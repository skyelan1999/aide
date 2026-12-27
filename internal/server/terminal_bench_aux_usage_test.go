package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBenchAuxiliaryUsageCapsAndChargesRepairs(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: newID(), Model: "fixture", Prompt: "Inspect this fixture.", TerminalBenchBridgeRequired: true, BenchMetrics: &terminalBenchMetrics{}, TokenBudget: 4500}
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		var body struct {
			Model     string
			Messages  []Message
			MaxTokens int `json:"max_tokens"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid provider request")
			http.Error(w, "invalid", 400)
			return
		}
		cap := compactSummaryOutput
		if n == 1 {
			cap = toolReflectionMaxTokens
		}
		reserve := estimateProviderRequestPromptTokens(Settings{Model: "fixture"}, body.Messages, nil)
		if body.Model != "fixture" || body.MaxTokens != min(cap, 4500-(n-1)*1500-reserve) || body.MaxTokens <= 0 {
			t.Errorf("request %d exceeds budget or changed model: model=%s max=%d reserve=%d", n, body.Model, body.MaxTokens, reserve)
		}
		reply := "malformed"
		if n == 1 {
			reply = reflectionJSON()
		}
		jsonOut(w, 200, map[string]any{
			"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: reply}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 1200, "completion_tokens": 300, "total_tokens": 1500},
		})
	}))
	defer provider.Close()
	cfg := Settings{Model: "fixture", BaseURL: provider.URL}
	call := readCall("read_file", "{}")
	ctx := a.withBenchCompaction(context.Background(), task)
	reflection, _ := a.reflectRepeatedTool(ctx, cfg, ProfileParams{}, task, call, 3)
	if reflection.Status != "completed" {
		t.Fatalf("reflection failed: %s", reflection.Error)
	}
	// An invalid first schema triggers a second attempt, whose usage
	// exhausts the balance. No third attempt or further reflection is allowed.
	_, err := a.summarizeCompactionBatch(ctx, cfg, []Message{{Role: "user", Content: task.Prompt}})
	if err == nil || !strings.Contains(err.Error(), "token budget exhausted") {
		t.Fatalf("expected budget exhaustion, got %v", err)
	}
	a.reflectRepeatedTool(ctx, cfg, ProfileParams{}, task, call, 0)
	if n := calls.Load(); n != 3 || task.Usage.Total != 4500 || task.BenchMetrics.ModelMismatch {
		t.Fatalf("calls=%d task usage=%+v metrics=%+v", n, task.Usage, task.BenchMetrics)
	}
	if m := task.BenchMetrics.Usage["reflection"]; m.Count != 1 || m.Total != 1500 {
		t.Fatalf("incorrect reflection totals: %+v", m)
	}
	if m := task.BenchMetrics.Usage["compaction"]; m.Count != 2 || m.Prompt != 2400 || m.Completion != 600 || m.Total != 3000 {
		t.Fatalf("incorrect compaction totals: %+v", m)
	}
}

func TestBenchAuxiliaryInsufficientPromptBudget(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: newID(), Model: "fixture", Prompt: "Inspect this fixture.", TerminalBenchBridgeRequired: true, BenchMetrics: &terminalBenchMetrics{}, TokenBudget: 1, Mode: "chat", Steps: []Step{{Name: "chat", Status: "running"}}, Status: "running", Steer: make(chan string, 1)}
	s := &Session{ID: newID(), Runs: []*Task{task}, TerminalBenchBridgeRequired: true}
	a.sessions[s.ID] = s
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("provider called with insufficient budget")
		http.Error(w, "rejected", 400)
	}))
	defer provider.Close()
	cfg := Settings{Model: task.Model, BaseURL: provider.URL}
	ctx := a.withBenchCompaction(context.Background(), task)
	messages := []Message{{Role: "user", Content: task.Prompt}}
	if _, err := completeCompactionRequest(ctx, cfg, messages); err == nil || !strings.Contains(err.Error(), "token budget exhausted") {
		t.Fatalf("compaction: %v", err)
	}
	a.reflectRepeatedTool(ctx, cfg, ProfileParams{}, task, readCall("read_file", "{}"), 3)
	_, _, err := a.toolLoop(ctx, cfg, messages, ProfileParams{MaxTokens: 8192}, nil, task, nil, 0)
	if err == nil || !strings.Contains(err.Error(), "token budget exhausted") || len(task.BenchMetrics.Usage) > 0 || len(task.ToolUses) > 0 {
		t.Fatalf("trial dispatched work: %v %+v", err, task.BenchMetrics)
	}
}
