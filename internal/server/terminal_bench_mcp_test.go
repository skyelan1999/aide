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

func TestTerminalBenchMCPRequestScope(t *testing.T) {
	for _, invalid := range [][]string{{""}, {"a,b"}, {"a", "a"}, {"http://host"}, make([]string, 9)} {
		if _, err := terminalBenchMCPNames(invalid); err == nil {
			t.Fatalf("accepted invalid bindings %q", invalid)
		}
	}
	servers, err := terminalBenchMCPNames([]string{"playwright", "second"})
	if err != nil || servers != "playwright,second" {
		t.Fatal(servers, err)
	}
	for _, invalid := range []map[string]any{
		{"server": "play"}, {"tool": "browser_snapshot"}, {"server": "playwright", "url": "http://host"},
		{"server": "playwright", "tool": "x/y"}, {"server": "playwright", "arguments": map[string]any{}},
		{"server": "second", "tool": "x", "arguments": "unparsed"},
		{"server": "second", "tool": "x", "arguments": map[string]any{"a": strings.Repeat("x", 32768)}},
	} {
		if _, err := terminalBenchMCPRequest(servers, invalid); err == nil {
			t.Fatal("out-of-scope request allowed")
		}
	}
	args := map[string]any{"server": "playwright", "tool": "browser_snapshot", approvalPurposeField: "internal"}
	request, err := terminalBenchMCPRequest(servers, args)
	if err != nil || len(request) != 4 || request[approvalPurposeField] != nil || request["op"] != "mcp" || request["arguments"] == nil {
		t.Fatalf("request = %v, err = %v", request, err)
	}
}

func TestTerminalBenchMCPBoundExchange(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial", Status: "running", TerminalBenchBridgeRequired: true,
		NetworkAccess: "enabled", MCPServers: "playwright", AgentToolsSet: true, AgentTools: []string{"trial_mcp"}}
	session := &Session{ID: "trial-owner", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	var calls atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var msg map[string]any
		if json.NewDecoder(r.Body).Decode(&msg) != nil || msg["op"] != "mcp" || msg["sessionId"] != session.ID ||
			msg["runId"] != task.ID || msg["server"] != "playwright" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("incorrect trial identity")
		}
		jsonOut(w, 200, map[string]string{"output": `{"tools":[]}`})
	}))
	defer fixture.Close()
	bridge := terminalBenchBridge{SessionID: session.ID, Token: "fixture", URL: fixture.URL, MCPServers: task.MCPServers}
	a.benchBridges = map[string]terminalBenchBridge{session.ID: bridge}
	call := func() error {
		_, err := a.executeTerminalBenchMCP(context.Background(), task, bridge, map[string]any{"server": "playwright"})
		return err
	}
	if taskToolDenied(task, "trial_mcp") || !taskToolDenied(&Task{}, "trial_mcp") {
		t.Fatal("incorrect tool visibility")
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	task.NetworkAccess = "disabled"
	if call() == nil || !taskToolDenied(task, "trial_mcp") {
		t.Fatal("network policy ignored")
	}
	task.NetworkAccess = "enabled"
	task.MCPServers = "different"
	if call() == nil {
		t.Fatal("changed service binding accepted")
	}
	task.MCPServers = bridge.MCPServers
	delete(a.benchBridges, session.ID)
	if call() == nil || calls.Load() != 1 {
		t.Fatalf("revoked binding reused, requests=%d", calls.Load())
	}
}

