package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// This bridge is deliberately process-local. Harbor owns the disposable task
// container and exposes only a short-lived localhost endpoint; AIDE stores its
// URL and capability in memory under one authenticated, assisted-auto session.
type terminalBenchBridge struct {
	SessionID  string
	URL        string
	Token      string
	SkillsRoot string
	MCPServers string
}

// Only an opted-in server accepts local API clients with the workbench token.
func benchClientAllowed(r *http.Request) bool {
	return os.Getenv("AIDE_TERMINAL_BENCH") == "1" && !lanAuthorized(r) && isLoopbackHost(r.Host) && r.Header.Get("Origin") == "" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// Only inspect live bindings. Ordinary tool calls must not scan the entire
// session history. Persisted trial runs cannot be retried or resumed.
func (a *App) unmarkedTrialLocked(task *Task) bool {
	if task == nil || task.TerminalBenchBridgeRequired {
		return false
	}
	for id := range a.benchBridges {
		if s := a.sessions[id]; s != nil && len(s.Runs) == 1 && s.Runs[0] == task {
			return true
		}
	}
	return false
}

func (a *App) terminalBenchBridgeForTask(task *Task) (terminalBenchBridge, bool) {
	if task == nil {
		return terminalBenchBridge{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !task.TerminalBenchBridgeRequired {
		return terminalBenchBridge{}, a.unmarkedTrialLocked(task)
	}
	session := a.approvalSessionLocked(task)
	if session != nil && session.TerminalBenchBridgeRequired {
		bridge := a.benchBridges[session.ID]
		if a.benchCurrentLocked(task, bridge) {
			return bridge, true
		}
		return terminalBenchBridge{}, true
	}
	return terminalBenchBridge{}, task.TerminalBenchBridgeRequired
}

func validTerminalBenchBridgeURL(raw string) bool {
	allowLocalhost := runtime.GOOS == "darwin" && os.Getenv("AIDE_TERMINAL_BENCH_LOCALHOST") == "1"
	return validTerminalBenchBridgeURLForHost(raw, allowLocalhost)
}

// The host-only broker can also be reached directly by an explicitly opted-in
// native macOS server. Keep the address canonical and disallow redirects.
func validTerminalBenchBridgeURLForHost(raw string, allowLocalhost bool) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/execute" {
		return false
	}
	host := u.Hostname()
	if host != "host.docker.internal" && !(allowLocalhost && host == "127.0.0.1") {
		return false
	}
	port := u.Port()
	if port == "" {
		return false
	}
	p, err := strconv.Atoi(port)
	return err == nil && p >= 1024 && p <= 65535 && raw == "http://"+host+":"+strconv.Itoa(p)+"/execute"
}

func (a *App) putTerminalBenchBridge(w http.ResponseWriter, r *http.Request) {
	if !benchClientAllowed(r) {
		fail(w, http.StatusForbidden, errors.New("Harbor 桥接仅供已启用本地测试的客户端使用"))
		return
	}
	var in struct {
		URL        string   `json:"url"`
		Token      string   `json:"token"`
		Protocol   int      `json:"protocol"`
		SkillsRoot string   `json:"skillsRoot,omitempty"`
		MCPServers []string `json:"mcpServers,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		return
	}
	servers, serverErr := terminalBenchMCPNames(in.MCPServers)
	if serverErr != nil || in.Protocol != 2 || !validTerminalBenchBridgeURL(in.URL) || !validBenchSkillsRoot(in.SkillsRoot) || len(in.Token) < 32 || len(in.Token) > 256 || strings.ContainsAny(in.Token, "\r\n\x00") {
		fail(w, http.StatusBadRequest, errors.New("本地 Terminal-Bench 桥接地址或令牌无效"))
		return
	}
	sessionID := r.PathValue("id")
	a.mu.Lock()
	session := a.sessionLocked(sessionID)
	if session == nil || session.Deleted {
		a.mu.Unlock()
		fail(w, http.StatusNotFound, errors.New("会话不存在"))
		return
	}
	if session.ApprovalMode != sessionApprovalAssistedAuto || a.workspaceMode() == "ssh" || a.approvalAudit == nil {
		a.mu.Unlock()
		fail(w, http.StatusForbidden, errors.New("桥接只允许绑定到已通过身份授权的辅助通过会话"))
		return
	}
	if _, bound := a.benchBridges[sessionID]; bound || session.TerminalBenchBridgeRequired || len(session.Runs) != 0 || session.ParentID != "" || len(session.Messages) != 0 {
		a.mu.Unlock()
		fail(w, http.StatusConflict, errors.New("每个 Harbor trial 必须绑定新的空白会话"))
		return
	}
	wasRequired := session.TerminalBenchBridgeRequired
	session.TerminalBenchBridgeRequired = true
	if err := a.save(session); err != nil {
		session.TerminalBenchBridgeRequired = wasRequired
		a.mu.Unlock()
		fail(w, http.StatusServiceUnavailable, errors.New("无法持久化 Harbor 专用会话隔离标记，未启用桥接"))
		return
	}
	if err := a.approvalAudit.append(approvalAuditEntry{Action: "terminal_bench_bridge_bound", SessionID: sessionID, Mode: sessionApprovalAssistedAuto, Detail: "一次性本地 Harbor 隔离任务桥接；地址与令牌仅存内存"}); err != nil {
		session.TerminalBenchBridgeRequired = wasRequired
		_ = a.save(session)
		a.mu.Unlock()
		fail(w, http.StatusServiceUnavailable, errors.New("审批审计日志不可写，未启用桥接"))
		return
	}
	if a.benchBridges == nil {
		a.benchBridges = make(map[string]terminalBenchBridge)
	}
	a.benchBridges[sessionID] = terminalBenchBridge{SessionID: sessionID, URL: strings.TrimSpace(in.URL), Token: in.Token, SkillsRoot: in.SkillsRoot, MCPServers: servers}
	a.mu.Unlock()
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "protocol": 2, "scope": "session", "sessionId": sessionID})
}

func (a *App) deleteTerminalBenchBridge(w http.ResponseWriter, r *http.Request) {
	if !benchClientAllowed(r) {
		fail(w, http.StatusForbidden, errors.New("Harbor 桥接仅供已启用本地测试的客户端使用"))
		return
	}
	sessionID := r.PathValue("id")
	a.mu.Lock()
	_, loaded := a.benchBridges[sessionID]
	delete(a.benchBridges, sessionID)
	a.mu.Unlock()
	if loaded && a.approvalAudit != nil {
		if err := a.approvalAudit.append(approvalAuditEntry{Action: "terminal_bench_bridge_cleared", SessionID: sessionID, Mode: sessionApprovalAssistedAuto, Detail: "本地 Harbor 隔离任务桥接已清除"}); err != nil {
			fail(w, http.StatusServiceUnavailable, errors.New("桥接已关闭，但审批审计日志写入失败"))
			return
		}
	}
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "scope": "session"})
}

type terminalBenchCommandResult struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ReturnCode int    `json:"return_code"`
}

func (a *App) benchCurrentLocked(task *Task, bridge terminalBenchBridge) bool {
	if task == nil || !task.TerminalBenchBridgeRequired || task.StopRequested || bridge.SessionID == "" || bridge.URL == "" || bridge.Token == "" {
		return false
	}
	session := a.approvalSessionLocked(task)
	if session == nil || session.Deleted || session.ID != bridge.SessionID || !session.TerminalBenchBridgeRequired || session.ApprovalMode != sessionApprovalAssistedAuto {
		return false
	}
	v, ok := a.benchBridges[session.ID]
	return ok && v == bridge
}

func (a *App) exchangeBench(parent context.Context, task *Task, bridge terminalBenchBridge, request map[string]any, timeoutSec int, result any) error {
	return a.exchangeBenchRequest(parent, task, bridge, request, timeoutSec, result, false)
}

// reviewRead permits bounded read-only evidence while this exact trial is
// reviewing a pending command. It never permits shell execution or writes.
func (a *App) exchangeBenchRequest(parent context.Context, task *Task, bridge terminalBenchBridge, request map[string]any, timeoutSec int, result any, reviewRead bool) error {
	a.mu.Lock()
	reviewing := reviewRead && (request["op"] == "read" || request["op"] == "executable_metadata" || request["op"] == "path_metadata" || request["op"] == "python_runtime_metadata" || request["op"] == "python_inline_runtime_metadata") && task != nil &&
		task.Status == "awaiting_clarification" && task.ApprovalState == "reviewing" &&
		task.approvalCtx != nil && !task.approvalAnswered
	current := a.benchCurrentLocked(task, bridge) && (task.Status == "running" || reviewing) && a.workspaceMode() != "ssh"
	if sandboxMode(a.settings.SandboxMode) == "read-only" {
		if command, ok := request["command"].(string); ok && !shellIsProvenReadOnly(command) {
			current = false
		}
		if request["op"] == "write" || request["op"] == "mcp" {
			current = false
		}
	}
	a.mu.Unlock()
	if !current || parent.Err() != nil {
		return errors.New("Harbor 桥接未激活或会话已变化，操作未执行")
	}
	request["protocol"], request["sessionId"], request["runId"], request["timeoutSec"] = 2, bridge.SessionID, task.ID, timeoutSec
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutSec+5)*time.Second)
	defer cancel()
	body, err := json.Marshal(request)
	if err != nil {
		return errors.New("无法编码 Harbor 请求")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bridge.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("Harbor 桥接请求无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bridge.Token)
	if u, parseErr := url.Parse(bridge.URL); parseErr == nil {
		req.Host = net.JoinHostPort("localhost", u.Port())
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // never forward a local capability to an HTTP proxy
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	transport.CloseIdleConnections()
	if err != nil {
		return errors.New("本地 Harbor 任务容器桥接连接失败或超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("本地 Harbor 任务容器桥接返回 HTTP %d", resp.StatusCode)
	}

	limit := int64(512 << 10)
	if request["op"] == "image" {
		limit = 6 << 20
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(raw)) > limit || json.Unmarshal(raw, result) != nil {
		return errors.New("本地 Harbor 桥接响应格式错误或超限")
	}
	return nil
}

func (a *App) benchTimeout(ctx context.Context) int {
	if n, ok := shellTimeoutOverride(ctx); ok {
		return n
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if n := a.settings.ShellTimeout; n > 0 && n <= maxShellCommandTimeoutSec {
		return n
	}
	return 60
}

func (a *App) executeTerminalBenchCommand(parent context.Context, task *Task, bridge terminalBenchBridge, command string) (string, int, error) {
	result := terminalBenchCommandResult{ReturnCode: -1}
	if err := a.exchangeBench(parent, task, bridge, map[string]any{"op": "shell", "command": command}, a.benchTimeout(parent), &result); err != nil {
		return "", -1, err
	}
	if len(result.Stdout) > 32768 || len(result.Stderr) > 32768 {
		return "", -1, errors.New("Harbor 命令输出过大，请缩小查询范围")
	}
	out := result.Stdout
	if strings.TrimSpace(result.Stderr) != "" {
		if out != "" {
			out += "\n"
		}
		out += "[stderr]\n" + result.Stderr
	}
	return out, result.ReturnCode, nil
}
