package server

import "testing"

func TestBenchPythonSiblingReferencesUseVerifiedSources(t *testing.T) {
	entry := "/app/pkg/check.py"
	source := "spec = importlib.util.spec_from_file_location('report', ROOT / \"report.py\")\n" +
		"other = Path(__file__).with_name('extra.py')\n" +
		"label = 'unrelated.py'\n"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/pkg/report.py", "value = 1\n"),
		benchDependencyRead("/app/pkg/extra.py", "value = 2\n"),
		benchDependencyRead("/app/pkg/unrelated.py", "value = 3\n"),
		benchDependencyRead("/output/report.py", "value = 4\n"),
	}}
	file := Change{Path: entry, Content: source}
	related := terminalBenchRelatedFiles(task, file, func(u ToolUse) bool {
		return u.Args != task.ToolUses[1].Args
	})
	if len(related) != 1 || related[0].Path != "/app/pkg/report.py" {
		t.Fatalf("expected only the verified sibling reference, got %+v", related)
	}
}

func TestBenchPythonSiblingReferencesPrioritizeObservedDependencies(t *testing.T) {
	sources := map[string]string{
		"/app/pkg/check.py":  "spec = load(ROOT / 'report.py')\n",
		"/app/pkg/report.py": "value = 1\n",
		"/app/pkg/other.py":  "value = 2\n",
	}
	deps := terminalBenchPythonEvidenceDepths("/app/pkg/check.py", sources)
	if deps["/app/pkg/report.py"] != 1 || deps["/app/pkg/other.py"] != 0 {
		t.Fatalf("unexpected Python dependencies: %+v", deps)
	}
}

func TestBenchPythonSiblingReferencesStayWithinDirectory(t *testing.T) {
	refs := terminalBenchPythonReferencePaths("/app/pkg/check.py", "ROOT / '../other.py'\n"+
		"ROOT / '/output/other.py'\nROOT / 'nested/other.py'\nlabel = 'plain.py'\n"+
		"ROOT / 'valid.py'\nPath(__file__).with_name(\"next.py\")\n")
	if len(refs) != 2 || !refs["/app/pkg/valid.py"] || !refs["/app/pkg/next.py"] {
		t.Fatalf("unexpected sibling candidates: %+v", refs)
	}
}
