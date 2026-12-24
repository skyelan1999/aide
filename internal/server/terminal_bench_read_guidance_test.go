package server

import (
	"strings"
	"testing"
)

func TestTerminalBenchSuppressedReadGuidanceUsesReceiptHeader(t *testing.T) {
	const path = "/app/source.py"
	for _, tc := range []struct {
		name, args, header string
		ranges             map[string]any
		partial            bool
	}{
		{"full", `{"path":"/app/source.py"}`, "Harbor file /app/source.py SHA256 abc", nil, false},
		{"last range", `{"path":"/app/source.py","byteOffset":5,"byteLimit":5}`,
			"Harbor file /app/source.py rangeSHA256=abc snapshotID=version range=bytes size=10 nextByteOffset=10 more=false",
			map[string]any{"byteOffset": int64(5), "byteLimit": int64(5)}, false},
		{"partial range", `{"path":"/app/source.py","byteOffset":0,"byteLimit":5}`,
			"Harbor file /app/source.py rangeSHA256=abc snapshotID=version range=bytes size=10 nextByteOffset=5 more=true",
			map[string]any{"byteOffset": int64(0), "byteLimit": int64(5)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{
				Tool: "read_file", Args: tc.args, Result: tc.header + "\nsource contains more=true",
			}}}
			suppressed := terminalBenchRepeatedReadGuidance(task, path, tc.ranges, func(ToolUse) bool { return true })
			if !strings.HasPrefix(suppressed, "Harbor 文件重复读取已抑制：") {
				t.Fatalf("expected a suppressed receipt, got %q", suppressed)
			}
			got := repeatedToolResultGuidance("read_file", suppressed, 3)
			if strings.Contains(got, "当前回执包含 more=true") != tc.partial {
				t.Fatalf("partial=%v, guidance=%q", tc.partial, got)
			}
		})
	}
}

func TestRepeatedReadGuidanceIgnoresSourceText(t *testing.T) {
	got := repeatedToolResultGuidance("read_file", "Harbor file /app/source.py SHA256 abc\n# more=true up to 32768 bytes", 3)
	if strings.Contains(got, "当前回执包含 more=true") || strings.Contains(got, "byteLimit=12288") {
		t.Fatalf("source content changed guidance: %q", got)
	}
}

func TestTerminalBenchRepeatedFullReadAfterExecution(t *testing.T) {
	const file = "/app/source.py"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/source.py"}`, Result: "Harbor file " + file + " SHA256 abc\nsource"}
	command := ToolUse{Tool: "run_shell", Args: `{"command":"python3 /app/check.py"}`, Result: "exit code: 0\nchecked"}
	for _, tc := range []struct {
		name          string
		last          ToolUse
		verify, match bool
		want          bool
	}{
		{"unchanged", command, true, true, true},
		{"changed", command, true, false, false},
		{"no verification", command, false, false, false},
		{"failed command, unchanged", ToolUse{Tool: "run_shell", Args: command.Args, Result: "exit code: 1"}, true, true, true},
		{"failed command, changed", ToolUse{Tool: "run_shell", Args: command.Args, Result: "exit code: 1"}, true, false, false},
		{"failed command, no verification", ToolUse{Tool: "run_shell", Args: command.Args, Result: "exit code: 1"}, false, true, false},
		{"unrecognized receipt", ToolUse{Tool: "run_shell", Args: command.Args, Result: "command unavailable"}, true, true, false},
		{"write boundary", ToolUse{Tool: "write_file", Args: `{"path":"/app/source.py","content":"new"}`}, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{read, tc.last}}
			calls := 0
			var verify func(ToolUse) bool
			if tc.verify {
				verify = func(use ToolUse) bool {
					calls++
					if use.Result != read.Result {
						t.Fatal("unexpected receipt")
					}
					return tc.match
				}
			}
			got := terminalBenchRepeatedReadGuidance(task, file, nil, verify)
			if strings.HasPrefix(got, terminalBenchSuppressedReadPrefix) != tc.want {
				t.Fatalf("guidance=%q want suppression=%v", got, tc.want)
			}
			if tc.last.Tool == "run_shell" && strings.HasPrefix(tc.last.Result, "exit code: ") && tc.verify && calls != 1 {
				t.Fatalf("expected one live verification, got %d", calls)
			}
		})
	}
}
