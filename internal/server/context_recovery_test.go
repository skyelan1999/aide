package server

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestContextRecoveryRetainsUncompactedHistory(t *testing.T) {
	a := testApp(t)
	cfg := Settings{Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 131072}}}
	s := &Session{Messages: []Message{{Role: "user", Content: "EARLY_CONSTRAINT_NEVER_DELETE"}, {Role: "assistant", Content: strings.Repeat("x", 64000)}}}
	p := a.buildContextPreview(s, "continue", "chat", "", nil, cfg, ProfileParams{MaxTokens: 512}, true)
	found := false
	for _, m := range p.Messages {
		if strings.Contains(m.Content, "EARLY_CONSTRAINT_NEVER_DELETE") {
			found = true
		}
	}
	if !found || p.Breakdown.HistoryMessages != len(s.Messages) {
		t.Fatal("uncompacted history silently discarded")
	}
}

func TestCompactionTransportRetryIsBoundedAndCancelable(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      string
		status    int
		wantCalls int32
	}{
		{"recover EOF", "eof", 0, 2},
		{"recover HTTP 429", "status", http.StatusTooManyRequests, 2},
		{"recover HTTP 500", "status", http.StatusInternalServerError, 2},
		{"recover HTTP 502", "status", http.StatusBadGateway, 2},
		{"permanent EOF", "eof", 0, compactionMaxAttempts},
		{"permanent HTTP 503", "status", http.StatusServiceUnavailable, compactionMaxAttempts},
		{"ordinary API error", "status", http.StatusUnauthorized, 1},
		{"cancel", "cancel", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				if tc.mode == "status" && (tc.wantCalls == 1 || tc.wantCalls == compactionMaxAttempts || n == 1) {
					http.Error(w, "fixture", tc.status)
					return
				}
				if tc.mode == "status" {
					parallelReply(w, `{"goal":"preserve evidence","decisions":[],"files":[],"facts":["ID-R42"],"pending":[]}`)
					return
				}
				if tc.mode == "eof" && n > 1 && tc.wantCalls == 2 {
					parallelReply(w, `{"goal":"preserve evidence","facts":["ID-R42"]}`)
					return
				}
				if tc.mode == "cancel" {
					cancel()
				}
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					_ = conn.Close()
				}
			}))
			defer provider.Close()
			out, err := completeCompactionRequest(ctx, Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: "ID-R42"}})
			if calls.Load() != tc.wantCalls {
				t.Fatalf("got %d requests; want %d (err=%v)", calls.Load(), tc.wantCalls, err)
			}
			if tc.wantCalls == 2 && (err != nil || !strings.Contains(out, "ID-R42")) {
				t.Fatalf("transient failure did not recover: %q %v", out, err)
			}
			if tc.wantCalls != 2 && err == nil {
				t.Fatal("failure hidden by retry")
			}
			if tc.name == "permanent EOF" && !errors.Is(err, io.EOF) {
				t.Fatalf("original EOF was not retained: %v", err)
			}
		})
	}
}

func TestCompactionTransportRetryPublishesBackoffAndHonorsCancellation(t *testing.T) {
	t.Run("recovery metadata", func(t *testing.T) {
		var calls atomic.Int32
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) < compactionMaxAttempts {
				http.Error(w, "fixture", http.StatusBadGateway)
				return
			}
			parallelReply(w, `{"goal":"ok"}`)
		}))
		defer provider.Close()
		var attempts []int
		var delays []time.Duration
		out, err := completeCompactionRequest(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: "fixture"}}, func(nextAttempt int, delay time.Duration, _ error) {
			attempts = append(attempts, nextAttempt)
			delays = append(delays, delay)
		})
		if err != nil || out == "" || calls.Load() != compactionMaxAttempts {
			t.Fatalf("calls=%d out=%q err=%v", calls.Load(), out, err)
		}
		if !reflect.DeepEqual(attempts, []int{2, 3}) || !reflect.DeepEqual(delays, compactionRetryBackoff) {
			t.Fatalf("attempts=%v delays=%v", attempts, delays)
		}
	})
	t.Run("cancel during backoff", func(t *testing.T) {
		var calls atomic.Int32
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, "fixture", http.StatusServiceUnavailable)
		}))
		defer provider.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, err := completeCompactionRequest(ctx, Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: "fixture"}}, func(_ int, _ time.Duration, _ error) { cancel() })
		if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
			t.Fatalf("calls=%d err=%v", calls.Load(), err)
		}
	})
}

func TestCompactionBatchRetryDoesNotReplayCompletedMap(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			http.Error(w, "temporary second-map failure", http.StatusInternalServerError)
			return
		}
		parallelReply(w, `{"goal":"keep continuity","decisions":[],"files":[],"facts":[],"pending":[]}`)
	}))
	defer provider.Close()
	folded := []Message{{Role: "user", Content: strings.Repeat("a", 8000)}, {Role: "assistant", Content: strings.Repeat("b", 8000)}}
	summary, err := a.buildCompactionSummary(context.Background(), folded, Settings{BaseURL: provider.URL, Model: "fixture"}, "")
	if err != nil || summary == "" {
		t.Fatalf("batch recovery failed: calls=%d summary=%q err=%v", calls.Load(), summary, err)
	}
	// Two map calls and one reduce are required. Only the failed second map is
	// replayed; replaying the completed first map would produce a fifth call.
	if calls.Load() != 4 {
		t.Fatalf("calls=%d, want 4 (successful map batches must not replay)", calls.Load())
	}
}

func TestCompactionRetryPolicyRejectsPermanentConfigurationErrors(t *testing.T) {
	for _, err := range []error{
		newProviderHTTPError(http.StatusBadRequest, errors.New("bad request")),
		newProviderHTTPError(http.StatusUnauthorized, errors.New("unauthorized")),
		fmt.Errorf("provider: %w", x509.UnknownAuthorityError{}),
		context.Canceled,
		context.DeadlineExceeded,
	} {
		if compactionRetryable(err) {
			t.Fatalf("permanent error was retryable: %v", err)
		}
	}
}

