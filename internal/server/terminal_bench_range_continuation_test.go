package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBenchRepeatedByteReadContinuesVerifiedRanges(t *testing.T) {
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
	bridge := terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	a.benchBridges[session.ID] = bridge
	args := map[string]any{"path": "/app/source.py", "byteOffset": int64(0), "byteLimit": int64(4)}
	const rawArgs = `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`
	for _, tc := range []struct{ content, metadata string }{
		{"abcd", "nextByteOffset=4 more=true"},
		{"efgh", "requestedByteOffset=0 servedByteOffset=4"},
		{"ij", "requestedByteOffset=0 servedByteOffset=8"},
	} {
		result, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
		if err != nil || !strings.HasSuffix(result, "\n"+tc.content) || !strings.Contains(result, tc.metadata) {
			t.Fatalf("result=%q err=%v", result, err)
		}
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: rawArgs, Result: result})
	}
	evidence := terminalBenchReviewEvidence(task, "python /app/source.py", func(ToolUse) bool { return true })
	for _, offset := range []string{"offset=0", "offset=4", "offset=8"} {
		if !strings.Contains(evidence, offset) {
			t.Fatalf("review evidence lost served range %s", offset)
		}
	}
	if _, err := a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil || !strings.Contains(err.Error(), "重复读取已抑制") {
		t.Fatalf("completed range should stop continuation: %v", err)
	}
	changed.Store(true)
	if _, err := a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil || !strings.Contains(err.Error(), "文件在分段读取期间发生变化") {
		t.Fatalf("changed file must require a fresh range: %v", err)
	}
}

func TestBenchRejectsInvalidContinuedRange(t *testing.T) {
	const p = "/app/source.py"
	requested := map[string]any{"byteOffset": int64(0), "byteLimit": int64(4)}
	for _, metadata := range []string{
		"continued=true requestedByteOffset=1 servedByteOffset=4",
		"continued=true requestedByteOffset=0 servedByteOffset=0",
		"continued=true requestedByteOffset=0 servedByteOffset=999999999",
		"continued=false requestedByteOffset=0 servedByteOffset=4",
	} {
		result := fmt.Sprintf("Harbor file %s rangeSHA256=abc range=bytes %s\ndata", p, metadata)
		if _, err := terminalBenchServedReadRanges(result, p, requested); err == nil {
			t.Fatalf("accepted invalid metadata %q", metadata)
		}
	}
}
