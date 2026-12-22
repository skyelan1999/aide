package server

import (
	"reflect"
	"testing"
)

func TestBenchReviewRefreshesCompoundDiagnosticPrefix(t *testing.T) {
	use := func(command, result string) ToolUse {
		return ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": command}), Result: result}
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		use("pwd; stat -c '%F %n' /app/output /app/output/result.txt; if [ -L /app/other ]; then stat /app/other; fi", "exit code: 0\ndirectory /app/output"),
		use("python3 -I -S -B /app/build.py", assistedShellDenied+"missing metadata"),
	}}
	got := terminalBenchReviewPathsWithDiagnostics(task, "python3 -I -S -B /app/build.py")
	want := []string{"/app/build.py", "/app/output", "/app/output/result.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestBenchReviewCompoundPrefixExcludesUnparsedPaths(t *testing.T) {
	use := func(command, result string) ToolUse {
		return ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": command}), Result: result}
	}
	for _, tc := range []struct {
		name, command, result, entry string
		want                         []string
	}{
		{"readlink", "readlink /app/output; if [ -L /app/other ]; then stat /app/other; fi", "exit code: 0\n", "/app/build.py", []string{"/app/build.py", "/app/output"}},
		{"changed directory", "cd /app; stat /app/output; if true; then true; fi", "exit code: 0\n", "/app/build.py", []string{"/app/build.py"}},
		{"failed diagnostic", "stat /app/output; if true; then true; fi", "exit code: 1\n", "/app/build.py", []string{"/app/build.py"}},
		{"different entry", "stat /app/output; if true; then true; fi", "exit code: 0\n", "/app/other.py", []string{"/app/build.py"}},
		{"restricted paths", "stat /etc/passwd /app/credentials.json /app/../escape; if true; then stat /app/other; fi", "exit code: 0\n", "/app/build.py", []string{"/app/build.py"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
				use(tc.command, tc.result),
				use("python3 -I -S -B "+tc.entry, assistedShellDenied+"missing metadata"),
			}}
			got := terminalBenchReviewPathsWithDiagnostics(task, "python3 -I -S -B /app/build.py")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("paths = %v, want %v", got, tc.want)
			}
		})
	}
}