func TestContextRecoveryCompactionKeepsToolExchange(t *testing.T) {
	a := testApp(t)
	s := &Session{Messages: []Message{{Role: "user", Content: "old question"}, {Role: "assistant", ToolCalls: []ToolCall{testToolCall("read_file", strings.Repeat("x", 8000))}}, {Role: "tool", ToolCallID: "call-1", Content: "result"}, {Role: "user", Content: "new question"}}}
	_, split := a.snapshotForCompactBudget(s, 1024)
	if split > 0 && s.Messages[split].Role == "tool" {
		t.Fatal("compaction retained orphan tool result")
	}
}

func TestContextRecoverySummarySeesMiddleContent(t *testing.T) {
	a := testApp(t)
	seen := false
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Messages []Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		for _, m := range b.Messages {
			if strings.Contains(m.Content, "MIDDLE_CONSTRAINT_731864") {
				seen = true
			}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"goal":"test","decisions":[],"files":[],"facts":[],"pending":[]}`}}}})
	}))
	defer p.Close()
	_, err := a.buildCompactionSummary(context.Background(), []Message{{Role: "user", Content: strings.Repeat("a", 8000) + " MIDDLE_CONSTRAINT_731864 " + strings.Repeat("z", 8000)}}, Settings{BaseURL: p.URL, Model: "test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("source middle discarded before summarizer saw it")
	}
}

func TestContextRecoveryStreamEOFIsNotSuccess(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial answer\"}}]}\n\n"))
	}))
	defer p.Close()
	out, calls, _, _, err := completeStream(context.Background(), Settings{BaseURL: p.URL, Model: "test"}, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, nil, nil)
	if err == nil || out != "partial answer" || len(calls) != 0 {
		t.Fatal("unterminated stream was treated as a complete answer", err)
	}
}

func TestContextRecoveryActiveBudgetPreservesScopeAndProtocol(t *testing.T) {
	a := testApp(t)
	cfg := Settings{Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 4096}}}
	a.settings = cfg
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"goal":"test","decisions":[],"files":[],"facts":["MIDDLE_CONSTRAINT_731864"],"pending":[]}`}}}})
	}))
	defer p.Close()
	cfg.BaseURL = p.URL
	original := []Message{{Role: "system", Content: "policy"}, {Role: "user", Content: "CURRENT_SCOPE"}, {Role: "assistant", ToolCalls: []ToolCall{testToolCall("read_file", strings.Repeat("x", 9000))}}, {Role: "tool", ToolCallID: "call-1", Content: strings.Repeat("z", 9000)}, {Role: "user", Content: "LATEST_CORRECTION"}}
	task := &Task{ID: newID(), Prompt: "CURRENT_SCOPE"}
	got, e := a.fitActiveContext(context.Background(), cfg, original, ProfileParams{MaxTokens: 512}, nil, task)
	if e != nil {
		t.Fatal(e)
	}
	if estimateProviderPromptTokens(got, nil)+512 > 4096 {
		t.Fatal("candidate still overflows")
	}
	seen := map[string]bool{}
	for _, m := range got {
		seen[m.Content] = true
		if m.Role == "tool" {
			t.Fatal("retained orphan result")
		}
	}
	if !seen["CURRENT_SCOPE"] || !seen["LATEST_CORRECTION"] || len(original[2].ToolCalls) != 1 {
		t.Fatal("scope or source mutated")
	}
	call := testToolCall("list_files", "{}")
	groupFirst := []Message{
		{Role: "assistant", ToolCalls: []ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: "result"},
		{Role: "assistant", Content: strings.Repeat("older work ", 1800)},
		{Role: "user", Content: "continue"},
	}
	got, e = a.fitActiveContext(context.Background(), cfg, groupFirst, ProfileParams{MaxTokens: 512}, nil, nil)
	if e != nil || len(got) != 4 || got[0].Role != "system" || !reflect.DeepEqual(got[1:3], groupFirst[:2]) {
		t.Fatal("summary must not separate an initial pinned tool call from its results", e)
	}
}

func TestContextRecoveryActiveFailurePreservesInput(t *testing.T) {
	a := testApp(t)
	cfg := Settings{Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 4096}}}
	a.settings = cfg
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "not JSON"}}}})
	}))
	defer p.Close()
	cfg.BaseURL = p.URL
	input := []Message{{Role: "system", Content: "policy"}, {Role: "assistant", Content: strings.Repeat("old", 8000)}, {Role: "user", Content: "current"}}
	before, _ := json.Marshal(input)
	got, e := a.fitActiveContext(context.Background(), cfg, input, ProfileParams{MaxTokens: 512}, nil, nil)
	after, _ := json.Marshal(got)
	if e == nil || string(before) != string(after) {
		t.Fatal("failed compaction destroyed original context")
	}
}

func TestContextRecoveryFinalToolGroupBoundary(t *testing.T) {
	a := testApp(t)
	first, second := testToolCall("read_file", strings.Repeat("x", 18000)), testToolCall("list_files", "{}")
	second.ID = "call-2"
	group := []Message{
		{Role: "user", Content: "original scope"},
		{Role: "assistant", ToolCalls: []ToolCall{first, second}},
		{Role: "tool", ToolCallID: second.ID, Content: "listed"},
		{Role: "tool", ToolCallID: first.ID, Content: "read"},
	}
	for _, end := range []int{2, 3, 4} {
		want := 1
		if end == len(group) {
			want = len(group)
		}
		if got := safeCompactionSplit(group[:end], 2); got != want {
			t.Errorf("%d messages: boundary %d, want %d", end, got, want)
		}
	}
	if _, cut := a.snapshotForCompactBudget(&Session{Messages: group}, 1200); cut != len(group) {
		t.Fatalf("completed final exchange stranded outside summary: cut %d", cut)
	}
	var long []Message
	for range compactMaxFolded - 1 {
		long = append(long, Message{Role: "assistant", Content: "completed"})
	}
	long = append(long, group[1:]...)
	if _, cut := a.snapshotForCompactBudget(&Session{Messages: long}, 0); cut != compactMaxFolded-1 {
		t.Fatalf("a tool group across the batch cap should remain intact for the next pass, got cut %d", cut)
	}
}

