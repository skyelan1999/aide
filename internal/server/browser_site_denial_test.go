package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBrowserReadDeclinedOncePerURL(t *testing.T) {
	a := testApp(t)
	task := planTask(a, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	args := map[string]any{"url": "https://example.org/item?id=1"}
	done := make(chan string, 1)
	go func() {
		_, denial := a.browserReadApproval(ctx, task, args)
		done <- denial
	}()
	planAwait(t, "browser-site approval", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return task.Status == "awaiting_clarification" && task.AnswerCh != nil
	})
	requireStatus(t, request(a, "POST", "/api/sessions/plan-session/runs/"+task.ID+"/answer", boundQuestionAnswerForTest(t, a, task, "拒绝")), 200)
	if denial := <-done; !strings.Contains(denial, "拒绝") {
		t.Fatalf("no explicit refusal: %q", denial)
	}
	got, denial := a.browserReadApproval(ctx, task, args)
	if !strings.Contains(denial, "未再次申请") || got.Value(browserReadApprovalKey{}) != nil || task.answerRound != 1 {
		t.Fatalf("repeated approval after refusal: %q round %d", denial, task.answerRound)
	}
	// A subsequent explicit host grant must take precedence over a past denial.
	a.mu.Lock()
	a.pluginRegistry.Plugins = []PluginManifest{{ID: "browser-control", Enabled: true, Settings: map[string]any{"allowedHosts": []string{"example.org"}}}}
	a.mu.Unlock()
	got, denial = a.browserReadApproval(ctx, task, args)
	if denial != "" || got.Value(browserReadApprovalKey{}) != nil || task.answerRound != 1 {
		t.Fatalf("host grant ignored: %q", denial)
	}
}

func TestBrowserReadDeclinedAssistedCooldown(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	reviewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decision := "approve"
		if calls.Add(1) == 1 {
			decision = "manual"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"` + decision + `","risk":"low","authorized":true,"reason":"审核结果"}`}}}})
	}))
	defer reviewer.Close()
	a.settings.BaseURL, a.settings.Model = reviewer.URL, "test"
	task := planTask(a, 1)
	task.Prompt = "读取 example.org 的公开资料"
	a.sessions["plan-session"].ApprovalMode = sessionApprovalAssistedAuto
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	args := map[string]any{"url": "https://example.org/page"}
	for i := 0; i < 2; i++ {
		checked, denial := a.browserReadApproval(ctx, task, args)
		if denial == "" || checked.Value(browserReadApprovalKey{}) != nil || calls.Load() != 1 {
			t.Fatalf("attempt %d: denial=%q calls=%d", i, denial, calls.Load())
		}
	}
	a.mu.Lock()
	task.ApprovalReviews[0].At = time.Now().Add(-3 * time.Minute).UTC().Format(time.RFC3339Nano)
	a.mu.Unlock()
	for i := int32(2); i <= 3; i++ {
		checked, denial := a.browserReadApproval(ctx, task, args)
		if denial != "" || checked.Value(browserReadApprovalKey{}) != args["url"] || calls.Load() != i {
			t.Fatalf("approval must remain one-shot: %q calls=%d", denial, calls.Load())
		}
	}
}

func TestBrowserReadDeclinedScope(t *testing.T) {
	a := testApp(t)
	task := planTask(a, 1)
	a.mu.Lock()
	defer a.mu.Unlock()
	const target = "https://example.org/item?id=1"
	old := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	rec := ApprovalReview{Kind: "browser-site", Workspace: task.WorkspaceID, Root: task.AgentRoot, Status: "declined", Source: "human", At: old,
		Command: `{"approvalKind":"browser-site","url":"https://example.org/item?id=1"}`}
	task.ApprovalReviews = []ApprovalReview{rec}
	if !a.browserReadDeclinedLocked(task, target) || a.browserReadDeclinedLocked(task, target+"2") ||
		a.browserReadDeclinedLocked(&Task{ID: "other", WorkspaceID: task.WorkspaceID}, target) {
		t.Fatal("denial must be bound to exactly one URL and run")
	}
	for _, change := range []func(*Task){
		func(v *Task) { v.Created = nowRFC3339() },
		func(v *Task) { v.WorkspaceID = "elsewhere" },
		func(v *Task) { v.AgentRoot.ID = "elsewhere" },
		func(v *Task) { v.Steers = []SteerMsg{{At: nowRFC3339()}} },
		func(v *Task) { v.ApprovalClarificationTimes = []string{nowRFC3339()} },
	} {
		v := &Task{WorkspaceID: task.WorkspaceID, AgentRoot: task.AgentRoot, ApprovalReviews: []ApprovalReview{rec}}
		change(v)
		if a.browserReadDeclinedLocked(v, target) {
			t.Fatal("denial outlived its scope")
		}
	}
	for _, status := range []string{"confirmed", "approved", "manual", "aborted", "reviewing"} {
		newer := rec
		newer.Status = status
		task.ApprovalReviews = []ApprovalReview{rec, newer}
		if a.browserReadDeclinedLocked(task, target) {
			t.Fatalf("superseded denial after %s", status)
		}
	}
}
