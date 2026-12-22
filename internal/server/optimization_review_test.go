package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnverifiedOptimizationGetsBoundedCorrection(t *testing.T) {
	a := testApp(t)
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		calls++
		content := "The global optimality is unverified."
		if calls == 2 {
			last := body.Messages[len(body.Messages)-1].Content
			if !strings.Contains(last, "optimization objective") {
				t.Errorf("missing objective correction: %q", last)
			}
			content = "The best feasible result has cost 42 after comparing alternatives."
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: content}}}})
	}))
	defer provider.Close()
	task := &Task{
		ID: newID(), Prompt: "Minimize the total cost and save the result.",
		Mode: "chat", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1),
		ToolUses:        []ToolUse{{Tool: "run_shell", Result: "exit code: 0"}},
		AgentReviewDone: true, AgentReviewCount: 3, AgentReviewToolCount: 1,
	}
	registerHarnessFixtureTask(t, a, task)
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "run_shell"}}}
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"},
		[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, tools, task, nil, 0)
	if err != nil || calls != 2 || !strings.Contains(out, "cost 42") {
		t.Fatalf("calls=%d output=%q err=%v", calls, out, err)
	}
}

func TestOptimizationObjectiveReviewConditions(t *testing.T) {
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "run_shell"}}}
	disabled := defaultExecutionPolicy(60)
	disabled.CompletionReviews = 0
	cases := []struct {
		name  string
		task  Task
		out   string
		tools []any
		want  bool
	}{
		{"Chinese objective", Task{Prompt: "最小化总成本", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "全局最优性未证明", tools, true},
		{"no optimization request", Task{Prompt: "Explain the result", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "Global optimality is unverified.", tools, false},
		{"negated objective", Task{Prompt: "Do not optimize the cost", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "Global optimality is unverified.", tools, false},
		{"explanation only", Task{Prompt: "Explain how to minimize cost", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "Global optimality is unverified.", tools, false},
		{"claimed result", Task{Prompt: "Minimize cost", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "The best feasible cost is 42.", tools, true},
		{"no execution evidence", Task{Prompt: "Minimize cost"}, "Global optimality is unverified.", tools, false},
		{"read only evidence", Task{Prompt: "Minimize cost", ToolUses: []ToolUse{{Tool: "read_file"}}}, "Global optimality is unverified.", tools, false},
		{"no execution tools available", Task{Prompt: "Minimize cost", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "Global optimality is unverified.", nil, false},
		{"empty response", Task{Prompt: "Minimize cost", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "", tools, false},
		{"wrapper is not an objective", Task{TerminalBenchBridgeRequired: true, Prompt: "缩小或优化计算\n\n原始任务\nCreate the requested file.", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "Done.", tools, false},
		{"original objective", Task{TerminalBenchBridgeRequired: true, Prompt: "缩小或优化计算\n\n原始任务\nMinimize total cost.", ToolUses: []ToolUse{{Tool: "run_shell"}}}, "Done.", tools, true},
		{"reviews disabled", Task{Prompt: "Minimize cost", ToolUses: []ToolUse{{Tool: "run_shell"}}, ExecutionPolicy: &disabled}, "Global optimality is unverified.", tools, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := optimizationObjectiveNeedsReview(&tc.task, tc.out, tc.tools); got != tc.want {
				t.Fatalf("review=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestOptimizationObjectiveCorrectionIsBounded(t *testing.T) {
	a := testApp(t)
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{
			Role: "assistant", Content: "All constraints pass and the best cost is 42.",
		}}}})
	}))
	defer provider.Close()
	task := &Task{
		ID: newID(), Prompt: "Minimize cost", Mode: "chat", Steps: []Step{{Name: "chat"}},
		Steer: make(chan string, 1), ToolUses: []ToolUse{{Tool: "run_shell", Result: "exit code: 0"}},
		AgentReviewDone: true, AgentReviewCount: 3, AgentReviewToolCount: 1,
	}
	registerHarnessFixtureTask(t, a, task)
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "run_shell"}}}
	_, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"},
		[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, tools, task, nil, 0)
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestOptimizationObjectiveReviewDoesNotTrustSuccessClaim(t *testing.T) {
	task := Task{Prompt: "Minimize total cost subject to the stated constraints.",
		ToolUses: []ToolUse{{Tool: "run_shell", Result: "exit code: 0\nchecks passed"}}}
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "run_shell"}}}
	if !optimizationObjectiveNeedsReview(&task, "All constraints pass; the best cost is 42.", tools) {
		t.Fatal("a positive claim must still receive an objective evidence review")
	}
}
