package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// ===== 常驻插件启动、停止与 RPC（自 plugin_daemon.go 拆出，内容与顺序不变）=====

// restore 容器/进程重启后按注册表期望状态自动恢复：声明 daemon、enabled 且允许自启动的插件自动拉起。
// 旧注册表没有 autoStart 字段，pluginAutoStart 将其视为 true，保持升级前行为。
func (m *DaemonManager) restore() {
	for _, p := range m.app.pluginRegistry.Plugins {
		if p.Daemon && p.Enabled && pluginAutoStart(p) {
			if err := m.Start(p.ID); err != nil {
				log.Printf("[daemon] 自动恢复 %s 失败: %v", p.ID, err)
			}
		}
	}
}

// Start 启动（或复用）一个 daemon 插件；幂等。
// 主文件路径由调用方在持 a.mu 时快照后传入（见 StartWithPath），避免在锁外读注册表引入数据竞争。
func (m *DaemonManager) Start(id string) error {
	return m.StartWithPath(id, m.app.daemonPluginMain(id))
}

// StartWithPath 是 Start 的实现；pluginMain 为该插件入口在磁盘上的绝对路径。
// 慢进程（go p.supervise → 实际 spawn node 宿主、等待 ready）在 m.mu 与 a.mu 之外进行：
// 本函数只在 m.mu 内做注册表登记/状态句柄的快速更新，随后即放锁，绝不在锁内等待子进程。
func (m *DaemonManager) StartWithPath(id, pluginMain string) error {
	settings := map[string]any{}
	m.app.mu.Lock()
	for _, reg := range m.app.pluginRegistry.Plugins {
		if reg.ID == id {
			settings = pluginSettingsOrEmpty(reg.Settings)
			break
		}
	}
	m.app.mu.Unlock()
	return m.StartWithSettings(id, pluginMain, settings)
}

// StartWithSettings starts a daemon with its workspace-local non-secret settings snapshot.
func (m *DaemonManager) StartWithSettings(id, pluginMain string, settings map[string]any) error {
	if retiredNativeCapabilityPlugin(id) {
		return errNativeCapabilityPluginRetired
	}
	if id == retiredOfficePluginID {
		return errRetiredOfficePlugin
	}
	version := ""
	// Read the package being started, not the old registry entry during upgrade.
	if file, openErr := os.Open(filepath.Join(filepath.Dir(pluginMain), "manifest.json")); openErr == nil {
		var manifest struct {
			Version string `json:"version"`
		}
		if json.NewDecoder(io.LimitReader(file, 64<<10)).Decode(&manifest) == nil {
			version = manifest.Version
		}
		file.Close()
	}
	settingsBytes, err := json.Marshal(pluginSettingsOrEmpty(settings))
	if err != nil || len(settingsBytes) > 32<<10 {
		return errors.New("daemon 插件设置无法序列化或超过 32 KiB")
	}
	m.mu.Lock()
	if m.eventPool == nil {
		m.eventPool = &daemonEventPool{}
	}
	p, exists := m.procs[id]
	if !exists {
		p = &daemonProc{
			app:          m.app,
			environment:  m.app.executionEnvironment,
			id:           id,
			pluginPath:   pluginMain,
			settingsJSON: string(settingsBytes),
			pending:      map[int64]chan rpcResp{},
			events:       []daemonEvent{},
			eventPool:    m.eventPool,
			stopCh:       make(chan struct{}),
			backoff:      daemonBaseBackoff,
		}
		m.procs[id] = p
	}
	m.mu.Unlock()

	// Keep the per-process lifecycle serialized while starting and waiting for
	// readiness. In particular, another Start must not launch a second
	// supervisor before the first spawn has published its running state.
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	if exists {
		p.mu.Lock()
		p.settingsJSON = string(settingsBytes)
		p.mu.Unlock()
	}
	m.mu.Lock()
	st := p.statusSnapshot()
	already := st == dsRunning || st == dsBackoff
	if already {
		m.mu.Unlock()
		return nil
	}
	// 重新进入运行：重置 stopCh 与退避
	p.mu.Lock()
	p.pluginPath = pluginMain
	p.version = version
	p.stopCh = make(chan struct{})
	readyCh := make(chan struct{})
	p.readyCh = readyCh
	p.mu.Unlock()
	m.mu.Unlock()

	go p.supervise()

	// 等待 ready（supervise 内首次 spawn 成功后会关闭 readyCh）
	deadline := time.Now().Add(daemonStartTimeout)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		rc := p.readyCh
		p.mu.Unlock()
		if rc != nil {
			select {
			case <-rc:
				return nil
			case <-time.After(100 * time.Millisecond):
			}
		} else {
			time.Sleep(30 * time.Millisecond)
		}
		if st2 := p.statusSnapshot(); st2 == dsCrashed {
			return fmt.Errorf("daemon %s 启动失败", id)
		}
	}
	return fmt.Errorf("daemon %s 启动超时（%v 内未就绪）", id, daemonStartTimeout)
}

