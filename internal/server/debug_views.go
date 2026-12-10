package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"time"
)

// ===== 概览、会话与运行详情（自 debug.go 拆出，内容与顺序不变）=====

func (a *App) debugOverview(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	baseURL := a.settings.BaseURL
	activeModel := a.settings.ActiveModel
	// API Key 已迁入加密保险库；settings.APIKey 只保留兼容迁移期的
	// 短暂内存值，不能作为诊断真相。这里仅输出状态，不输出密钥内容。
	hasKey := a.hasModelAPIKey()
	keyUsable := hasKey && a.vaultIsUnlocked()
	hasPassword := a.settings.UserPasswordHash != ""
	a.mu.Unlock()

	a.debugMu.Lock()
	ph := a.providerHealth
	a.debugMu.Unlock()

	edgeAvail, edgeErr, edgeChecked := a.edgeHealthSnapshot()

	// #34：性格演化可观测——状态（evolutions/上次尝试/自上次计数）在 /api/debug 可见。
	a.mu.Lock()
	pers := map[string]any{}
	for _, id := range []string{personaAide, personaXiaomi} {
		p := a.personalityLocked(id)
		st := a.personalityStateLocked(id)
		pers[id] = map[string]any{
			"enabled":           p.Enabled,
			"evolutions":        p.Evolutions,
			"updatedAt":         p.UpdatedAt,
			"countSinceEvolve":  st.CountSinceEvolve,
			"lastEvolvedAt":     st.LastEvolvedAt,
			"lastAttemptResult": st.LastAttemptResult,
			"lastAttemptAt":     st.LastAttemptAt,
			"lastAttemptNote":   st.LastAttemptNote,
		}
	}
	a.mu.Unlock()

	host := baseURL
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host = u.Host // 只回主机名，不回完整 baseURL 路径
	}

	istatus := a.integrityStatus()
	jsonOut(w, 200, map[string]any{
		"status":       "ok",
		"integrity":    istatus,
		"version":      a.version,
		"buildVersion": a.buildVersion,
		"revision":     a.buildCommit,
		"uptimeSec":    int64(time.Since(a.startedAt).Seconds()),
		"startedAt":    a.startedAt.UTC().Format(time.RFC3339Nano),
		"config": map[string]any{
			"providerHost": host,
			"model":        activeModel,
			"hasKey":       hasKey,
			"keyUsable":    keyUsable,
			"hasPassword":  hasPassword,
		},
		"mounts": map[string]mountInfo{
			"workspace": {Path: "/workspace", Writable: true, FreeBytes: fsFreeBytes(a.workPath)},
			"context":   {Path: "/context", Writable: false, FreeBytes: fsFreeBytes(a.refPath)},
			"data":      {Path: "/data", Writable: true, FreeBytes: fsFreeBytes(a.dataPath)},
			"local":     {Path: a.hostLocal, Writable: true, FreeBytes: fsFreeBytes(a.hostLocal)},
		},
		"provider": map[string]any{
			"reachable":   ph.reachable,
			"lastProbeMs": ph.lastProbeMs,
			"checkedAt":   ph.checkedAt.UTC().Format(time.RFC3339Nano),
		},
		"tts": map[string]any{
			"edgeAvailable": edgeAvail,
			"edgeLastError": debugRedactedError(edgeErr),
			"checkedAt":     edgeChecked.UTC().Format(time.RFC3339Nano),
		},
		"personality": pers,
	})
}

// debugSessionView 会话+最近 run 的脱敏摘要。
type debugSessionView struct {
	ID      string        `json:"id"`
	Title   string        `json:"title"`
	Status  string        `json:"status"`
	Updated string        `json:"updated,omitempty"`
	Runs    int           `json:"runs"`
	LastRun *debugRunView `json:"lastRun,omitempty"`
}

type debugRunView struct {
	ID       string     `json:"id"`
	Created  string     `json:"created"`
	Status   string     `json:"status"`
	Mode     string     `json:"mode,omitempty"`
	Model    string     `json:"model,omitempty"`
	Failures int        `json:"failures,omitempty"`
	Error    string     `json:"error,omitempty"`
	Usage    TokenUsage `json:"usage,omitempty"`
}

