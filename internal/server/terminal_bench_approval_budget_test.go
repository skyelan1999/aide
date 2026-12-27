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

const benchBudgetApprove = `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"fixture"}`

func TestTerminalBenchApprovalBudget(t *testing.T) {
	messages := []Message{{Role: "user", Content: "Review the proposed change."}}
	input := estimateProviderRequestPromptTokens(Settings{Model: "test"}, messages, nil)
	const prior = 37
	for _, tc := range []struct {
		name    string
		left    int
		replies []string
		usage   []int
		approve bool
	}{
		{"exhausted", 0, nil, nil, false},
		{"input only", input, nil, nil, false},
		{"exact", input + 19, []string{benchBudgetApprove}, []int{input + 19}, true},
		{"overrun", input + 19, []string{benchBudgetApprove}, []int{input + 20}, false},
		{"empty exhausts budget", input + 19, []string{""}, []int{input + 19}, false},
		{"retry prompt no longer fits", 2*input + 15, []string{"bad"}, []int{input + 14}, false},
		{"malformed then transient", input + 700, []string{"bad", "503", benchBudgetApprove}, []int{input + 10, 0, 52}, true},
		{"unlimited", 0, []string{benchBudgetApprove}, []int{54}, true},
		{"ordinary", 0, []string{benchBudgetApprove}, []int{54}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: tc.name != "ordinary", TokenBudget: prior + tc.left, Usage: TokenUsage{Total: prior}}
			if tc.name == "unlimited" {
				task.TokenBudget = 0
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(requests.Add(1)) - 1
				if i >= len(tc.replies) {
					t.Error("unexpected approval request")
					http.Error(w, "rejected", 400)
					return
				}
				var body struct {
					Messages  []Message
					MaxTokens int `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				want := 512
				if i > 0 {
					want = 2048
				}
				if task.TokenBudget > 0 && task.TerminalBenchBridgeRequired {
					left := tc.left
					for _, spent := range tc.usage[:i] {
						left -= spent
					}
					want = min(want, left-estimateProviderRequestPromptTokens(Settings{Model: "test"}, body.Messages, nil))
				}
				if body.MaxTokens != want || want <= 0 {
					t.Errorf("call %d output cap %d want %d", i, body.MaxTokens, want)
				}
				if tc.replies[i] == "503" {
					http.Error(w, "fixture failure", 503)
					return
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: tc.replies[i]}}}, "usage": map[string]any{"total_tokens": tc.usage[i]}})
			}))
			defer server.Close()
			v, usage := requestApprovalVerdict(withBenchApprovalBudget(context.Background(), task), Settings{Model: "test", BaseURL: server.URL}, messages)
			total := 0
			for _, n := range tc.usage {
				total += n
			}
			if v.approves(true) != tc.approve || usage.Total != total || int(requests.Load()) != len(tc.replies) || (!tc.approve && !strings.Contains(v.Reason, "token budget exhausted")) {
				t.Fatalf("verdict=%+v total=%d calls=%d", v, usage.Total, requests.Load())
			}
		})
	}
}

func TestTerminalBenchApprovalBudgetAcrossFileBatches(t *testing.T) {
	const limit = 200000
	files := []Change{}
	for _, p := range []string{"/app/a", "/app/b", "/app/c"} {
		files = append(files, Change{Path: p, Before: strings.Repeat("a", 32000), Content: strings.Repeat("b", 32000)})
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: benchBudgetApprove}}}, "usage": map[string]any{"total_tokens": limit}})
	}))
	defer server.Close()
	cfg := Settings{Model: "test", BaseURL: server.URL, Models: []ModelRef{{ID: "test", ContextWindow: 500000}}}
	ctx := withBenchApprovalBudget(context.Background(), &Task{TerminalBenchBridgeRequired: true, TokenBudget: limit})
	ok, reason, _, usage := reviewFileBatches(ctx, cfg, "Update files", "/app", "workspace-write", "terminal-bench-container", nil, files)
	if ok || !strings.Contains(reason, "token budget exhausted") || calls.Load() != 1 || usage.Total != limit {
		t.Fatalf("allowed=%v reason=%s calls=%d usage=%d", ok, reason, calls.Load(), usage.Total)
	}
}

func TestTerminalBenchApprovalBudgetPreflight(t *testing.T) {
	for _, tool := range []string{"run_shell", "write_file"} {
		t.Run(tool, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "run", Prompt: "Create a new target under /app.", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(), Model: "test", TokenBudget: 1}
			s := &Session{ID: "owner", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[s.ID] = s
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Op string }
				if json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("malformed request")
					return
				}
				switch req.Op {
				case "read":
					jsonOut(w, 200, benchFileSnapshot{Version: "missing"})
				case "path_metadata", "executable_metadata":
					jsonOut(w, 200, map[string]any{"Error": "no metadata"})
				default:
					t.Errorf("unexpected model or trial operation %q", req.Op)
					http.Error(w, "not allowed", 400)
				}
			}))
			defer service.Close()
			a.settings.Model, a.settings.BaseURL = "test", service.URL
			a.benchBridges = map[string]terminalBenchBridge{s.ID: {SessionID: s.ID, URL: service.URL, Token: "fixture"}}
			var call ToolCall
			call.ID, call.Function.Name, call.Function.Arguments = "test", tool, `{"path":"/app/proof","content":"test"}`
			if tool == "run_shell" {
				call.Function.Arguments = `{"command":"mkdir /app/proof","timeoutSec":5}`
			}
			got := a.executeToolCall(context.Background(), call, task, map[string]Change{})
			a.mu.Lock()
			defer a.mu.Unlock()
			if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status == "approved" || !strings.Contains(task.ApprovalReviews[0].Reason, "token budget exhausted") || task.Usage.Total != 0 {
				t.Fatalf("expected unexecuted operation with approval evidence, got %q, receipts=%+v", got, task.ApprovalReviews)
			}
		})
	}
}
