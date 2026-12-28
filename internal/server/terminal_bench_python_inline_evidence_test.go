package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewPrioritizesInlinePythonImports(t *testing.T) {
	const command = `python3 -I -S -B -c 'import sys; sys.path.insert(0, "/app"); from pkg.db import open_db; print(open_db())'`
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/pkg/__init__.py", "# package\n"),
		benchDependencyRead("/app/pkg/db.py", "from .schema import Schema\ndef open_db(): return Schema()\n"),
		benchDependencyRead("/app/pkg/schema.py", "class Schema: pass\n"),
	}}
	for i := 0; i < 22; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%02d.py", i), "# "+strings.Repeat("x", 1000)+"\n"))
	}
	evidence := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true })
	for p, content := range map[string]string{"/app/pkg/__init__.py": "# package\n", "/app/pkg/db.py": "from .schema import Schema\ndef open_db(): return Schema()\n", "/app/pkg/schema.py": "class Schema: pass\n"} {
		if !strings.Contains(evidence, "Harbor file "+p+" SHA256 "+approvalFingerprint(content)+"\n"+content) {
			t.Errorf("missing verified source for %s", p)
		}
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("review evidence exceeded its byte budget")
	}
}

func TestBenchInlinePythonRejectsUnverifiedImportChain(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/pkg/db.py", "from .schema import Schema\n"),
		benchDependencyRead("/app/pkg/schema.py", "class Schema: pass\n"),
	}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%02d.py", i), "# noise\n"))
	}
	command := `python3 -I -S -B -c 'from pkg.db import open_db; print(open_db())'`
	evidence := terminalBenchReviewEvidence(task, command, func(use ToolUse) bool {
		return !strings.Contains(use.Args, "/app/pkg/db.py")
	})
	for _, p := range []string{"/app/pkg/db.py", "/app/pkg/schema.py"} {
		if strings.Contains(evidence, "Harbor file "+p+" SHA256 ") {
			t.Errorf("unverified import chain exposed %s", p)
		}
	}
}

func TestBenchInlinePythonStatementBoundaries(t *testing.T) {
	sources := map[string]string{
		"/app/real.py": "", "/app/quoted.py": "", "/app/comment.py": "", "/app/relative.py": "",
	}
	source := `message = "x; import quoted"; import real # ; import comment`
	got := terminalBenchPythonInlineEvidenceDepths(source, sources, nil)
	if len(got) != 1 || got["/app/real.py"] != 1 {
		t.Fatalf("unexpected inline imports: %v", got)
	}
	for _, source := range []string{
		"from .relative import value",
		`text = '''; import quoted; '''; import real`,
		`text = "unterminated; import quoted`,
	} {
		if got := terminalBenchPythonInlineEvidenceDepths(source, sources, nil); len(got) != 0 {
			t.Errorf("unsupported source selected imports: %v", got)
		}
	}
}