func TestContextRecoveryFitsRecentHistoryBesideRequiredRequest(t *testing.T) {
	a := testApp(t)
	requests := make(chan []Message, 1)
	var sawRecent atomic.Bool
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
			Tools    []any     `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("request JSON: %v", err)
		}
		if len(body.Tools) != 0 {
			requests <- body.Messages
			parallelReply(w, "done")
			return
		}
		for _, message := range body.Messages {
			if strings.Contains(message.Content, "RECENT_RESULT") {
				sawRecent.Store(true)
			}
		}
		parallelReply(w, `{"goal":"preserve scope","decisions":[],"files":[],"facts":["RECENT_RESULT"],"pending":[]}`)
	}))
	defer p.Close()
	cfg := Settings{BaseURL: p.URL, Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 4096}}}
	a.settings = cfg
	call := testToolCall("inspect", "{}")
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "inspect", "description": strings.Repeat("d", 2400)}}}
	input := []Message{
		{Role: "system", Content: strings.Repeat("s", 8800)},
		{Role: "assistant", Content: strings.Repeat("h", 8000)},
		{Role: "user", Content: "CURRENT_REQUEST"},
		{Role: "assistant", ToolCalls: []ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: "RECENT_RESULT " + strings.Repeat("r", 3500)},
	}
	original := cloneCompactMessages(input)
	params := ProfileParams{MaxTokens: 512}
	got, err := a.fitActiveContext(context.Background(), cfg, input, params, tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = complete(context.Background(), cfg, got, params, tools, nil); err != nil {
		t.Fatal(err)
	}
	var final []Message
	select {
	case final = <-requests:
	default:
		t.Fatal("provider did not receive the fitted tool-enabled request")
	}
	if !sawRecent.Load() || len(final) != 3 || final[0].Content != input[0].Content || !strings.Contains(final[1].Content, "RECENT_RESULT") || final[2].Content != "CURRENT_REQUEST" {
		t.Fatalf("fitted provider request lost required input or tool evidence (messages=%d)", len(final))
	}
	if estimateProviderPromptTokens(final, tools)+params.MaxTokens > 4096 || !reflect.DeepEqual(input, original) {
		t.Fatal("fitted request exceeded budget or changed source")
	}
}

func TestContextRecoveryUnfinishedToolGroupStaysRaw(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		parallelReply(w, `{"goal":"work","decisions":[],"files":[],"facts":[],"pending":[]}`)
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 4096}}}
	a.settings = cfg
	first, second := testToolCall("read_file", strings.Repeat("a", 19000)), testToolCall("list_files", "{}")
	second.ID = "call-2"
	input := []Message{{Role: "system", Content: "policy"}, {Role: "user", Content: "current scope"}, {Role: "assistant", ToolCalls: []ToolCall{first, second}}, {Role: "tool", ToolCallID: first.ID, Content: "partial result"}}
	before := cloneCompactMessages(input)
	got, err := a.fitActiveContext(context.Background(), cfg, input, ProfileParams{MaxTokens: 512}, nil, nil)
	if err == nil || calls.Load() != 0 || !reflect.DeepEqual(before, got) || !reflect.DeepEqual(before, input) {
		t.Fatal("oversized unfinished exchange must remain available to resume without a summary request")
	}
}

func TestContextRecoveryOversizedLastMessageCanBeSummarized(t *testing.T) {
	a := testApp(t)
	s := &Session{Messages: []Message{{Role: "assistant", Content: strings.Repeat("x", 24000)}}}
	_, split := a.snapshotForCompactBudget(s, 1024)
	if split != 1 {
		t.Fatal("a single oversized completed answer cannot be compacted")
	}
	call := testToolCall("read_file", "{}")
	if cut := safeCompactionSplit([]Message{{Role: "assistant", ToolCalls: []ToolCall{call}}}, 1); cut != 0 {
		t.Fatal("unfinished tool exchange must stay raw")
	}
}

func TestContextRecoveryPrematureStreamKeepsResumableCheckpoint(t *testing.T) {
	a := testApp(t)
	var streamCalls atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !body.Stream {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "topic"}}}})
			return
		}
		if streamCalls.Add(1) > 1 {
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"continued answer"},"finish_reason":"stop"}]}`})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial answer\"},\"finish_reason\":null}],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":5,\"total_tokens\":45}}\n\n"))
	}))
	defer p.Close()
	a.settings = Settings{BaseURL: p.URL, Model: "test", ActiveModel: "test"}
	s := createSession(t, a)
	w := request(a, "POST", "/api/sessions/"+s.ID+"/runs", map[string]any{"prompt": "hello", "mode": "chat"})
	requireStatus(t, w, 202)
	waitTaskDone(t, a, s.ID)
	a.mu.Lock()
	run := a.sessions[s.ID].Runs[0]
	bad := run.Status != "paused" || !run.CanResume || run.Usage.Total < 45
	runID := run.ID
	n := 0
	for _, m := range run.CheckpointMessages {
		if m.Role == "assistant" && m.Content == "partial answer" {
			n++
		}
	}
	a.mu.Unlock()
	if bad {
		t.Fatal("incomplete answer cannot safely resume or usage was lost")
	}
	if n != 1 {
		t.Fatal("partial output not preserved exactly once")
	}
	w = request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+runID+"/resume", map[string]any{})
	requireStatus(t, w, 202)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		next := a.sessions[s.ID].Runs[len(a.sessions[s.ID].Runs)-1]
		done := next.Status == "completed"
		a.mu.Unlock()
		if done {
			if streamCalls.Load() != 2 {
				t.Fatal("visible stream was replayed")
			}
			time.Sleep(100 * time.Millisecond)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("incomplete stream could not resume to completion")
}

func TestContextRecoveryCompactionInvalidatesOldUsageAnchor(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 65536}}}
	s := &Session{ID: "anchor", Messages: []Message{{Role: "user", Content: "new"}}}
	params := ProfileParams{MaxTokens: 512}
	base := a.buildContextPreview(s, "next", "chat", "", nil, a.settings, params, true)
	anchor := &ContextUsageAnchor{Usage: TokenUsage{Prompt: 50000, Completion: 100}, PromptEstimate: 100, CompletionEstimate: 20, HeaderFingerprint: contextHeaderFingerprint(a.settings, base.Messages[0].Content, base.Tools)}
	s.Runs = []*Task{{ID: "old", ContextAnchor: anchor}}
	if a.buildContextPreview(s, "next", "chat", "", nil, a.settings, params, false).Breakdown.UsageCalibration == 0 {
		t.Fatal("fixture lacks baseline usage calibration")
	}
	s.Compact = `{"goal":"new short summary"}`
	s.CompactedMessages = 20
	s.CompactedAt = "generation-after-compaction"
	if a.buildContextPreview(s, "next", "chat", "", nil, a.settings, params, false).Breakdown.UsageCalibration != 0 {
		t.Fatal("compacted history still inherits pre-compaction token pressure")
	}
	anchor.CompactedAt = s.CompactedAt
	anchor.SummaryFingerprint = contextSummaryFingerprint(a.buildContextPreview(s, "next", "chat", "", nil, a.settings, params, true).Messages)
	if a.buildContextPreview(s, "next", "chat", "", nil, a.settings, params, false).Breakdown.UsageCalibration == 0 {
		t.Fatal("new-generation calibration was disabled")
	}
	anchor.Scope = "active_compact"
	if a.buildContextPreview(s, "next", "chat", "", nil, a.settings, params, false).Breakdown.UsageCalibration != 0 {
		t.Fatal("transient active context inflated the next request")
	}
}

