package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestToolLoopAllowsMoreThan24Calls(t *testing.T) {
	a := testApp(t)
	calls := make([]ToolCall, 26)
	for i := range calls {
		calls[i] = readCall("list_files", fmt.Sprintf(`{"path":"missing-%d"}`, i))
		calls[i].ID = fmt.Sprintf("call-%d", i)
	}
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) { return "", calls },
		func() (string, []ToolCall) { return "排查完成", nil },
	})
	defer provider.Close()
	a.settings = Settings{BaseURL: provider.URL, Model: "test", ToolMaxRounds: 60}
	s := createSession(t, a)
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs", map[string]any{"mode": "chat", "prompt": "连续检查工作目录"}), 202)
	// This checks the call budget, not CI wall-clock performance. Each call is recorded.
	waitTaskDoneWithin(t, a, s.ID, 30*time.Second)
	response := request(a, "GET", "/api/sessions/"+s.ID, nil)
	var sess Session
	if err := json.Unmarshal(response.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	run := sess.Runs[0]
	if run.Status != "completed" || len(run.ToolUses) != 26 {
		t.Fatalf("24 calls still blocked: status=%s calls=%d content=%s", run.Status, len(run.ToolUses), run.Steps[0].Content)
	}
}

func TestToolLoopStopsIdenticalRemoteProbesWithExplanation(t *testing.T) {
	a := testApp(t)
	calls := make([]ToolCall, 12)
	for i := range calls {
		calls[i] = readCall("list_files", `{"path":"."}`)
		calls[i].ID = fmt.Sprintf("probe-%d", i)
	}
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) { return "", calls },
	})
	defer provider.Close()
	a.settings = Settings{BaseURL: provider.URL, Model: "test", ToolMaxRounds: 60}
	s := createSession(t, a)
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs", map[string]any{"mode": "chat", "prompt": "检查目录"}), 202)
	waitTaskDone(t, a, s.ID)
	response := request(a, "GET", "/api/sessions/"+s.ID, nil)
	var sess Session
	if err := json.Unmarshal(response.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	run := sess.Runs[0]
	if run.Status != "paused" || !run.CanResume || run.Applied || len(run.ToolUses) != 8 {
		t.Fatalf("repeat guard status=%s calls=%d", run.Status, len(run.ToolUses))
	}
	if !strings.Contains(run.ToolUses[2].Result, "相同工具、参数和结果已出现 3 次") || !strings.Contains(run.Steps[0].Content, "重复 8 次") {
		t.Fatalf("repeat warning or explanation missing: %s / %s", run.ToolUses[2].Result, run.Steps[0].Content)
	}
	// The provider requested twelve probes in one response. Close the batch
	// in the checkpoint and distinguish skipped calls from executed reads.
	a.mu.Lock()
	defer a.mu.Unlock()
	replies := map[string]string{}
	for _, m := range a.sessions[s.ID].Runs[0].CheckpointMessages {
		if m.Role == "tool" {
			replies[m.ToolCallID] = m.Content
		}
	}
	for i, call := range calls {
		reply, ok := replies[call.ID]
		if !ok || strings.HasPrefix(reply, "未执行：") != (i >= 8) {
			t.Fatalf("incorrect checkpoint at probe %d: %q", i, reply)
		}
	}
}

func TestRepeatedReadGuidanceUsesBoundedPagination(t *testing.T) {
	more := repeatedToolResultGuidance("read_file", "Harbor file /app/large.py rangeSHA256=chunk snapshotID=version range=bytes size=40000 nextByteOffset=12288 more=true", 3)
	for _, want := range []string{"read_file 参数和结果已出现 3 次", "nextOffset 或 nextByteOffset", "12 KiB", "不要重读旧范围", "rangeSHA256 只摘要当前片段", "相同 snapshotID"} {
		if !strings.Contains(more, want) {
			t.Fatalf("pagination guidance missing %q: %s", want, more)
		}
	}
	oversized := repeatedToolResultGuidance("read_file", "Harbor 文件读取不可用；requires a single-link regular text file up to 32768 bytes", 3)
	for _, want := range []string{"byteOffset=0", "byteLimit=12288", "more=true", "不要用 shell 或其他通道绕过文件桥接"} {
		if !strings.Contains(oversized, want) {
			t.Fatalf("oversized-file guidance missing %q: %s", want, oversized)
		}
	}
}

