package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTokenBudgetOverrunStopsToolExecution(t *testing.T) {
	for _, tc := range []struct {
		name      string
		retry     bool
		budget    int
		wantTools int
		wantError bool
	}{
		{name: "first response", budget: 20, wantError: true},
		{name: "retried response", retry: true, budget: 20, wantError: true},
		{name: "within budget", budget: 25, wantTools: 1},
		{name: "unlimited", budget: 0, wantTools: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, task := parallelFixture(t, 1)
			task.WorkspaceMode, task.WorkspaceID = "local", a.wsID()
			task.TokenBudget = tc.budget
			var requests atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				if tc.retry && n == 1 {
					jsonOut(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]string{"message": "temporary"}})
					return
				}
				first := int32(1)
				if tc.retry {
					first++
				}
				if n > first {
					jsonOut(w, http.StatusOK, map[string]any{
						"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "done"}}},
						"usage":   map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
					})
					return
				}
				jsonOut(w, http.StatusOK, map[string]any{
					"choices": []any{map[string]any{
						"finish_reason": "tool_calls",
						"message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
							"id": "budget-read", "type": "function",
							"function": map[string]any{"name": "list_files", "arguments": `{"path":"."}`},
						}}},
					}},
					"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 11, "total_tokens": 21},
				})
			}))
			defer provider.Close()
			_, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"},
				[]Message{{Role: "user", Content: "list"}}, ProfileParams{MaxTokens: 100}, builtinTools, task, map[string]Change{}, 0)
			if tc.wantError && (err == nil || !strings.Contains(err.Error(), "token budget exhausted")) {
				t.Fatalf("expected budget exhaustion, got %v", err)
			}
			if !tc.wantError && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(task.ToolUses) != tc.wantTools {
				t.Fatalf("got %d tools, want %d", len(task.ToolUses), tc.wantTools)
			}
			if tc.wantError && task.Usage.Total != 21 {
				t.Fatalf("usage must be retained, got %d", task.Usage.Total)
			}
			if tc.retry && requests.Load() != 2 {
				t.Fatalf("expected exactly one retry, got %d requests", requests.Load())
			}
		})
	}
}
