package server

import (
	"strings"
	"testing"
)

func TestBenchReadAfterRejectedOrFailedShellRevalidates(t *testing.T) {
	const path = "/app/source.py"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/source.py"}`, Result: "Harbor file " + path + " SHA256 abc\nsource"}
	for _, receipt := range []struct{ name, result string }{
		{"approval denied", assistedShellDenied + "missing evidence"},
		{"duplicate denied", "Harbor 已拒绝相同操作，未再次送审。"},
		{"execution failed", "⚠ 命令执行失败（exit code: 1）\n--- 原始输出 ---\nfailed"},
	} {
		t.Run(receipt.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{read, {Tool: "run_shell", Args: `{"command":"python3 /app/check.py"}`, Result: receipt.result}}}
			for _, unchanged := range []bool{true, false} {
				calls := 0
				got := terminalBenchRepeatedReadGuidance(task, path, nil, func(use ToolUse) bool {
					calls++
					if use.Result != read.Result {
						t.Fatal("unexpected receipt")
					}
					return unchanged
				})
				if calls != 1 || strings.HasPrefix(got, terminalBenchSuppressedReadPrefix) != unchanged {
					t.Errorf("unchanged=%v: calls=%d suppressed=%v", unchanged, calls, strings.HasPrefix(got, terminalBenchSuppressedReadPrefix))
				}
			}
			if got := terminalBenchRepeatedReadGuidance(task, path, nil, nil); got != "" {
				t.Errorf("missing verification must allow a fresh read: %q", got)
			}
			calls := 0
			ranges := map[string]any{"byteOffset": int64(0), "byteLimit": int64(5)}
			task.ToolUses[0].Args = `{"path":"/app/source.py","byteOffset":0,"byteLimit":5}`
			if got := terminalBenchRepeatedReadGuidance(task, path, ranges, func(ToolUse) bool { calls++; return true }); got != "" || calls != 0 {
				t.Errorf("range retry must stay fresh: guidance=%q calls=%d", got, calls)
			}
		})
	}
}