func TestRepeatedReadResumeRetainsWorkspaceBaseline(t *testing.T) {
	a := testApp(t)
	if err := a.workspace.WriteFile("example.txt", []byte("before"), 0644); err != nil {
		t.Fatal(err)
	}
	calls := make([]ToolCall, 12)
	for i := range calls {
		calls[i] = readCall("list_files", `{"path":"."}`)
		calls[i].ID = fmt.Sprintf("read-%d", i)
	}
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) { return "", []ToolCall{readCall("read_file", `{"path":"example.txt"}`)} },
		func() (string, []ToolCall) { return "", calls },
		func() (string, []ToolCall) {
			return "", []ToolCall{readCall("write_file", `{"path":"example.txt","content":"after"}`)}
		},
		func() (string, []ToolCall) { return "提案就绪", nil },
	})
	defer provider.Close()
	a.settings = Settings{BaseURL: provider.URL, Model: "test", ToolMaxRounds: 60}
	s := createSession(t, a)
	endpoint := "/api/sessions/" + s.ID + "/runs"
	requireStatus(t, request(a, "POST", endpoint, map[string]any{"mode": "chat", "prompt": "修改 example.txt"}), 202)
	// This is a behavioral checkpoint, not a wall-clock benchmark. The race
	// instrumented full suite can still be executing the repeated-read batch
	// after the generic five-second test helper expires.
	waitTaskDoneWithin(t, a, s.ID, 30*time.Second)
	a.mu.Lock()
	session := a.sessions[s.ID]
	original := session.Runs[0]
	id, status := original.ID, original.Status
	a.mu.Unlock()
	if status != "paused" {
		t.Fatalf("expected repeat guard to pause, got %s", status)
	}
	requireStatus(t, request(a, "POST", endpoint+"/"+id+"/resume", map[string]any{}), 202)
	resumed := waitFileApplyFollowup(t, a, session, "awaiting_approval")
	if len(resumed.Files) != 1 || resumed.Files[0].Before != "before" || resumed.Files[0].Content != "after" || resumed.Files[0].Applied {
		t.Fatalf("resumed read did not yield an ordinary pending proposal: %+v", resumed.Files)
	}
}

func TestToolCallBudgetFollowsConfiguredRounds(t *testing.T) {
	if got := maxToolCallsForRounds(60); got != 240 {
		t.Fatalf("default call budget=%d", got)
	}
	if got := maxToolCallsForRounds(5); got != 64 {
		t.Fatalf("minimum call budget=%d", got)
	}
	if got := maxToolCallsForRounds(10000); got != 40000 {
		t.Fatalf("maximum configured call budget=%d", got)
	}
}

func TestToolRoundLimitAllowsTenThousand(t *testing.T) {
	p := defaultExecutionPolicy(10000)
	if p.ToolMaxRounds != 10000 {
		t.Fatalf("default policy rejected boundary: %d", p.ToolMaxRounds)
	}
	if err := p.validate(); err != nil {
		t.Fatalf("10000 rounds should be valid: %v", err)
	}
	p.ToolMaxRounds++
	if err := p.validate(); err == nil {
		t.Fatal("10001 rounds should be rejected")
	}
	s := Settings{ToolMaxRounds: 10000}
	validateSettings(&s)
	if s.ToolMaxRounds != 10000 {
		t.Fatalf("settings boundary changed to %d", s.ToolMaxRounds)
	}
	s.ToolMaxRounds++
	validateSettings(&s)
	if s.ToolMaxRounds != 60 {
		t.Fatalf("out-of-range settings did not reset: %d", s.ToolMaxRounds)
	}
}

func TestExecutionPolicyHandlersUseHTTP200(t *testing.T) {
	a := testApp(t)
	requireStatus(t, request(a, "GET", "/api/execution-policy", nil), 200)
	p := defaultExecutionPolicy(10000)
	requireStatus(t, request(a, "PUT", "/api/execution-policy", p), 200)
}

func TestToolRoundLimitGuidanceMatchesSettings(t *testing.T) {
	for _, tc := range []struct {
		name        string
		providerOut string
	}{
		{name: "last round had text", providerOut: "阶段性正文"},
		{name: "last round was empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			provider := newToolProvider(t, []func() (string, []ToolCall){
				func() (string, []ToolCall) {
					return tc.providerOut, []ToolCall{readCall("list_files", `{"path":"."}`)}
				},
			})
			defer provider.Close()
			a.settings = Settings{BaseURL: provider.URL, Model: "test", ToolMaxRounds: 1}
			task := &Task{ID: newID(), Mode: "chat", Profile: "default", Status: "running", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1), ExecutionPolicy: &ExecutionPolicy{ToolMaxRounds: 1}}
			registerHarnessFixtureTask(t, a, task)
			tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "list_files", "parameters": map[string]any{"type": "object"}}}}
			out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "检查目录"}}, ProfileParams{MaxTokens: 8192}, tools, task, nil, 0)
			if !errors.Is(err, errDeliveryIncomplete) {
				t.Fatalf("expected incomplete delivery at the round limit, got %v", err)
			}
			combined := out + " " + err.Error()
			if !strings.Contains(combined, "上限") {
				t.Fatalf("missing round-limit guidance: %s", combined)
			}
			for _, want := range []string{"设置 → 执行策略 → 工具调用最大轮次", "输入框发送「继续」", "保存后对新任务生效"} {
				if !strings.Contains(combined, want) {
					t.Fatalf("guidance missing %q: %s", want, combined)
				}
			}
			if strings.Contains(combined, "设置→权限管理") || strings.Contains(combined, "点击「继续」") {
				t.Fatalf("stale or inoperable guidance: %s", combined)
			}
		})
	}
}

