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

func TestBenchReviewRefreshesHistoricalFilesOnly(t *testing.T) {
	const p = "/app/config.json"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "read_file", Args: mustJSON(map[string]any{"path": p}), Result: "Harbor file " + p + " SHA256 old\nCONFIG"},
		{Tool: "run_shell", Args: `{"command":"python /app/run.py"}`, Result: "exit code: 0\nOLD_OUTPUT"},
		{Tool: "read_file", Args: `{"path":"/app/current.txt"}`, Result: "Harbor file /app/current.txt SHA256 new\nCURRENT"},
	}}
	if got := terminalBenchReadOnlyReviewEvidence(task); strings.Contains(got, "CONFIG") {
		t.Fatal("unverified historical evidence crossed a shell boundary")
	}
	for _, matches := range []bool{false, true} {
		count := 0
		got := terminalBenchReviewEvidence(task, "python /app/run.py", func(u ToolUse) bool {
			count++
			if u.Tool != "read_file" || !strings.Contains(u.Result, "CONFIG") {
				t.Fatalf("unexpected revalidation: %#v", u)
			}
			return matches
		})
		if count != 1 || strings.Contains(got, "CONFIG") != matches || !strings.Contains(got, "CURRENT") || strings.Contains(got, "OLD_OUTPUT") {
			t.Fatalf("matches=%v count=%d evidence=%q", matches, count, got)
		}
	}
}

func TestBenchReviewSnapshotMatches(t *testing.T) {
	const p = "/app/config.json"
	s := benchFileSnapshot{Exists: true, Version: "v1", Content: "alpha", Hash: approvalFingerprint("alpha")}
	full := ToolUse{Tool: "read_file", Result: "Harbor file " + p + " SHA256 " + s.Hash + "\nalpha"}
	if !terminalBenchReviewSnapshotMatches(full, p, s) {
		t.Fatal("matching full snapshot rejected")
	}
	changed := s
	changed.Content = "beta"
	changed.Hash = approvalFingerprint(changed.Content)
	if terminalBenchReviewSnapshotMatches(full, p, changed) || terminalBenchReviewSnapshotMatches(full, p, benchFileSnapshot{}) {
		t.Fatal("changed or missing file accepted")
	}
	ranged := s
	ranged.RangeKind = "bytes"
	chunk := ToolUse{Tool: "read_file", Result: "Harbor file " + p + " rangeSHA256=" + s.Hash + " snapshotID=" + approvalFingerprint(s.Version) + " range=bytes\nalpha"}
	if !terminalBenchReviewSnapshotMatches(chunk, p, ranged) {
		t.Fatal("matching range rejected")
	}
	ranged.Version = "v2"
	if terminalBenchReviewSnapshotMatches(chunk, p, ranged) {
		t.Fatal("range from a different whole-file version accepted")
	}
	write := ToolUse{Tool: "write_file", Args: `{"content":"alpha"}`, Result: "Harbor file verified " + p + " SHA256 " + s.Hash}
	if !terminalBenchReviewSnapshotMatches(write, p, s) || terminalBenchReviewSnapshotMatches(write, p, changed) {
		t.Fatal("verified write mismatch")
	}
}

func TestBenchReadAfterDiagnosticsChecksCurrentFile(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial-run", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "trial-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	var content atomic.Value
	content.Store("alpha")
	var reads atomic.Int32
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path, SessionID, RunID string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" ||
			req.Path != "/app/config.json" || req.SessionID != session.ID || req.RunID != task.ID {
			t.Error("unexpected trial read")
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		reads.Add(1)
		value := content.Load().(string)
		jsonOut(w, http.StatusOK, benchFileSnapshot{Exists: true, Version: value, Content: value, Hash: approvalFingerprint(value)})
	}))
	defer trial.Close()
	bridge := terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	a.benchBridges[session.ID] = bridge
	task.ToolUses = []ToolUse{
		{Tool: "read_file", Args: `{"path":"/app/config.json"}`, Result: "Harbor file /app/config.json SHA256 " + approvalFingerprint("alpha") + "\nalpha"},
		{Tool: "run_shell", Args: `{"command":"type -P python3"}`, Result: "exit code: 0\n/usr/bin/python3"},
	}
	args := map[string]any{"path": "/app/config.json"}
	if _, err := a.terminalBenchFile(context.Background(), task, "read_file", args); err == nil ||
		!strings.Contains(err.Error(), "重复读取已抑制") || reads.Load() != 1 {
		t.Fatal("unchanged file was not verified and suppressed")
	}
	content.Store("beta")
	got, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
	if err != nil || !strings.HasSuffix(got, "\nbeta") || reads.Load() != 3 {
		t.Fatalf("changed file was not read afresh: %q, %v, reads=%d", got, err, reads.Load())
	}
}

