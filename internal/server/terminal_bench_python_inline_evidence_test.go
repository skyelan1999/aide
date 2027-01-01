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

func TestBenchInlinePythonPrioritizesObservedModulesOnLiteralPaths(t *testing.T) {
	const module = "/app/pkg/entry.py"
	const source = "def greet(): return 'hello'\n"
	const command = `/usr/local/bin/python3.11 -I -S -B -c 'import sys
sys.path.extend(["/usr/local/lib/python3.11/site-packages", "/app", "/app/pkg"])
from entry import greet
print(greet())'`
	inline, ok := terminalBenchPythonInlineEvidenceSource(command)
	if !ok {
		t.Fatal("literal inline source was not identified")
	}
	if got := terminalBenchPythonInlineEvidenceDepths(inline, map[string]string{module: source}, nil); got[module] != 1 {
		t.Fatalf("missing candidate %q: %v", module, got)
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchRelatedByteRange(module, source, approvalFingerprint("range:fixture"), 0, len(source)),
	}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%02d.py", i), "# unrelated\n"))
	}
	evidence := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true })
	if !strings.Contains(evidence, source) {
		t.Fatal("missing verified module in the bounded review payload")
	}
	evidence = terminalBenchReviewEvidence(task, command, func(use ToolUse) bool {
		return !strings.Contains(use.Args, module)
	})
	if strings.Contains(evidence, source) {
		t.Fatal("unverified module entered the review payload")
	}
}

func TestBenchInlinePythonEvidenceOnlyAcceptsLiteralSource(t *testing.T) {
	const prefix = "python3 -I -S -B -c "
	const literal = "'from package import value\nprint(value)'"
	for _, command := range []string{
		"python3 -c " + literal,
		prefix + literal + " && echo done",
		prefix + literal + "\nother",
		prefix + literal + " extra",
		prefix + "\"from package import value\nprint(value)\"",
		prefix + "'from package import value\nprint(value)' 'other'",
		prefix + "'import package\n" + strings.Repeat("x", 8192) + "'",
	} {
		if _, ok := terminalBenchPythonInlineEvidenceSource(command); ok {
			t.Fatal("ambiguous or oversized command selected review evidence")
		}
	}
	if terminalBenchPythonMetadataRequest(prefix+literal) != nil {
		t.Fatal("multiline evidence must not enable runtime inspection")
	}
	for _, path := range []string{"/app/../pkg", "/app/.cache", "/shared/pkg", "/outside", "/app/pkg/"} {
		source := "sys.path.extend([\"" + path + "\"])\nfrom entry import greet"
		if got := terminalBenchPythonInlineEvidenceDepths(source, map[string]string{"/app/pkg/entry.py": "pass"}, nil); len(got) != 0 {
			t.Fatalf("invalid directory selected a file: %v", got)
		}
	}
}

func TestBenchInlinePythonInsertedProjectPath(t *testing.T) {
	const entry = "/app/lib/worker.py"
	const source = "def greet(): return 42\n"
	const command = `/opt/demo/bin/python3 -I -S -B -c 'import sys; sys.path.insert(0,"/opt/demo/lib/python3.12/site-packages"); sys.path.insert(0, "/app/lib"); from worker import greet; print(greet())'`
	inline, ok := terminalBenchPythonInlineEvidenceSource(command)
	if !ok {
		t.Fatal("literal inline source unavailable")
	}
	observed := map[string]string{entry: source, "/output/worker.py": source}
	if got := terminalBenchPythonInlineEvidenceDepths(inline, observed, nil); len(got) != 1 || got[entry] != 1 {
		t.Errorf("missing observed module on inserted project path: %v", got)
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{benchDependencyRead(entry, source)}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%02d.py", i), "# unrelated\n"))
	}
	if evidence := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true }); !strings.Contains(evidence, source) {
		t.Error("missing verified module in the reviewer payload")
	}
	if evidence := terminalBenchReviewEvidence(task, command, func(use ToolUse) bool {
		return !strings.Contains(use.Args, entry)
	}); strings.Contains(evidence, source) {
		t.Error("unverified inserted module in the reviewer payload")
	}
	for _, code := range []string{
		`sys.path.insert(1, "/app/lib")`,
		`sys.path.insert(0, "/app/lib" + part)`,
		`sys.path.insert(0, "/app/../lib")`,
		`sys.path.insert(0, "/app/.hidden")`,
		`sys.path.insert(0, "/output")`,
		`sys.path.insert(0, "/app/lib/")`,
		`# sys.path.insert(0, "/app/lib")`,
		`text = "sys.path.insert(0, '/app/lib')"`,
	} {
		if got := terminalBenchPythonInlineEvidenceDepths(code+"\nfrom worker import greet", observed, nil); len(got) != 0 {
			t.Errorf("ambiguous or out-of-scope root selected a module: %v", got)
		}
	}
}
