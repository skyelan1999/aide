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

// Exercise the real agent loop and approval path with only synthetic data.
// The isolated broker models a test whose exit code depends on the last write.
func TestBenchToolChainReceiptsAndRevision(t *testing.T) {
	for _, window := range []int{65536, 12288} {
		t.Run(fmt.Sprintf("window-%d", window), func(t *testing.T) {
			runBenchToolChain(t, window, false)
		})
	}
}
func TestBenchNewFileCreationEvidence(t *testing.T) {
	runBenchToolChain(t, 65536, true)
}

func runBenchToolChain(t *testing.T, window int, newFile bool) {
	t.Setenv("AIDE_TERMINAL_BENCH", "1")
	a := testApp(t)
	const prompt = "Read /app/value.txt and /app/expected.txt, update value.txt and run ./check. Correct any failed check and verify again."
	const token = "fixture-only"
	task := &Task{ID: newID(), Mode: "chat", Prompt: prompt, Status: "running", AutoReview: true,
		TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision,
		WorkspaceMode: a.workspaceMode(), AgentRoot: a.snapshotAgentRootLocked(), Model: "fixture",
		Steps: []Step{{Name: "chat", Status: "running"}}, Steer: make(chan string, 1),
		AgentToolsSet: true, AgentTools: []string{"read_file", "write_file", "run_shell", "view_image", "search_text"},
		BenchReadParallelism: 2, BenchMetrics: &terminalBenchMetrics{}}
	session := &Session{ID: newID(), ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true,
		Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: prompt}}}
	a.sessions[session.ID] = session
	var mu sync.Mutex
	value, writes, tests := "0", 0, 0
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path, Content, Command, Version, SessionID, RunID string
			Protocol                                              int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Protocol != 2 || req.SessionID != session.ID ||
			req.RunID != task.ID || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "invalid binding", http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch req.Op {
		case "read", "write":
			content := value
			if req.Path == "/app/expected.txt" && req.Op == "read" {
				content = "42"
			} else if req.Path != "/app/value.txt" {
				t.Errorf("out-of-scope path %s", req.Path)
				http.Error(w, "wrong path", http.StatusForbidden)
				return
			}
			if newFile && req.Path == "/app/value.txt" && writes == 0 && req.Op == "read" {
				jsonOut(w, 200, benchFileSnapshot{Version: "missing", PathGuard: "openat2-no-xdev"})
				return
			}
			if req.Op == "write" {
				version := fmt.Sprint(writes)
				if newFile && writes == 0 {
					version = "missing"
				}
				if req.Version != version {
					t.Error("stale write")
				}
				writes++
				value, content = req.Content, req.Content
			}
			jsonOut(w, 200, benchFileSnapshot{Exists: true, Regular: true, LinkCount: 1, PathGuard: "openat2-no-xdev", Version: fmt.Sprint(writes), Content: content, Hash: approvalFingerprint(content)})
		case "shell":
			if req.Command != "./check" {
				t.Error("unexpected command")
			}
			tests++
			result := terminalBenchCommandResult{Stdout: "actual=" + value}
			if value != "42" {
				result.Stderr, result.ReturnCode = "expected=42", 1
				if window == 12288 {
					result.Stdout += strings.Repeat(" 1 2 3 4 5", 2800)
				}
			}
			jsonOut(w, 200, result)
		case "path_metadata", "executable_metadata":
			jsonOut(w, 200, map[string]any{"Error": "fixture metadata unavailable"})
		default:
			t.Errorf("unexpected bridge operation %s", req.Op)
			http.Error(w, "unexpected operation", http.StatusBadRequest)
		}
	}))
	defer trial.Close()
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: token}}
	call := func(id, name, arguments string) ToolCall {
		c := readCall(name, arguments)
		c.ID = id
		return c
	}
	steps := [][]ToolCall{
		{call("first", "read_file", `{"path":"/app/value.txt"}`), call("second", "read_file", `{"path":"/app/expected.txt"}`)},
		{call("edit", "write_file", `{"path":"/app/value.txt","content":"41"}`)},
		{call("test", "run_shell", `{"command":"./check"}`)},
		{call("reread", "read_file", `{"path":"/app/value.txt"}`)},
		{call("revision", "write_file", `{"path":"/app/value.txt","content":"42"}`)},
		{call("verify", "run_shell", `{"command":"./check"}`)},
	}
	var rounds int
	var observedFailure bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools    []any
			Messages []Message
			Model    string
			Effort   string `json:"reasoning_effort"`
			Budget   int    `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if len(req.Tools) == 0 {
			if len(req.Messages) > 0 && strings.HasPrefix(req.Messages[0].Content, "压缩给定历史") {
				mu.Lock()
				defer mu.Unlock()
				if len(req.Messages) > 1 && strings.Contains(req.Messages[1].Content, "exit code: 1") && strings.Contains(req.Messages[1].Content, "expected=42") {
					observedFailure = true
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"goal":"Update value and verify","decisions":[],"files":["/app/value.txt"],"facts":["actual=41","expected=42","exit code: 1"],"pending":["Revise and test again"]}`}}}})
				return
			}
			if len(req.Messages) > 1 && strings.Contains(req.Messages[1].Content, "review exact trial file before and after content") {
				mu.Lock()
				defer mu.Unlock()
				if writes == 1 {
					var review struct {
						TrialFileBridgeEvidence []map[string]any
						PriorShellObservation   *terminalBenchShellObservation
					}
					if err := json.Unmarshal([]byte(req.Messages[1].Content), &review); err != nil {
						t.Error(err)
					}
					if len(review.TrialFileBridgeEvidence) != 1 || review.TrialFileBridgeEvidence[0]["createdByThisTrial"] != newFile {
						t.Error("unexpected creation evidence on revision")
					}
					receipt := review.PriorShellObservation
					if receipt == nil || receipt.Command != "./check" || !strings.Contains(receipt.Output, "exit code: 1") || !strings.Contains(receipt.Output, "actual=41") || !strings.Contains(receipt.Output, "[stderr]") || !strings.Contains(receipt.Output, "expected=42") {
						t.Error("file reviewer did not receive the failed check and both output streams")

					}
				}
			}
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","authorized":true,"withinWorkspace":true,"reason":"fixture operation within requested scope"}`}}}})
			return
		}
		if req.Model != "fixture" || req.Effort != "max" || req.Budget != 8192 || len(req.Tools) != 5 {
			t.Errorf("unexpected profile %s %s %d tools=%d", req.Model, req.Effort, req.Budget, len(req.Tools))
		}
		mu.Lock()
		defer mu.Unlock()
		var results []Message
		for _, m := range req.Messages {
			if m.Role == "tool" {
				results = append(results, m)
			}
		}
		if rounds == 3 && window == 12288 {
			var summary string
			for _, m := range req.Messages {
				if m.Role == "system" && strings.HasPrefix(m.Content, "运行上下文摘要") {
					summary = m.Content
				}
			}
			if !observedFailure || !strings.Contains(summary, "exit code: 1") || !strings.Contains(summary, "expected=42") || !strings.Contains(summary, "actual=41") {
				t.Error("failure evidence was not recovered after context compaction")
			}
		} else if rounds > 0 {
			want := steps[rounds-1]
			if len(results) < len(want) {
				t.Error("missing tool results")
				return
			}
			for i, c := range want {
				actual := results[len(results)-len(want)+i]
				if actual.ToolCallID != c.ID {
					t.Errorf("receipt order %s, want %s", actual.ToolCallID, c.ID)
				}
			}
			last := results[len(results)-1].Content
			if rounds == 3 && (!strings.Contains(last, "actual=41") || !strings.Contains(last, "expected=42") || !strings.Contains(last, "exit code: 1")) {
				t.Errorf("missing failure evidence %s", last)
			}
			if rounds == 6 && (!strings.Contains(last, "actual=42") || !strings.Contains(last, "exit code: 0")) {
				t.Errorf("missing success evidence %s", last)
			}
		}
		if rounds >= len(steps) {
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"Verified."},"finish_reason":"stop"}]}`})
			return
		}
		var chunks []string
		for i, c := range steps[rounds] {
			split := len(c.Function.Arguments) / 2
			for k, args := range []string{c.Function.Arguments[:split], c.Function.Arguments[split:]} {
				fn := map[string]string{"arguments": args}
				item := map[string]any{"index": i, "function": fn}
				if k == 0 {
					item["id"], item["type"], fn["name"] = c.ID, c.Type, c.Function.Name
				}
				chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{item}}}}})
				chunks = append(chunks, string(chunk))
			}
		}
		rounds++
		chunks = append(chunks, `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		sseSeq(w, w.(http.Flusher), chunks)
	}))
	defer model.Close()
	cfg := Settings{BaseURL: model.URL, Model: "fixture", Protocol: "openai-compatible", ReasoningEffort: "max",
		Models:         []ModelRef{{ID: "fixture", ProviderID: "default", ContextWindow: window}},
		ModelProviders: []ModelProvider{{ID: "default", BaseURL: model.URL, Protocol: "openai-compatible", ReasoningEffortFormat: "codex-bridge"}}}
	a.settings = cfg
	a.mu.Lock()
	tools := a.executionToolsLocked(task, a.contextToolsFor(session))
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, _, err := a.toolLoop(ctx, cfg, session.Messages, ProfileParams{MaxTokens: 8192}, tools, task, nil, 0)
	mu.Lock()
	defer mu.Unlock()
	if task.BenchMetrics.ReadBatches != 1 || task.BenchMetrics.ParallelReads != 2 {
		t.Errorf("parallel read counts: batches=%d reads=%d", task.BenchMetrics.ReadBatches, task.BenchMetrics.ParallelReads)
	}
	if task.BenchMetrics.Usage["file_review"].Count != 2 || task.BenchMetrics.Usage["shell_review"].Count != 2 {
		t.Error("each write and test should have its own review")
	}
	if task.BenchMetrics.ConfiguredContextWindow != window {
		t.Error("missing configured window")
	}
	if window == 12288 && task.BenchMetrics.Usage["compaction"].Count == 0 {
		t.Error("expected a context recovery")
	}
	if err != nil || out != "Verified." || writes != 2 || tests != 2 || value != "42" || len(task.ToolUses) != 7 {
		for _, u := range task.ToolUses {
			t.Log(u.Tool, truncateRunes(u.Result, 190))
		}
		t.Fatalf("end state %q, writes=%d tests=%d value=%s calls=%d err=%v", out, writes, tests, value, len(task.ToolUses), err)
	}
}
