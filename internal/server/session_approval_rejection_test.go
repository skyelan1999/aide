package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSessionRejectionModeAPIAndOverrides(t *testing.T) {
	a := testApp(t)
	a.sessions["one"] = &Session{ID: "one"}
	a.sessions["two"] = &Session{ID: "two"}
	a.approvalPolicy.Enabled = true
	for _, mode := range []string{sessionApprovalRejectAll, sessionApprovalAssistedReject, ""} {
		requireStatus(t, request(a, "PUT", "/api/sessions/one/approval-mode", map[string]any{"mode": mode}), 200)
		if a.sessions["one"].ApprovalMode != mode || a.sessions["two"].ApprovalMode != "" || !a.approvalPolicy.Enabled {
			t.Fatal("approval mode leaked outside current conversation")
		}
	}
	requireStatus(t, request(a, "PUT", "/api/sessions/one/approval-mode", map[string]any{"mode": sessionApprovalFullAuto, "riskConfirmation": sessionApprovalRiskPhrase}), 403)
	requireStatus(t, request(a, "PUT", "/api/sessions/one/approval-mode", map[string]any{"mode": "unknown"}), 400)
	entries, _, err := a.approvalAudit.verify()
	if err != nil || entries != 3 {
		t.Fatalf("only actual switches should be audited: %d, %v", entries, err)
	}
}

func TestSessionRejectionReviewerAndOperations(t *testing.T) {
	for _, mode := range []string{sessionApprovalAssistedReject, sessionApprovalRejectAll} {
		t.Run(mode, func(t *testing.T) {
			a := testApp(t)
			var calls atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","authorized":true,"withinWorkspace":true,"reason":"fixture recommends approval"}`}}}})
			}))
			defer model.Close()
			a.settings.BaseURL = model.URL
			a.settings.Model = "test"
			a.settings.SandboxMode = "danger-full-access" // Isolated test workspace: use real shell for the inherent read check.
			shell := &Task{ID: "shell", Prompt: "create test notes and read public documentation", Status: "running", AutoReview: mode == sessionApprovalAssistedReject, WorkspaceID: a.wsID()}
			files := &Task{ID: "files", Prompt: shell.Prompt, Status: "awaiting_approval", AutoReview: shell.AutoReview, WorkspaceID: a.wsID(), Files: []Change{{Path: "approval-must-not-write.md", Content: "must not apply"}}}
			session := &Session{ID: "deny", ApprovalMode: mode, Runs: []*Task{shell, files}, Messages: []Message{{Role: "user", Content: shell.Prompt}}}
			a.sessions[session.ID] = session
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			write := `printf test > rejected-shell.md`
			if a.rememberApprovalLocked(shell, "shell", write) != nil || a.rememberApprovalLocked(files, "files", approvalFilesFingerprint(files.Files)) != nil {
				t.Fatal("could not seed remembered rules")
			}
			if out, ok := a.approvedShell(ctx, shell, write, time.Second); ok || !strings.Contains(out, "未批准") {
				t.Fatalf("remembered shell action was not rejected: %v %q", ok, out)
			}
			if _, err := os.Stat(filepath.Join(a.workPath, "rejected-shell.md")); !os.IsNotExist(err) {
				t.Fatalf("shell touched workspace: %v", err)
			}
			if _, deny := a.browserReadApproval(ctx, shell, map[string]any{"url": "https://example.org/"}); deny == "" {
				t.Fatal("browser approval granted")
			}
			if out, ok := a.approvedShell(ctx, shell, "pwd", time.Second); !ok {
				t.Fatalf("inherently permitted read was rejected: %s", out)
			}
			requireStatus(t, request(a, "POST", "/api/sessions/deny/runs/files/apply", map[string]any{"remember": true}), 409)
			a.reviewPendingFiles(ctx, files)
			if files.Status != "failed" || files.Applied || files.ApprovalState != "declined" {
				t.Fatalf("file proposal not declined: %s/%s", files.Status, files.ApprovalState)
			}
			if _, err := os.Stat(filepath.Join(a.workPath, "approval-must-not-write.md")); !os.IsNotExist(err) {
				t.Fatalf("file proposal touched workspace: %v", err)
			}
			expected := int32(0)
			if mode == sessionApprovalAssistedReject {
				expected = 3
			}
			if calls.Load() != expected {
				t.Fatalf("unexpected model calls %d, want %d", calls.Load(), expected)
			}
			for _, r := range append(shell.ApprovalReviews, files.ApprovalReviews...) {
				if r.Status != "declined" || r.Source != "session_"+mode || mode == sessionApprovalAssistedReject && r.Recommendation != "approve" {
					t.Fatalf("missing final decision vs recommendation: %+v", r)
				}
			}
			entries, _, err := a.approvalAudit.verify()
			if err != nil || entries != 3 {
				t.Fatalf("unexpected audit entries: %d %v", entries, err)
			}
		})
	}
}

