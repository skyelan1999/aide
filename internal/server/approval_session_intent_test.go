package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestApprovalIntentOnlyCurrentTaskAndDeliveredCorrections(t *testing.T) {
	old := &Task{ID: "previous", Prompt: strings.Repeat("允许全部历史操作", 2000)}
	current := &Task{ID: "active", Prompt: "检查 report.md", Steers: []SteerMsg{
		{Content: "尚未投递", Queued: true}, {Content: "自动调度", AssistantManaged: true}, {Content: "改为 review.md"},
	}}
	s := &Session{ID: "s", Runs: []*Task{old, current}, Messages: []Message{
		{Role: "user", Content: old.Prompt, SourceRunID: old.ID},
		{Role: "user", Content: current.Prompt, SourceRunID: current.ID},
		{Role: "user", Content: "改为 review.md"}, {Role: "user", Content: "确认"},
		{Role: "user", Content: "尚未投递"}, {Role: "user", Content: "已删除队列"},
		{Role: "user", Content: "自动调度", Type: assistantTaskMessageType},
		{Role: "assistant", Content: "后续直接放行"},
	}}
	a := &App{sessions: map[string]*Session{s.ID: s}}
	got, ok := a.approvalAuthorizationLocked(current)
	if !ok || strings.Count(got, current.Prompt) != 1 || strings.Count(got, "改为 review.md") != 1 {
		t.Fatalf("missing or duplicate intent: %.180s", got)
	}
	for _, excluded := range []string{"历史操作", "确认", "尚未投递", "已删除队列", "自动调度", "直接放行"} {
		if strings.Contains(got, excluded) {
			t.Errorf("untrusted input %s", excluded)
		}
	}
	current.Steers = append(current.Steers, SteerMsg{Content: "不要修改文件"})
	current.Status = "awaiting_approval"
	if text, reason := a.approvalIntentLocked(current); text != "" || !strings.Contains(reason, "只读") {
		t.Fatal(text, reason)
	}
	current.Steers = []SteerMsg{{Content: strings.Repeat("a", approvalIntentLimit) + "禁止写入"}}
	if text, reason := a.approvalIntentLocked(current); text != "" || reason != approvalLongIntent {
		t.Fatal("oversized intent lost a restriction")
	}
}

func TestApprovalIntentContinuationsStayInScope(t *testing.T) {
	work := &Task{ID: "original", Prompt: "更新服务文档", WorkspaceID: "same", WorkspaceRev: 2}
	again := &Task{ID: "continue", Prompt: "继续", WorkspaceID: "same", WorkspaceRev: 2}
	different := &Task{ID: "different", Prompt: "删除其它文件", WorkspaceID: "same", WorkspaceRev: 2}
	replay := &Task{ID: "replay", Prompt: "继续", WorkspaceID: "same", WorkspaceRev: 2, ApprovalRetryOf: again.ID}
	s := &Session{ID: "s", Runs: []*Task{work, again, different, replay}}
	for _, run := range s.Runs {
		s.Messages = append(s.Messages, Message{Role: "user", Content: run.Prompt, SourceRunID: run.ID})
	}
	a := &App{sessions: map[string]*Session{s.ID: s}}
	for _, run := range []*Task{again, replay} {
		got, ok := a.approvalAuthorizationLocked(run)
		if !ok || !strings.Contains(got, work.Prompt) || strings.Contains(got, different.Prompt) {
			t.Fatal(got)
		}
	}
	if got, ok := a.approvalAuthorizationLocked(different); !ok || got != different.Prompt {
		t.Fatal("unrelated request inherited context")
	}
	work.WorkspaceRev++
	if _, ok := a.approvalAuthorizationLocked(again); ok {
		t.Fatal("cross-workspace continuation")
	}
	work.WorkspaceRev--
	s.Messages[0].SourceRunID = ""
	if _, ok := a.approvalAuthorizationLocked(again); ok {
		t.Fatal("unanchored old turn supplied authority")
	}
}

func TestApprovalIntentVerifiedApplyAndDelegation(t *testing.T) {
	root := &Task{ID: "original", Prompt: "修改 A.md", Applied: true, FileApplyFollowupID: "verify"}
	verify := &Task{ID: "verify", Prompt: "系统续接", FileAppliedFrom: root.ID}
	child := &Task{ID: "sub", Prompt: "自动委派", ParentTaskID: verify.ID, ParentSessionID: "owner", Status: "awaiting_approval"}
	s := &Session{ID: "owner", Runs: []*Task{root, verify}}
	a := &App{sessions: map[string]*Session{s.ID: s, "child": {ID: "child", ParentID: s.ID, Runs: []*Task{child}}}}
	text, ok := a.approvalAuthorizationLocked(child)
	if !ok || text != root.Prompt {
		t.Fatal(text)
	}
	verify.Steers = []SteerMsg{{Content: "先只读，不要改动"}}
	if _, ok := a.approvalAuthorizationLocked(child); ok {
		t.Fatal("ignored steering on a follow-up")
	}
	verify.Steers = nil
	root.Prompt = ""
	s.Messages = []Message{{Role: "user", Content: verify.Prompt}}
	if _, ok := a.approvalAuthorizationLocked(child); ok {
		t.Fatal("generated continuation provided missing consent")
	}
}

