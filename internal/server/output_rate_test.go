package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOutputTokenMeterIsChunkInvariant(t *testing.T) {
	const text = "A😀你好，stream"
	var whole, chunked outputTokenMeter
	want := whole.add(text)
	var got int
	for _, part := range []string{"A", "😀", "你好", "，st", "ream"} {
		got += chunked.add(part)
	}
	if got == 0 || got != want {
		t.Fatalf("chunked tokens = %d, whole = %d", got, want)
	}
	if extra := chunked.add(""); extra != 0 {
		t.Fatalf("empty delta produced %d tokens", extra)
	}
}

func TestParallelCallStreamsOnlyOutputRate(t *testing.T) {
	a, _, task := parallelFixture(t, 0)
	var streamRequested bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		streamRequested = body.Stream
		w.Header().Set("Content-Type", "text/event-stream")
		for _, part := range []string{"你好，", "world"} {
			payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": part}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer provider.Close()

	events, cancel := a.subscribeStream(task.ID)
	defer cancel()
	const purpose = "parallel/wave-1/part-1"
	out, err := a.parallelCall(a.withSessionOutputRate(context.Background(), "session", task.ID), task, Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: "test"}}, ProfileParams{MaxTokens: 128}, purpose, nil)
	if err != nil || out != "你好，world" {
		t.Fatalf("parallelCall = %q, %v", out, err)
	}
	if !streamRequested {
		t.Fatal("parallel provider request did not enable streaming")
	}
	var tokens, rateEvents int
	for len(events) > 0 {
		event := <-events
		if event.Event == "delta" {
			t.Fatal("parallel output leaked into the primary answer delta stream")
		}
		if event.Event != "output-rate" {
			continue
		}
		rateEvents++
		if event.StreamID == "" || event.OutputTokens == 0 {
			t.Fatalf("invalid output-rate event: %+v", event)
		}
		tokens += event.OutputTokens
	}
	want := contextMessageTokens(Message{Role: "assistant", Content: out})
	if rateEvents == 0 || tokens != want {
		t.Fatalf("rate events = %d, tokens = %d, want %d", rateEvents, tokens, want)
	}
}

