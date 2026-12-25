package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBenchWriteReportsUnwritableTargetBeforeReview(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "run", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/read-only.txt" {
			t.Error("unexpected bridge operation")
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		jsonOut(w, http.StatusOK, map[string]any{"Exists": true, "Version": "v1", "Hash": approvalFingerprint("original"), "Content": "original", "WriteDenied": true})
	}))
	defer trial.Close()
	a.benchBridges[session.ID] = terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	args := map[string]any{"path": "/app/read-only.txt"}
	if _, err := a.terminalBenchFile(context.Background(), task, "read_file", args); err != nil {
		t.Fatal(err)
	}
	args["content"] = "updated"
	_, err := a.terminalBenchFile(context.Background(), task, "write_file", args)
	if err == nil || !strings.Contains(err.Error(), "不可写") {
		t.Fatalf("expected explicit unwritable target before review, got %v", err)
	}
}
