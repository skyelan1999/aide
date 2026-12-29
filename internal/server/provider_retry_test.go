package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolLoopRetriesTransientProviderFailureTwice(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			http.Error(w, "workspace routing discovery failed", http.StatusServiceUnavailable)
			return
		}
		flusher, _ := w.(http.Flusher)
		sseSeq(w, flusher, []string{
			`{"choices":[{"delta":{"content":"done"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		})
	}))
	defer provider.Close()

	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	out, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, nil, task, nil, 0)
	if err != nil {
		t.Fatalf("toolLoop err = %v", err)
	}
	if out != "done" {
		t.Fatalf("toolLoop output = %q, want done", out)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("provider attempts = %d, want initial request plus two retries", got)
	}
	if strings.Contains(out, "workspace routing discovery failed") {
		t.Fatalf("upstream error leaked into successful output: %q", out)
	}
}

func TestToolLoopRetriesCodexWorkspaceRoutingStreamError(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"Codex: workspace routing discovery failed\"}}\n\n"))
			return
		}
		flusher, _ := w.(http.Flusher)
		sseSeq(w, flusher, []string{
			`{"choices":[{"delta":{"content":"done"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		})
	}))
	defer provider.Close()

	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	out, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, nil, task, nil, 0)
	if err != nil {
		t.Fatalf("toolLoop err = %v", err)
	}
	if out != "done" || attempts.Load() != 2 {
		t.Fatalf("toolLoop output=%q provider attempts=%d, want done after one retry", out, attempts.Load())
	}
}

func TestToolLoopStopsRetryingAfterPermanentProviderFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		statuses  []int
		wantCalls int32
	}{
		// completeStream makes one compatibility request without stream_options
		// after HTTP 400. Keep both responses permanent so this test measures the
		// outer toolLoop retry policy rather than that provider compatibility path.
		{name: "permanent first response", statuses: []int{http.StatusBadRequest, http.StatusBadRequest}, wantCalls: 2},
		{name: "permanent response after transient", statuses: []int{http.StatusServiceUnavailable, http.StatusBadRequest, http.StatusBadRequest}, wantCalls: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := int(attempts.Add(1)) - 1
				if index >= len(tc.statuses) {
					t.Errorf("unexpected provider retry %d", index+1)
					http.Error(w, "unexpected retry", http.StatusServiceUnavailable)
					return
				}
				http.Error(w, "invalid request", tc.statuses[index])
			}))
			defer provider.Close()

			a := testApp(t)
			task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
			registerHarnessFixtureTask(t, a, task)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			_, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, nil, task, nil, 0)
			if err == nil {
				t.Fatal("toolLoop unexpectedly accepted a permanent provider error")
			}
			if got := attempts.Load(); got != tc.wantCalls {
				t.Fatalf("provider attempts = %d, want %d", got, tc.wantCalls)
			}
		})
	}
}

