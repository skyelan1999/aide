package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestToolLoopDoesNotInferFailureFromSuccessfulContent(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	task.Prompt = "Read the file and summarize its contents."
	content := "error, permission denied and no such file are ordinary words in this note"
	if err := a.workspace.WriteFile("ordinary.txt", []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "read-ordinary", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"ordinary.txt"}`}},
			}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
			return
		}
		parallelReply(w, "The file was read successfully.")
	}))
	defer provider.Close()
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512}, builtinTools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if out != "The file was read successfully." || requests.Load() < 2 {
		t.Fatalf("successful tool content was misclassified: out=%q requests=%d", out, requests.Load())
	}
}

func TestPreToolUseBlockReturnsTypedFailureToModel(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	task.Prompt = "Read the requested file."
	task.HarnessConfig = &HarnessConfig{Hooks: []HarnessHook{{
		Name: "blocker", Enabled: true, Event: "PreToolUse", Tool: "read_file", TimeoutSec: 5,
		Command: `echo '{"decision":"block","reason":"policy stop"}'`,
	}}}
	var requests atomic.Int32
	var sawBlockedResult atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "blocked-read", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"must-not-be-read.txt"}`}},
			}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
			return
		}
		var body struct {
			Messages []Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, message := range body.Messages {
			if message.Role == "tool" && message.ToolCallID == "blocked-read" && strings.Contains(message.Content, "policy stop") {
				sawBlockedResult.Store(true)
			}
		}
		parallelReply(w, "model received the hook decision")
	}))
	defer provider.Close()
	out, chain, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512}, builtinTools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatalf("PreToolUse block aborted the whole task instead of feeding the model: %v", err)
	}
	if !sawBlockedResult.Load() || out != "model received the hook decision" || requests.Load() < 2 {
		t.Fatalf("blocked tool result did not reach the model: out=%q requests=%d saw=%t", out, requests.Load(), sawBlockedResult.Load())
	}
	if len(task.ToolUses) != 1 || !strings.Contains(task.ToolUses[0].Result, "policy stop") {
		t.Fatalf("blocked call was not recorded exactly once: %+v", task.ToolUses)
	}
	var found bool
	for _, message := range chain {
		found = found || message.Role == "tool" && message.ToolCallID == "blocked-read" && strings.Contains(message.Content, "policy stop")
	}
	if !found {
		t.Fatal("typed hook-block receipt missing from model conversation")
	}
}

func TestStructuredHarnessHookInputDecisionAndLegacyOutput(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	task.HarnessConfig = &HarnessConfig{Hooks: []HarnessHook{{
		Name: "structured", Enabled: true, Event: "PreToolUse", Tool: "read_file", TimeoutSec: 5,
		Command: `grep -q '"path":"a.txt"' && echo '{"decision":"continue","context":"hook context"}'`,
	}}}
	directives, err := a.runHarnessHooksWithInput(context.Background(), task, "chat", nil, HookBeforeTool, HarnessHookInput{Tool: "read_file", ToolArgs: json.RawMessage(`{"path":"a.txt"}`)})
	if err != nil || len(directives.Context) != 1 || directives.Context[0] != "hook context" {
		t.Fatalf("structured hook did not receive stdin or return context: directives=%+v err=%v", directives, err)
	}

	task.HarnessConfig.Hooks[0].Command = `echo '{"decision":"block","reason":"policy stop"}'`
	_, err = a.runHarnessHooksWithInput(context.Background(), task, "chat", nil, HookBeforeTool, HarnessHookInput{Tool: "read_file"})
	var blocked *HarnessHookBlockError
	if !errors.As(err, &blocked) || blocked.Reason != "policy stop" {
		t.Fatalf("block decision was not enforced: %v", err)
	}

	task.HarnessConfig.Hooks[0].Command = `echo legacy output`
	directives, err = a.runHarnessHooksWithInput(context.Background(), task, "chat", nil, HookBeforeTool, HarnessHookInput{Tool: "read_file"})
	if err != nil || len(directives.Context) != 0 {
		t.Fatalf("legacy output compatibility changed: directives=%+v err=%v", directives, err)
	}

	for _, command := range []string{`echo '{'`, `echo '{"decision":"ask"}'`} {
		task.HarnessConfig.Hooks[0].Command = command
		if _, err := a.runHarnessHooksWithInput(context.Background(), task, "chat", nil, HookBeforeTool, HarnessHookInput{Tool: "read_file"}); err == nil {
			t.Fatalf("invalid or unsupported hook output was accepted: %s", command)
		}
	}
}