func TestSessionOutputRateReconcilesAllGeneratedOutput(t *testing.T) {
	a, _, task := parallelFixture(t, 0)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []map[string]any{
			{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": "hidden reasoning"}}}},
			{"choices": []any{map[string]any{"delta": map[string]any{"content": "visible"}}}},
			{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call-1", "type": "function", "function": map[string]any{"name": "run_shell", "arguments": `{"command":"pwd"}`}}}}}}},
			{"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 37, "total_tokens": 47}, "choices": []any{}},
		}
		for _, chunk := range chunks {
			payload, _ := json.Marshal(chunk)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer provider.Close()

	events, cancel := a.subscribeStream(task.ID)
	defer cancel()
	ctx := a.withSessionOutputRate(context.Background(), "session", task.ID)
	_, calls, usage, _, err := completeStream(ctx, Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: "test"}}, ProfileParams{MaxTokens: 128}, nil, nil, nil, nil)
	if err != nil || usage.Completion != 37 || len(calls) != 1 {
		t.Fatalf("completeStream usage=%+v calls=%d err=%v", usage, len(calls), err)
	}
	tokens := 0
	for len(events) > 0 {
		event := <-events
		if event.Event == "output-rate" {
			tokens += event.OutputTokens
		}
	}
	if tokens != 37 {
		t.Fatalf("session output tokens = %d, want provider completion 37", tokens)
	}
}

func TestSessionOutputRateCombinesConcurrentNonStreamRequests(t *testing.T) {
	a, _, task := parallelFixture(t, 0)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"background session work"}}],"usage":{"prompt_tokens":5,"completion_tokens":11,"total_tokens":16}}`)
	}))
	defer provider.Close()

	events, cancel := a.subscribeStream(task.ID)
	defer cancel()
	ctx := a.withSessionOutputRate(context.Background(), "session", task.ID)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _, err := complete(ctx, Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: "test"}}, ProfileParams{MaxTokens: 64}, nil, nil)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	tokens := 0
	streams := map[string]bool{}
	for len(events) > 0 {
		event := <-events
		if event.Event == "output-rate" {
			tokens += event.OutputTokens
			streams[event.StreamID] = true
		}
	}
	if tokens != 22 || len(streams) != 2 {
		t.Fatalf("session tokens=%d streams=%d, want 22 across 2 requests", tokens, len(streams))
	}
}

func TestSessionOutputRateFallsBackToSessionEventsAfterRunCloses(t *testing.T) {
	a, _, task := parallelFixture(t, 0)
	ch := make(chan string, 1)
	a.eventMu.Lock()
	a.globalSubs = map[chan string]struct{}{ch: {}}
	a.eventMu.Unlock()
	defer func() {
		a.eventMu.Lock()
		delete(a.globalSubs, ch)
		a.eventMu.Unlock()
	}()
	a.publishSessionOutputRate("session-late", task.ID, streamEvent{Event: "output-rate", StreamID: "session/request/9", OutputTokens: 7})
	msg := <-ch
	if !strings.HasPrefix(msg, "output-rate:") {
		t.Fatalf("unexpected global event: %s", msg)
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(msg, "output-rate:")), &event); err != nil {
		t.Fatal(err)
	}
	if event["sessionId"] != "session-late" || event["runId"] != task.ID || event["streamId"] != "session/request/9" || event["outputTokens"] != float64(7) {
		t.Fatalf("unexpected session output event: %#v", event)
	}
}

func TestSessionOutputRateBatchesAndFlushes(t *testing.T) {
	a, _, task := parallelFixture(t, 0)
	events, cancel := a.subscribeStream(task.ID)
	defer cancel()
	ctx := a.withSessionOutputRate(context.Background(), "parallel-session", task.ID)
	meter := newSessionRequestOutputMeter(ctx)
	now := time.Unix(100, 0)
	meter.now = func() time.Time { return now }
	drain := func() (int, int) {
		count, tokens := 0, 0
		for {
			select {
			case event := <-events:
				count++
				tokens += event.OutputTokens
			default:
				return count, tokens
			}
		}
	}
	meter.add("abcd")
	if count, tokens := drain(); count != 1 || tokens != 1 {
		t.Fatalf("first output was not published immediately: count=%d tokens=%d", count, tokens)
	}
	meter.add("efgh")
	meter.add("ijkl")
	if count, tokens := drain(); count != 0 || tokens != 0 {
		t.Fatalf("unchanged window unexpectedly published: count=%d tokens=%d", count, tokens)
	}
	now = now.Add(sessionOutputRateFlushInterval)
	meter.add("mnop")
	if count, tokens := drain(); count != 1 || tokens != 3 {
		t.Fatalf("window flush mismatch: count=%d tokens=%d", count, tokens)
	}
	meter.add("qrst")
	meter.finish(5)
	if count, tokens := drain(); count != 1 || tokens != 1 {
		t.Fatalf("final flush mismatch: count=%d tokens=%d", count, tokens)
	}
}

func TestProviderRequestTimingComputesTTFTAndTPOT(t *testing.T) {
	started := time.Unix(1000, 0)
	usage := TokenUsage{Completion: 11, firstOutputAt: started.Add(250 * time.Millisecond), lastOutputAt: started.Add(1250 * time.Millisecond)}
	var snapshot RequestSnapshot
	applyProviderRequestTiming(&snapshot, started, usage)
	if snapshot.FirstTokenAt == "" || snapshot.TTFTMillis != 250 || snapshot.TPOTMillis != 100 || snapshot.DecodeTokensPerSecond != 10 {
		t.Fatalf("unexpected request timing: %+v", snapshot)
	}
}

func TestToolLoopBatchesReasoningWithoutLosingContent(t *testing.T) {
	a, _, task := parallelFixture(t, 0)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 128; i++ {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"abcd\"}}]}\n\n")
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":200,\"total_tokens\":210}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "fixture"}
	out, _, err := a.toolLoop(context.Background(), cfg, []Message{{Role: "user", Content: "test"}}, ProfileParams{}, nil, task, nil, 0)
	if err != nil || out != "done" {
		t.Fatalf("toolLoop output=%q err=%v", out, err)
	}
	if got, want := task.Steps[0].Reasoning, strings.Repeat("abcd", 128); got != want {
		t.Fatalf("reasoning length=%d, want %d", len(got), len(want))
	}
	if len(task.RequestSnapshots) != 1 || task.RequestSnapshots[0].FirstTokenAt == "" {
		t.Fatalf("missing provider request timing: %+v", task.RequestSnapshots)
	}
}

func TestTokenUsageTimingRejectsUnmeasurableBurst(t *testing.T) {
	started := time.Unix(1000, 0)
	usage := TokenUsage{
		Completion: 18, Estimated: true,
		firstOutputAt: started.Add(10 * time.Second),
		lastOutputAt:  started.Add(10*time.Second + 32*time.Microsecond),
	}
	ttft, tpot, rate := tokenUsageTiming(started, usage)
	if ttft != 10000 || tpot != 0 || rate != 0 {
		t.Fatalf("unmeasurable burst: ttft=%d tpot=%g rate=%g", ttft, tpot, rate)
	}
}

func TestTokenUsageTimingWindowBoundary(t *testing.T) {
	started := time.Unix(1000, 0)
	first := started.Add(250 * time.Millisecond)
	for _, tc := range []struct {
		name               string
		span               time.Duration
		wantTPOT, wantRate float64
	}{
		{"before window", -time.Millisecond, 0, 0},
		{"below window", time.Millisecond - time.Microsecond, 0, 0},
		{"at window", time.Millisecond, 0.1, 10000},
		{"normal", time.Second, 100, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ttft, tpot, rate := tokenUsageTiming(started, TokenUsage{Completion: 11, firstOutputAt: first, lastOutputAt: first.Add(tc.span)})
			if ttft != 250 || tpot != tc.wantTPOT || rate != tc.wantRate {
				t.Fatalf("ttft=%d tpot=%g rate=%g", ttft, tpot, rate)
			}
		})
	}
}

func TestTokenUsageTimingAccountsForHiddenReasoningAndToolHandoffs(t *testing.T) {
	started := time.Unix(1000, 0)
	first := started.Add(250 * time.Millisecond)
	for _, tc := range []struct {
		name               string
		reasoning          int
		streamed, tool     bool
		wantTPOT, wantRate float64
	}{
		{"hidden reasoning", 5, false, false, 200, 5},
		{"streamed reasoning", 5, true, false, 100, 10},
		{"tool handoff", 5, false, true, 0, 0},
		{"no visible tokens", 11, false, false, 0, 0},
		{"invalid reasoning count", 12, false, false, 0, 0},
		{"negative reasoning count", -1, false, false, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := TokenUsage{Completion: 11, firstOutputAt: first, lastOutputAt: first.Add(time.Second), reasoningStreamed: tc.streamed, toolCallOutput: tc.tool}
			src := providerUsage{}
			src.CompletionDetails.ReasoningTokens = &tc.reasoning
			applyPromptCacheUsage(&usage, src)
			ttft, tpot, rate := tokenUsageTiming(started, usage)
			if ttft != 250 || tpot != tc.wantTPOT || rate != tc.wantRate || usage.Completion != 11 {
				t.Fatalf("ttft=%d tpot=%g rate=%g usage=%+v", ttft, tpot, rate, usage)
			}
		})
	}
}

func TestStreamRecordsReasoningAndToolTimingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, delta    string
		streamed, tool bool
	}{
		{"text", `"content":"hello"`, false, false},
		{"reasoning", `"reasoning_content":"thinking","content":"hello"`, true, false},
		{"tool", `"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{%s},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":11,\"total_tokens\":21,\"completion_tokens_details\":{\"reasoning_tokens\":5}}}\n\n", tc.delta)
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer provider.Close()
			_, _, usage, _, err := completeStream(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, nil, ProfileParams{}, nil, nil, nil, nil)
			if err != nil || usage.reasoningTokens != 5 || usage.reasoningStreamed != tc.streamed || usage.toolCallOutput != tc.tool {
				t.Fatalf("usage=%+v err=%v", usage, err)
			}
		})
	}
}

