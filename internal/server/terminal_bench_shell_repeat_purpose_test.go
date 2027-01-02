package server

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestTerminalBenchShellRepeatIgnoresApprovalPurpose(t *testing.T) {
	global := toolRepeatCounts{bySignature: make(map[string]int)}
	var scoped terminalBenchToolRepeats
	for i := 1; i <= 8; i++ {
		args, err := json.Marshal(map[string]any{
			"command":    "pwd; stat -c '%F %n' /app/input.txt",
			"timeoutSec": 120,
			"approvalPurpose": map[string]string{
				"goal": fmt.Sprintf("Inspect input %d", i), "reason": "Check the input metadata",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		call := readCall("run_shell", string(args))
		result := "exit code: 0\n/app\nregular file /app/input.txt"
		if got := scoped.observe(call, result, true, global.observe(call, result)); got != i {
			t.Fatalf("same shell action with a changed approval purpose: got %d, want %d", got, i)
		}
	}
}

func TestTerminalBenchShellRepeatKeepsExecutionAndReceiptDistinct(t *testing.T) {
	global := toolRepeatCounts{bySignature: make(map[string]int)}
	var scoped terminalBenchToolRepeats
	observe := func(args, result string) int {
		call := readCall("run_shell", args)
		return scoped.observe(call, result, true, global.observe(call, result))
	}
	first := "{\"command\":\"pwd\",\"timeoutSec\":120,\"approvalPurpose\":{\"goal\":\"Inspect\"}}"
	if got := observe(first, "exit code: 0\n/app"); got != 1 {
		t.Fatal(got)
	}
	for _, tc := range []struct{ args, result string }{
		{"{\"command\":\"ls\",\"timeoutSec\":120}", "exit code: 0\n/app"},
		{"{\"command\":\"pwd\",\"timeoutSec\":60}", "exit code: 0\n/app"},
		{first, "exit code: 0\n/other"},
	} {
		if got := observe(tc.args, tc.result); got != 1 {
			t.Fatalf("distinct action or receipt counted %d, want 1", got)
		}
	}
}

func TestTerminalBenchShellRepeatTracksVerifiedInputs(t *testing.T) {
	var scoped terminalBenchToolRepeats
	global := toolRepeatCounts{bySignature: make(map[string]int)}
	observe := func(call ToolCall, result string, ok bool) int {
		return scoped.observe(call, result, ok, global.observe(call, result))
	}
	const file = "/app/src/check.txt"
	check := readCall("run_shell", `{"command":"tool ./src/check.txt","timeoutSec":30}`)
	write := func(path, content string) {
		call := readCall("write_file", mustJSON(map[string]any{"path": path, "content": content}))
		observe(call, "Harbor file verified "+path+" SHA256 "+approvalFingerprint(content), true)
	}
	for _, content := range []string{"one", "two", "three"} {
		write(file, content)
		if got := observe(check, "exit code: 0", true); got != 1 {
			t.Fatalf("distinct verified input counted %d times, want 1", got)
		}
	}
	write("/app/unrelated.txt", "other")
	if got := observe(check, "exit code: 0", true); got != 2 {
		t.Fatalf("unrelated write cleared the repetition count: %d", got)
	}
	write(file, "three")
	if got := observe(check, "exit code: 0", true); got != 3 {
		t.Fatalf("identical rewrite cleared the repetition count: %d", got)
	}
	write(file, "one")
	if got := observe(check, "exit code: 0", true); got != 2 {
		t.Fatalf("reverting the input must count the earlier check: %d", got)
	}
}

func TestTerminalBenchShellFailureStreakTracksVerifiedInputs(t *testing.T) {
	var tracker terminalBenchToolRepeats
	const file = "/app/check.v"
	write := func(path, content string) {
		call := readCall("write_file", mustJSON(map[string]any{"path": path, "content": content}))
		tracker.observe(call, "Harbor file verified "+path+" SHA256 "+approvalFingerprint(content), true, 1)
	}
	probe := readCall("run_shell", `{"command":"stat /app/check.v"}`)
	streak := tracker.shellFailureStreak(probe, 0)
	write(file, "initial")
	check := readCall("run_shell", `{"command":"coqc -Q . Top check.v"}`)
	streak = tracker.shellFailureStreak(check, streak)
	if streak != 1 {
		t.Fatalf("different command retained %d failures", streak)
	}
	write(file, "revision")
	streak = tracker.shellFailureStreak(check, streak)
	if streak != 1 {
		t.Fatalf("new input retained %d failures", streak)
	}
	write("/app/other.v", "unrelated")
	check.Function.Arguments = `{"command":"coqc -Q . Top check.v","approvalPurpose":{"reason":"new wording"}}`
	streak = tracker.shellFailureStreak(check, streak)
	if streak != 2 || tracker.shellFailureStreak(check, streak) != 3 {
		t.Fatal("the same command and input must still reach the threshold")
	}
	write(file, "revision")
	if got := tracker.shellFailureStreak(check, streak); got != 3 {
		t.Fatalf("identical input reset the failure count to %d", got)
	}
}
