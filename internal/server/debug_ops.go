package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ===== 错误、连通性与管理接口（自 debug.go 拆出，内容与顺序不变）=====

// debugPingProvider 只读连通性探测：测 HTTP 可达与延迟，不回传模型列表、不发起推理。
func (a *App) debugPingProvider(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	baseURL := a.settings.BaseURL
	hasKey := a.hasModelAPIKey()
	key, keyErr := a.modelAPIKeyLocked()
	a.mu.Unlock()
	if baseURL == "" {
		fail(w, 400, errors.New("未配置 Provider Base URL"))
		return
	}
	if keyErr != nil {
		// 不以空凭据探测已配置但暂不可用的 Provider，否则会把本地保险库
		// 问题伪装成上游 401。错误本身不包含任何凭据。
		fail(w, http.StatusConflict, errors.New("模型 API 凭证已配置但当前不可用；请在本机解锁凭证保险库后重试"))
		return
	}
	if !hasKey {
		fail(w, 400, errors.New("未配置模型 API Key，无法进行需要认证的 Provider 探测"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	reachable := err == nil
	status := 0
	if reachable {
		status = resp.StatusCode
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
		_ = resp.Body.Close()
	}
	a.debugMu.Lock()
	a.providerHealth = providerHealth{reachable: reachable, lastProbeMs: int(elapsed.Milliseconds()), checkedAt: time.Now().UTC()}
	a.debugMu.Unlock()
	if err != nil {
		a.pushError("provider", "", "", "ping: "+err.Error())
	}
	host := baseURL
	if u, perr := url.Parse(baseURL); perr == nil && u.Host != "" {
		host = u.Host
	}
	jsonOut(w, 200, map[string]any{
		"reachable":   reachable,
		"host":        host,
		"httpStatus":  status,
		"lastProbeMs": int(elapsed.Milliseconds()),
		"checkedAt":   time.Now().UTC().Format(time.RFC3339Nano),
	})
}

// debugDiagnosticBundle 导出脱敏诊断包：overview + errors 摘要 + 最近 5 个 run 头部。
func (a *App) debugDiagnosticBundle(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	baseURL := a.settings.BaseURL
	a.mu.Unlock()
	host := baseURL
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host = u.Host
	}

	type bundleRun struct {
		SessionID string `json:"sessionId"`
		RunID     string `json:"runId"`
		Status    string `json:"status"`
		Model     string `json:"model,omitempty"`
		Failures  int    `json:"failures,omitempty"`
		Error     string `json:"error,omitempty"`
	}
	type bundlePlugin struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Enabled bool   `json:"enabled"`
		Daemon  bool   `json:"daemon"`
	}
	type bundle struct {
		GeneratedAt      string             `json:"generatedAt"`
		Version          string             `json:"version"`
		Revision         string             `json:"revision"`
		UptimeSec        int64              `json:"uptimeSec"`
		ProviderHost     string             `json:"providerHost"`
		Errors           []recentError      `json:"recentErrors"`
		Incidents        []incident         `json:"incidents"`
		Plugins          []bundlePlugin     `json:"plugins"`
		Daemons          []daemonStatusInfo `json:"daemons"`
		DiagnosticHealth map[string]uint64  `json:"diagnosticHealth"`
		Runs             []bundleRun        `json:"recentRuns"`
	}
	b := bundle{
		GeneratedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		Version:      a.version,
		Revision:     a.buildCommit,
		UptimeSec:    int64(time.Since(a.startedAt).Seconds()),
		ProviderHost: host,
	}
	a.debugMu.Lock()
	errs := make([]recentError, len(a.errorRing))
	copy(errs, a.errorRing)
	a.debugMu.Unlock()
	for i := range errs {
		errs[i].Message = debugRedactedError(errs[i].Message)
	}
	if len(errs) > 50 {
		errs = errs[len(errs)-50:]
	}
	b.Errors = errs
	b.Incidents, b.DiagnosticHealth = a.incidentSnapshot()

	type st struct {
		Updated string
		Run     bundleRun
	}
	var recent []st
	a.mu.Lock()
	for _, p := range a.pluginRegistry.Plugins {
		b.Plugins = append(b.Plugins, bundlePlugin{ID: incidentIdentifier(p.ID), Version: incidentIdentifier(p.Version), Enabled: p.Enabled, Daemon: p.Daemon})
	}
	if a.daemons != nil {
		b.Daemons = a.daemons.List()
	}
	for _, s := range a.sessions {
		if s.Deleted {
			continue
		}
		for _, t := range s.Runs {
			recent = append(recent, st{
				Updated: s.Updated,
				Run:     bundleRun{SessionID: s.ID, RunID: t.ID, Status: t.Status, Model: t.Model, Failures: t.Failures, Error: debugRedactedError(t.Error)},
			})
		}
	}
	a.mu.Unlock()
	sort.Slice(recent, func(i, j int) bool { return recent[i].Updated > recent[j].Updated })
	if len(recent) > 5 {
		recent = recent[:5]
	}
	for _, x := range recent {
		b.Runs = append(b.Runs, x.Run)
	}
	jsonOut(w, 200, b)
}

// ──────────────────────────── 管理面（普通 access-token） ────────────────────────────

// debugAdminToken 生成/轮换调试令牌；明文仅本次返回一次，落盘仅哈希。
func (a *App) debugAdminToken(w http.ResponseWriter, r *http.Request) {
	raw := make([]byte, debugTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		fail(w, 500, err)
		return
	}
	plain := hex.EncodeToString(raw)
	now := time.Now().UTC()
	exp := now.Add(debugTokenTTL)
	a.mu.Lock()
	a.settings.DebugTokenHash = sha256Hex(plain)
	a.settings.DebugTokenCreatedAt = now.Format(time.RFC3339Nano)
	a.settings.DebugTokenExpiresAt = exp.Format(time.RFC3339Nano)
	if err := atomicJSON(SettingsPath(a.dataPath), a.settings); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.mu.Unlock()
	jsonOut(w, 200, map[string]any{
		"token":     plain, // 仅本次返回
		"createdAt": a.settings.DebugTokenCreatedAt,
		"expiresAt": a.settings.DebugTokenExpiresAt,
		"note":      "明文令牌仅此一次显示，关闭对话框后无法再次查看。",
	})
}

// debugAdminRevoke 立即吊销调试令牌（清空哈希）。
func (a *App) debugAdminRevoke(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.settings.DebugTokenHash = ""
	a.settings.DebugTokenCreatedAt = ""
	a.settings.DebugTokenExpiresAt = ""
	if err := atomicJSON(SettingsPath(a.dataPath), a.settings); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.mu.Unlock()
	jsonOut(w, 200, map[string]bool{"revoked": true})
}

// debugAdminToggle 开关切换（规范入口仍是 PUT /api/settings）。关闭即清空令牌哈希。
func (a *App) debugAdminToggle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	a.mu.Lock()
	a.settings.DebugAccessEnabled = in.Enabled != nil && *in.Enabled
	if !a.settings.DebugAccessEnabled {
		a.settings.DebugTokenHash = ""
		a.settings.DebugTokenCreatedAt = ""
		a.settings.DebugTokenExpiresAt = ""
	}
	if err := atomicJSON(SettingsPath(a.dataPath), a.settings); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.mu.Unlock()
	jsonOut(w, 200, map[string]bool{"enabled": a.settings.DebugAccessEnabled})
}