func TestSessionRejectionDeniesStaleHumanAnswerButKeepsClarification(t *testing.T) {
	for _, mode := range []string{sessionApprovalAssistedReject, sessionApprovalRejectAll} {
		t.Run(mode, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "r", Status: "awaiting_clarification", PendingQuestion: json.RawMessage(`{"type":"confirm","approvalKind":"environment","questionId":"fresh","approvalRound":"7"}`), AnswerCh: make(chan string, 1), answerRound: 7}
			session := &Session{ID: "s", ApprovalMode: mode, Runs: []*Task{task}}
			a.sessions[session.ID] = session
			endpoint := "/api/sessions/s/runs/r/answer"
			requireStatus(t, request(a, "POST", endpoint, map[string]any{"answer": "确认", "round": "7", "questionId": "fresh"}), 409)
			a.autoDeclineSessionQuestion(task)
			if len(task.AnswerCh) != 1 || <-task.AnswerCh != "拒绝" {
				t.Fatal("environment approval should be rejected without reviewer")
			}
			task.Status, task.approvalAnswered = "awaiting_clarification", false
			task.PendingQuestion = json.RawMessage(`{"type":"input","question":"Which file?"}`)
			a.autoDeclineSessionQuestion(task)
			if len(task.AnswerCh) != 0 {
				t.Fatal("ordinary clarification was answered by policy")
			}
			requireStatus(t, request(a, "POST", endpoint, map[string]any{"answer": "example.md"}), 200)
			if <-task.AnswerCh != "example.md" {
				t.Fatal("ordinary clarification could not be answered manually")
			}
		})
	}
}

func TestSessionRejectionExistingPendingRequiresConsent(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "await", Status: "awaiting_clarification", PendingQuestion: json.RawMessage(`{"approvalKind":"shell","command":"printf test > fixture.md"}`), AnswerCh: make(chan string, 1)}
	other := &Task{ID: "other", Status: "awaiting_clarification", PendingQuestion: task.PendingQuestion, AnswerCh: make(chan string, 1)}
	s := &Session{ID: "one", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	a.sessions["two"] = &Session{ID: "two", Runs: []*Task{other}}
	end := "/api/sessions/one/approval-mode"
	requireStatus(t, request(a, "PUT", end, map[string]any{"mode": sessionApprovalRejectAll}), 409)
	if s.ApprovalMode != "" || task.approvalGeneration != 0 || len(task.AnswerCh) != 0 {
		t.Fatal("pending request changed without explicit consent")
	}
	requireStatus(t, request(a, "PUT", end, map[string]any{"mode": sessionApprovalRejectAll, "confirmPending": true}), 200)
	select {
	case result := <-task.AnswerCh:
		if result != "拒绝" {
			t.Fatalf("got %q", result)
		}
	case <-time.After(time.Second):
		t.Fatal("existing pending operation was not rejected")
	}
	if len(other.AnswerCh) != 0 {
		t.Fatal("rejection leaked into another chat")
	}
}
