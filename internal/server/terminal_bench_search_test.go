package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTerminalBenchSearchBoundaries(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "run", TerminalBenchBridgeRequired: true, Status: "running", AgentToolsSet: true, AgentTools: []string{"read_file", "search_text"}, WorkspaceMode: "local"}
	s := &Session{ID: "sess", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[s.ID] = s
	var count atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path, SessionID, RunID string
			ByteOffset, ByteLimit      int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.SessionID != "sess" || req.RunID != "run" || req.ByteLimit != maxBenchRangeBytes {
			t.Error("unbound trial search")
			http.Error(w, "invalid", 400)
			return
		}
		count.Add(1)
		data := "first\n测试\nneedle suffix"
		if req.Path == "/app/huge" {
			data = strings.Repeat("x", 1024)
		}
		start, end := req.ByteOffset, min(len(data), req.ByteOffset+15)
		version := "range:1"
		if start > 0 && req.Path == "/app/drift" {
			version = "range:2"
		}
		if req.Path == "/app/stall" {
			end = start
		}
		text := data[start:end]
		jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: version, Content: text, Hash: approvalFingerprint(text), FileSize: int64(len(data)), RangeKind: "bytes", NextByteOffset: int64(end), More: end < len(data)})
	}))
	defer fixture.Close()
	a.benchBridges = map[string]terminalBenchBridge{s.ID: {SessionID: s.ID, Token: "local", URL: fixture.URL}}
	search := func(p string) (string, error) {
		return a.searchTerminalBench(context.Background(), task, map[string]any{"path": p, "query": "needle"})
	}
	got, err := search("input")
	if err != nil || !strings.Contains(got, `"line":3,"byteOffset":13`) || !strings.Contains(got, `"truncated":false`) || count.Load() != 2 || len(task.benchVersions) > 0 {
		t.Fatalf("cross-range search: %s %v", got, err)
	}
	for _, p := range []string{"drift", "stall", "../outside", "/app/.env", "/workspace/.ssh/id_rsa"} {
		if _, err := search(p); err == nil {
			t.Errorf("accepted %s", p)
		}
	}
	before := count.Load()
	got, err = search("huge")
	if err != nil || !strings.Contains(got, `"truncated":true`) || count.Load()-before != 16 {
		t.Fatal(got, err)
	}
	task.AgentTools = []string{"search_text"}
	if _, err := search("input"); err == nil {
		t.Fatal("search bypassed read denial")
	}
}

func TestTerminalBenchSearchBatchEligibility(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, AgentToolsSet: true, AgentTools: []string{"read_file", "search_text", "run_shell"}, WorkspaceMode: "local", BenchReadParallelism: 2}
	call := func(name, args string) ToolCall {
		var c ToolCall
		c.Function.Name = name
		c.Function.Arguments = args
		return c
	}
	first := call("read_file", `{"path":"a"}`)
	search := call("search_text", `{"path":"b","query":"test"}`)
	good := []ToolCall{first, search}
	if !parallelReadOnlyToolBatchEligible(task, good) {
		t.Fatal("independent trial reads rejected")
	}
	for _, unsafe := range []ToolCall{call("read_file", `{"path":"/app/a"}`), call("search_text", `{"path":"../b","query":"test"}`), call("run_shell", `{"command":"pwd"}`), call("read_file", `{"path":"b","source":"other"}`)} {
		if parallelReadOnlyToolBatchEligible(task, []ToolCall{first, unsafe}) {
			t.Error("unsafe batch admitted")
		}
	}
	task.BenchReadParallelism = 1
	if parallelReadOnlyToolBatchEligible(task, good) {
		t.Fatal("ignored serial mode")
	}
}

