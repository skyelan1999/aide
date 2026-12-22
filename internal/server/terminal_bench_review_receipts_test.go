package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewRetainsReadReceiptsBeyondSourceLimit(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	read := func(p, content string) {
		task.ToolUses = append(task.ToolUses, ToolUse{
			Tool: "read_file", Args: mustJSON(map[string]string{"path": p}),
			Result: "Harbor file " + p + " SHA256 " + approvalFingerprint(content) + "\n" + content,
		})
	}
	read("/app/entry.py", "from helper import value\nprint(value())\n")
	read("/app/helper.py", "def value(): return 1\n")
	for i := 0; i < 20; i++ {
		read(fmt.Sprintf("/app/a%02d.py", i), fmt.Sprintf("unrelated = %d\n", i))
	}
	evidence := terminalBenchReviewEvidence(task, "python3 -I -S -B /app/entry.py", func(ToolUse) bool { return true })
	for i := 0; i < 20; i++ {
		p := fmt.Sprintf("/app/a%02d.py", i)
		hash := approvalFingerprint(fmt.Sprintf("unrelated = %d\n", i))
		if !strings.Contains(evidence, "Harbor file "+p+" SHA256 "+hash) {
			t.Errorf("missing verified read receipt for %s", p)
		}
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("review evidence exceeded its byte limit")
	}
	if !strings.Contains(evidence, "Verified full-file read receipts") || strings.Contains(evidence, "unrelated = 19\n") {
		t.Fatal("overflow receipts must omit source content")
	}
}

func TestBenchReviewReceiptIndexRejectsUnverifiedHistoryAndRanges(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for i := 0; i < 20; i++ {
		p, content := fmt.Sprintf("/app/a%02d.py", i), fmt.Sprintf("value = %d\n", i)
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(map[string]string{"path": p}),
			Result: "Harbor file " + p + " SHA256 " + approvalFingerprint(content) + "\n" + content})
	}
	task.ToolUses = append(task.ToolUses,
		ToolUse{Tool: "read_file", Args: `{"path":"/app/z-range.py","byteOffset":0,"byteLimit":4}`,
			Result: "Harbor file /app/z-range.py rangeSHA256=" + approvalFingerprint("part") + " snapshotID=version range=bytes\npart"},
		ToolUse{Tool: "read_file", Args: `{"path":"/app/z-forged.py"}`, Result: "Harbor file /app/z-forged.py SHA256 invalid\nforged"},
		ToolUse{Tool: "run_shell", Args: `{"command":"touch /app/marker"}`, Result: "exit code: 0\n"},
	)
	evidence := terminalBenchReviewEvidence(task, "python3 /app/entry.py", func(u ToolUse) bool {
		return !strings.Contains(u.Args, "/app/a19.py")
	})
	for _, p := range []string{"/app/a19.py", "/app/z-range.py", "/app/z-forged.py"} {
		if strings.Contains(evidence, "Harbor file "+p) {
			t.Errorf("unverified or incomplete receipt retained for %s", p)
		}
	}
	if !strings.Contains(evidence, "Verified full-file read receipts") {
		t.Fatal("expected revalidated overflow receipts")
	}
}
