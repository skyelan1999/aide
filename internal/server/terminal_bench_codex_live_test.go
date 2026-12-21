package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveCodexHarborRead(t *testing.T) {
	// Opt in explicitly because this test calls a real model through the host bridge.
	if os.Getenv("AIDE_LIVE_CODEX_HARBOR") != "1" {
		t.Skip("live Codex Harbor acceptance is opt-in")
	}
	url, key, model := os.Getenv("AIDE_LIVE_CODEX_URL"), os.Getenv("AIDE_LIVE_CODEX_KEY"), os.Getenv("AIDE_LIVE_CODEX_MODEL")
	if url == "" || key == "" || model == "" {
		t.Fatal("live bridge configuration required")
	}
	a := testApp(t)
	const marker = "HARBOR_LIVE_RESULT_4C21"
	const token = "isolated-trial-token"
	var reads atomic.Int32
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path string
			Protocol int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/probe.txt" || req.Protocol != 2 || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "invalid trial request", http.StatusForbidden)
			return
		}
		reads.Add(1)
		jsonOut(w, http.StatusOK, benchFileSnapshot{Exists: true, Regular: true, Version: "fixture-v1", Content: marker, Hash: approvalFingerprint(marker)})
	}))
	defer trial.Close()
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "Read /app/probe.txt using read_file. Reply with exactly the file contents.", TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(), Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1), AgentToolsSet: true, AgentTools: []string{"run_shell", "read_file", "write_file", "view_image"}}
	session := &Session{ID: "fixture-" + task.ID, ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.mu.Lock()
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: token}}
	err := a.save(session)
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	cfg := Settings{BaseURL: url, APIKey: key, Model: model, Protocol: "openai-compatible", ModelProviders: []ModelProvider{{ID: "default", ReasoningEffortFormat: "codex-bridge"}}, ReasoningEffort: "low"}
	params := ProfileParams{MaxTokens: 1024}
	a.mu.Lock()
	preview := a.buildContextPreviewWithTask(session, task.Prompt, "chat", "", nil, cfg, params, true, a.currentExecutionPolicy(), defaultHarnessConfig(), task)
	tools := a.executionToolsLocked(task, a.contextToolsFor(session))
	a.mu.Unlock()
	names := requestToolNames(tools)
	if !names["read_file"] || !requestToolNames(preview.Tools)["read_file"] {
		t.Fatal("production context omitted read_file")
	}
	t.Logf("production context includes read_file, tools=%d messages=%d", len(tools), len(preview.Messages))
	out, _, err := a.toolLoop(ctx, cfg, preview.Messages, params, tools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatalf("live tool loop failed (%T)", err)
	}
	found := false
	for _, u := range task.ToolUses {
		if u.Tool == "read_file" && strings.Contains(u.Result, marker) {
			found = true
		}
	}
	if !found || reads.Load() < 1 || strings.TrimSpace(out) != marker {
		t.Fatalf("live evidence missing: found=%v reads=%d tools=%d finalMatches=%v", found, reads.Load(), len(task.ToolUses), strings.TrimSpace(out) == marker)
	}
	t.Log("PASS real Codex Bridge, Harbor-scoped read_file and result replay")
}
