package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func testToolCall(name, arguments string) ToolCall {
	var call ToolCall
	call.ID = "call-1"
	call.Type = "function"
	call.Function.Name = name
	call.Function.Arguments = arguments
	return call
}

func TestContextBreakdownSeparatesRequestPartsAndSums(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "test-model", Models: []ModelRef{{ID: "test-model", ContextWindow: 32768}}}
	s := &Session{ID: "session-1", Messages: []Message{
		{Role: "user", Content: "earlier question"},
		{Role: "assistant", Content: "I will inspect it", ToolCalls: []ToolCall{testToolCall("read_file", `{"path":"a.txt"}`)}},
		{Role: "tool", ToolCallID: "call-1", Content: "tool output body"},
		{Role: "assistant", Content: "earlier answer"},
	}}
	preview := a.buildContextPreview(s, "new question", "chat", "<untrusted-file root=\"context\" path=\"brief.md\">reference</untrusted-file>", nil, a.settings, ProfileParams{MaxTokens: 512}, true)
	bd := preview.Breakdown

	if bd.System.Tokens == 0 || bd.HistoryUser.Tokens == 0 || bd.HistoryAssistant.Tokens == 0 || bd.ToolCalls.Tokens == 0 || bd.ToolResults.Tokens == 0 || bd.Prompt.Tokens == 0 || bd.Attachments.Tokens == 0 || bd.ToolSchemas.Tokens == 0 || bd.Protocol.Tokens == 0 {
		t.Fatalf("missing request category: %#v", bd)
	}
	if bd.HistoryMessages != 4 || bd.ToolCallCount != 1 || bd.AttachmentFiles != 1 || bd.MessageCount != len(preview.Messages) {
		t.Fatalf("unexpected counters: %#v", bd)
	}
	if got := bd.price(); got != preview.InputEstimate {
		t.Fatalf("breakdown=%d, preview=%d", got, preview.InputEstimate)
	}
	if preview.TotalEstimate != preview.InputEstimate+preview.OutputReserve {
		t.Fatalf("total=%d input=%d reserve=%d", preview.TotalEstimate, preview.InputEstimate, preview.OutputReserve)
	}
}

func TestContextPreviewBaselineAllowsEmptyPromptWithoutRequestBody(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "test-model", Models: []ModelRef{{ID: "test-model", ContextWindow: 32768}}}
	s := &Session{ID: "session-1", Messages: []Message{{Role: "user", Content: "previous input"}}}
	a.sessions[s.ID] = s
	w := request(a, "POST", "/api/context-preview", map[string]any{"sessionId": s.ID, "prompt": "", "mode": "chat", "baseline": true})
	requireStatus(t, w, 200)
	var preview ContextPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.InputEstimate == 0 || len(preview.Messages) != 0 || len(preview.Tools) != 0 {
		t.Fatalf("baseline should contain a metered request without returning request body: %#v", preview)
	}
	if preview.Breakdown.HistoryUser.Tokens == 0 || preview.Breakdown.Protocol.Tokens == 0 {
		t.Fatalf("baseline omitted history/protocol: %#v", preview.Breakdown)
	}
}

func TestContextPreviewAccumulatesHistoryAndReflectsCompaction(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "test-model", Models: []ModelRef{{ID: "test-model", ContextWindow: 32768}}}
	short := &Session{ID: "session-1", Messages: []Message{{Role: "user", Content: "first question"}}}
	shortPreview := a.buildContextPreview(short, "second question", "chat", "", nil, a.settings, ProfileParams{MaxTokens: 512}, false)
	long := &Session{ID: "session-1", Messages: []Message{
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "a detailed prior answer with decisions and explanation"},
		{Role: "user", Content: "another question"},
	}}
	longPreview := a.buildContextPreview(long, "second question", "chat", "", nil, a.settings, ProfileParams{MaxTokens: 512}, false)
	if longPreview.InputEstimate <= shortPreview.InputEstimate {
		t.Fatalf("activity context should include earlier conversation: short=%d long=%d", shortPreview.InputEstimate, longPreview.InputEstimate)
	}
	long.Compact = "Summary of the earlier questions and decisions."
	long.CompactedMessages = 2
	long.Messages = []Message{{Role: "user", Content: "another question"}}
	compactedPreview := a.buildContextPreview(long, "second question", "chat", "", nil, a.settings, ProfileParams{MaxTokens: 512}, false)
	if compactedPreview.InputEstimate >= longPreview.InputEstimate {
		t.Fatalf("compaction should reduce active context while retaining its summary: before=%d after=%d", longPreview.InputEstimate, compactedPreview.InputEstimate)
	}
}

