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

func TestBenchRangeAfterFailedShellRevalidates(t *testing.T) {
	const p = "/app/source.py"
	const args = `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`
	requested := map[string]any{"byteOffset": int64(0), "byteLimit": int64(4)}
	read := ToolUse{Tool: "read_file", Args: args, Result: "Harbor file " + p +
		" rangeSHA256=" + approvalFingerprint("abcd") + " snapshotID=" + approvalFingerprint("v1") +
		" range=bytes size=10 nextByteOffset=4 more=true\nabcd"}
	for _, tc := range []struct {
		name, receipt       string
		verify, match, want bool
	}{
		{"approval denied", assistedShellDenied + "missing evidence", true, true, true},
		{"duplicate denied", "Harbor 已拒绝相同操作，未再次送审。", true, true, true},
		{"execution error", "⚠ 命令执行失败（exit code: 1）", true, true, true},
		{"nonzero exit", "exit code: 1\nfailed", true, true, true},
		{"changed file", "exit code: 1\nfailed", true, false, false},
		{"unavailable verification", "exit code: 1\nfailed", false, false, false},
		{"unknown receipt", "unrecognized result", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
				read, {Tool: "run_shell", Args: `{"command":"python3 /app/check.py"}`, Result: tc.receipt},
			}}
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
			got := terminalBenchRepeatedReadGuidance(task, p, requested, verify)
			if strings.HasPrefix(got, terminalBenchSuppressedReadPrefix) != tc.want || (tc.want && calls != 1) {
				t.Errorf("suppressed=%v verification calls=%d; want suppression=%v", strings.HasPrefix(got, terminalBenchSuppressedReadPrefix), calls, tc.want)
			}
		})
	}
}

func TestBenchRangeAfterFailedShellUsesLiveBridge(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial-run", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "trial-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	var changed atomic.Bool
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path              string
			ByteOffset, ByteLimit int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/source.py" ||
			req.ByteOffset < 0 || req.ByteOffset > 10 || req.ByteLimit != 4 {
			t.Error("invalid bridge request")
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		text, version := "abcdefghij", "range:v1"
		if changed.Load() {
			text, version = "ABCDEFGHIJ", "range:v2"
		}
		end := req.ByteOffset + req.ByteLimit
		if end > len(text) {
			end = len(text)
		}
		content := text[req.ByteOffset:end]
		jsonOut(w, http.StatusOK, benchFileSnapshot{
			Exists: true, Version: version, Hash: approvalFingerprint(content), Content: content,
			FileSize: int64(len(text)), RangeKind: "bytes", NextByteOffset: int64(end), More: end < len(text),
		})
	}))
	defer trial.Close()
	a.benchBridges[session.ID] = terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	args := map[string]any{"path": "/app/source.py", "byteOffset": int64(0), "byteLimit": int64(4)}
	const rawArgs = `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`
	result, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil || !strings.HasSuffix(result, "\nabcd") {
		t.Fatalf("initial read=%q err=%v", result, err)
	}
	task.ToolUses = append(task.ToolUses,
		ToolUse{Tool: "read_file", Args: rawArgs, Result: result},
		ToolUse{Tool: "run_shell", Args: `{"command":"python3 /app/check.py"}`, Result: "exit code: 1\nfailed"},
	)
	result, err = a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil || !strings.HasSuffix(result, "\nefgh") || !strings.Contains(result, "requestedByteOffset=0 servedByteOffset=4") {
		t.Fatalf("unchanged range should continue: %q err=%v", result, err)
	}
	changed.Store(true)
	if _, err = a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil || !strings.Contains(err.Error(), "文件在分段读取期间发生变化") {
		t.Fatalf("changed range must request a restart: %v", err)
	}
	result, err = a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil || !strings.HasSuffix(result, "\nABCD") || strings.Contains(result, "continued=true") {
		t.Fatalf("changed range should start fresh: %q err=%v", result, err)
	}
}

func TestBenchCompletedRangeAfterFailedShellSuppresses(t *testing.T) {
	const p = "/app/source.py"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`,
		Result: "Harbor file " + p + " rangeSHA256=" + approvalFingerprint("abcd") +
			" snapshotID=" + approvalFingerprint("v1") + " range=bytes size=4 nextByteOffset=4 more=false\nabcd"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		read, {Tool: "run_shell", Args: `{"command":"python3 /app/check.py"}`, Result: "exit code: 1\nfailed"},
	}}
	requested := map[string]any{"byteOffset": int64(0), "byteLimit": int64(4)}
	for _, unchanged := range []bool{false, true} {
		got := terminalBenchRepeatedReadGuidance(task, p, requested, func(ToolUse) bool { return unchanged })
		if strings.HasPrefix(got, terminalBenchSuppressedReadPrefix) != unchanged {
			t.Fatalf("unchanged=%v guidance=%q", unchanged, got)
		}
	}
}