func TestCompactionRequestsStructuredJSONWhenSupported(t *testing.T) {
	for _, tc := range []struct {
		name       string
		capability string
		wantFormat bool
	}{
		{name: "compatible provider", wantFormat: true},
		{name: "explicitly unsupported", capability: "unsupported", wantFormat: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				format, hasFormat := body["response_format"]
				if hasFormat != tc.wantFormat {
					t.Errorf("response_format presence=%v, want %v", hasFormat, tc.wantFormat)
				}
				if hasFormat {
					value, ok := format.(map[string]any)
					if !ok || value["type"] != "json_object" {
						t.Errorf("unexpected response_format: %#v", format)
					}
				}
				parallelReply(w, `{"goal":"preserve context","decisions":[],"files":[],"facts":[],"pending":[]}`)
			}))
			defer provider.Close()
			cfg := Settings{BaseURL: provider.URL, Model: "fixture"}
			if tc.capability != "" {
				cfg.Models = []ModelRef{{ID: "fixture", Capabilities: map[string]string{"structured_output": tc.capability}}}
			}
			summary, err := a.summarizeCompactionBatch(context.Background(), cfg, []Message{{Role: "user", Content: "history"}})
			if err != nil || summary == "" || calls.Load() != 1 {
				t.Fatalf("calls=%d summary=%q err=%v", calls.Load(), summary, err)
			}
		})
	}
}

func TestManualCompactionUsesProviderUsageCalibration(t *testing.T) {
	a := testApp(t)
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		parallelReply(w, `{"goal":"compressed after observed overflow","decisions":[],"files":[],"facts":[],"pending":[]}`)
	}))
	defer provider.Close()
	a.settings.BaseURL = provider.URL
	a.settings.Model = "fixture"
	a.settings.ModelProviders = nil
	a.settings.Models = []ModelRef{{ID: "fixture", ContextWindow: 65536}}
	created := createSession(t, a)
	a.mu.Lock()
	s := a.sessions[created.ID]
	s.Messages = []Message{{Role: "user", Content: "old"}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "latest"}}
	base := a.buildContextPreview(s, "", "chat", "", nil, a.settings, ProfileParams{}, true)
	s.Runs = []*Task{{ID: "observed", ContextAnchor: &ContextUsageAnchor{
		Usage: TokenUsage{Prompt: 93178, Completion: 1970}, PromptEstimate: base.InputEstimate, CompletionEstimate: 1251,
		// A changed runtime header must not hide the same observed overflow that
		// the sidebar already presents to the user.
		HeaderFingerprint: "changed-runtime-header", SummaryFingerprint: contextSummaryFingerprint(base.Messages),
	}}}
	a.mu.Unlock()
	if _, split := a.snapshotForCompact(s); split != 0 {
		t.Fatal("small raw history fixture unexpectedly exceeds the legacy threshold")
	}
	w := request(a, "POST", "/api/sessions/"+s.ID+"/compact", map[string]any{})
	if w.Code != 200 || requests.Load() == 0 || s.CompactedMessages == 0 {
		t.Fatalf("status=%d requests=%d folded=%d body=%s", w.Code, requests.Load(), s.CompactedMessages, w.Body.String())
	}
}

func TestRequiredCompactionFoldsDespiteNominalHistoryBudget(t *testing.T) {
	a := testApp(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parallelReply(w, `{"goal":"required recovery","decisions":[],"files":[],"facts":[],"pending":[]}`)
	}))
	defer provider.Close()
	created := createSession(t, a)
	a.mu.Lock()
	s := a.sessions[created.ID]
	s.Messages = []Message{{Role: "user", Content: "old"}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "latest"}}
	a.mu.Unlock()
	if _, split := a.snapshotForCompactBudget(s, compactKeepTokens); split != 0 {
		t.Fatal("fixture must begin below the nominal history budget")
	}
	cfg := Settings{BaseURL: provider.URL, Model: "fixture"}
	if err := a.compactSessionForContext(context.Background(), s.ID, cfg, 8192, compactKeepTokens); err != nil {
		t.Fatal(err)
	}
	if s.CompactedMessages == 0 {
		t.Fatal("confirmed over-window recovery deadlocked on the nominal history estimate")
	}
}

func TestContextRecoverySummaryNormalizesTextShapesOnly(t *testing.T) {
	summary, e := parseCompactSummary(`{"goal":["first goal","second goal"],"constraints":"no writes","decisions":[],"files":[],"facts":"code R731861","pending":[]}`)
	if e != nil {
		t.Fatal(e)
	}
	var record compactSummaryRecord
	_ = json.Unmarshal([]byte(summary), &record)
	if !strings.Contains(record.Goal, "first goal") || !strings.Contains(record.Goal, "second goal") || len(record.Constraints) != 1 || len(record.Facts) != 1 {
		t.Fatal("text normalization lost content")
	}
	for _, bad := range []string{`{"goal":42,"decisions":[],"files":[],"facts":[],"pending":[]}`, `{"goal":[{"value":"unsafe"}],"decisions":[],"files":[],"facts":[],"pending":[]}`} {
		if _, e := parseCompactSummary(bad); e == nil {
			t.Fatal("non-text summary shape accepted")
		}
	}
}

