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

func TestBenchReadAfterOtherWriteRevalidatesSnapshot(t *testing.T) {
	const file = "/app/input.txt"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/input.txt"}`, Result: "Harbor file " + file + " SHA256 abc\noriginal"}
	for _, tc := range []struct {
		name, args          string
		verify, match, want bool
	}{
		{"other file unchanged", `{"path":"/app/output.txt","content":"new"}`, true, true, true},
		{"other file changed", `{"path":"/app/output.txt","content":"new"}`, true, false, false},
		{"no live verification", `{"path":"/app/output.txt","content":"new"}`, false, false, false},
		{"same file", `{"path":"/app/input.txt","content":"new"}`, true, true, false},
		{"invalid target", `{"content":"new"}`, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{read, {Tool: "write_file", Args: tc.args}}}
			calls := 0
			var verify func(ToolUse) bool
			if tc.verify {
				verify = func(use ToolUse) bool {
					calls++
					if use.Result != read.Result {
						t.Fatal("unexpected receipt")
					}
					return tc.match
				}
			}
			got := terminalBenchRepeatedReadGuidance(task, file, nil, verify)
			if strings.HasPrefix(got, terminalBenchSuppressedReadPrefix) != tc.want {
				t.Fatalf("guidance=%q, want suppression=%v", got, tc.want)
			}
			if tc.name == "other file unchanged" && calls != 1 {
				t.Fatalf("live checks=%d", calls)
			}
		})
	}
}

func TestBenchReadAfterOtherWriteUsesLiveBridge(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "run", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	var changed atomic.Bool
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/input.txt" {
			t.Error("invalid bridge request")
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		content, version := "original", "v1"
		if changed.Load() {
			content, version = "updated", "v2"
		}
		jsonOut(w, http.StatusOK, benchFileSnapshot{Exists: true, Version: version, Hash: approvalFingerprint(content), Content: content})
	}))
	defer trial.Close()
	a.benchBridges[session.ID] = terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	args := map[string]any{"path": "/app/input.txt"}
	result, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil {
		t.Fatal(err)
	}
	task.ToolUses = append(task.ToolUses,
		ToolUse{Tool: "read_file", Args: `{"path":"/app/input.txt"}`, Result: result},
		ToolUse{Tool: "write_file", Args: `{"path":"/app/output.txt","content":"new"}`, Result: "Harbor file written: /app/output.txt"})
	if _, err = a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil || !strings.Contains(err.Error(), "重复读取已抑制") {
		t.Fatalf("unchanged input should be suppressed: %v", err)
	}
	changed.Store(true)
	result, err = a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil || !strings.HasSuffix(result, "\nupdated") {
		t.Fatalf("changed input: %q, %v", result, err)
	}
}