func TestCollectSubagentReturnsTerminalOutputAndEnforcesOwnership(t *testing.T) {
	a := testApp(t)
	parent := &Task{ID: "parent-run", Subagents: []SubagentRef{{SessionID: "child", Title: "child"}}}
	a.sessions["parent"] = &Session{ID: "parent", Runs: []*Task{parent}}
	a.sessions["child"] = &Session{ID: "child", ParentID: "parent", Messages: []Message{{Role: "assistant", Content: "child final response"}}, Runs: []*Task{{ID: "child-run", Status: "completed"}}}
	report, err := a.collectSubagent(context.Background(), parent, "child", false, 0)
	if err != nil || !report.Terminal || !report.Collected || report.Output != "child final response" {
		t.Fatalf("terminal child was not collected: report=%+v err=%v", report, err)
	}
	if pending := a.pendingSubagents(parent); len(pending) != 0 {
		t.Fatalf("collected child still blocks completion: %+v", pending)
	}
	other := &Task{ID: "other-run"}
	a.sessions["other"] = &Session{ID: "other", Runs: []*Task{other}}
	if _, err := a.collectSubagent(context.Background(), other, "child", false, 0); err == nil {
		t.Fatal("another parent collected a child it does not own")
	}

	runningParent := &Task{ID: "running-parent-run", Subagents: []SubagentRef{{SessionID: "running-child"}}}
	a.sessions["running-parent"] = &Session{ID: "running-parent", Runs: []*Task{runningParent}}
	a.sessions["running-child"] = &Session{ID: "running-child", ParentID: "running-parent", Runs: []*Task{{ID: "running-child-run", Status: "running"}}}
	report, err = a.collectSubagent(context.Background(), runningParent, "running-child", false, 0)
	if err != nil || report.Terminal || report.Collected || len(a.pendingSubagents(runningParent)) != 1 {
		t.Fatalf("nonterminal child was incorrectly collected: report=%+v err=%v", report, err)
	}
}

func TestToolLoopRequiresForegroundSubagentCollection(t *testing.T) {
	a, parentSession, task := parallelFixture(t, 4)
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	task.Subagents = []SubagentRef{{SessionID: "child", Title: "child"}}
	a.sessions["child"] = &Session{ID: "child", ParentID: parentSession.ID, Messages: []Message{{Role: "assistant", Content: "collected child result"}}, Runs: []*Task{{ID: "child-run", Status: "completed"}}}
	var requests atomic.Int32
	var sawCollectionCorrection atomic.Bool
	var collectIssued atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var body struct {
			Messages []Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, message := range body.Messages {
			if strings.Contains(message.Content, "foreground subagents have not been collected") {
				sawCollectionCorrection.Store(true)
			}
		}
		if !sawCollectionCorrection.Load() {
			parallelReply(w, "premature parent completion")
			return
		}
		if collectIssued.CompareAndSwap(false, true) {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "collect-child", "type": "function", "function": map[string]any{"name": "collect_subagent", "arguments": `{"sessionId":"child","wait":false}`}},
			}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
			return
		}
		parallelReply(w, "parent completed after collecting: collected child result")
	}))
	defer provider.Close()
	out, chain, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512}, builtinTools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() < 3 || !strings.Contains(out, "after collecting") || len(task.Subagents) != 1 || !task.Subagents[0].Collected {
		t.Fatalf("foreground collection barrier failed: out=%q requests=%d subagents=%+v", out, requests.Load(), task.Subagents)
	}
	var toolResult bool
	for _, message := range chain {
		toolResult = toolResult || message.Role == "tool" && message.ToolCallID == "collect-child" && strings.Contains(message.Content, "collected child result")
	}
	if !sawCollectionCorrection.Load() || !toolResult {
		t.Fatalf("collection receipt missing from model context: correction=%t result=%t", sawCollectionCorrection.Load(), toolResult)
	}
}