// supervise 是单个 daemon 插件的重启循环：spawn → 等待退出 → 退避 → 再 spawn。
func (p *daemonProc) supervise() {
	for {
		p.spawn()
		p.mu.Lock()
		done := p.doneCh
		stop := p.stopCh
		p.mu.Unlock()
		<-done // 等待本次进程退出

		select {
		case <-stop:
			p.setStatus(dsStopped)
			return
		default:
		}

		// 异常退出：退避重启
		if p.app != nil {
			p.recordIncident("daemon-restart", errors.New("daemon process exited unexpectedly"))
		}
		p.statusMu.Lock()
		p.crashCount++
		uptime := time.Since(p.startedAt)
		if uptime > daemonResetUptime {
			p.backoff = daemonBaseBackoff // 长时间健康后崩溃，重置退避基数
		}
		delay := p.backoff
		p.statusMu.Unlock()
		p.setStatus(dsBackoff)
		log.Printf("[daemon] %s 异常退出（已运行 %v），%v 后第 %d 次重启", p.id, uptime.Truncate(time.Second), delay, p.crashCount)

		select {
		case <-time.After(delay):
		case <-stop:
			p.setStatus(dsStopped)
			return
		}
		p.statusMu.Lock()
		p.backoff *= 2
		if p.backoff > daemonMaxBackoff {
			p.backoff = daemonMaxBackoff
		}
		p.statusMu.Unlock()
	}
}

// spawn 拉起一次子进程，建立 stdio JSON-RPC。
func (p *daemonProc) spawn() {
	p.mu.Lock()
	if hook := p.launchHook; hook != nil {
		// 测试替身：不拉起真实 node；由钩子模拟慢启动（就绪后 close readyCh）与退出（close doneCh）。
		doneCh := make(chan struct{})
		p.pending = map[int64]chan rpcResp{}
		p.terminalReads = nil
		p.doneCh = doneCh
		readyCh := p.readyCh
		p.mu.Unlock()
		p.setStatus(dsRunning)
		go hook(readyCh, doneCh)
		return
	}
	cmd := exec.Command("node", "-e", pluginHostJS, "daemon", p.pluginPath)
	configurePluginProcess(cmd, false)
	settingsJSON := p.settingsJSON
	// 与 v1.1 短命进程同一受限环境；AIDE_DAEMON_BIND 告知协议插件仅绑回环。
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide", "AIDE_DAEMON=1", "AIDE_DAEMON_BIND=127.0.0.1", "AIDE_PLUGIN_SETTINGS=" + settingsJSON}
	var cleanup = func() {}
	if p.environment != nil {
		var err error
		cmd, cleanup, err = p.environment.command(p.environment.ctx, []string{"daemon", p.pluginPath}, cmd.Env)
		if err != nil {
			p.doneCh = make(chan struct{})
			close(p.doneCh)
			p.mu.Unlock()
			p.setStatus(dsCrashed)
			return
		}
		configurePluginProcess(cmd, true)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		p.mu.Unlock()
		log.Printf("[daemon] %s stdin 管道失败: %v", p.id, err)
		p.setStatus(dsCrashed)
		p.mu.Lock()
		p.doneCh = make(chan struct{})
		close(p.doneCh)
		p.mu.Unlock()
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.mu.Unlock()
		p.setStatus(dsCrashed)
		p.mu.Lock()
		p.doneCh = make(chan struct{})
		close(p.doneCh)
		p.mu.Unlock()
		return
	}
	doneCh := make(chan struct{})
	p.stdin = stdin
	p.pending = map[int64]chan rpcResp{}
	p.terminalReads = nil
	p.doneCh = doneCh
	p.mu.Unlock()

	if err := cmd.Start(); err != nil {
		cleanup()
		log.Printf("[daemon] %s 启动失败: %v", p.id, err)
		p.setStatus(dsCrashed)
		close(doneCh)
		return
	}
	p.mu.Lock()
	p.cmd = cmd
	p.mu.Unlock()
	p.startedAt = time.Now()
	p.setStatus(dsRunning)
	go p.readLoop(stdout, doneCh, cmd)
	go p.heartbeat(doneCh)
	go func() { _ = cmd.Wait(); cleanup() }() // 回收进程；stdout EOF 由 readLoop 处理
}

// readLoop 逐行解析子进程 stdout：响应路由到 pending，事件入缓存，pong 更新心跳。
func (p *daemonProc) readLoop(stdout io.ReadCloser, doneCh chan struct{}, cmd *exec.Cmd) {
	defer close(doneCh)
	defer func() { _ = killPluginProcess(cmd) }()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var msg struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if msg.Method == "event" {
			var ev daemonEvent
			_ = json.Unmarshal(msg.Params, &ev)
			ev.Diagnostic = sanitizedPluginFault(ev.Diagnostic)
			p.appendEvent(ev)
			if p.app != nil && ev.Type == "log" && ev.Level == "error" {
				p.recordIncident("daemon-event", &pluginCallFailure{message: ev.Message, diagnostic: ev.Diagnostic})
			}
			if ev.Subtype == "ready" {
				p.mu.Lock()
				select {
				case <-p.readyCh:
				default:
					close(p.readyCh)
				}
				p.mu.Unlock()
			}
			continue
		}
		if msg.Method == "pong" {
			continue
		}
		if msg.ID != nil {
			p.mu.Lock()
			ch, ok := p.pending[*msg.ID]
			if ok {
				delete(p.pending, *msg.ID)
				delete(p.terminalReads, *msg.ID)
			}
			p.mu.Unlock()
			if ok {
				ch <- rpcResp{result: msg.Result, err: msg.Error}
			}
		}
	}
}