func TestContextRecoverySummaryExtractsWrappedJSON(t *testing.T) {
	valid := `{"goal":"continue","decisions":[],"files":[],"facts":[],"pending":[]}`
	for _, output := range []string{"Summary:\n" + valid + "\nDone.", "```json\n" + valid + "\n```"} {
		if _, err := parseCompactSummary(output); err != nil {
			t.Fatalf("wrapped valid summary rejected: %v", err)
		}
	}
	if _, err := parseCompactSummary(`{"goal":"truncated","decisions":[]`); err == nil {
		t.Fatal("truncated summary was accepted")
	}
}

func TestContextRecoverySummaryRetriesAndSurvivesRepeatedRuns(t *testing.T) {
	a := testApp(t)
	cfg := Settings{Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 4096}}}
	a.settings = cfg
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := requests.Add(1)
		if call == 1 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"goal":"truncated`}}}})
			return
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"goal":"stable","decisions":[],"files":[],"facts":[],"pending":[]}`}}}})
	}))
	defer provider.Close()
	cfg.BaseURL = provider.URL
	for i := 0; i < 100; i++ {
		input := []Message{{Role: "system", Content: "policy"}, {Role: "assistant", Content: fmt.Sprintf("synthetic run %d: %s", i, strings.Repeat("historical context ", 1000))}, {Role: "user", Content: "CURRENT_REQUEST"}}
		before, _ := json.Marshal(input)
		candidate, err := a.fitActiveContext(context.Background(), cfg, input, ProfileParams{MaxTokens: 512}, nil, nil)
		if err != nil {
			t.Fatalf("run %d failed to recover: %v", i, err)
		}
		after, _ := json.Marshal(input)
		if string(before) != string(after) {
			t.Fatalf("run %d mutated original input", i)
		}
		if estimateProviderPromptTokens(candidate, nil)+512 > 4096 {
			t.Fatalf("run %d returned over-budget context", i)
		}
		foundSummary := false
		for _, message := range candidate {
			if strings.Contains(message.Content, `"goal":"stable"`) {
				foundSummary = true
			}
		}
		if !foundSummary {
			t.Fatalf("run %d did not include recovered compaction summary", i)
		}
	}
	if got := requests.Load(); got < 100 || got > 1000 {
		t.Fatalf("got unexpected request count %d across 100 bounded compactions", got)
	}
}

func TestContextRecoveryPreflightCompactsMultipleHistoryBatches(t *testing.T) {
	a := testApp(t)
	var responseReserve atomic.Int64
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream    bool `json:"stream"`
			MaxTokens int  `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Stream {
			responseReserve.Store(int64(body.MaxTokens))
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`})
			return
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"goal":"continue","decisions":[],"files":[],"facts":[],"pending":[]}`}}}})
	}))
	defer p.Close()
	a.settings = Settings{BaseURL: p.URL, Model: "test", ActiveModel: "test", Models: []ModelRef{{ID: "test", ContextWindow: 16000}}}
	s := createSession(t, a)
	// Exercise repeated history compaction, independently of the evolving
	// builtin schema size. Genuine over-budget-current-input tests stay separate.
	minimum := a.buildContextPreview(s, "continue", "chat", "", nil, a.settings, ProfileParams{MaxTokens: 8192}, false)
	a.settings.Models[0].ContextWindow = max(16000, minimum.TotalEstimate+2048)
	a.mu.Lock()
	s = a.sessions[s.ID]
	for i := 0; i < 450; i++ {
		s.Messages = append(s.Messages, Message{Role: "user", Content: strings.Repeat("x", 1000)})
	}
	_ = a.save(s)
	a.mu.Unlock()
	w := request(a, "POST", "/api/sessions/"+s.ID+"/runs", map[string]any{"mode": "chat", "prompt": "continue"})
	requireStatus(t, w, 202)
	waitTaskDone(t, a, s.ID)
	if got := responseReserve.Load(); got <= 1024 || got > 8192 {
		t.Fatalf("expected compaction to restore a usable bounded output reserve, got max_tokens=%d", got)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s.CompactedMessages <= 400 || s.Runs[0].Status != "completed" {
		t.Fatal("long history did not progress through multiple compaction passes")
	}
}

func TestContextRecoverySummaryFingerprintInvalidatesOldAnchor(t *testing.T) {
	a := testApp(t)
	a.settings = Settings{Model: "fixture", Models: []ModelRef{{ID: "fixture", ContextWindow: 65536}}}
	s := &Session{ID: "calibration", Messages: []Message{{Role: "user", Content: "question"}}}
	base := a.buildContextPreview(s, "next", "chat", "", nil, a.settings, ProfileParams{}, true)
	s.Runs = []*Task{{ID: "run", ContextAnchor: &ContextUsageAnchor{Usage: TokenUsage{Prompt: 50000}, PromptEstimate: 100, HeaderFingerprint: contextHeaderFingerprint(a.settings, base.Messages[0].Content, base.Tools)}}}
	before := a.buildContextPreview(s, "next", "chat", "", nil, a.settings, ProfileParams{}, false)
	if before.Breakdown.UsageCalibration == 0 {
		t.Fatal("control calibration missing")
	}
	s.Compact = "short summary"
	s.CompactedMessages = 10
	s.CompactedAt = "2026-10-28T18:00:00Z"
	after := a.buildContextPreview(s, "next", "chat", "", nil, a.settings, ProfileParams{}, false)
	if after.Breakdown.UsageCalibration != 0 {
		t.Fatalf("stale generation calibration%d", after.Breakdown.UsageCalibration)
	}
	// Even if a request completed after the generation changed, its old input
	// cannot calibrate the new summary. A genuinely new request can calibrate.
	anchor := s.Runs[0].ContextAnchor
	anchor.CompactedAt = s.CompactedAt
	stale := a.buildContextPreview(s, "next", "chat", "", nil, a.settings, ProfileParams{}, true)
	if stale.Breakdown.UsageCalibration != 0 {
		t.Fatal("concurrent old input calibrated new summary")
	}
	anchor.SummaryFingerprint = contextSummaryFingerprint(stale.Messages)
	fresh := a.buildContextPreview(s, "next", "chat", "", nil, a.settings, ProfileParams{}, false)
	if fresh.Breakdown.UsageCalibration == 0 {
		t.Fatal("new generation calibration lost")
	}

}