func TestSessionHistoryPageIncludesLifetimeUsageAcrossAllRuns(t *testing.T) {
	s := &Session{Runs: []*Task{
		{Usage: TokenUsage{Prompt: 100, Completion: 20, Total: 120}},
		{Usage: TokenUsage{Prompt: 200, Completion: 30, Total: 230, Estimated: true}},
	}}
	view := makeSessionHistoryView(s, 1)
	if len(view.Runs) != 1 || view.RunsTotal != 2 {
		t.Fatalf("runs should be paginated while preserving total metadata: %#v", view)
	}
	if view.SessionUsage.Prompt != 300 || view.SessionUsage.Completion != 50 || view.SessionUsage.Total != 350 || !view.SessionUsage.Estimated {
		t.Fatalf("session usage must cover all runs and mark estimates: %#v", view.SessionUsage)
	}
}

func TestSessionHistoryMetadataOmitsProviderPayloadWithoutMutatingSession(t *testing.T) {
	s := &Session{Runs: []*Task{{
		ID: "run-1",
		RequestSnapshots: []RequestSnapshot{{
			Purpose: "chat#0", At: "2026-12-08T00:00:00Z", CompletedAt: "2026-12-08T00:00:01Z",
			ElapsedMillis: 1000, Outcome: "success", SHA256: "digest", Messages: []Message{{Role: "user", Content: "private request"}},
			Tools: []any{map[string]any{"name": "private-tool"}}, Body: json.RawMessage(`{"prompt":"private request"}`),
		}, {
			Purpose: "chat#1", At: "2026-12-08T00:00:02Z", SHA256: "compact-digest",
			Body: json.RawMessage(`{"prompt":"` + strings.Repeat("private request", 20000) + `"}`),
		}},
	}}}
	storedCompact := &s.Runs[0].RequestSnapshots[1]
	storedCompact.compactBody()
	if storedCompact.bodyChunks == nil || storedCompact.Body != nil {
		t.Fatal("test fixture did not exercise compacted snapshot storage")
	}
	view := makeSessionHistoryViewWithOptions(s, 1, true)
	for i, snapshot := range view.Runs[0].RequestSnapshots {
		if snapshot.Messages != nil || snapshot.Tools != nil || snapshot.Body != nil || snapshot.bodyChunks != nil || snapshot.bodySize != 0 {
			t.Fatalf("timeline response retained provider payload %d: %#v", i, snapshot)
		}
	}
	snapshot := view.Runs[0].RequestSnapshots[0]
	if snapshot.Purpose != "chat#0" || snapshot.ElapsedMillis != 1000 || snapshot.Outcome != "success" || snapshot.SHA256 != "digest" {
		t.Fatalf("timeline metadata was lost: %#v", snapshot)
	}
	if len(s.Runs[0].RequestSnapshots[0].Messages) != 1 || len(s.Runs[0].RequestSnapshots[0].Tools) != 1 || string(s.Runs[0].RequestSnapshots[0].Body) == "" {
		t.Fatal("metadata view mutated the stored session")
	}
	storedBody, err := storedCompact.bodyBytes()
	if err != nil || !strings.Contains(string(storedBody), "private request") || storedCompact.bodyChunks == nil {
		t.Fatal("metadata view mutated compacted provider payload storage")
	}
	if full := makeSessionHistoryView(s, 1); len(full.Runs[0].RequestSnapshots[0].Messages) != 1 {
		t.Fatal("default history compatibility lost its full request snapshots")
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private request") || strings.Contains(string(encoded), "private-tool") {
		t.Fatal("provider payload leaked into metadata JSON")
	}
}

func TestContextParallelTransientAnchorDoesNotInflateBaseline(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "fixture", Models: []ModelRef{{ID: "fixture", ContextWindow: 65536}}}
	sess := &Session{ID: "calibration", Messages: []Message{{Role: "user", Content: "question"}, {Role: "assistant", Content: "answer"}}}
	params := ProfileParams{MaxTokens: 512}
	base := a.buildContextPreview(sess, "next", "chat", "", nil, a.settings, params, true)
	anchor := &ContextUsageAnchor{Usage: TokenUsage{Prompt: 20000, Completion: 100}, PromptEstimate: 100, CompletionEstimate: 10, HeaderFingerprint: contextHeaderFingerprint(a.settings, base.Messages[0].Content, base.Tools)}
	task := &Task{ID: "run", ContextAnchor: anchor}
	sess.Runs = []*Task{task}
	ordinary := a.buildContextPreview(sess, "next", "chat", "", nil, a.settings, params, false)
	if ordinary.Breakdown.UsageCalibration == 0 {
		t.Fatal("normal request calibration was lost")
	}
	anchor.Scope = "parallel_merge"
	merged := a.buildContextPreview(sess, "next", "chat", "", nil, a.settings, params, false)
	if merged.Breakdown.UsageCalibration != 0 || merged.InputEstimate != base.InputEstimate {
		t.Fatal("temporary working notes contaminated later baseline")
	}
	anchor.Scope = ""
	task.ParallelPrepared = true
	task.Parallel = &ParallelProgress{Phase: "completed", Parts: []ParallelPart{{Title: "a"}, {Title: "b"}}}
	legacy := a.buildContextPreview(sess, "next", "chat", "", nil, a.settings, params, false)
	if legacy.InputEstimate != base.InputEstimate {
		t.Fatal("legacy parallel anchor inflated baseline")
	}
	task.Parallel.Phase = "fallback"
	fallback := a.buildContextPreview(sess, "next", "chat", "", nil, a.settings, params, false)
	if fallback.Breakdown.UsageCalibration == 0 {
		t.Fatal("ordinary fallback request should retain calibration")
	}
}