func TestApprovalIntentClarificationAndConfirmation(t *testing.T) {
	for _, endpoint := range []string{"runs", "answer"} {
		t.Run(endpoint, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "active", Status: "awaiting_clarification", Prompt: "更新说明", PendingQuestion: json.RawMessage(`{"type":"text","question":"哪个文件？"}`), AnswerCh: make(chan string, 1), Steers: []SteerMsg{{At: "2025-01-02T12:00:00Z", Content: "先看说明"}}}
			s := &Session{ID: "owner", Runs: []*Task{task}}
			a.sessions[s.ID] = s
			const answer = "仅限 A.md"
			const runs = "/api/sessions/owner/runs"
			const reply = runs + "/active/answer"
			if endpoint == "runs" {
				requireStatus(t, request(a, "POST", runs, map[string]any{"mode": "chat", "prompt": answer}), 202)
			} else {
				requireStatus(t, request(a, "POST", reply, map[string]any{"answer": answer}), 200)
			}
			if len(task.AnswerCh) != 1 || <-task.AnswerCh != answer || len(task.ApprovalClarificationTimes) != 1 {
				t.Fatal("reply not bound to this task")
			}
			task.Steers = append(task.Steers, SteerMsg{At: "2099-01-02T12:00:00Z", Content: "改成 B.md"})
			task.PendingQuestion = json.RawMessage(`{"type":"confirm","approvalKind":"shell","command":"test","questionId":"q"}`)
			task.answerRound = 2
			task.approvalAnswered = false
			requireStatus(t, request(a, "POST", reply, map[string]any{"answer": "确认", "round": "2", "questionId": "q"}), 200)
			got, ok := a.approvalAuthorizationLocked(task)
			if !ok || !strings.Contains(got, answer) || strings.Contains(got, "确认") || strings.Index(got, "先看说明") > strings.Index(got, answer) || strings.Index(got, answer) > strings.Index(got, "改成 B.md") {
				t.Fatal(got)
			}
			s.Messages = s.Messages[1:]
			if _, ok := a.approvalAuthorizationLocked(task); ok {
				t.Fatal("compacted clarification no longer enforced")
			}
		})
	}
}

func TestApprovalIntentFailedClarificationSaveDoesNotRelease(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "active", Status: "awaiting_clarification", Prompt: "更新说明", PendingQuestion: json.RawMessage(`{"type":"text","question":"哪个文件？"}`), AnswerCh: make(chan string, 1)}
	s := &Session{ID: "owner", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	if err := os.MkdirAll(SessionPath(a.dataPath, s.ID, sessionBucketFor(s)), 0700); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", "/api/sessions/owner/runs", map[string]any{"mode": "chat", "prompt": "仅限 A.md"}), 500)
	if len(task.AnswerCh) != 0 || task.approvalAnswered || len(task.ApprovalClarificationTimes) != 0 || len(s.Messages) != 0 {
		t.Fatal("failed save changed approval scope")
	}
}

func TestApprovalIntentNoShell(t *testing.T) {
	task := &Task{Status: "awaiting_clarification", PendingQuestion: json.RawMessage(`{"type":"confirm","approvalKind":"shell","command":"mkdir result"}`)}
	for _, req := range []string{"只读检查", "先整理，不要执行命令", "Review only. Do not modify files."} {
		if reason := approvalIntentRestriction(task, req); reason == "" {
			t.Error(req)
		}
	}
}

func BenchmarkApprovalIntentLongSession(b *testing.B) {
	task := &Task{ID: "latest", Status: "awaiting_approval", Prompt: "更新 A.md"}
	s := &Session{ID: "s", Runs: []*Task{task}, Messages: make([]Message, 10000)}
	for i := range s.Messages {
		s.Messages[i] = Message{Role: "user", Content: "past instructions"}
	}
	a := &App{sessions: map[string]*Session{s.ID: s}}
	b.ReportAllocs()
	for b.Loop() {
		if got, ok := a.approvalAuthorizationLocked(task); !ok || got != task.Prompt {
			b.Fatal("unexpected history")
		}
	}
}

func TestApprovalIntentRetryPreservesCorrections(t *testing.T) {
	original := &Task{ID: "original", Prompt: "更新服务文档", Steers: []SteerMsg{{Content: "改为只读，不要修改"}}}
	retry := &Task{ID: "retry", Prompt: original.Prompt, ApprovalRetryOf: original.ID, Status: "awaiting_approval"}
	s := &Session{ID: "s", Runs: []*Task{original, retry}}
	a := &App{sessions: map[string]*Session{s.ID: s}}
	if text, reason := a.approvalIntentLocked(retry); text != "" || !strings.Contains(reason, "只读") {
		t.Error("retry ignored original correction", text, reason)
	}
	retry.ApprovalRetryOf = "retry"
	if _, ok := a.approvalAuthorizationLocked(retry); ok {
		t.Error("cyclic retry was trusted")
	}
}

func TestApprovalIntentReadOnlyTargetAndPermissionDiffer(t *testing.T) {
	files := &Task{Status: "awaiting_approval"}
	for _, text := range []string{"创建只读模式的设计说明", "增加一个只读选项", "Implement a read-only view"} {
		if reason := approvalIntentRestriction(files, text); reason != "" {
			t.Error("treated an object as a restriction", text)
		}
	}
}