func TestContextRecoveryActiveCompactionFailureRetainsPartial(t *testing.T) {
	a := testApp(t)
	var requests atomic.Int32
	partial := strings.Repeat("Z", 18000)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) > 1 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "content_filter", "message": Message{Role: "assistant"}}}})
			return
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "length", "message": Message{Role: "assistant", Content: partial}}}})
	}))
	defer provider.Close()
	a.settings.Models = []ModelRef{{ID: "fixture", ContextWindow: 4096}}
	task := &Task{ID: newID(), Prompt: "write", Mode: "chat", Status: "running", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1)}
	registerHarnessFixtureTask(t, a, task)
	out, chain, e := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 128}, nil, task, nil, 0)
	// First request produces the partial answer; the following summary request is
	// explicitly blocked by the provider. No oversized continuation is sent and the partial survives.
	if !errors.Is(e, errDeliveryIncomplete) || requests.Load() != 2 || !strings.Contains(e.Error(), "继续") || !strings.Contains(out, partial) || len(chain) < 2 {
		t.Fatalf("overflow not stopped with partial retained: requests%d outLen%d chain%d err%v", requests.Load(), len(out), len(chain), e)
	}
}

func TestContextRecoveryTruncatedToolCallNeverDispatches(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"owned","type":"function","function":{"name":"read_file","arguments":"{}"}}]}}]}` + "\n\n"))
	}))
	defer provider.Close()
	_, calls, usage, _, err := completeStream(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, nil, ProfileParams{}, nil, nil, nil, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(calls) != 0 || usage.Total == 0 {
		t.Fatalf("truncated calls escaped or usage lost: calls%d usage%d err%v", len(calls), usage.Total, err)
	}
}

func TestLiveParallelNumberedHeadingCoverageIgnoresDecimals(t *testing.T) {
	answer := "识别码 R73186；阈值 27.4 MHz。\n\n### 1. 身份\n内容\n\n### 2. 备份\n内容\n"
	labels := []string{"1.", "2.", "7."}
	if liveLabelHeadingCount(answer, labels[0]) != 1 || liveLabelHeadingCount(answer, labels[1]) != 1 || liveLabelHeadingCount(answer, labels[2]) != 0 {
		t.Fatal("numbered label detection should count section headings and ignore decimal facts")
	}
	parts := liveComplexDraftParts(answer, labels[:2])
	if len(parts) != 2 || !strings.HasPrefix(parts[0].Content, "### 1.") || !strings.HasPrefix(parts[1].Content, "### 2.") {
		t.Fatalf("numbered sections were not isolated correctly: %#v", parts)
	}
}

func TestCompactionEmptyLengthRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, finish string
		recover      bool
		wantCalls    int
	}{
		{"recovers with a complete summary", "length", true, 2},
		{"stops if still empty", "length", false, 3},
		{"does not retry filtering", "content_filter", false, 1},
		{"does not retry an empty normal stop", "stop", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			var calls atomic.Int32
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var b struct {
					Messages  []Message `json:"messages"`
					MaxTokens int       `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
					return
				}
				if len(b.Messages) != 2 || !strings.Contains(b.Messages[1].Content, "constraint R42") {
					t.Error("retry must see the same source")
				} else if n == 2 && (b.MaxTokens <= compactSummaryOutput || !strings.Contains(b.Messages[0].Content, "紧凑")) {
					t.Errorf("length retry must alter prompt and give more output room: %d", b.MaxTokens)
				}
				msg := map[string]string{"content": "", "reasoning_content": "private reasoning is not a summary"}
				finish := tc.finish
				if n == 2 && tc.recover {
					msg["content"] = `{"goal":"retain R42","constraints":["constraint R42"],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`
					finish = "stop"
				}
				jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": msg}}})
			}))
			defer p.Close()
			source := []Message{{Role: "user", Content: "constraint R42"}}
			got, err := a.buildCompactionSummary(context.Background(), source, Settings{BaseURL: p.URL, Model: "fixture"}, "")
			if int(calls.Load()) != tc.wantCalls || (err == nil) != tc.recover {
				t.Fatalf("calls=%d want=%d summary=%q err=%v", calls.Load(), tc.wantCalls, got, err)
			}
			if tc.recover && !strings.Contains(got, "constraint R42") || !tc.recover && got != "" || source[0].Content != "constraint R42" {
				t.Fatalf("unexpected summary or mutated source: %q, %+v", got, source)
			}
		})
	}
}

func TestCompactionSchemaRetryRecoversMissingGoal(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Messages) != 2 || !strings.Contains(body.Messages[1].Content, "constraint R42") {
			t.Error("every regeneration must see the same unchanged source")
		}
		if n == 3 && !strings.Contains(body.Messages[0].Content, "goal 必须") {
			t.Error("final retry must explicitly require the missing goal field")
		}
		content := `{"goal":"truncated`
		if n == 2 {
			content = `{"constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`
		} else if n >= 3 {
			content = `{"goal":"retain R42","constraints":["constraint R42"],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`
		}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: content}}}})
	}))
	defer provider.Close()
	source := []Message{{Role: "user", Content: "constraint R42"}}
	got, err := a.buildCompactionSummary(context.Background(), source, Settings{BaseURL: provider.URL, Model: "fixture"}, "")
	if err != nil || calls.Load() != 3 {
		t.Fatalf("calls=%d summary=%q err=%v", calls.Load(), got, err)
	}
	var record compactSummaryRecord
	if err := json.Unmarshal([]byte(got), &record); err != nil || record.Goal != "retain R42" || len(record.Constraints) != 1 || record.Constraints[0] != "constraint R42" {
		t.Fatalf("unexpected recovered summary: %+v, err=%v", record, err)
	}
	if len(source) != 1 || source[0].Content != "constraint R42" {
		t.Fatalf("summary retries mutated source: %+v", source)
	}
}