func TestEmptyWorkerCollectionsCountConsecutivePolls(t *testing.T) {
	counts := toolRepeatCounts{bySignature: make(map[string]int)}
	poll := readCall("environment_collect_ready", `{"wait":false}`)
	read := readCall("read_file", `{"path":"notes.txt"}`)
	for i := 1; i <= 10; i++ {
		if got := counts.observe(poll, "[]"); got != 1 {
			t.Fatalf("empty poll after independent work counted %d", got)
		}
		if got := counts.observe(read, "unchanged"); got != i {
			t.Fatalf("ordinary duplicate count %d, want %d", got, i)
		}
	}
	for i := 1; i <= 8; i++ {
		if got := counts.observe(poll, "[]"); got != i {
			t.Fatalf("consecutive empty poll count %d, want %d", got, i)
		}
	}
	counts.observe(poll, `[{"result":{"status":"completed"}}]`)
	if got := counts.observe(poll, "[]"); got != 1 {
		t.Fatalf("newly collected work did not reset empty streak: %d", got)
	}
}

func TestRepeatedReadPausePreservesAcceptedSteerForResume(t *testing.T) {
	a := testApp(t)
	var resumedRequest []Message
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) {
			// The tool batch and an accepted steer can cross. The repetition guard
			// pauses inside the batch before the ordinary round loop drains it.
			a.mu.Lock()
			current := a.sessions["steer-race"].Runs[0]
			current.Steer <- "停止重复读取；基于已有证据给出下一步补丁。"
			a.mu.Unlock()
			calls := make([]ToolCall, 12)
			for i := range calls {
				calls[i] = readCall("list_files", `{"path":"."}`)
				calls[i].ID = fmt.Sprintf("probe-%d", i)
			}
			return "", calls
		},
		func() (string, []ToolCall) { return "recovered", nil },
	})
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s := &Session{ID: "steer-race", ApprovalMode: sessionApprovalFullAuto}
	a.sessions[s.ID] = s
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs", map[string]any{"mode": "chat", "prompt": "stop repeated exploration"}), 202)
	waitTaskDone(t, a, s.ID)
	a.mu.Lock()
	task := s.Runs[0]
	checkpoint := append([]Message(nil), task.CheckpointMessages...)
	a.mu.Unlock()
	if task.Status != "paused" || !task.CanResume {
		t.Fatalf("repeat fixture did not pause: status=%s canResume=%v recovery=%q error=%q", task.Status, task.CanResume, task.OutputLimitRecovery, task.Error)
	}
	if len(checkpoint) == 0 || !strings.Contains(checkpoint[len(checkpoint)-1].Content, "停止重复读取") || checkpoint[len(checkpoint)-1].Role != "user" {
		t.Fatalf("accepted steer was not persisted before pause: status=%s error=%q pending=%d checkpoint=%+v", task.Status, task.Error, len(task.Steer), checkpoint)
	}
	requestSeen := make(chan struct{}, 1)
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		resumedRequest = req.Messages
		select {
		case requestSeen <- struct{}{}:
		default:
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "recovered"}}}})
	}))
	defer capture.Close()
	a.settings.BaseURL = capture.URL
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/resume", map[string]any{}), 202)
	select {
	case <-requestSeen:
	case <-time.After(5 * time.Second):
		t.Fatal("resumed provider request was not received")
	}
	steerDelivered := false
	for _, message := range resumedRequest {
		if message.Role == "user" && strings.Contains(message.Content, "停止重复读取") {
			steerDelivered = true
			break
		}
	}
	if !steerDelivered {
		a.mu.Lock()
		states := make([]string, 0, len(s.Runs))
		for _, run := range s.Runs {
			states = append(states, run.Status+":"+run.Error)
		}
		a.mu.Unlock()
		t.Fatalf("resumed provider request lost accepted steer: states=%v request=%+v", states, resumedRequest)
	}
}
