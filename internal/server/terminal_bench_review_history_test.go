package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewFindsOlderRelevantFilesAndRevalidates(t *testing.T) {
	read := func(path, content string) ToolUse {
		return ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": path}),
			Result: "Harbor file " + path + " SHA256 " + approvalFingerprint(content) + "\n" + content}
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		read("/app/package.json", `{"scripts":{"test":"vitest"}}`),
		read("/app/vite.config.ts", "export const config = true"),
		read("/app/src/feature.test.ts", "test('feature', () => {})"),
		read("/app/src/required.ts", "export const required = true"),
	}}
	for i := 0; i < terminalBenchReviewEvidenceMaxCandidates+10; i++ {
		task.ToolUses = append(task.ToolUses, read(fmt.Sprintf("/app/notes/%03d.txt", i), "unrelated"))
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"npm test"}`,
		Result: assistedShellDenied + "请核实 required.ts 的内容"})
	checked := map[string]bool{}
	evidence := terminalBenchReviewEvidence(task, "npm test", func(use ToolUse) bool {
		checked[use.Args] = true
		return !strings.Contains(use.Args, "feature.test.ts")
	})
	for _, want := range []string{"package.json", "vite.config.ts", "required.ts"} {
		if !strings.Contains(evidence, want) {
			t.Errorf("missing relevant file %s", want)
		}
	}
	if strings.Contains(evidence, "feature.test.ts") {
		t.Fatal("a failed live revalidation was retained")
	}
	if len(checked) == 0 {
		t.Fatal("older evidence was not revalidated")
	}
	if !terminalBenchRequestedReviewPaths(task)["/app/src/required.ts"] {
		t.Fatal("older reviewer-requested path was not identified")
	}
}

func TestBenchReviewDoesNotReuseSupersededFiles(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "read_file", Args: `{"path":"/app/entry.py"}`, Result: "Harbor file /app/entry.py SHA256 old\nold source"},
		{Tool: "write_file", Args: mustJSON(map[string]any{"path": "/app/entry.py", "content": "new source"}),
			Result: "Harbor file verified /app/entry.py SHA256 " + approvalFingerprint("new source")},
	}}
	evidence := terminalBenchReviewEvidence(task, "python3 /app/entry.py", func(ToolUse) bool { return true })
	if strings.Contains(evidence, "old source") || !strings.Contains(evidence, "new source") {
		t.Fatal("superseded file was reused")
	}
}

func TestBenchReviewSkipsStaleFilesBeforeApplyingEvidenceLimit(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for i := 0; i < terminalBenchReviewEvidenceMaxItems+2; i++ {
		p := fmt.Sprintf("/app/a/%03d.txt", i)
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file",
			Args:   mustJSON(map[string]any{"path": p}),
			Result: "Harbor file " + p + " SHA256 " + approvalFingerprint("stale") + "\nstale"})
	}
	p := "/app/z/current.txt"
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": p}),
		Result: "Harbor file " + p + " SHA256 " + approvalFingerprint("current") + "\ncurrent"})
	for i := 0; i < terminalBenchReviewEvidenceMaxCandidates; i++ {
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"pwd"}`, Result: "exit code: 0\n/app"})
	}
	evidence := terminalBenchReviewEvidence(task, "", func(use ToolUse) bool {
		return strings.Contains(use.Args, p)
	})
	if !strings.Contains(evidence, p) || strings.Contains(evidence, "\nstale") {
		t.Fatal("stale files displaced the current evidence")
	}
}
