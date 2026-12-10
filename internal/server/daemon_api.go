package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

// ===== 常驻插件调用、状态与接口（自 plugin_daemon.go 拆出，内容与顺序不变）=====

func (m *DaemonManager) CallContext(ctx context.Context, id, tool string, args map[string]any) (any, error) {
	m.mu.Lock()
	p := m.procs[id]
	m.mu.Unlock()
	if p == nil {
		return nil, fmt.Errorf("daemon %s 不存在", id)
	}
	if st := p.statusSnapshot(); st != dsRunning {
		return nil, fmt.Errorf("daemon %s 未运行（状态 %s）", id, st)
	}
	return p.callContext(ctx, tool, args, daemonCallTimeout)
}

func (p *daemonProc) call(tool string, args map[string]any) (any, error) {
	return p.callWithTimeout(tool, args, daemonCallTimeout)
}

func (p *daemonProc) callWithTimeout(tool string, args map[string]any, timeout time.Duration) (any, error) {
	return p.callContext(context.Background(), tool, args, timeout)
}

func (p *daemonProc) callContext(ctx context.Context, tool string, args map[string]any, timeout time.Duration) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := atomic.AddInt64(&p.nextID, 1)
	ch := make(chan rpcResp, 1)
	// Bind registration AND send to one process generation. A restart between
	// these operations must not send the old call into its replacement.
	p.lifecycleMu.Lock()
	if err := ctx.Err(); err != nil {
		p.lifecycleMu.Unlock()
		return nil, err
	}
	if p.statusSnapshot() != dsRunning {
		p.lifecycleMu.Unlock()
		return nil, errors.New("daemon 未运行，调用未执行")
	}
	p.mu.Lock()
	p.pending[id] = ch
	doneCh := p.doneCh
	p.mu.Unlock()
	p.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tool.call", "params": map[string]any{"tool": tool, "args": args, "workspace": pluginWorkspaceFromContext(ctx), "terminalContext": ctx.Value(terminalContextKey{})}})
	p.lifecycleMu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	defer func() {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
	}()
	select {
	case resp := <-ch:
		if resp.err != nil {
			return nil, &pluginCallFailure{message: resp.err.Message, diagnostic: resp.err.Diagnostic}
		}
		var v any
		if len(resp.result) > 0 {
			if err := json.Unmarshal(resp.result, &v); err != nil {
				return nil, fmt.Errorf("daemon 结果解析失败: %w", err)
			}
		}
		return v, nil
	case <-ctx.Done():
		p.stopTimedOutGeneration(doneCh)
		return nil, fmt.Errorf("daemon 调用已取消，执行实例已结束；执行结果待核实，未重放调用: %w", ctx.Err())
	case <-timer.C:
		// A deadline is not evidence that the handler stopped writing. Stop the
		// admitted process generation before releasing the caller's plugin queue.
		if p.stopTimedOutGeneration(doneCh) {
			return nil, errors.New("daemon 工具调用超时，插件已停止；执行结果待核实，请检查后再重启")
		}
		return nil, errors.New("daemon 工具调用超时，原执行实例已结束；执行结果待核实，未重放调用")
	case <-doneCh:
		return nil, errors.New("daemon 进程已退出")
	}
}

// lifecycleMu prevents a timeout from stopping a replacement started by an
// operator. A stopped generation cannot continue overlapping the next call.
func (p *daemonProc) stopTimedOutGeneration(generation chan struct{}) bool {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	p.mu.Lock()
	current := p.doneCh == generation
	p.mu.Unlock()
	if !current {
		return false
	}
	p.stop()
	p.appendEvent(daemonEvent{Type: "log", Level: "error", Message: "工具调用超时或取消，已停止对应执行实例；副作用结果待核实，不自动重放"})
	return true
}

