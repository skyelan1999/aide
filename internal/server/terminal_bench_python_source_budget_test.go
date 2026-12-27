package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchPythonReviewRetainsRequestedSourceClassesUnderBudget(t *testing.T) {
	padding := func(n int) string { return strings.Repeat("# "+strings.Repeat("x", 98)+"\n", n) }
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/check.py", "import abstract, base, extra, worker\n"+padding(129)),
		benchDependencyRead("/app/abstract.py", padding(279)+"class BigParser: pass\n"),
		benchDependencyRead("/app/base.py", "class BaseParser: pass\n"+padding(79)),
		benchDependencyRead("/app/extra.py", "class ExtraParser: pass\n"+padding(22)),
		benchDependencyRead("/app/worker.py", "class WorkerParser: pass\n"+padding(22)),
		{Tool: "run_shell", Args: mustJSON(map[string]string{"command": "python3 /app/check.py"}),
			Result: assistedShellDenied + "Missing BigParser in abstract.py, BaseParser in base.py, WorkerParser in worker.py and ExtraParser in extra.py."},
	}}
	evidence := terminalBenchReviewEvidence(task, "python3 -I -S -B /app/check.py", func(ToolUse) bool { return true })
	for _, definition := range []string{"class BigParser", "class BaseParser", "class WorkerParser", "class ExtraParser"} {
		if !strings.Contains(evidence, definition) {
			t.Errorf("missing requested definition %s", definition)
		}
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("review payload exceeds byte limit")
	}
}

func TestBenchPythonReviewExcerptRejectsInvalidReceipts(t *testing.T) {
	content := strings.Repeat("# padding\n", 800) + "class WorkerParser:\n    value = 1\n"
	p := "/app/worker.py"
	valid := "Harbor file " + p + " SHA256 " + approvalFingerprint(content) + "\n" + content
	reasons := []string{"WorkerParser needs source evidence"}
	excerpt, matched := terminalBenchPythonReviewExcerpt(p, valid, "read_file", "", reasons)
	if !matched || !strings.Contains(excerpt, "partial, original receipt:") ||
		!strings.Contains(excerpt, "class WorkerParser") || len(excerpt) > terminalBenchPythonExcerptBytes {
		t.Fatal("expected a bounded, labelled excerpt of the verified source")
	}
	for _, data := range []string{
		"Harbor file " + p + " SHA256 invalid\n" + content,
		"Harbor file " + p + " rangeSHA256=" + approvalFingerprint(content) + " snapshotID=invalid range=bytes\n" + content,
	} {
		if _, ok := terminalBenchPythonReviewExcerpt(p, data, "read_file", "", reasons); ok {
			t.Fatal("accepted an invalid receipt")
		}
	}
	if _, ok := terminalBenchPythonReviewExcerpt(p, valid, "read_file", "", []string{"OtherParser"}); ok {
		t.Fatal("unrequested definitions must not be selected")
	}
}

func TestBenchPythonReviewExcerptRevalidatesHistoricalSource(t *testing.T) {
	content := strings.Repeat("# padding\n", 800) + "class WorkerParser:\n    value = 1\n"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/check.py", "import worker\n"),
		benchDependencyRead("/app/worker.py", content),
		{Tool: "run_shell", Args: mustJSON(map[string]string{"command": "touch /app/marker"}), Result: "exit code: 0\n"},
		{Tool: "run_shell", Args: mustJSON(map[string]string{"command": "python3 /app/check.py"}), Result: assistedShellDenied + "WorkerParser needs source evidence."},
	}}
	// Force the payload pressure that selects the excerpt.
	for i := 0; i < 6; i++ {
		task.ToolUses = append([]ToolUse{benchDependencyRead("/app/noise"+string(rune('a'+i))+".py", strings.Repeat("# noise\n", 800))}, task.ToolUses...)
	}
	evidence := terminalBenchReviewEvidence(task, "python3 -I -S -B /app/check.py", func(u ToolUse) bool {
		return !strings.Contains(u.Args, "/app/worker.py")
	})
	if strings.Contains(evidence, "class WorkerParser") {
		t.Fatal("stale source reached review")
	}
}

func TestBenchPythonObservedNestedImportsSurviveCandidateLimit(t *testing.T) {
	var entry strings.Builder
	for i := 0; i < 24; i++ {
		fmt.Fprintf(&entry, "from external%d import Item%d\n", i, i)
	}
	entry.WriteString("from pkg.worker import Parser\n")
	sources := map[string]string{
		"/app/pkg/check.py":      entry.String(),
		"/app/pkg/pkg/worker.py": "class Parser: pass\n",
	}
	if depth, ok := terminalBenchPythonEvidenceDepths("/app/pkg/check.py", sources)["/app/pkg/pkg/worker.py"]; !ok || depth != 1 {
		t.Fatalf("observed nested import missing or misranked: depth=%d found=%t", depth, ok)
	}
}