func TestContextRecoveryUnexpectedEOFResumesWithoutReplayingTools(t *testing.T) {
	a := testApp(t)
	var rounds atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Stream   bool      `json:"stream"`
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		if !b.Stream {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "topic"}}}})
			return
		}
		switch rounds.Add(1) {
		case 1:
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read-once","type":"function","function":{"name":"list_files","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`})
		case 2, 3:
			// A content-length mismatch forces net/http's body reader to
			// return io.ErrUnexpectedEOF instead of scanner's clean EOF.
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "4096")
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"incomplete","type":"function","function":{"name":"list_files","arguments":"{}"}}]},"finish_reason":null}]}`+"\n\n")
		case 4, 5: // Resume and optional completion review both reuse the same tool receipt.
			matches := 0
			for _, m := range b.Messages {
				if m.Role == "tool" && m.ToolCallID == "read-once" {
					matches++
				}
				for _, tc := range m.ToolCalls {
					if tc.ID == "incomplete" {
						t.Error("uncommitted tool fragment was replayed in the checkpoint")
					}
				}
			}
			if matches != 1 {
				t.Errorf("prior tool result appeared %d times, want 1", matches)
			}
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"continued answer"},"finish_reason":"stop"}]}`})
		default:
			t.Error("unexpected provider replay")
		}
	}))
	defer p.Close()
	a.settings = Settings{BaseURL: p.URL, Model: "test", ActiveModel: "test"}
	s := createSession(t, a)
	api := "/api/sessions/" + s.ID
	requireStatus(t, request(a, "POST", api+"/runs", map[string]any{"prompt": "hello", "mode": "chat"}), 202)
	waitTaskDone(t, a, s.ID)
	a.mu.Lock()
	run := a.sessions[s.ID].Runs[0]
	id, status, canResume, errText, n := run.ID, run.Status, run.CanResume, run.Error, len(run.ToolUses)
	a.mu.Unlock()
	if status != "paused" || !canResume || n != 1 || rounds.Load() != 3 {
		t.Fatalf("status=%s canResume=%t tools=%d rounds=%d err=%s", status, canResume, n, rounds.Load(), errText)
	}
	requireStatus(t, request(a, "POST", api+"/runs/"+id+"/resume", map[string]any{}), 202)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		runs := a.sessions[s.ID].Runs
		next := runs[len(runs)-1]
		completed, tools := next.Status == "completed", len(next.ToolUses)
		a.mu.Unlock()
		if completed {
			if rounds.Load() < 4 || rounds.Load() > 5 || tools != 1 {
				t.Fatalf("resume changed tool receipt count: rounds=%d tools=%d", rounds.Load(), tools)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("resumed run did not finish")
}

func TestContextRecoveryUnexpectedEOFAfterTerminalKeepsText(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Length", "4096")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"complete"},"finish_reason":"stop"}]}`+"\n\n"+`data: {"usage":`)
	}))
	defer p.Close()
	out, calls, usage, finish, err := completeStream(context.Background(), Settings{BaseURL: p.URL, Model: "fixture"}, nil, ProfileParams{}, nil, nil, nil, nil)
	if err != nil || out != "complete" || len(calls) != 0 || finish != "stop" || !usage.Estimated {
		t.Fatalf("complete choice should survive missing usage tail: out=%q calls=%d finish=%s usage=%+v err=%v", out, len(calls), finish, usage, err)
	}
}

func TestContextRecoveryActiveCompactionSuppliesOnlyMissingGoal(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{
			"message": Message{Role: "assistant", Content: `{"constraints":["do not change contracts"],"decisions":[],"files":[],"facts":[],"evidence":["baseline failed offline"],"pending":["verify patch"]}`},
		}}})
	}))
	defer provider.Close()
	a.settings.Models = []ModelRef{{ID: "fixture", ContextWindow: 4096}}
	cfg := Settings{BaseURL: provider.URL, Model: "fixture"}
	task := &Task{ID: newID(), Prompt: "Continue the original task without network use"}
	input := []Message{
		{Role: "system", Content: "Policy"},
		{Role: "user", Content: task.Prompt},
		{Role: "assistant", Content: strings.Repeat("old source ", 2400)},
	}
	fitted, err := a.fitActiveContext(context.Background(), cfg, input, ProfileParams{MaxTokens: 512}, nil, task)
	if err != nil {
		t.Fatal(err)
	}
	if len(fitted) != 3 || fitted[2].Content != task.Prompt ||
		!strings.Contains(fitted[1].Content, `"goal":"Continue the original task without network use"`) ||
		!strings.Contains(fitted[1].Content, "baseline failed offline") ||
		!strings.Contains(fitted[1].Content, "verify patch") ||
		!strings.HasPrefix(input[2].Content, "old source old source") {
		t.Fatalf("wrong candidate or mutated source: %+v", fitted)
	}
	if calls.Load() == 0 {
		t.Fatal("summary request did not run")
	}
}

func TestCompactionMissingGoalDoesNotAcceptInvalidLedger(t *testing.T) {
	for _, input := range []string{
		`null`, `{}`, `{"summary":"unrelated"}`,
		`{"constraints":[],"decisions":[],"files":[],"facts":[],"pending":[]}`,
		`{"constraints":[],"decisions":[],"files":[],"facts":[],"evidence":null,"pending":[]}`,
		`{"constraints":[],"decisions":[],"files":[],"facts":[3],"evidence":[],"pending":[]}`,
		`{"constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":`,
	} {
		if _, err := parseCompactSummaryWithGoal(input, "Pinned scope"); err == nil {
			t.Errorf("invalid response accepted: %s", input)
		}
	}
	complete := `{"goal":"Actual historical goal","constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`
	if got, err := parseCompactSummaryWithGoal(complete, "Pinned scope"); err != nil || !strings.Contains(got, "Actual historical goal") {
		t.Fatalf("valid goal must not be replaced: %s, %v", got, err)
	}
}

