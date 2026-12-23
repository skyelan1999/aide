package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestTerminalBenchReviewPrioritizesUnambiguousRequestedNames(t *testing.T) {
	uses := []ToolUse{
		benchDependencyRead("/app/src/lib/payload.ts", "PAYLOAD_SOURCE_MARKER"),
		benchDependencyRead("/app/src/lib/validation.ts", "VALIDATION_SOURCE_MARKER"),
		{Tool: "run_shell", Args: mustJSON(map[string]string{"command": "npm test"}), Result: assistedShellDenied + "缺少 payload、validation 的源码正文，无法核实导入。"},
	}
	for i := 0; i < 5; i++ {
		uses = append(uses, benchDependencyRead(fmt.Sprintf("/app/a%d.ts", i), strings.Repeat("x", 12000)))
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	evidence := terminalBenchReviewEvidence(task, "npm test", func(ToolUse) bool { return true })
	for _, marker := range []string{"PAYLOAD_SOURCE_MARKER", "VALIDATION_SOURCE_MARKER"} {
		if !strings.Contains(evidence, marker) {
			t.Fatalf("requested source %s missing from review evidence", marker)
		}
	}
}

func TestTerminalBenchReviewIgnoresAmbiguousAndPartialIdentifiers(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/src/payload.ts", "one"),
		benchDependencyRead("/app/other/payload.ts", "two"),
		benchDependencyRead("/app/src/validation.ts", "three"),
		{Tool: "run_shell", Args: `{"command":"touch /app/marker"}`, Result: "exit code: 0\n"},
		{Tool: "run_shell", Args: `{"command":"npm test"}`, Result: assistedShellDenied + "payload and prevalidation and validations are missing"},
	}}
	paths := terminalBenchRequestedReviewPaths(task)
	for _, p := range []string{"/app/src/payload.ts", "/app/other/payload.ts", "/app/src/validation.ts"} {
		if paths[p] {
			t.Errorf("unexpected identifier match for %s", p)
		}
	}
	task.ToolUses[len(task.ToolUses)-1].Result = assistedShellDenied + "请检查 validation 的实现"
	paths = terminalBenchRequestedReviewPaths(task)
	if !paths["/app/src/validation.ts"] {
		t.Error("unique identifier was not matched")
	}
	evidence := terminalBenchReviewEvidence(task, "npm test", func(u ToolUse) bool {
		return !strings.Contains(u.Args, "validation.ts")
	})
	if strings.Contains(evidence, "three") {
		t.Error("unverified source was retained")
	}
}
