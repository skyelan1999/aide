package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchPythonRunPathReferencesUseVerifiedSources(t *testing.T) {
	source := "import runpy\n" +
		"runpy.run_path('/app/lib/helper.py')\n" +
		"runpy.run_path('/output/foreign.py')\n" +
		"runpy.run_path('/app/../outside.py')\n" +
		"label = '/app/unrelated.py'\n"
	refs := terminalBenchPythonReferencePaths("/app/main.py", source)
	if !refs["/app/lib/helper.py"] || refs["/output/foreign.py"] || refs["/app/../outside.py"] || refs["/app/unrelated.py"] {
		t.Fatalf("expected only the same-root literal run_path reference, got %v", refs)
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/lib/helper.py", "value = 1\n"),
		benchDependencyRead("/app/unrelated.py", "value = 2\n"),
		benchDependencyRead("/output/foreign.py", "value = 3\n"),
	}}
	file := Change{Path: "/app/main.py", Content: source}
	related := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(related) != 1 || related[0].Path != "/app/lib/helper.py" {
		t.Fatalf("expected only verified referenced source, got %v", related)
	}
	if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return false }); len(got) != 0 {
		t.Fatalf("unverified source was included: %v", got)
	}
}

func TestBenchPythonRunPathPrioritizesObservedSource(t *testing.T) {
	source := "import runpy\nrunpy.run_path('/app/lib/helper.py')\n"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/main.py", source),
		benchDependencyRead("/app/lib/helper.py", "value = 1\n"),
	}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/aaa%02d.py", i), strings.Repeat("x", 4096)))
	}
	evidence := terminalBenchReviewEvidence(task, "python3 -B /app/main.py", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "Harbor file /app/lib/helper.py SHA256 "+approvalFingerprint("value = 1\n")+"\nvalue = 1\n") {
		t.Fatal("verified run_path source was omitted from the review")
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("review evidence exceeded its byte budget")
	}
}

func TestBenchPythonRunPathRejectsNonliteralAndEscapingPaths(t *testing.T) {
	source := "# runpy.run_path('/app/comment.py')\n" +
		"runpy.run_path('/app/dynamic.py' + suffix)\n" +
		"runpy.run_path('/app/../outside.py')\n" +
		"runpy.run_path('/output/foreign.py')\n" +
		"runpy.run_path('/app/.hidden.py')\n" +
		"runpy.run_path('/app/mismatch.py\")\n"
	refs := terminalBenchPythonReferencePaths("/app/main.py", source)
	for _, p := range []string{"/app/comment.py", "/app/dynamic.py", "/app/../outside.py", "/output/foreign.py", "/app/.hidden.py", "/app/mismatch.py"} {
		if refs[p] {
			t.Errorf("unexpected reference %s", p)
		}
	}
}

func TestBenchPythonRunPathInlineEvidence(t *testing.T) {
	const entry = "/app/lib/job.py"
	const source = "import runpy\nmodule = runpy.run_path(\"/app/lib/job.py\")\nprint(module[\"value\"])"
	const command = "python3 -I -S -B -c '" + source + "'"
	body := "value = 42\n#" + strings.Repeat("x", 28000) + "\n"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{benchDependencyRead(entry, body)}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/aaa%02d.py", i), strings.Repeat("x", 4096)))
	}
	verify := func(ToolUse) bool { return true }
	if evidence := terminalBenchReviewEvidence(task, command, verify); !strings.Contains(evidence, body) {
		t.Error("full verified run_path source missing from the bounded review")
	}
	if evidence := terminalBenchReviewEvidence(task, command, func(use ToolUse) bool {
		return !strings.Contains(use.Args, entry)
	}); strings.Contains(evidence, body) {
		t.Error("stale entry included in review")
	}
	edit := ToolUse{Tool: "write_file", Args: mustJSON(map[string]any{"path": entry, "oldText": "41", "content": "42", "snapshotID": approvalFingerprint("range:v1")}), Result: "Harbor file verified " + entry + " SHA256 " + approvalFingerprint(body)}
	if got := terminalBenchEditedInlineModule([]ToolUse{edit}, source); got != entry {
		t.Error("edited run_path entry was not selected for receipt verification")
	}
	for _, code := range []string{
		"runpy.run_path('/output/other.py')",
		"runpy.run_path('/app/../other.py')",
		"runpy.run_path('/app/.hidden/script.py')",
		"runpy.run_path('/app/lib/job.py' + suffix)",
		"# runpy.run_path('/app/lib/job.py')",
		"message = '''\nrunpy.run_path('/app/lib/job.py')\n'''",
	} {
		if got := terminalBenchPythonInlineEvidenceDepths(code, map[string]string{entry: body, "/output/other.py": body}, nil); len(got) != 0 {
			t.Errorf("unexpected inline reference %v", got)
		}
	}
}