func TestToolLoopPausesOnExhaustedTransientAfterToolProgress(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
			Tools    []any     `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		msg := Message{Role: "assistant"}
		var n int32
		if len(body.Tools) > 0 { // Exclude concurrent title generation.
			n = attempts.Add(1)
		}
		switch n {
		case 0:
			msg.Content = "读取文件"
		case 1:
			msg.ToolCalls = []ToolCall{readCall("read_file", `{"path":"hello.txt"}`)}
		case 2, 3, 4:
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		case 5:
			receipts := 0
			for _, m := range body.Messages {
				if m.Role == "tool" && strings.Contains(m.Content, "saved-evidence") {
					receipts++
				}
			}
			if receipts != 1 {
				t.Errorf("continued with %d read receipts, want 1", receipts)
			}
			msg.Content = "hello.txt 中有 saved-evidence。"
		default:
			t.Errorf("unexpected request %d", n)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer provider.Close()

	a := testApp(t)
	disableCompletionReviewsForTest(t, a)
	if err := a.workspace.WriteFile("hello.txt", []byte("saved-evidence"), 0644); err != nil {
		t.Fatal(err)
	}
	a.settings = Settings{BaseURL: provider.URL, Model: "test"}
	sid := createSession(t, a).ID
	base := "/api/sessions/" + sid
	run := func(endpoint string, payload map[string]any) *Task {
		t.Helper()
		w := request(a, "POST", endpoint, payload)
		requireStatus(t, w, 202)
		var started Task
		if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			data, err := os.ReadFile(SessionPath(a.dataPath, sid, "active"))
			if err != nil {
				t.Fatal(err)
			}
			var s Session
			if err := json.Unmarshal(data, &s); err != nil {
				t.Fatal(err)
			}
			for _, r := range s.Runs {
				if r.ID == started.ID && r.Status != "running" && r.Status != "queued" {
					return r
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("run did not finish")
		return nil
	}
	paused := run(base+"/runs", map[string]any{"mode": "chat", "prompt": "读一下 hello.txt"})
	if paused.Status != "paused" || !paused.CanResume || len(paused.ToolUses) != 1 || attempts.Load() != 4 {
		t.Fatalf("status=%s resumable=%v tools=%d calls=%d error=%s", paused.Status, paused.CanResume, len(paused.ToolUses), attempts.Load(), paused.Error)
	}
	resumed := run(base+"/runs/"+paused.ID+"/resume", map[string]any{})
	if resumed.Status != "completed" || resumed.ResumedFrom != paused.ID || len(resumed.ToolUses) != 1 || attempts.Load() != 5 {
		t.Fatalf("status=%s tools=%d calls=%d error=%s", resumed.Status, len(resumed.ToolUses), attempts.Load(), resumed.Error)
	}
}

func TestToolLoopContinuesPartialTransientStreamWithoutExecutingFragment(t *testing.T) {
	var attempts atomic.Int32
	var continuationContext atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if attempts.Add(1) == 1 {
			flusher, _ := w.(http.Flusher)
			sseSeq(w, flusher, []string{
				`{"choices":[{"delta":{"content":"partial progress","tool_calls":[{"index":0,"id":"unfinished","type":"function","function":{"name":"run_shell","arguments":"{\"command\":\"touch /tmp/aide-partial-tool-must-not-run\""}}]}}]}`,
				`{"error":{"message":"Codex request timed out","type":"bridge_error"}}`,
			})
			return
		}
		foundPartial, foundContinuation := false, false
		for _, message := range body.Messages {
			if message.Role == "assistant" && strings.Contains(message.Content, "partial progress") {
				foundPartial = true
			}
			if message.Role == "user" && strings.Contains(message.Content, "工具调用片段没有执行") {
				foundContinuation = true
			}
		}
		continuationContext.Store(foundPartial && foundContinuation)
		flusher, _ := w.(http.Flusher)
		sseSeq(w, flusher, []string{
			`{"choices":[{"delta":{"content":"completed after safe continuation"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		})
	}))
	defer provider.Close()

	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "Continue the task and report completion.", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "run_shell", "parameters": map[string]any{"type": "object"}}}}

	out, chain, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, tools, task, nil, 0)
	if err != nil {
		t.Fatalf("toolLoop err = %v", err)
	}
	if out != "completed after safe continuation" {
		t.Fatalf("toolLoop output = %q", out)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("provider attempts = %d, want one continuation request", got)
	}
	if !continuationContext.Load() {
		t.Fatal("continuation request did not include the saved partial output and safe-recovery instruction")
	}
	if len(task.ToolUses) != 0 {
		t.Fatalf("fragmented tool call was executed: %+v", task.ToolUses)
	}
	if len(chain) < 3 {
		t.Fatalf("continuation chain lost partial output: %+v", chain)
	}
}

func TestToolLoopDoesNotContinuePartialNonTransientStream(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		flusher, _ := w.(http.Flusher)
		sseSeq(w, flusher, []string{
			`{"choices":[{"delta":{"content":"partial output"}}]}`,
			`{"error":{"message":"workspace state conflict","type":"bridge_error"}}`,
		})
	}))
	defer provider.Close()

	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "Continue safely.", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, nil, task, nil, 0)
	if err == nil || !strings.Contains(err.Error(), "workspace state conflict") {
		t.Fatalf("toolLoop err = %v, want the original non-transient failure", err)
	}
	if out != "partial output" || attempts.Load() != 1 {
		t.Fatalf("out=%q provider attempts=%d, want saved partial output and no retry", out, attempts.Load())
	}
}

