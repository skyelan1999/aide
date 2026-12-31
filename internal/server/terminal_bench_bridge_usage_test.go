package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBenchBridgeContextWindowAndReasoningUsage(t *testing.T) {
	const usage = `{"prompt_tokens":120,"completion_tokens":32,"total_tokens":152,"completion_tokens_details":{"reasoning_tokens":18},"model_context_window":258400}`
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		sseSeq(w, w.(http.Flusher), []string{
			`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":` + usage + `}`,
		})
	}))
	defer provider.Close()
	cfg := Settings{Model: "fixture", BaseURL: provider.URL}
	_, _, observed, _, err := completeStream(context.Background(), cfg, []Message{{Role: "user", Content: "test"}}, ProfileParams{MaxTokens: 8192}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	task := &Task{Model: cfg.Model, TerminalBenchBridgeRequired: true, BenchMetrics: &terminalBenchMetrics{}}
	task.benchUsage("model", observed, time.Second)
	task.benchUsage("model", TokenUsage{Estimated: true, Prompt: 50, Completion: 3, Total: 53}, time.Second)
	raw, err := json.Marshal(task.BenchMetrics)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		ModelContextWindow int
		Usage              map[string]struct{ ReasoningTokens, Total int }
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.ModelContextWindow != 258400 || result.Usage["model"].ReasoningTokens != 18 || result.Usage["model"].Total != 205 {
		t.Fatalf("unexpected bridge usage %s", raw)
	}
}
