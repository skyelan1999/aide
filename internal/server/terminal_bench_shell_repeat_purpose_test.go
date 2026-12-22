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
