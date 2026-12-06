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

func TestHeadlessRunDriverUsesAgentLoopAndSchema(t *testing.T) {
	a, _, _ := parallelFixture(t, 1)
	if err := a.workspace.WriteFile("note.txt", []byte("HEADLESS_TOOL_CONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "headless-read", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"note.txt"}`}}}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
			return
		}
		parallelReply(w, `{"answer":"HEADLESS_OK","count":2}`)
	}))
	defer provider.Close()
	a.mu.Lock()
	a.settings.BaseURL, a.settings.Model = provider.URL, "fixture"
	a.mu.Unlock()
	schema := json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"},"count":{"type":"integer"}},"required":["answer","count"],"additionalProperties":false}`)
	started, err := a.runDriver().Start(context.Background(), HeadlessStartOptions{Prompt: "Read note and return the required JSON.", AllowedTools: []string{"read_file"}, MaxTurns: 3, MaxTokens: 1000, TimeoutSec: 30, OutputSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	var toolEvents atomic.Int32
	var lastSeq uint64
	result, err := a.runDriver().Wait(context.Background(), started.SessionID, started.RunID, func(event HeadlessEvent) error {
		if event.SchemaVersion != CoreEventSchemaVersion {
			t.Errorf("headless event has no core schema: %+v", event)
		}
		if event.Seq > 0 {
			if event.Seq <= lastSeq {
				t.Errorf("headless sequence went backwards: %d after %d", event.Seq, lastSeq)
			}
			lastSeq = event.Seq
		}
		if event.Type == "tool_result" {
			toolEvents.Add(1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.Result != `{"answer":"HEADLESS_OK","count":2}` || len(result.ToolUses) != 1 || !strings.Contains(result.ToolUses[0].Result, "HEADLESS_TOOL_CONTENT") || toolEvents.Load() != 1 {
		t.Fatalf("unexpected headless result: %+v events=%d", result, toolEvents.Load())
	}
	if err := validateStructuredOutput(schema, result.Result); err != nil {
		t.Fatal(err)
	}
	if err := validateStructuredOutput(schema, `{"answer":"bad","count":2,"extra":true}`); err == nil {
		t.Fatal("additional property was accepted")
	}
	forked, err := a.runDriver().ForkSession(started.SessionID)
	if err != nil || forked == started.SessionID {
		t.Fatalf("fork failed: %q %v", forked, err)
	}
}

func TestHeadlessTokenBudgetBoundsNextRound(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode, task.WorkspaceID = "local", a.wsID()
	task.TokenBudget = 20
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "budget-read", "type": "function", "function": map[string]any{"name": "list_files", "arguments": `{"path":"."}`}}}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
	}))
	defer provider.Close()
	_, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: "list"}}, ProfileParams{MaxTokens: 100}, builtinTools, task, map[string]Change{}, 0)
	if err == nil || !strings.Contains(err.Error(), "token budget exhausted") {
		t.Fatalf("budget did not stop the next model round: %v", err)
	}
}

func TestStructuredOutputNumericEnumAndSingleValue(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"choice":{"type":"number","enum":[1,2.5]}},"required":["choice"],"additionalProperties":false}`)
	if err := validateStructuredOutput(schema, `{"choice":1.0}`); err != nil {
		t.Fatalf("mathematically equal numeric enum was rejected: %v", err)
	}
	if err := validateStructuredOutput(schema, `{"choice":3}`); err == nil {
		t.Fatal("numeric value outside enum was accepted")
	}
	if err := validateStructuredOutput(schema, `{"choice":1} {"choice":1}`); err == nil {
		t.Fatal("trailing second JSON value was accepted")
	}
}

func TestHeadlessCLIParsing(t *testing.T) {
	config, err := parseHeadlessCLI([]string{"--output-format", "stream-json", "--resume", "session-one", "--allowedTools", "read_file,list_files", "--max-turns", "4", "continue"}, &strings.Builder{})
	if err != nil || config.format != "stream-json" || config.resume != "session-one" || config.maxTurns != 4 || config.prompt != "continue" {
		t.Fatalf("parse mismatch: %+v err=%v", config, err)
	}
	if _, err := parseHeadlessCLI([]string{"--resume", "one", "--fork-session", "two", "prompt"}, &strings.Builder{}); err == nil {
		t.Fatal("mutually exclusive resume/fork accepted")
	}
}