func TestTerminalBenchMetricsEvictionAndWire(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "r", TerminalBenchBridgeRequired: true, Model: "test", BenchMetrics: &terminalBenchMetrics{}}
	s := &Session{ID: "s", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[s.ID] = s
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := 0; i < 52; i++ {
		if err := a.persistApprovalReceiptLocked(task, ApprovalReview{Kind: "files", Status: "approved"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(task.ApprovalReviews) != 50 || task.BenchMetrics.PriorApprovals["approved"] != 2 {
		t.Fatal("lost approval totals")
	}
	task.benchRequestProfile([]byte(`{"model":"test","reasoning_effort":"max","thinking":{"type":"enabled"},"messages":["do-not-log"]}`), "test", 8192)
	task.benchUsage("model", TokenUsage{Prompt: 3, Completion: 4, Total: 7}, time.Second)
	raw, _ := json.Marshal(task.BenchMetrics)
	if strings.Contains(string(raw), "do-not-log") || !strings.Contains(string(raw), "max") || task.BenchMetrics.Usage["model"].Total != 7 || task.BenchMetrics.ModelMismatch {
		t.Fatal(string(raw))
	}
	task.benchRequestProfile([]byte(`{"model":"drift"}`), "test", 1)
	if !task.BenchMetrics.ModelMismatch {
		t.Fatal("model drift was silent")
	}
}

func TestTerminalBenchPreflightLocalOnly(t *testing.T) {
	a := testApp(t)
	a.settings.Model = "test"
	a.settings.Models = nil
	t.Setenv("AIDE_TERMINAL_BENCH", "0")
	for _, tc := range []struct {
		host, origin, token string
		status              int
	}{{"localhost", "", "Bearer local", 200}, {"localhost", "https://remote.invalid", "Bearer local", 403}, {"localhost", "", "", 403}, {"example.invalid", "", "Bearer local", 403}} {
		r := httptest.NewRequest("POST", "https://"+tc.host+"/api/terminal-bench/preflight", strings.NewReader(`{"model":"test","reasoningEffort":"auto","mcpServers":["playwright"]}`))
		r.Header.Set("Authorization", tc.token)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		a.terminalBenchPreflight(w, r)
		body := w.Body.String()
		if w.Code != tc.status {
			t.Fatalf("status %d: %s", w.Code, body)
		}
		if tc.status == 200 {
			for _, want := range []string{`"enabled":false`, `"maxCommandSeconds":300`, `"trial_mcp":true`, `"search_text":true`, `"write_file":true`} {
				if !strings.Contains(body, want) {
					t.Fatalf("missing %s in %s", want, body)
				}
			}
			if len(a.benchBridges) > 0 || strings.Contains(body, "Bearer") {
				t.Fatal("dry run changed local state")
			}
		}
	}
}

func TestTerminalBenchPreflightIsolatesDailyPersona(t *testing.T) {
	a := testApp(t)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.settings.ActivePersona = personaXiaomi
	a.settings.VoiceAssistantName = "PRIVATE_PERSONA_SENTINEL"
	daily := a.systemPromptForSession(&Session{})
	if !strings.Contains(daily, a.settings.VoiceAssistantName) {
		t.Fatal("daily persona fixture was not active")
	}
	task := &Task{TerminalBenchBridgeRequired: true, Model: "test", AgentToolsSet: true, AgentTools: []string{"run_shell", "read_file", "write_file", "search_text"}, ProjectInstructionContext: "PROJECT_INSTRUCTION_SENTINEL"}
	preview := a.buildContextPreviewWithTask(&Session{TerminalBenchBridgeRequired: true}, "Inspect the supplied file", "chat", "", nil, Settings{Model: "test"}, ProfileParams{MaxTokens: 256}, true, a.currentExecutionPolicy(), HarnessConfig{}, task)
	raw, _ := json.Marshal(preview.Messages)
	for _, bad := range []string{a.settings.VoiceAssistantName, task.ProjectInstructionContext, "7200 秒", "write_file creates a proposal", "trial_mcp"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("unexpected trial prompt fragment %s", bad)
		}
	}
	for _, want := range []string{"最长 300 秒", "search_text", "snapshotID", "oldText"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing trial prompt fragment %s", want)
		}
	}
}