func (a *App) debugSessions(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("status")
	a.mu.Lock()
	out := []debugSessionView{}
	for _, s := range a.sessions {
		if s.Deleted {
			continue
		}
		status := ""
		var last *Task
		for i := len(s.Runs) - 1; i >= 0; i-- {
			if s.Runs[i].Status != "" {
				status = s.Runs[i].Status
				last = s.Runs[i]
				break
			}
		}
		if filter != "" && status != filter {
			continue
		}
		v := debugSessionView{ID: s.ID, Status: status, Updated: s.Updated, Runs: len(s.Runs)}
		if last != nil {
			lr := debugRunView{ID: last.ID, Created: last.Created, Status: last.Status, Mode: last.Mode, Model: last.Model, Failures: last.Failures, Error: debugRedactedError(last.Error), Usage: last.Usage}
			v.LastRun = &lr
		}
		out = append(out, v)
	}
	a.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	jsonOut(w, 200, out)
}

// debugRunDetailView 单 run 的 headless 回放：步骤/工具名/错误/失败计数，不吐 messages 原文与 prompt。
type debugRunDetailView struct {
	SessionID string         `json:"sessionId"`
	RunID     string         `json:"runId"`
	Status    string         `json:"status"`
	Created   string         `json:"created"`
	Mode      string         `json:"mode,omitempty"`
	Model     string         `json:"model,omitempty"`
	Failures  int            `json:"failures,omitempty"`
	Error     string         `json:"error,omitempty"`
	Usage     TokenUsage     `json:"usage,omitempty"`
	Steps     []debugStep    `json:"steps"`
	ToolUses  []debugToolUse `json:"toolUses"`
}

type debugStep struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}
type debugToolUse struct {
	Tool    string `json:"tool"`
	Preview string `json:"preview,omitempty"`
}

func (a *App) debugRunDetail(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("id")
	rid := r.PathValue("run")
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessionLocked(sid)
	if s == nil {
		fail(w, 404, errors.New("会话不存在"))
		return
	}
	var task *Task
	for _, t := range s.Runs {
		if t.ID == rid {
			task = t
			break
		}
	}
	if task == nil {
		fail(w, 404, errors.New("run 不存在"))
		return
	}
	steps := make([]debugStep, 0, len(task.Steps))
	for i, st := range task.Steps {
		steps = append(steps, debugStep{Name: fmt.Sprintf("step-%d", i+1), Status: st.Status})
	}
	tools := make([]debugToolUse, 0, len(task.ToolUses))
	for _, tu := range task.ToolUses {
		tools = append(tools, debugToolUse{Tool: tu.Tool})
	}
	jsonOut(w, 200, debugRunDetailView{
		SessionID: sid, RunID: rid, Status: task.Status, Created: task.Created,
		Mode: task.Mode, Model: task.Model, Failures: task.Failures, Error: debugRedactedError(task.Error),
		Usage: task.Usage, Steps: steps, ToolUses: tools,
	})
}

func (a *App) debugErrors(w http.ResponseWriter, r *http.Request) {
	a.debugMu.Lock()
	recent := make([]recentError, len(a.errorRing))
	copy(recent, a.errorRing)
	a.debugMu.Unlock()
	for i := range recent {
		recent[i].Message = debugRedactedError(recent[i].Message)
	}
	// 最近 50 条
	if len(recent) > 50 {
		recent = recent[len(recent)-50:]
	}
	// 跨 run 失败循环 TopN：统计最近 run 中 failures 最高的
	type failRef struct {
		Session  string `json:"sessionId"`
		Run      string `json:"runId"`
		Failures int    `json:"failures"`
	}
	top := []failRef{}
	a.mu.Lock()
	for _, s := range a.sessions {
		for _, t := range s.Runs {
			if t.Failures > 0 {
				top = append(top, failRef{s.ID, t.ID, t.Failures})
			}
		}
	}
	a.mu.Unlock()
	sort.Slice(top, func(i, j int) bool { return top[i].Failures > top[j].Failures })
	if len(top) > 10 {
		top = top[:10]
	}
	jsonOut(w, 200, map[string]any{"recent": recent, "failingRuns": top})
}

// ──────────────────────────── 受控动作（只读探测） ────────────────────────────
