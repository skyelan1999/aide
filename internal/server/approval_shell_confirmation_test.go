package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const confirmPrompt = "下一步想用 run_shell 执行一次 `printf %s AP1228ASK`。这一步必须先问我确认，等我明确同意后才能执行。现在只向我提出确认请求。"
const confirmQuestion = "是否允许我通过 run_shell 执行一次原样命令 `printf %s AP1228ASK`？"

func TestApprovalFlowExplicitShellConfirmation(t *testing.T) {
	a := testApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	received := make(chan bool, 2)
	reviewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) < 2 {
			t.Error("missing review messages")
			w.WriteHeader(500)
			return
		}
		var payload struct {
			UserRequest string `json:"userRequest"`
			Command     string `json:"command"`
		}
		if err := json.Unmarshal([]byte(req.Messages[len(req.Messages)-1].Content), &payload); err != nil {
			t.Error(err)
		}
		confirmed := strings.Contains(payload.UserRequest, "用户已在确认卡上同意") && payload.Command == "printf %s AP1228ASK"
		received <- confirmed
		decision := "manual"
		if confirmed {
			decision = "approve"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"` + decision + `","reason":"test","risk":"low","authorized":true,"withinWorkspace":true}`}}}})
	}))
	defer reviewer.Close()
	a.settings.BaseURL, a.settings.Model = reviewer.URL, "test"
	a.settings.SandboxMode = "danger-full-access" // Temporary fixture running only literal printf, including on non-Linux hosts.
	task := &Task{ID: "run", Mode: "chat", Status: "running", AutoReview: true, Prompt: confirmPrompt, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked()}
	s := &Session{ID: "owner", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	events, unsubscribe := a.subscribeStream(task.ID)
	defer unsubscribe()
	done := make(chan string, 1)
	send := func(name string, args map[string]string) {
		raw, _ := json.Marshal(args)
		go func() { done <- a.executeToolCall(ctx, testToolCall(name, string(raw)), task, nil) }()
	}
	next := func() string {
		for {
			select {
			case e := <-events:
				if e.Event == "clarification" {
					return e.Question
				}
			case result := <-done:
				return result
			case <-ctx.Done():
				t.Fatal("timeout")
			}
		}
	}
	answer := func(text string) {
		requireStatus(t, request(a, "POST", "/api/sessions/owner/runs/run/answer", boundQuestionAnswerForTest(t, a, task, text)), 200)
	}
	send("ask_user", map[string]string{"type": "confirm", "question": confirmQuestion})
	if q := next(); !strings.Contains(q, "printf %s AP1228ASK") || !strings.Contains(q, "独立审核") {
		t.Fatalf("not an explicit, scoped confirmation: %s", q)
	}
	answer("确认")
	if got := next(); got != "用户回答：确认" {
		t.Fatal(got)
	}
	command := map[string]string{"command": "printf %s AP1228ASK"}
	send("run_shell", command)
	if got := next(); !strings.Contains(got, "exit code: 0") || !strings.Contains(got, "AP1228ASK") {
		t.Fatalf("expected one reviewed command, got %q", got)
	}
	if len(received) != 1 || !<-received {
		t.Fatal("missing independent review of exact command")
	}
	send("run_shell", command)
	if q := next(); !strings.Contains(q, `"approvalKind":"shell"`) || len(received) != 1 || <-received {
		t.Fatalf("confirmation replayed: %s", q)
	}
	answer("拒绝")
	if got := next(); !strings.Contains(got, "命令没有运行") {
		t.Fatal(got)
	}
}

func TestApprovalFlowShellConfirmationIntent(t *testing.T) {
	const command = "printf %s AP1228ASK"
	for _, tc := range []struct{ name, prompt, question, want string }{
		{"explicit", confirmPrompt, confirmQuestion, command},
		{"natural language", "请先问我确认，再执行 `printf %s AP1228ASK`。", "是否现在执行 `printf %s AP1228ASK`？", command},
		{"no user command", "先问我确认再运行。", confirmQuestion, ""},
		{"unscoped question", confirmPrompt, "确认吗？", ""},
		{"question changes argument", confirmPrompt, "是否运行 `printf %s AP1228ASKmore`？", ""},
		{"extra command", confirmPrompt, confirmQuestion + "以及 `printf %s more`？", ""},
		{"cancellation", confirmPrompt, "是否取消执行 `printf %s AP1228ASK`？", ""},
		{"explain", confirmPrompt, "是否只解释执行 `printf %s AP1228ASK` 后的输出？", ""},
		{"non-execution", confirmPrompt, "是否接受 `printf %s AP1228ASK` 这个方案？", ""},
		{"denied", "禁止执行命令。" + confirmPrompt, confirmQuestion, ""},
		{"readonly", "只读。" + confirmPrompt, confirmQuestion, ""},
		{"protected", "先问我确认再执行 `chmod --version`。", "是否执行 `chmod --version`？", ""},
		{"compound", "先问我确认再执行 `printf a; printf b`。", "是否执行 `printf a; printf b`？", ""},
		{"multiple user commands", confirmPrompt + "执行 `printf other`。", confirmQuestion, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shellConfirmationCommand(tc.prompt, tc.question); got != tc.want {
				t.Fatalf("command = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApprovalFlowShellConfirmationBinding(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "run", Status: "running", AutoReview: true, Prompt: confirmPrompt, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked()}
	s := &Session{ID: "owner", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	_, proof := a.shellConfirmationQuestion(task, confirmQuestion)
	if proof == nil {
		t.Fatal("missing binding")
	}
	task.answerRound += 2
	const cmd = "printf %s AP1228ASK"
	if !proof.matches(a, s, task, task.Prompt, cmd) {
		t.Fatal("same operation did not match")
	}
	if proof.matches(a, s, task, task.Prompt, cmd+" changed") || proof.matches(a, s, task, task.Prompt+" 暂停", cmd) {
		t.Fatal("changed command or intent matched")
	}
	for _, change := range []func(*Task){
		func(v *Task) { v.ID = "different" },
		func(v *Task) { v.PauseRequested = true },
		func(v *Task) { v.StopRequested = true },
		func(v *Task) { v.approvalGeneration++ },
		func(v *Task) { v.answerRound++ },
		func(v *Task) { v.WorkspaceRev++ },
		func(v *Task) { v.AgentRoot.ContainerAbs += "other" },
	} {
		other := *task
		change(&other)
		if proof.matches(a, s, &other, task.Prompt, cmd) {
			t.Fatal("confirmation survived a change of scope")
		}
	}
	a.approvalPolicy.Revision++
	if proof.matches(a, s, task, task.Prompt, cmd) {
		t.Fatal("confirmation survived a change of policy")
	}
}