func TestBenchReviewReadIsBoundToPendingTrial(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial-run", Status: "awaiting_clarification", ApprovalState: "reviewing", AutoReview: true, TerminalBenchBridgeRequired: true, approvalCtx: context.Background()}
	session := &Session{ID: "trial-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	var calls, metadataCalls atomic.Int32
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path, SessionID, RunID string
			Names                      []string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.SessionID != session.ID || req.RunID != task.ID {
			t.Error("unexpected review binding")
			http.Error(w, "invalid", 400)
			return
		}
		if req.Op == "executable_metadata" && len(req.Names) == 1 && req.Names[0] == "python3" {
			metadataCalls.Add(1)
			jsonOut(w, 200, map[string]any{"Executables": []string{"fixture"}})
			return
		}
		if req.Op == "path_metadata" {
			metadataCalls.Add(1)
			jsonOut(w, 200, map[string]any{"Paths": []string{"fixture"}})
			return
		}
		if req.Op != "read" || req.Path != "/app/config.json" {
			t.Error("unexpected review request")
			http.Error(w, "invalid", 400)
			return
		}
		calls.Add(1)
		jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "v1", Content: "alpha", Hash: approvalFingerprint("alpha")})
	}))
	defer trial.Close()
	bridge := terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	a.benchBridges[session.ID] = bridge
	use := ToolUse{Tool: "read_file", Args: `{"path":"/app/config.json"}`, Result: "Harbor file /app/config.json SHA256 " + approvalFingerprint("alpha") + "\nalpha"}
	if !a.revalidateTerminalBenchEvidence(context.Background(), task, bridge, use) || calls.Load() != 1 {
		t.Fatal("pending review did not revalidate the file")
	}
	var metadata map[string]any
	if a.exchangeBenchRequest(context.Background(), task, bridge, map[string]any{
		"op": "executable_metadata", "names": []string{"python3"},
	}, 10, &metadata, true) != nil || metadataCalls.Load() != 1 {
		t.Fatal("pending review did not collect bounded executable metadata")
	}
	if a.exchangeBenchRequest(context.Background(), task, bridge, map[string]any{
		"op": "path_metadata", "paths": []string{"/app/config.json"},
	}, 10, &metadata, true) != nil || metadataCalls.Load() != 2 {
		t.Fatal("pending review did not collect bounded path metadata")
	}
	for _, op := range []string{"shell", "write"} {
		if a.exchangeBenchRequest(context.Background(), task, bridge, map[string]any{"op": op}, 1, &map[string]any{}, true) == nil {
			t.Fatalf("review allowed %s", op)
		}
	}
	if a.revalidateTerminalBenchEvidence(context.Background(), task, bridge, ToolUse{Tool: "read_file", Args: `{"path":"/etc/passwd"}`, Result: use.Result}) {
		t.Fatal("review accepted a path outside the trial roots")
	}
	if a.exchangeBenchRequest(context.Background(), task, bridge, map[string]any{
		"op": "executable_metadata", "names": []string{"python3"},
	}, 10, &metadata, false) == nil {
		t.Fatal("metadata review was available without review authorization")
	}
	task.approvalAnswered = true
	if a.exchangeBenchRequest(context.Background(), task, bridge, map[string]any{
		"op": "executable_metadata", "names": []string{"python3"},
	}, 10, &metadata, true) == nil || metadataCalls.Load() != 2 {
		t.Fatal("metadata review continued after approval was answered")
	}
	if a.exchangeBenchRequest(context.Background(), task, bridge, map[string]any{
		"op": "path_metadata", "paths": []string{"/app/config.json"},
	}, 10, &metadata, true) == nil || metadataCalls.Load() != 2 {
		t.Fatal("path metadata review continued after approval was answered")
	}
	if a.revalidateTerminalBenchEvidence(context.Background(), task, bridge, use) || calls.Load() != 1 {
		t.Fatal("review read continued after the approval was answered")
	}
}

func TestBenchReviewDropsRangesBeforeVerifiedWrite(t *testing.T) {
	const p = "/app/config.json"
	content := "new"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "read_file", Args: `{"path":"/app/config.json","byteOffset":0,"byteLimit":3}`, Result: "Harbor file " + p + " rangeSHA256=old snapshotID=old\nOLD_RANGE"},
		{Tool: "write_file", Args: mustJSON(map[string]any{"path": p, "content": content}), Result: "Harbor file verified " + p + " SHA256 " + approvalFingerprint(content)},
	}}
	got := terminalBenchReviewEvidence(task, "", func(ToolUse) bool {
		t.Fatal("a range before a verified write must not be revalidated")
		return false
	})
	if strings.Contains(got, "OLD_RANGE") || !strings.Contains(got, content) {
		t.Fatalf("incorrect evidence: %q", got)
	}
}
