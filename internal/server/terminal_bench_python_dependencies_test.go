package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewPrioritizesPythonLocalDependencies(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/entry.py", "from helper import run\nrun()\n"),
		benchDependencyRead("/app/helper.py", "from leaf import value\ndef run(): return value\n"),
		benchDependencyRead("/app/leaf.py", "value = 1\n"),
	}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%02d.py", i), "unrelated = 1\n"))
	}
	evidence := terminalBenchReviewEvidence(task, "python3 -I -S -B /app/entry.py", func(ToolUse) bool { return true })
	for _, p := range []string{"/app/entry.py", "/app/helper.py", "/app/leaf.py"} {
		if !strings.Contains(evidence, "Harbor file "+p+" SHA256 ") {
			t.Errorf("missing source evidence for %s", p)
		}
	}
}

func TestBenchReviewPrioritizesPythonRangeAndRevalidates(t *testing.T) {
	content := "from leaf import value\n"
	helper := ToolUse{
		Tool: "read_file",
		Args: mustJSON(map[string]any{"path": "/app/helper.py", "byteOffset": 0, "byteLimit": 12288}),
		Result: "Harbor file /app/helper.py rangeSHA256=" + approvalFingerprint(content) +
			" snapshotID=" + approvalFingerprint("snapshot") + " range=bytes more=false\n" + content,
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/entry.py", "import helper\n"),
		helper,
		benchDependencyRead("/app/leaf.py", "value = 1\n"),
	}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%02d.py", i), "other = 1\n"))
	}
	task.ToolUses = append(task.ToolUses, ToolUse{
		Tool: "run_shell", Args: mustJSON(map[string]string{"command": "python3 /app/other.py"}),
		Result: "exit code: 0\n",
	})
	command := "python3 -I -S -B /app/entry.py"
	evidence := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "Harbor file /app/helper.py rangeSHA256=") ||
		!strings.Contains(evidence, "Harbor file /app/leaf.py SHA256 ") {
		t.Fatal("verified initial range or its dependency was omitted")
	}
	evidence = terminalBenchReviewEvidence(task, command, func(u ToolUse) bool {
		return !strings.Contains(u.Args, "/app/helper.py")
	})
	if strings.Contains(evidence, "Harbor file /app/helper.py rangeSHA256=") {
		t.Fatal("an unverified range was included")
	}
}

func TestBenchPythonImportPathsStayWithinTrial(t *testing.T) {
	refs := terminalBenchPythonImportPaths("/app/pkg/sub/main.py",
		"from ..helper import value\nfrom . import local\nimport other.module as m\n"+
			"# import ignored\nfrom ....outside import x\n")
	for _, p := range []string{"/app/pkg/helper.py", "/app/pkg/sub/local.py", "/app/other/module.py"} {
		if !refs[p] {
			t.Errorf("missing local candidate %s", p)
		}
	}
	for p := range refs {
		if !strings.HasPrefix(p, "/app/") || strings.Contains(p, "ignored") || strings.Contains(p, "outside") {
			t.Errorf("unexpected candidate %s", p)
		}
	}
}