// All services in this test are synthetic loopback fixtures.
func TestTerminalBenchMCPIndependentReview(t *testing.T) {
	for _, scenario := range []string{"approve", "decline", "revoked", "budget", "exact-budget", "insufficient-before-review"} {
		t.Run(scenario, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "mcp-review", Status: "running", TerminalBenchBridgeRequired: true, Model: "test",
				WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(),
				NetworkAccess: "enabled", MCPServers: "playwright", AgentToolsSet: true, AgentTools: []string{"trial_mcp"},
				Prompt: "Inspect the trial site page.", AutoReview: true}
			s := &Session{ID: "owner", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true,
				Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[s.ID] = s
			total := 15
			switch scenario {
			case "budget":
				task.TokenBudget, total = 10000, 10001
			case "exact-budget":
				task.TokenBudget, total = 10000, 10000
			case "insufficient-before-review":
				task.TokenBudget, total = 1, 0
			}
			var reviews, calls atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reviews.Add(1)
				if scenario == "insufficient-before-review" {
					t.Error("reviewer contacted with insufficient preflight budget")
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				var body struct{ Messages []Message }
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 ||
					!strings.Contains(body.Messages[1].Content, task.Prompt) || !strings.Contains(body.Messages[1].Content, "browser_snapshot") {
					t.Error("reviewer did not receive task and exact call")
				}
				if scenario == "revoked" {
					a.mu.Lock()
					delete(a.benchBridges, s.ID)
					a.mu.Unlock()
				}
				decision := "approve"
				if scenario == "decline" {
					decision = "reject"
				}
				record := `{"decision":"` + decision + `","risk":"low","authorized":true,"withinWorkspace":true,"reason":"fixture"}`
				jsonOut(w, 200, map[string]any{
					"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: record}}},
					"usage":   map[string]any{"prompt_tokens": total - 5, "completion_tokens": 5, "total_tokens": total},
				})
			}))
			defer model.Close()
			a.settings.Model, a.settings.BaseURL = "test", model.URL
			broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				a.mu.Lock()
				defer a.mu.Unlock()
				if reviews.Load() != 1 || len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "approved" {
					t.Error("tool invoked before durable approval")
				}
				jsonOut(w, 200, map[string]string{"output": `{"isError":false,"text":"fixture ok"}`})
			}))
			defer broker.Close()
			a.benchBridges = map[string]terminalBenchBridge{s.ID: {SessionID: s.ID, URL: broker.URL, Token: "fixture", MCPServers: "playwright"}}
			var call ToolCall
			call.ID = "test"
			call.Function.Name = "trial_mcp"
			call.Function.Arguments = `{"server":"playwright","tool":"browser_snapshot","arguments":{}}`
			output := a.executeToolCall(context.Background(), call, task, map[string]Change{})
			want, wantReviews := int32(0), int32(1)
			if scenario == "approve" || scenario == "exact-budget" {
				want = 1
			}
			if scenario == "insufficient-before-review" {
				wantReviews = 0
			}
			if calls.Load() != want || reviews.Load() != wantReviews || task.Usage.Total != total || strings.Contains(output, "fixture ok") != (want == 1) {
				t.Fatalf("calls=%d reviews=%d tokens=%d output=%q", calls.Load(), reviews.Load(), task.Usage.Total, output)
			}
		})
	}
}

func TestTerminalBenchMCPFirstRequest(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "first", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, NetworkAccess: "enabled",
		AgentToolsSet: true, AgentTools: []string{"run_shell", "read_file", "trial_mcp"}, Model: "test", WorkspaceMode: a.workspaceMode()}
	s := &Session{ID: "first-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	for _, check := range []struct {
		servers, network string
		want             bool
	}{{"playwright", "enabled", true}, {"", "enabled", false}, {"playwright", "disabled", false}} {
		task.MCPServers, task.NetworkAccess = check.servers, check.network
		a.mu.Lock()
		preview := a.buildContextPreviewWithTask(s, "Inspect trial", "chat", "", nil, Settings{Model: "test"}, ProfileParams{MaxTokens: 256}, true, a.currentExecutionPolicy(), HarnessConfig{}, task)
		a.mu.Unlock()
		names := requestToolNames(preview.Tools)
		if names["trial_mcp"] != check.want || names["mcp_call"] || names["list_sources"] {
			t.Fatalf("trial exposure for %+v: %v", check, names)
		}
	}
}