func TestProviderRequestRetryDelayRoutingBudget(t *testing.T) {
	routing := errors.New("Codex: workspace routing discovery failed")
	for attempt := 1; attempt <= maxCodexRoutingRetries+1; attempt++ {
		want := codexRoutingBackoffCap
		switch attempt {
		case 1:
			want = time.Second
		case 2:
			want = 2 * time.Second
		case 3:
			want = 15 * time.Second
		case 4:
			want = 45 * time.Second
		case 5:
			want = 90 * time.Second
		case 6:
			want = 3 * time.Minute
		}
		if attempt > maxCodexRoutingRetries {
			want = 0
		}
		delay, limit := providerRequestRetryDelay(routing, attempt)
		if delay != want || limit != maxCodexRoutingRetries {
			t.Fatalf("routing attempt %d: delay=%v limit=%d", attempt, delay, limit)
		}
	}
	for _, err := range []error{
		context.Canceled,
		newProviderHTTPError(http.StatusUnauthorized, routing),
		newProviderHTTPError(http.StatusBadRequest, routing),
	} {
		if delay, _ := providerRequestRetryDelay(err, 1); delay != 0 {
			t.Fatalf("permanent error %v unexpectedly retried after %v", err, delay)
		}
	}
	if delay, limit := providerRequestRetryDelay(errors.New("connection refused"), 3); delay != 0 || limit != 2 {
		t.Fatalf("ordinary error: delay=%v limit=%d", delay, limit)
	}
	if delay, limit := providerRequestRetryDelayWithRouting(errors.New("connection refused"), 5, true); delay != 90*time.Second || limit != maxCodexRoutingRetries {
		t.Fatalf("routing recovery after a transient error: delay=%v limit=%d", delay, limit)
	}
	if delay, _ := providerRequestRetryDelayWithRouting(newProviderHTTPError(http.StatusUnauthorized, routing), 5, true); delay != 0 {
		t.Fatalf("permanent error unexpectedly retried after %v", delay)
	}
}

func TestToolLoopRecoversAfterThreeCodexRoutingErrors(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) <= 3 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"Codex: workspace routing discovery failed\"}}\n\n"))
			return
		}
		flusher, _ := w.(http.Flusher)
		sseSeq(w, flusher, []string{
			`{"choices":[{"delta":{"content":"done"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		})
	}))
	defer provider.Close()

	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, nil, task, nil, 0)
	if err != nil || out != "done" || attempts.Load() != 4 {
		t.Fatalf("output=%q attempts=%d err=%v", out, attempts.Load(), err)
	}
}

func TestToolLoopCancelsCodexRoutingRecovery(t *testing.T) {
	var attempts atomic.Int32
	requested := make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		select {
		case requested <- struct{}{}:
		default:
		}
		http.Error(w, "Codex: workspace routing discovery failed", http.StatusServiceUnavailable)
	}))
	defer provider.Close()

	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	parent, stop := context.WithTimeout(context.Background(), 60*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() {
		select {
		case <-requested:
			time.Sleep(100 * time.Millisecond)
			cancel()
		case <-ctx.Done():
		}
	}()
	_, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, nil, task, nil, 0)
	if !errors.Is(err, context.Canceled) || attempts.Load() != 1 {
		t.Fatalf("err=%v attempts=%d, want cancellation with one request", err, attempts.Load())
	}
}

func TestToolLoopRearmsPartialStreamRecoveryAfterFreshToolProgress(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	task.Prompt = "Read three files and summarize them."
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := a.workspace.WriteFile(name, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		flusher := w.(http.Flusher)
		switch n {
		case 1, 3, 5:
			sseSeq(w, flusher, []string{
				`{"choices":[{"delta":{"content":"partial progress"}}]}`,
				`{"error":{"message":"Codex request timed out","type":"bridge_error"}}`,
			})
		case 2, 4, 6:
			name := map[int32]string{2: "a.txt", 4: "b.txt", 6: "c.txt"}[n]
			args, err := json.Marshal(map[string]string{"path": name})
			if err != nil {
				t.Error(err)
				return
			}
			sseSeq(w, flusher, []string{fmt.Sprintf(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read-%d","type":"function","function":{"name":"read_file","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, n, string(args))})
		default:
			sseSeq(w, flusher, []string{`{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`})
		}
	}))
	defer provider.Close()

	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"},
		[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || out != "done" || attempts.Load() < 7 || len(task.ToolUses) != 3 {
		t.Fatalf("out=%q err=%v requests=%d tool receipts=%d", out, err, attempts.Load(), len(task.ToolUses))
	}
	for _, use := range task.ToolUses {
		if use.Tool != "read_file" || !strings.Contains(use.Result, ".txt") {
			t.Fatalf("unexpected tool receipt: %+v", use)
		}
	}
}

func TestToolLoopBoundsPartialStreamRecoveryWithoutProgress(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		sseSeq(w, w.(http.Flusher), []string{
			`{"choices":[{"delta":{"content":"partial progress"}}]}`,
			`{"error":{"message":"Codex request timed out","type":"bridge_error"}}`,
		})
	}))
	defer provider.Close()
	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "Continue safely.",
		Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	_, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"},
		[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, nil, task, nil, 0)
	if !errors.Is(err, errDeliveryIncomplete) || attempts.Load() != 3 || len(task.ToolUses) != 0 {
		t.Fatalf("err=%v requests=%d tool receipts=%d", err, attempts.Load(), len(task.ToolUses))
	}
}