func TestCompactionResumesAfterSchemaErrorAndPartialLength(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var body struct {
			Messages  []Message `json:"messages"`
			MaxTokens int       `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		cap := compactSummaryOutput
		if n == 3 {
			cap *= 2
		}
		if body.MaxTokens != cap || len(body.Messages) != 2 || !strings.Contains(body.Messages[1].Content, "R42") {
			t.Errorf("attempt %d: got budget %d and %d messages, expected %d and unchanged source", n, body.MaxTokens, len(body.Messages), cap)
		}
		finish := "stop"
		content := `{"constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`
		switch n {
		case 2:
			finish, content = "length", `{"goal":"R42","constraints":[`
		case 3:
			content = `{"goal":"retain R42","constraints":[],"decisions":[],"files":[],"facts":["R42"],"evidence":[],"pending":[]}`
		}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": Message{Role: "assistant", Content: content}}}})
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "fixture"}
	out, err := a.buildCompactionSummary(context.Background(), []Message{{Role: "user", Content: "Keep constraint R42"}}, cfg, "")
	if err != nil || calls.Load() != 3 || !strings.Contains(out, "retain R42") {
		t.Fatalf("summary did not recover: calls=%d, output=%q, err=%v", calls.Load(), out, err)
	}
}

func TestCompactionRejectsPartialEvenWhenItParses(t *testing.T) {
	const ledger = `{"goal":"R42","constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`
	for _, finish := range []string{"length", "content_filter"} {
		t.Run(finish, func(t *testing.T) {
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": Message{Role: "assistant", Content: ledger}}}})
			}))
			defer p.Close()
			cfg := Settings{BaseURL: p.URL, Model: "fixture"}
			messages := []Message{{Role: "user", Content: "R42"}}
			raw, _, _, err := complete(context.Background(), cfg, messages, ProfileParams{}, nil, nil)
			if err != nil || raw != ledger {
				t.Fatal("ordinary completion contract changed")
			}
			out, err := completeCompactionRequest(context.Background(), cfg, messages)
			if err == nil || out != "" || compactionHitOutputLimit(err) != (finish == "length") {
				t.Fatalf("incomplete summary accepted or misclassified: %q %v", out, err)
			}
		})
	}
}

func TestContextRecoveryUsesPinnedGoalForIncompleteLedger(t *testing.T) {
	a := testApp(t)
	var calls, retries atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if len(req.Messages) > 0 && (strings.Contains(req.Messages[0].Content, "上一次未返回完整摘要") || strings.Contains(req.Messages[0].Content, "最后一次重新生成")) {
			retries.Add(1)
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": Message{Role: "assistant", Content: `{"facts":["Tool output verified R42"],"pending":["Run self-test"]}`}}}})
	}))
	defer p.Close()
	a.settings.Models = []ModelRef{{ID: "fixture", ContextWindow: 4096}}
	input := []Message{
		{Role: "system", Content: "policy"},
		{Role: "user", Content: "Repair R42 while preserving public contracts"},
		{Role: "assistant", Content: strings.Repeat("older evidence ", 2300)},
		{Role: "user", Content: "继续"},
	}
	out, err := a.fitActiveContext(context.Background(), Settings{Model: "fixture", BaseURL: p.URL}, input, ProfileParams{MaxTokens: 512}, nil, &Task{Prompt: "继续"})
	if err != nil || len(out) != 4 {
		t.Fatalf("active fit failed: len=%d err=%v", len(out), err)
	}
	if out[2].Content != input[1].Content || out[3].Content != "继续" ||
		!strings.Contains(out[1].Content, `"goal":"Repair R42 while preserving public contracts"`) ||
		!strings.Contains(out[1].Content, "Run self-test") || calls.Load() == 0 || retries.Load() != 0 {
		t.Fatalf("scope or useful partial ledger was lost, or was retried: %+v", out)
	}
}

func TestContextRecoveryLocalFallbackKeepsInstructionsAndRecentToolPair(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": Message{Role: "assistant", Content: `{"facts":[`}}}})
	}))
	defer p.Close()
	a.settings.Models = []ModelRef{{ID: "fixture", ContextWindow: 4096}}
	call := testToolCall("read_file", "{}")
	input := []Message{
		{Role: "system", Content: "approval policy"},
		{Role: "user", Content: "Original task and scope"},
		{Role: "assistant", Content: strings.Repeat("old result ", 2400)},
		{Role: "user", Content: "Additional user constraint"},
		{Role: "assistant", ToolCalls: []ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: "LATEST_RESULT"},
		{Role: "user", Content: "继续"},
	}
	start := append([]Message(nil), input...)
	cfg := Settings{Model: "fixture", BaseURL: p.URL}
	task := &Task{Prompt: "继续", Status: "running"}
	out, err := a.fitActiveContext(context.Background(), cfg, input, ProfileParams{MaxTokens: 512}, nil, task)
	if err != nil || len(out) != 7 || !reflect.DeepEqual(input, start) || calls.Load() < 3 {
		t.Fatalf("local fallback failed: len=%d requests=%d err=%v", len(out), calls.Load(), err)
	}
	want := []Message{input[0], {Role: "system", Content: compactLocalRecoveryNotice}, input[1], input[3], input[4], input[5], input[6]}
	if !reflect.DeepEqual(out, want) || estimateProviderRequestPromptTokens(cfg, out, nil)+512 > 4096 {
		t.Fatalf("local fallback lost exact user intent or recent tool exchange: %+v", out)
	}
}

func TestContextRecoveryToolLoopContinuesWhenSummaryUnavailable(t *testing.T) {
	a := testApp(t)
	var summaries, executor atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		content := "Continue from the actual retained evidence."
		if len(body.Messages) == 2 && strings.HasPrefix(body.Messages[0].Content, "压缩给定历史") {
			summaries.Add(1)
			content = `{"facts":[`
		} else {
			executor.Add(1)
			wire, _ := json.Marshal(body.Messages)
			if !strings.Contains(string(wire), compactLocalRecoveryNotice) ||
				!strings.Contains(string(wire), "Original scope R42") ||
				!strings.Contains(string(wire), "LATEST_RESULT") {
				t.Error("executor request lost recovery notice, original scope, or latest evidence")
			}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": Message{Role: "assistant", Content: content}}}})
	}))
	defer p.Close()
	a.settings.Models = []ModelRef{{ID: "fixture", ContextWindow: 4096}}
	task := &Task{ID: newID(), Prompt: "继续", Mode: "chat", Status: "running", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1)}
	registerHarnessFixtureTask(t, a, task)
	input := []Message{
		{Role: "system", Content: "policy"},
		{Role: "user", Content: "Original scope R42"},
		{Role: "assistant", Content: strings.Repeat("old result ", 1600)},
		{Role: "assistant", Content: "LATEST_RESULT"},
		{Role: "user", Content: "继续"},
	}
	out, _, err := a.toolLoop(context.Background(), Settings{Model: "fixture", BaseURL: p.URL}, input, ProfileParams{MaxTokens: 512}, nil, task, nil, 0)
	if err != nil || !strings.Contains(out, "actual retained evidence") || summaries.Load() < 3 || executor.Load() != 1 {
		t.Fatalf("expected executor to run after bounded failed summaries: summaries=%d executor=%d out=%q err=%v", summaries.Load(), executor.Load(), out, err)
	}
}
