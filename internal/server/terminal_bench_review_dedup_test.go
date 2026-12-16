package server

import (
	"strings"
	"testing"
)

func TestBenchReviewDeduplicatesVerifiedFullRead(t *testing.T) {
	const p = "/app/example.py"
	full := strings.Repeat("line of source\n", 1900)
	part := full[100:9000]
	fullUse := ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": p}), Result: "Harbor file " + p + " SHA256 " + approvalFingerprint(full) + "\n" + full}
	rangeUse := ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": p, "byteOffset": 100, "byteLimit": 9000}), Result: "Harbor file " + p + " rangeSHA256=" + approvalFingerprint(part) + " snapshotID=version range=bytes\n" + part}
	dependency := ToolUse{Tool: "read_file", Args: `{"path":"/app/config.json"}`, Result: "Harbor file /app/config.json SHA256 " + approvalFingerprint("config") + "\nconfig"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{rangeUse, fullUse, dependency, {Tool: "run_shell", Args: `{"command":"mkdir /app/output"}`, Result: "exit code: 0\n"}}}
	fullReads := 0
	evidence := terminalBenchReviewEvidence(task, "python /app/example.py", func(u ToolUse) bool {
		if strings.Contains(u.Result, " SHA256 "+approvalFingerprint(full)) {
			fullReads++
		}
		return true
	})
	if fullReads != 1 || !strings.Contains(evidence, full) || strings.Contains(evidence, "rangeSHA256=") || !strings.Contains(evidence, "\nconfig\n") {
		t.Fatalf("full reads=%d, evidence bytes=%d, dependency=%t", fullReads, len(evidence), strings.Contains(evidence, "\nconfig\n"))
	}
	evidence = terminalBenchReviewEvidence(task, "python /app/example.py", func(u ToolUse) bool {
		return !strings.Contains(u.Result, " SHA256 "+approvalFingerprint(full))
	})
	if strings.Contains(evidence, " SHA256 "+approvalFingerprint(full)) || !strings.Contains(evidence, "rangeSHA256=") {
		t.Fatal("stale full read must not replace a revalidated range")
	}
}

func TestBenchReviewDedupRequiresMatchingRange(t *testing.T) {
	const p = "/app/example.txt"
	full := "first\nsecond\nthird\n"
	rangeUse := ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": p, "offset": 1, "limit": 1}), Result: "Harbor file " + p + " rangeSHA256=" + approvalFingerprint("different\n") + " snapshotID=other range=lines\ndifferent\n"}
	fullUse := ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": p}), Result: "Harbor file " + p + " SHA256 " + approvalFingerprint(full) + "\n" + full}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{rangeUse, fullUse}}
	evidence := terminalBenchReviewEvidence(task, "cat /app/example.txt", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "different\n") || !strings.Contains(evidence, full) {
		t.Fatal("a mismatched range must be retained for independent verification")
	}
}