func TestTokenStatsFiltersUnmeasurableHistoricalTiming(t *testing.T) {
	a := testApp(t)
	a.tokenCalls = []TokenCallRec{
		{Model: "burst", Completion: 18, Total: 28, TTFTMillis: 10000, TPOTMillis: 0.001, DecodeTokensPerSecond: 1000000, Cost: 2},
		{Model: "normal", Completion: 11, Total: 21, TTFTMillis: 250, TPOTMillis: 100, DecodeTokensPerSecond: 10, Cost: 3},
	}
	w := request(a, "GET", "/api/token-stats", nil)
	requireStatus(t, w, 200)
	var result struct {
		CallRecords []TokenCallRec `json:"callRecords"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.CallRecords) != 2 {
		t.Fatalf("unexpected records: %+v", result.CallRecords)
	}
	burst, normal := result.CallRecords[0], result.CallRecords[1]
	if burst.TTFTMillis != 10000 || burst.TPOTMillis != 0 || burst.DecodeTokensPerSecond != 0 || burst.Completion != 18 || burst.Total != 28 || burst.Cost != 2 {
		t.Fatalf("unexpected burst view: %+v", burst)
	}
	if normal.TPOTMillis != 100 || normal.DecodeTokensPerSecond != 10 || a.tokenCalls[0].TPOTMillis != 0.001 {
		t.Fatalf("valid timing or original record changed: normal=%+v original=%+v", normal, a.tokenCalls[0])
	}
}
