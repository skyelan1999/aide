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
		if tc.content == "abcd" {
			// A validation command can run between two requests for the same range.
			task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"python /app/check.py"}`, Result: "exit code: 0\nchecked\n"})
		}
	}
	evidence := terminalBenchReviewEvidence(task, "python /app/source.py", func(ToolUse) bool { return true })
	for _, offset := range []string{"offset=0", "offset=4", "offset=8"} {
		if !strings.Contains(evidence, offset) {
			t.Fatalf("review evidence lost served range %s", offset)
		}
	}
	// The model can ask to review the original range after an automatic
	// continuation finishes. Re-deliver it once against the same snapshot.
	for _, want := range []string{"abcd", "efgh", "ij"} {
		result, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
		if err != nil || !strings.HasSuffix(result, "\n"+want) {
			t.Fatalf("replay %q: result=%q err=%v", want, result, err)
		}
		if want == "abcd" && strings.Contains(strings.SplitN(result, "\n", 2)[0], "continued=true") {
			t.Fatalf("original range marked as continuation: %q", result)
		}
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: rawArgs, Result: result})
	}
	if _, err := a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil || !strings.Contains(err.Error(), "重复读取已抑制") {
		t.Fatalf("a second replay should remain suppressed: %v", err)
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

func TestBenchReplayCompletedRangeRequiresOriginalMatchingVersion(t *testing.T) {
	const p = "/app/source.py"
	const args = `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`
	snapshot := strings.Repeat("a", 64)
	header := "Harbor file " + p + " rangeSHA256=chunk snapshotID=" + snapshot + " range=bytes"
	original := ToolUse{Tool: "read_file", Args: args, Result: header + " size=10 nextByteOffset=4 more=true\nabcd"}
	final := ToolUse{Tool: "read_file", Args: args, Result: header + " size=10 nextByteOffset=10 more=false continued=true requestedByteOffset=0 servedByteOffset=8\nij"}
	requested := map[string]any{"byteOffset": int64(0), "byteLimit": int64(4)}
	for _, tc := range []struct {
		name string
		uses []ToolUse
		last ToolUse
		want bool
	}{
		{"matching", []ToolUse{original, final}, final, true},
		{"no original", []ToolUse{final}, final, false},
		{"already replayed", []ToolUse{original, final, original}, final, false},
		{"different version", []ToolUse{original, final}, ToolUse{Tool: final.Tool, Args: args, Result: strings.Replace(final.Result, snapshot, strings.Repeat("b", 64), 1)}, false},
		{"not finished", []ToolUse{original, final}, ToolUse{Tool: final.Tool, Args: args, Result: strings.Replace(final.Result, "more=false", "more=true", 1)}, false},
		{"invalid offset", []ToolUse{original, final}, ToolUse{Tool: final.Tool, Args: args, Result: strings.Replace(final.Result, "requestedByteOffset=0", "requestedByteOffset=1", 1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := terminalBenchReplayCompletedRange(&Task{ToolUses: tc.uses}, tc.last, p, requested)
			if ok != tc.want {
				t.Fatalf("replay allowed=%v want=%v", ok, tc.want)
			}
		})
	}
}

func TestBenchRangeContinuationAfterExecutionRequiresLiveMatch(t *testing.T) {
	const file = "/app/source.py"
	const args = `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`
	requested := map[string]any{"byteOffset": int64(0), "byteLimit": int64(4)}
	header := "Harbor file " + file + " rangeSHA256=chunk snapshotID=" + strings.Repeat("a", 64) + " range=bytes size=10 nextByteOffset=4 more=true\nabcd"
	read := ToolUse{Tool: "read_file", Args: args, Result: header}
	command := ToolUse{Tool: "run_shell", Args: `{"command":"python /app/check.py"}`, Result: "exit code: 0\nchecked"}
	for _, tc := range []struct {
		name                string
		last                ToolUse
		read                ToolUse
		verify, match, want bool
	}{
		{"unchanged", command, read, true, true, true},
		{"changed", command, read, true, false, false},
		{"no verification", command, read, false, false, false},
		{"failed command", ToolUse{Tool: "run_shell", Args: command.Args, Result: "exit code: 1"}, read, true, true, false},
		{"write boundary", ToolUse{Tool: "write_file"}, read, true, true, false},
		{"complete range", command, ToolUse{Tool: "read_file", Args: args, Result: strings.Replace(header, "more=true", "more=false", 1)}, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{tc.read, tc.last}}
			var verify func(ToolUse) bool
			if tc.verify {
				verify = func(ToolUse) bool { return tc.match }
			}
			got := terminalBenchRepeatedReadGuidance(task, file, requested, verify)
			if (got != "") != tc.want {
				t.Fatalf("guidance=%q want=%v", got, tc.want)
			}
		})
	}
}

func TestBenchRepeatedFullReadAfterExecutionUsesLiveBridge(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial-run", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "trial-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	var changed atomic.Bool
	var reads atomic.Int32
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/source.py" {
			t.Error("invalid bridge request")
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		reads.Add(1)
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
	task.ToolUses = append(task.ToolUses,
		ToolUse{Tool: "read_file", Args: `{"path":"/app/source.py"}`, Result: result},
		ToolUse{Tool: "run_shell", Args: `{"command":"python3 /app/check.py"}`, Result: "exit code: 0"},
	)
	before := reads.Load()
	if _, err := a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil || !strings.Contains(err.Error(), "重复读取已抑制") {
		t.Fatalf("unchanged read should be suppressed: %v", err)
	}
	if reads.Load() != before+1 {
		t.Fatal("unchanged receipt was not verified once")
	}
	changed.Store(true)
	result, err = a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil || !strings.HasSuffix(result, "\nupdated") {
		t.Fatalf("changed file must be read again: %q, %v", result, err)
	}
}
