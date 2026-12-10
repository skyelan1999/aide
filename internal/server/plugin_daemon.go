package server

/* 协议 v1.2：daemon（常驻守护）宿主管理器。
 *
 * 每个 daemon 插件对应一个长驻 `node -e <pluginHostJS> daemon <pluginPath>` 子进程，
 * Go 与子进程之间用 stdio 行分隔 JSON-RPC 通信（见 docs/plugins/daemon-protocol.md）。
 *
 * 安全模型：
 *   - daemon 插件默认全部禁用，仅当 manifest 声明 `"daemon": true` 且注册表显式 enabled 才会被自动拉起；
 *   - 管理器自身不监听网络端口；协议插件如需绑定套接字，必须仅绑 127.0.0.1（通过 AIDE_DAEMON_BIND 传递）；
 *   - 崩溃后指数退避重启（1s→2s→4s→8s，封顶 30s）；连续健康运行 60s 后重置退避基数。
 *
 * 本文件只新增，不改 #30（会话）/#31（数据目录）/#38（密钥库）区域。
 */

import (
	"container/list"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

const (
	daemonEventCap     = 1000              // 每个 daemon 进程事件环形缓存容量
	daemonPingInterval = 30 * time.Second  // 心跳周期
	daemonPingTimeout  = 5 * time.Second   // 心跳等待 pong 超时，超时即判崩溃
	daemonCallTimeout  = 310 * time.Second // 覆盖 Python 工具最长 280s 与 IPC 收尾
	daemonStartTimeout = 15 * time.Second  // 启动等待 ready 事件超时
	daemonMaxBackoff   = 30 * time.Second  // 崩溃退避上限
	daemonBaseBackoff  = time.Second       // 首次崩溃退避
	daemonResetUptime  = 60 * time.Second  // 连续健康运行超过此时长则重置退避基数
	daemonGraceStop    = 3 * time.Second   // 优雅停止宽限，超时后 SIGKILL
)

type daemonStatus string

const (
	dsRunning daemonStatus = "running"
	dsStopped daemonStatus = "stopped"
	dsBackoff daemonStatus = "backoff"
	dsCrashed daemonStatus = "crashed"
)

// daemonEvent 是守护进程上报的一条事件（traffic/event/log），Go 侧环形缓存最近 N 条。
type daemonEvent struct {
	Type             string                 `json:"type"`
	Time             string                 `json:"time,omitempty"`
	Direction        string                 `json:"direction,omitempty"`
	Length           int                    `json:"length,omitempty"`
	PayloadTruncated bool                   `json:"payloadTruncated,omitempty"`
	Subtype          string                 `json:"subtype,omitempty"`
	Message          string                 `json:"message,omitempty"`
	Level            string                 `json:"level,omitempty"`
	Diagnostic       *pluginFailureMetadata `json:"diagnostic,omitempty"`
}

type rpcError struct {
	Code       int                    `json:"code"`
	Message    string                 `json:"message"`
	Diagnostic *pluginFailureMetadata `json:"diagnostic,omitempty"`
}

type rpcResp struct {
	result json.RawMessage
	err    *rpcError
}

// daemonProc 单个 daemon 插件的运行态。
type daemonProc struct {
	app          *App
	version      string
	environment  *executionEnvironment
	id           string
	pluginPath   string
	settingsJSON string
	lifecycleMu  sync.Mutex // 串行化 Start/Stop，防止并发启动多个 supervise 循环
	cmd          *exec.Cmd
	stdin        io.WriteCloser

	mu            sync.Mutex // 保护 cmd/stdin/pending/nextID
	nextID        int64
	pending       map[int64]chan rpcResp
	terminalReads map[int64]struct{} // kept until response or replacement process, even if browser disconnects
	readyCh       chan struct{}
	doneCh        chan struct{}
	stopCh        chan struct{}

	statusMu   sync.RWMutex
	status     daemonStatus
	since      time.Time
	crashCount int

	eventsMu     sync.Mutex
	events       []daemonEvent
	eventPool    *daemonEventPool
	eventBytes   int
	eventWeights []int
	eventRefs    []*list.Element
	eventDrops   int

	startedAt time.Time
	backoff   time.Duration

	// launchHook 测试注入点：非 nil 时由 spawn 调用以代替真实 node 宿主进程。
	// 钩子应在进程就绪后 close(readyCh)、在进程退出后 close(doneCh)，并监听 p.stopCh 触发退出。
	// 生产为 nil，走真实 exec.Command("node",...)。
	launchHook func(readyCh, doneCh chan struct{})
}

// DaemonManager 管理所有 daemon 插件子进程的生命周期。
type DaemonManager struct {
	app         *App
	pluginsPath string
	mu          sync.Mutex
	procs       map[string]*daemonProc
	eventPool   *daemonEventPool
}

func newDaemonManager(a *App) *DaemonManager {
	return &DaemonManager{app: a, pluginsPath: a.pluginsPath, procs: map[string]*daemonProc{}, eventPool: &daemonEventPool{}}
}

// closeReadyOnce 幂等地就绪信号 readyCh（readLoop 与测试 launchHook 共用，避免重启循环重复 close）。
func (p *daemonProc) closeReadyOnce() {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.readyCh:
	default:
		close(p.readyCh)
	}
}

func (p *daemonProc) setStatus(s daemonStatus) {
	p.statusMu.Lock()
	p.status = s
	p.since = time.Now()
	p.statusMu.Unlock()
}

func (p *daemonProc) statusSnapshot() daemonStatus {
	p.statusMu.RLock()
	defer p.statusMu.RUnlock()
	return p.status
}

func (p *daemonProc) crashCountSnapshot() int {
	p.statusMu.RLock()
	defer p.statusMu.RUnlock()
	return p.crashCount
}

// isDaemonPlugin 报告某 id 是否在注册表中声明为 daemon 插件。
func (a *App) isDaemonPlugin(id string) bool {
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id {
			return p.Daemon
		}
	}
	return false
}

// daemonManifestSnapshotLocked 在持有 a.mu 时快照某 id 是否为 daemon 插件及其入口在磁盘上的路径。
// 调用方据此放锁后再做慢进程启停，避免在 a.mu 锁外读注册表切片引入数据竞争。
// 必须持有 a.mu 调用。
func (a *App) daemonManifestSnapshotLocked(id string) (isDaemon bool, mainPath string) {
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id {
			main := p.Main
			if main == "" {
				main = "index.js"
			}
			return p.Daemon, filepath.Join(a.pluginsPath, id, main)
		}
	}
	return false, ""
}

func (a *App) daemonPluginMain(id string) string {
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id {
			main := p.Main
			if main == "" {
				main = "index.js"
			}
			return filepath.Join(a.pluginsPath, id, main)
		}
	}
	return filepath.Join(a.pluginsPath, id, "index.js")
}
