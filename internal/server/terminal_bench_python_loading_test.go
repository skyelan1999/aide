package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchPythonManagedSourceReview(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/check.py", "import worker\n"),
		benchDependencyRead("/app/worker.py", "checked_worker = True\n"),
	}}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%02d.py", i), "noise = 1\n"))
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: mustJSON(map[string]string{"command": "python3 other.py"}), Result: "exit code: 0\n"})
	for _, exe := range []string{"/usr/bin/python3", "/opt/uv/python/cpython-3.12-linux-x86_64-gnu/bin/python3.12"} {
		cmd := exe + " -I -S -B /app/check.py sample.case"
		ev := terminalBenchReviewEvidence(task, cmd, func(ToolUse) bool { return true })
		if !strings.Contains(ev, "checked_worker = True") {
			t.Errorf("%s omitted the revalidated direct import under read pressure", exe)
		}
		if len(ev) > terminalBenchReviewEvidenceMaxBytes {
			t.Fatal("review payload exceeds byte limit")
		}
		stale := terminalBenchReviewEvidence(task, cmd, func(u ToolUse) bool { return !strings.Contains(u.Args, "worker.py") })
		if strings.Contains(stale, "/app/worker.py") {
			t.Error("stale import reached review")
		}
	}
}

func TestBenchPythonDirectBeforeTransitive(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/entry.py", "import middle, worker\n"),
		benchDependencyRead("/app/middle.py", "import a0, a1, a2, a3, a4\n"),
		benchDependencyRead("/app/worker.py", "direct_worker = True\n"),
	}}
	for i := 0; i < 5; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/a%d.py", i), "#"+strings.Repeat("x", 10240)+"\n"))
	}
	ev := terminalBenchReviewEvidence(task, "python3 -I -S -B /app/entry.py", func(ToolUse) bool { return true })
	direct, indirect := strings.Index(ev, "direct_worker = True"), strings.Index(ev, "Harbor file /app/a0.py SHA256 ")
	if direct < 0 || indirect < 0 || direct > indirect {
		t.Fatal("indirect module displaced a direct import in source priority")
	}
	if len(ev) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("review payload exceeds byte limit")
	}
}

func TestBenchManagedPythonSourceDoesNotExpandRuntimeInspection(t *testing.T) {
	const exe = "/opt/uv/python/cpython-3.12.8-linux-aarch64-gnu/bin/python3.12"
	const cmd = exe + " -I -S -B /app/check.py"
	if entry, ok := terminalBenchPythonSourceEntry(cmd); !ok || entry != "/app/check.py" {
		t.Fatal("missing source candidate")
	}
	if terminalBenchPythonMetadataRequest(cmd) != nil || terminalBenchPythonExecutable(exe) {
		t.Fatal("source hint changed executable or metadata eligibility")
	}
	for _, bad := range []string{
		strings.Replace(cmd, "python3.12 ", "python3.11 ", 1),
		strings.Replace(cmd, "/opt/", "/app/opt/", 1),
		strings.Replace(cmd, "-S ", "", 1),
		strings.Replace(cmd, "/app/check.py", "/output/check.py", 1),
		strings.Replace(cmd, "/app/check.py", "/app/../app/check.py", 1),
		exe + " -I -S -B -c 'import check'",
		cmd + " && true", cmd + " > /app/out", cmd + " $(echo value)", "env " + cmd,
	} {
		if _, ok := terminalBenchPythonSourceEntry(bad); ok {
			t.Errorf("unexpected source selection for %q", bad)
		}
	}
}

func TestBenchPythonOversizedDirectImportKeepsPrefix(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/entry.py", "import big, small\n#"+strings.Repeat("x", 22000)),
		benchDependencyRead("/app/big.py", "#"+strings.Repeat("y", 4096)+"\nimportant_init = True\n#"+strings.Repeat("z", 19000)+"\nend_of_big = True\n"),
		benchDependencyRead("/app/small.py", "small_sibling = True\n"),
		benchDependencyRead("/app/other.py", "#"+strings.Repeat("w", 18000)),
	}}
	ev := terminalBenchReviewEvidence(task, "python3 -I -S -B /app/entry.py", func(ToolUse) bool { return true })
	if !strings.Contains(ev, "important_init = True") || !strings.Contains(ev, "small_sibling = True") {
		t.Fatal("unrelated file displaced a direct import prefix or its smaller sibling")
	}
	if !strings.Contains(ev, "[partial evidence]") || strings.Contains(ev, "end_of_big = True") || len(ev) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("missing truncation notice or exceeded review limit")
	}
}
