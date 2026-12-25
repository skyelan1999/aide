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

func TestTerminalBenchReadAfterFailedShellRevalidates(t *testing.T) {
	const path = "/app/source.py"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/source.py"}`, Result: "Harbor file " + path + " SHA256 abc\nsource"}
	failed := ToolUse{Tool: "run_shell", Args: `{"command":"python3 /app/check.py"}`, Result: "exit code: 1\ncheck failed"}
	for _, tc := range []struct {
		name     string
		verified bool
		suppress bool
	}{
		{"unchanged", true, true},
		{"changed or unavailable", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{read, failed}}
			calls := 0
			got := terminalBenchRepeatedReadGuidance(task, path, nil, func(use ToolUse) bool {
				calls++
				return tc.verified
			})
			if strings.HasPrefix(got, terminalBenchSuppressedReadPrefix) != tc.suppress || calls != 1 {
				t.Fatalf("suppressed=%v, verification calls=%d, want suppressed=%v and one verification", strings.HasPrefix(got, terminalBenchSuppressedReadPrefix), calls, tc.suppress)
			}
		})
	}
}

func TestBenchFailedShellReadUsesLiveBridge(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial-run", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "trial-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	var changed, unavailable atomic.Bool
	var reads atomic.Int32
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/source.py" {
			t.Error("invalid bridge request")
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		reads.Add(1)
		if unavailable.Swap(false) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		content, version := "original", "v1"
		if changed.Load() {
			content, version = "updated", "v2"
		}
		jsonOut(w, http.StatusOK, benchFileSnapshot{
			Exists: true, Version: version, Hash: approvalFingerprint(content), Content: content,
		})
	}))
	defer trial.Close()
	a.benchBridges[session.ID] = terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	args := map[string]any{"path": "/app/source.py"}
	result, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil || !strings.HasSuffix(result, "\noriginal") {
		t.Fatalf("initial read=%q err=%v", result, err)
	}
	for _, receipt := range []string{
		"exit code: 1",
		assistedShellDenied + "missing evidence",
		"Harbor 已拒绝相同操作，未再次送审。",
		"⚠ 命令执行失败（exit code: 1）\n--- 原始输出 ---\nfailed",
	} {
		t.Run(strings.SplitN(receipt, "\n", 2)[0], func(t *testing.T) {
			changed.Store(false)
			unavailable.Store(false)
			task.ToolUses = []ToolUse{
				{Tool: "read_file", Args: `{"path":"/app/source.py"}`, Result: result},
				{Tool: "run_shell", Args: `{"command":"false"}`, Result: receipt},
			}
			before := reads.Load()
			if _, err := a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil || !strings.Contains(err.Error(), "重复读取已抑制") {
				t.Fatalf("unchanged read should be suppressed: %v", err)
			}
			if reads.Load() != before+1 {
				t.Fatal("unchanged receipt was not verified once")
			}
			unavailable.Store(true)
			fresh, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
			if err != nil || !strings.HasSuffix(fresh, "\noriginal") {
				t.Fatalf("unavailable verification must allow a fresh read: %q, %v", fresh, err)
			}
			changed.Store(true)
			fresh, err = a.terminalBenchFile(context.Background(), task, "read_file", args)
			if err != nil || !strings.HasSuffix(fresh, "\nupdated") {
				t.Fatalf("changed file must be read again: %q, %v", fresh, err)
			}
		})
	}
}
