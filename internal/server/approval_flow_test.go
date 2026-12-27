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

func TestApprovalFlowQuestionDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, mode, command, decision string
		manual, called, change        bool
	}{
		{"automatic", "", "mkdir reports", "approve", false, true, false},
		{"escalate", "", "mkdir reports", "manual", true, true, false},
		{"intent changed", "", "mkdir reports", "approve", true, true, true},
		{"decline without question", sessionApprovalAssistedAuto, "mkdir reports", "manual", false, true, false},
		{"protected", "", "git push origin main", "approve", true, false, false},
		{"protected even in full auto", sessionApprovalFullAuto, "git push origin main", "approve", true, false, false},
		{"reject all", sessionApprovalRejectAll, "mkdir reports", "approve", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			var calls atomic.Int32
			entered, release := make(chan struct{}, 1), make(chan struct{})
			reviewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				select {
				case entered <- struct{}{}:
				default:
				}
				if tc.called {
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"` + tc.decision + `","reason":"审核结果","risk":"low","authorized":true,"withinWorkspace":true}`}}}})
			}))
			defer reviewer.Close()
			defer cancel()
			a.settings.BaseURL, a.settings.Model = reviewer.URL, "test"
			task := &Task{ID: "pending", Status: "running", AutoReview: true, Prompt: "创建 reports 目录", WorkspaceID: a.wsID()}
			session := &Session{ID: "flow-owner", ApprovalMode: tc.mode, Runs: []*Task{task}}
			a.sessions[session.ID] = session
			ch, unsubscribe := a.subscribeStream(task.ID)
			defer unsubscribe()
			q, _ := json.Marshal(map[string]any{"type": "confirm", "approvalKind": "shell", "command": tc.command, "tool": "run_shell"})
			done := make(chan string, 1)
			go func() { done <- a.awaitUserAnswer(ctx, task, q) }()
			if tc.called {
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("review did not start")
				}
				a.mu.Lock()
				hidden := backgroundApproval(task) && sessionDisplayStatus(session) == "running" && a.sessionWorkEventLocked(session) == nil && len(a.humanApprovalEventsLocked()) == 0
				if tc.change {
					task.Steers = append(task.Steers, SteerMsg{Content: "只读，不修改", At: time.Now().UTC().Format(time.RFC3339Nano)})
				}
				a.mu.Unlock()
				if !hidden {
					t.Fatal("an automatic decision created a human todo")
				}
				select {
				case e := <-ch:
					t.Fatalf("unexpected pre-verdict event %v", e.Event)
				default:
				}
				close(release)
			}
			if tc.manual {
				select {
				case e := <-ch:
					if e.Event != "clarification" || !strings.Contains(e.Question, tc.command) {
						t.Fatalf("missing exact question: %v", e.Event)
					}
				case <-ctx.Done():
					t.Fatal("human fallback did not arrive")
				}
				a.mu.Lock()
				manual := !backgroundApproval(task) && len(a.humanApprovalEventsLocked()) == 1 && sessionDisplayStatus(session) == "awaiting_clarification"
				a.mu.Unlock()
				if !manual {
					t.Fatal("manual fallback hidden")
				}
				requireStatus(t, request(a, "POST", "/api/sessions/flow-owner/runs/pending/answer", boundQuestionAnswerForTest(t, a, task, "拒绝")), 200)
			}
			select {
			case got := <-done:
				if (got == "确认") != (tc.name == "automatic") {
					t.Fatalf("incorrect answer %q", got)
				}
			case <-ctx.Done():
				t.Fatal("question hung")
			}
			if n := calls.Load(); n > 1 || (n == 1) != tc.called {
				t.Fatalf("review calls %d", n)
			}
			if len(task.ApprovalReviews) == 0 {
				t.Fatal("missing review record")
			}
			for len(ch) > 0 {
				if e := <-ch; e.Event == "clarification" || e.Event == "approval-wait" {
					t.Fatalf("unexpected extra %s", e.Event)
				}
			}
		})
	}
}

func TestApprovalFlowPendingPriorityAndManualFiles(t *testing.T) {
	a := testApp(t)
	files := &Task{ID: "files", WorkspaceID: a.wsID(), Status: "awaiting_approval", Files: []Change{{Path: "result.txt"}}, FileAudit: &groupedFileAudit{}, approvalAnswered: true, ApprovalState: "recommended", ApprovalDeadline: "old"}
	auto := &Task{ID: "silent", Status: "awaiting_clarification", ApprovalState: "reviewing"}
	s := &Session{ID: "priority", Runs: []*Task{files, auto}}
	a.sessions[s.ID] = s
	if preparePendingApproval(files, s) || files.ApprovalState != "manual" || files.ApprovalDeadline != "" {
		t.Fatal("group review must stay manual")
	}
	if sessionDisplayStatus(s) != "awaiting_approval" || len(a.humanApprovalEventsLocked()) != 1 {
		t.Fatal("an earlier answer or newer review hid a manual file proposal")
	}
	q := &Task{Status: "awaiting_clarification", AutoReview: true, AnswerCh: make(chan string, 1), PendingQuestion: json.RawMessage(`{"type":"confirm"}`)}
	if preparePendingApproval(q, s) || backgroundApproval(q) {
		t.Fatal("ordinary human clarification was suppressed")
	}
	for _, state := range []string{"reviewing", "recommended", "approved", "applying", "declined"} {
		files.ApprovalState = state
		if len(a.humanApprovalEventsLocked()) != 0 || sessionDisplayStatus(s) != "running" {
			t.Fatalf("not silent: %s", state)
		}
	}
}

func TestApprovalFlowFileRechecksAtDeadline(t *testing.T) {
	a := testApp(t)
	docs := bindProposalDocs(t, a, "docs")
	s, task := documentProposalTask(a)
	if _, err := proposeDocument(a, task, nil, "report.md", "# Report\n"); err != nil {
		t.Fatal(err)
	}
	a.reviewPendingFiles(context.Background(), task)
	if task.ApprovalState != "recommended" {
		t.Fatal("expected a recommendation")
	}
	a.mu.Lock()
	prompt, ok := a.approvalAuthorizationLocked(task)
	if !ok {
		a.mu.Unlock()
		t.Fatal("missing intent")
	}
	binding := fileReviewBinding{at: task.ApprovalReviews[0].At, intent: approvalFingerprint(prompt), revision: a.wsRevision}
	task.Steers = append(task.Steers, SteerMsg{Content: "不要保存文件", At: time.Now().UTC().Format(time.RFC3339Nano)})
	a.mu.Unlock()
	a.applyRecommendedFiles(s.ID, task.ID, task.approvalGeneration, binding)
	if task.Applied || task.ApprovalState != "manual" || task.ApprovalDeadline != "" {
		t.Fatalf("stale intent state %s", task.ApprovalState)
	}
	if _, err := os.Stat(filepath.Join(docs, "report.md")); !os.IsNotExist(err) {
		t.Fatal("stale write")
	}
}

func TestApprovalFlowDirectDocumentRequest(t *testing.T) {
	files := []Change{{Source: systemDocsSource, Path: "报告.md", Content: "# Title"}}
	for _, prompt := range []string{"你好", "请检查报告.md", "不要在自动系统文档新建报告.md", "在自动系统文档新建其他报告.md", "在自动系统文档新建报告.md\n用户插话：先等等"} {
		if directlyRequestedDocument(prompt, files) {
			t.Fatalf("approval bypass: %q", prompt)
		}
	}
	if !directlyRequestedDocument("请在自动系统文档中新建 报告.md。", files) {
		t.Fatal("explicit request needs no extra model call")
	}
	if directlyRequestedDocument("请在自动系统文档中新建 报告.md。", append(files, files...)) {
		t.Fatal("unexpected second proposal")
	}
}

func TestApprovalFlowStaleStateDoesNotHideClarification(t *testing.T) {
	task := &Task{Status: "awaiting_clarification", ApprovalState: "approved", PendingQuestion: []byte(`{"question":"Which document?"}`)}
	if backgroundApproval(task) {
		t.Fatal("ordinary clarification hidden")
	}
}