// daemonStatusInfo 对外暴露的 daemon 状态行。
type daemonStatusInfo struct {
	ID         string `json:"id"`
	Daemon     bool   `json:"daemon"`
	Enabled    bool   `json:"enabled"`
	Status     string `json:"status"`
	Since      string `json:"since,omitempty"`
	CrashCount int    `json:"crashCount,omitempty"`
}

// List 返回所有 daemon 插件的状态（含从未启动者，默认 stopped）。
func (m *DaemonManager) List() []daemonStatusInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []daemonStatusInfo{}
	for _, reg := range m.app.pluginRegistry.Plugins {
		if !reg.Daemon {
			continue
		}
		info := daemonStatusInfo{ID: reg.ID, Daemon: true, Enabled: reg.Enabled, Status: string(dsStopped), CrashCount: 0}
		if p, ok := m.procs[reg.ID]; ok {
			info.Status = string(p.statusSnapshot())
			info.CrashCount = p.crashCountSnapshot()
			p.statusMu.RLock()
			if !p.since.IsZero() {
				info.Since = p.since.UTC().Format(time.RFC3339)
			}
			p.statusMu.RUnlock()
		}
		out = append(out, info)
	}
	return out
}

// Events 返回某 daemon 进程缓存的最近事件。
func (m *DaemonManager) Events(id string) []daemonEvent {
	m.mu.Lock()
	p := m.procs[id]
	m.mu.Unlock()
	if p == nil {
		return []daemonEvent{}
	}
	mu := p.eventMutex()
	mu.Lock()
	defer mu.Unlock()
	out := make([]daemonEvent, len(p.events))
	copy(out, p.events)
	return out
}

// ── HTTP 路由处理器 ──

func (a *App) listDaemons(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	jsonOut(w, 200, map[string]any{"daemons": a.daemons.List()})
}

func (a *App) daemonStartHandler(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	id := r.PathValue("id")
	// 仅在 a.mu 内做注册表快速校验与入口路径快照；慢进程（等待 node 宿主 ready，最长 15s）放锁外执行。
	a.mu.Lock()
	isDaemon, mainPath := a.daemonManifestSnapshotLocked(id)
	a.mu.Unlock()
	if !isDaemon {
		fail(w, 404, errors.New("非 daemon 插件"))
		return
	}
	if err := a.daemons.StartWithPath(id, mainPath); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, map[string]any{"id": id, "status": string(dsRunning)})
}

func (a *App) daemonStopHandler(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	id := r.PathValue("id")
	// 仅在 a.mu 内做注册表快速校验；慢停止（等待进程退出/宽限后 kill）放锁外执行。
	a.mu.Lock()
	isDaemon := a.isDaemonPlugin(id)
	a.mu.Unlock()
	if !isDaemon {
		fail(w, 404, errors.New("非 daemon 插件"))
		return
	}
	_ = a.daemons.Stop(id)
	jsonOut(w, 200, map[string]any{"id": id, "status": string(dsStopped)})
}

func (a *App) daemonRestartHandler(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	id := r.PathValue("id")
	// 仅在 a.mu 内做注册表快速校验与入口路径快照；慢重启（Stop+Start）放锁外执行。
	a.mu.Lock()
	isDaemon, mainPath := a.daemonManifestSnapshotLocked(id)
	a.mu.Unlock()
	if !isDaemon {
		fail(w, 404, errors.New("非 daemon 插件"))
		return
	}
	if err := a.daemons.RestartWithPath(id, mainPath); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, map[string]any{"id": id, "status": string(dsRunning)})
}

func (a *App) daemonEventsHandler(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := r.PathValue("id")
	events := a.daemons.Events(id)
	jsonOut(w, 200, map[string]any{"id": id, "events": events})
}

func (p *daemonProc) recordIncident(phase string, err error) {
	p.mu.Lock()
	version := p.version
	p.mu.Unlock()
	p.app.recordIncident(context.Background(), incident{Module: "plugins", Phase: phase, Plugin: p.id, PluginVersion: version}, err, time.Time{})
}