// heartbeat 周期 ping；超时未 pong 视为崩溃，杀掉进程触发重启。
func (p *daemonProc) heartbeat(doneCh chan struct{}) {
	p.mu.Lock()
	stopCh := p.stopCh
	p.mu.Unlock()
	t := time.NewTicker(daemonPingInterval)
	defer t.Stop()
	for {
		select {
		case <-doneCh:
			return
		case <-stopCh:
			return
		case <-t.C:
		}
		id := atomic.AddInt64(&p.nextID, 1)
		ch := make(chan rpcResp, 1)
		p.mu.Lock()
		p.pending[id] = ch
		p.mu.Unlock()
		p.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "ping"})
		select {
		case <-ch:
		case <-time.After(daemonPingTimeout):
			log.Printf("[daemon] %s 心跳超时，判定崩溃", p.id)
			if p.app != nil {
				p.recordIncident("daemon-heartbeat", context.DeadlineExceeded)
			}
			p.killGeneration(doneCh)
			return
		case <-doneCh:
			return
		}
	}
}

func (p *daemonProc) kill() {
	p.killGeneration(nil)
}

func (p *daemonProc) killGeneration(generation chan struct{}) {
	p.mu.Lock()
	if generation != nil && p.doneCh != generation {
		p.mu.Unlock()
		return
	}
	cmd := p.cmd
	p.mu.Unlock()
	_ = killPluginProcess(cmd)
}

func (p *daemonProc) send(obj any) {
	b, err := json.Marshal(obj)
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stdin == nil {
		return
	}
	_, _ = p.stdin.Write(b)
	_, _ = p.stdin.Write([]byte("\n"))
}

func (p *daemonProc) appendEvent(ev daemonEvent) {
	p.retainEvent(ev)
}

// Stop 终止 daemon 插件并释放其占用的端口（协议插件 stop() 钩子负责关套接字）。
func (m *DaemonManager) Stop(id string) error {
	m.mu.Lock()
	p := m.procs[id]
	m.mu.Unlock()
	if p == nil {
		return nil
	}
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	p.stop()
	return nil
}

func (p *daemonProc) stop() {
	p.mu.Lock()
	select {
	case <-p.stopCh: // 已关闭
	default:
		close(p.stopCh)
	}
	stdin := p.stdin
	cmd := p.cmd
	p.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close() // stdin EOF → 宿主进入 stop() → 退出
	}
	p.mu.Lock()
	done := p.doneCh
	p.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(daemonGraceStop):
			_ = killPluginProcess(cmd)
			<-done
		}
	}
	_ = killPluginProcess(cmd)
	p.setStatus(dsStopped)
}

// Restart 先 Stop 再 Start。
func (m *DaemonManager) Restart(id string) error {
	return m.RestartWithPath(id, m.app.daemonPluginMain(id))
}

// RestartWithPath 是 Restart 的实现；pluginMain 为入口磁盘路径（调用方持 a.mu 时快照）。
func (m *DaemonManager) RestartWithPath(id, pluginMain string) error {
	settings := map[string]any{}
	m.app.mu.Lock()
	for _, reg := range m.app.pluginRegistry.Plugins {
		if reg.ID == id {
			settings = pluginSettingsOrEmpty(reg.Settings)
			break
		}
	}
	m.app.mu.Unlock()
	return m.RestartWithSettings(id, pluginMain, settings)
}

func (m *DaemonManager) RestartWithSettings(id, pluginMain string, settings map[string]any) error {
	_ = m.Stop(id)
	return m.StartWithSettings(id, pluginMain, settings)
}

// StopAll 应用关闭时调用。
func (m *DaemonManager) StopAll() {
	m.mu.Lock()
	procs := make([]*daemonProc, 0, len(m.procs))
	for _, p := range m.procs {
		procs = append(procs, p)
	}
	m.mu.Unlock()
	var stopped sync.WaitGroup
	for _, p := range procs {
		stopped.Add(1)
		go func(p *daemonProc) {
			defer stopped.Done()
			p.lifecycleMu.Lock()
			defer p.lifecycleMu.Unlock()
			p.stop()
		}(p)
	}
	stopped.Wait()
}

// Call 经 IPC 转发一次工具调用，等待结果。
func (m *DaemonManager) Call(id, tool string, args map[string]any) (any, error) {
	return m.CallContext(context.Background(), id, tool, args)
}