// debugAudit 读取最近审计记录（管理面，普通 access-token）。仅返回最近 20 条用于面板预览；
// 完整日志走 /api/debug/audit/export 下载。
func (a *App) debugAudit(w http.ResponseWriter, r *http.Request) {
	out, err := a.readDebugAudit()
	if err != nil {
		fail(w, 500, err)
		return
	}
	if len(out) > 20 {
		out = out[len(out)-20:]
	}
	jsonOut(w, 200, out)
}

// debugAuditExport 导出完整审计日志（管理面，普通 access-token，附件下载）。
// format=jsonl（默认，逐行 JSON）| json（JSON 数组）| csv（带 BOM，便于 Excel 打开）。
// 导出本身不写审计（见 debugAuditShouldWrite：审计自身的查看/导出不记录）。
func (a *App) debugAuditExport(w http.ResponseWriter, r *http.Request) {
	entries, err := a.readDebugAudit()
	if err != nil {
		fail(w, 500, err)
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "jsonl"
	}
	switch format {
	case "jsonl":
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="debug-audit.jsonl"`)
		for _, e := range entries {
			if b, merr := json.Marshal(e); merr == nil {
				_, _ = w.Write(append(b, '\n'))
			}
		}
	case "json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="debug-audit.json"`)
		jsonOut(w, 200, entries)
	case "csv":
		var buf bytes.Buffer
		buf.WriteString("\xEF\xBB\xBF") // UTF-8 BOM，Excel 正确识别中文
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{"time", "ip", "ua", "method", "path", "owner", "tokenFp", "result"})
		for _, e := range entries {
			src := "owner"
			if !e.Owner {
				src = "token"
			}
			_ = cw.Write([]string{e.Time, e.IP, e.UA, e.Method, e.Path, src, e.TokenFP, e.Result})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="debug-audit.csv"`)
		w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		_, _ = w.Write(buf.Bytes())
	default:
		fail(w, 400, errors.New("format 仅支持 jsonl|json|csv"))
	}
}
