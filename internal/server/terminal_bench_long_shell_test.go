package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBenchOversizedShellReviewGivesFileToolGuidance(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: newID(), Prompt: "Create and run a synthetic fixture.", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(), Model: "test"}
	session := &Session{ID: newID(), ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[session.ID] = session
	a.benchBridges = make(map[string]terminalBenchBridge)
	var calls atomic.Int32
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "oversized command must never execute", http.StatusForbidden)
	}))
	defer trial.Close()
	a.benchBridges[session.ID] = terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
	// A short character count can still exceed the UTF-8 byte limit.
	command := "python3 -c '" + strings.Repeat("界", approvalIntentLimit/3+1) + "'"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, ran := a.approvedShell(ctx, task, command, 0)
	if ran || calls.Load() != 0 || !strings.HasPrefix(result, assistedShellDenied) {
		t.Fatalf("oversized command was not safely denied: ran=%v calls=%d result=%q", ran, calls.Load(), result)
	}
	for _, word := range []string{"超过 16000 字节审核上限", "先用 read_file", "再用 write_file", "短 run_shell", "独立审核"} {
		if !strings.Contains(result, word) {
			t.Errorf("missing %s recovery guidance in %q", word, result)
		}
	}
	if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "declined" || task.ApprovalReviews[0].Source != "system" {
		t.Fatalf("missing fail-closed review receipt: %+v", task.ApprovalReviews)
	}
	if reason := commandManualReason("shell", command); reason != "命令超过审核长度上限，需要手动确认" {
		t.Fatalf("ordinary shell policy changed: %q", reason)
	}
}

func TestBenchShellAdvertisesReviewByteLimit(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, AgentToolsSet: true, AgentTools: []string{"run_shell"}}
	for _, raw := range filterTaskTools(task, builtinTools) {
		tool := raw.(map[string]any)["function"].(map[string]any)
		if tool["name"] != "run_shell" {
			continue
		}
		description := tool["description"].(string)
		for _, want := range []string{fmt.Sprintf("%d UTF-8 bytes", approvalIntentLimit), "read_file", "write_file", "independent review", "short invocation"} {
			if !strings.Contains(description, want) {
				t.Errorf("run_shell description does not advertise %q before execution", want)
			}
		}
		return
	}
	t.Fatal("missing Harbor run_shell definition")
}
