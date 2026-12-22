package server

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestBenchReviewRefreshesPreviouslyObservedPaths(t *testing.T) {
	use := func(command, result string) ToolUse {
		return ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": command}), Result: result}
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		use("stat -c '%F' /app/output /app/output/result.json", "exit code: 0\ndirectory"),
		use("python3 -I -S -B /app/build.py --write --mode a", assistedShellDenied+"缺少路径证据"),
		use("stat /etc/passwd /app/credentials.json /app/other", "exit code: 1\nfailed"),
	}}
	got := terminalBenchReviewPathsWithDiagnostics(task, "python3 -I -S -B /app/build.py --write --mode b")
	want := []string{"/app/build.py", "/app/output", "/app/output/result.json"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestBenchReviewRefreshRequiresSameRefusedScript(t *testing.T) {
	use := func(command, result string) ToolUse {
		return ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": command}), Result: result}
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		use("stat /app/output/result.json", "exit code: 0\nregular file"),
		use("python3 /app/other.py --write", assistedShellDenied+"review"),
	}}
	got := terminalBenchReviewPathsWithDiagnostics(task, "python3 /app/build.py --write")
	if want := []string{"/app/build.py"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	task.TerminalBenchBridgeRequired = false
	if got := terminalBenchReviewPathsWithDiagnostics(task, "python3 /app/other.py --write"); !reflect.DeepEqual(got, []string{"/app/other.py"}) {
		t.Fatalf("non-benchmark paths = %v", got)
	}
}

func TestBenchReviewRefreshFiltersAndBoundsPaths(t *testing.T) {
	use := func(command, result string) ToolUse {
		return ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": command}), Result: result}
	}
	args := []string{"/etc/passwd", "/app/credentials.json", "/app/../escape"}
	for i := 0; i < 30; i++ {
		args = append(args, fmt.Sprintf("/app/output/file%02d.txt", i))
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		use("stat "+strings.Join(args, " "), "exit code: 0\nmetadata"),
		use("python3 /app/build.py --write", assistedShellDenied+"review"),
	}}
	paths := terminalBenchReviewPathsWithDiagnostics(task, "python3 /app/build.py --write --mode b")
	if len(paths) != 16 {
		t.Fatalf("expected bounded paths, got %v", paths)
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if _, err := benchPath(p); err != nil || seen[p] {
			t.Fatalf("invalid or duplicate path %q in %v", p, paths)
		}
		seen[p] = true
	}
}
