package server

import (
	"encoding/json"
	"fmt"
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

func TestToolCallBudgetFollowsConfiguredRounds(t *testing.T) {
	if got := maxToolCallsForRounds(60); got != 240 {
		t.Fatalf("default call budget=%d", got)
	}
	if got := maxToolCallsForRounds(5); got != 64 {
		t.Fatalf("minimum call budget=%d", got)
	}
	if got := maxToolCallsForRounds(200); got != 800 {
		t.Fatalf("maximum configured call budget=%d", got)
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