func TestContextPreviewFitsOversizedOutputReserve(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "test-model", Models: []ModelRef{{ID: "test-model", ContextWindow: 65536}}}
	a.profileState.Profiles = []Profile{{ID: "large-output", Name: "Large output", Params: ProfileParams{MaxTokens: 393216}}}
	session := createSession(t, a)
	w := request(a, "POST", "/api/context-preview", map[string]any{
		"sessionId": session.ID, "mode": "chat", "prompt": "continue", "strategy": "manual", "profile": "large-output",
	})
	requireStatus(t, w, 200)
	var preview ContextPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.OverLimit || preview.TotalEstimate > preview.ContextWindow {
		t.Fatalf("bounded preview still exceeds window: input=%d reserve=%d total=%d window=%d", preview.InputEstimate, preview.OutputReserve, preview.TotalEstimate, preview.ContextWindow)
	}
	if preview.OutputReserve >= 393216 || preview.OutputReserve < minimumContextOutputReserve {
		t.Fatalf("output reserve was not bounded for this request: %d", preview.OutputReserve)
	}
	if !strings.Contains(preview.EstimationNote, "策略配置未修改") {
		t.Fatalf("automatic reserve adjustment is not disclosed: %q", preview.EstimationNote)
	}

	a.mu.Lock()
	a.sessions[session.ID].Messages = []Message{{Role: "user", Content: strings.Repeat("prior ", 20000)}}
	a.mu.Unlock()
	w = request(a, "POST", "/api/context-preview", map[string]any{
		"sessionId": session.ID, "mode": "chat", "prompt": "continue", "strategy": "manual", "profile": "large-output",
	})
	requireStatus(t, w, 200)
	var withHistory ContextPreview
	if err := json.Unmarshal(w.Body.Bytes(), &withHistory); err != nil {
		t.Fatal(err)
	}
	if withHistory.OutputReserve <= minimumContextOutputReserve {
		t.Fatalf("recoverable history consumed the output reserve before compaction: %d", withHistory.OutputReserve)
	}
	if withHistory.OverLimit && !withHistory.CanCompactHistory {
		t.Fatalf("current input fits but preview rejects recoverable history: %#v", withHistory)
	}

	params := ProfileParams{MaxTokens: 393216}
	impossible := &ContextPreview{InputEstimate: 65500, OutputReserve: 393216, TotalEstimate: 458716, ContextWindow: 65536, OverLimit: true}
	if !fitContextOutputReserve(impossible, &params) || params.MaxTokens != minimumContextOutputReserve || !impossible.OverLimit {
		t.Fatalf("genuinely oversized input must remain blocked: params=%d preview=%#v", params.MaxTokens, impossible)
	}
}

func TestDraftBudgetIdentifiesRecoverableHistory(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "local", Models: []ModelRef{{ID: "local", ContextWindow: 65536}}}
	session := createSession(t, a)
	a.mu.Lock()
	a.sessions[session.ID].Messages = []Message{{Role: "user", Content: strings.Repeat("prior ", 55000)}}
	a.mu.Unlock()
	draft := map[string]any{"sessionId": session.ID, "mode": "chat", "prompt": "hello"}
	preview := func() ContextPreview {
		t.Helper()
		w := request(a, "POST", "/api/context-preview", draft)
		requireStatus(t, w, 200)
		var v ContextPreview
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := preview(); !v.OverLimit || !v.CanCompactHistory {
		t.Fatalf("wanted recoverable history overflow, got %d/%d, recoverable=%t", v.TotalEstimate, v.ContextWindow, v.CanCompactHistory)
	}
	a.settings.Models[0].ContextWindow = 1024
	if v := preview(); !v.OverLimit || v.CanCompactHistory {
		t.Fatalf("current input overflow should block sending, got %d/%d", v.TotalEstimate, v.ContextWindow)
	}
}
