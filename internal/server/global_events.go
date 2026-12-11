package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"aide/internal/events"
)

// ── 全局 SSE：会话列表变更广播（#60）─────────────────────────────────────────
//
// 前端开一条 GET /api/events 长连接；后端在会话创建/删除/归档/置顶/标题或状态变更时
// 广播 sessions-changed 事件。前端据此刷新侧栏、保留折叠态，并在重连后核对列表。

// broadcastSessionsChanged 向所有全局 SSE 订阅者广播一次会话列表变更。
// sessionID 为空表示全量刷新；非空时前端可做增量更新。仅取 eventMu，不持 a.mu。
func (a *App) broadcastSessionsChanged(sessionID string) {
	a.eventMu.RLock()
	defer a.eventMu.RUnlock()
	if events.Count(a.globalSubs) == 0 {
		return
	}
	events.Fanout(a.globalSubs, "sessions:"+sessionID)
}

// A persisted linked run may appear after the source's stream has closed.
func (a *App) broadcastFileApplyFollowup(sessionID string) {
	a.eventMu.RLock()
	defer a.eventMu.RUnlock()
	events.Fanout(a.globalSubs, "file-apply-followup:"+sessionID)
}

// publishSessionOutputRate uses the active run stream while it exists. If a
// background session request outlives that stream (for example title
// generation), it falls back to the session-level global event channel so the
// final output is not lost merely because the primary answer has finished.
func (a *App) publishSessionOutputRate(sessionID, taskID string, ev streamEvent) {
	a.eventMu.RLock()
	defer a.eventMu.RUnlock()
	// 是否走兜底取决于“是否存在 run 订阅者”，而不是本次投递是否成功：
	// 缓冲满的订阅者仍然算在线，不能因此再补发一条会话级事件（会重复计数）。
	if events.Count(a.eventSubs[taskID]) > 0 {
		events.Fanout(a.eventSubs[taskID], ev)
		return
	}
	// 线上格式由 events.RunEvent 的 JSON tag 冻结：event/sessionId/runId/streamId/outputTokens。
	payload, _ := json.Marshal(events.RunEvent{
		Event: ev.Event, SessionID: sessionID, RunID: taskID, StreamID: ev.StreamID, OutputTokens: ev.OutputTokens,
	})
	events.Fanout(a.globalSubs, "output-rate:"+string(payload))
}

// beginRuntimeShutdown prioritizes the terminal privacy event over queued
// refreshes and waits a bounded time for event writers to flush it. New work is
// rejected as soon as runtimeStopping becomes true.
func (a *App) beginRuntimeShutdown() {
	if !a.runtimeStopping.CompareAndSwap(false, true) {
		return
	}
	a.eventMu.Lock()
	events.PriorityPush(a.globalSubs, "runtime-stopping:")
	a.eventMu.Unlock()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		a.eventMu.Lock()
		remaining := events.Count(a.globalSubs)
		a.eventMu.Unlock()
		if remaining == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// globalEvents GET /api/events：全局事件 SSE。
func (a *App) globalEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		fail(w, 500, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	ch := make(chan string, 32)
	a.eventMu.Lock()
	if a.globalSubs == nil {
		a.globalSubs = map[chan string]struct{}{}
	}
	a.globalSubs[ch] = struct{}{}
	a.eventMu.Unlock()
	if a.runtimeStopping.Load() {
		fmt.Fprint(w, "event: runtime-stopping\ndata: {\"event\":\"runtime-stopping\"}\n\n")
		flusher.Flush()
		a.eventMu.Lock()
		delete(a.globalSubs, ch)
		a.eventMu.Unlock()
		return
	}
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	defer func() {
		a.eventMu.Lock()
		delete(a.globalSubs, ch)
		a.eventMu.Unlock()
	}()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case msg := <-ch:
			parts := strings.SplitN(msg, ":", 2)
			sid := ""
			if len(parts) == 2 {
				sid = parts[1]
			}
			event := "sessions-changed"
			if parts[0] == "runtime-stopping" {
				event = "runtime-stopping"
			} else if parts[0] == "approval" {
				event = "approval-policy-changed"
			} else if parts[0] == "file-apply-followup" {
				event = "file-apply-followup"
			}
			if parts[0] == "output-rate" {
				fmt.Fprintf(w, "event: output-rate\ndata: %s\n\n", sid)
				flusher.Flush()
				continue
			}
			data, _ := json.Marshal(map[string]any{"event": event, "sessionId": sid})
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
			flusher.Flush()
			if event == "runtime-stopping" {
				return
			}
		}
	}
}
