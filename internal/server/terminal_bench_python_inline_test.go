package server

import (
	"reflect"
	"strings"
	"testing"
)

func TestTerminalBenchPythonInlineReviewTarget(t *testing.T) {
	source := "import example; print(example.__version__)"
	executable, got, ok := terminalBenchPythonInlineReviewTarget("python3 -I -S -B -c '" + source + "'")
	if !ok || executable != "python3" || got != source {
		t.Fatalf("isolated inline target: %q %q %v", executable, got, ok)
	}
	for _, command := range []string{
		"python3 -c 'print(1)'",
		"python3 -I -B -c 'print(1)'",
		"python3 -I -S -B -c ''",
		"python3 -I -S -B -c 'print(1)' extra",
		"python3 -I -S -B -c 'print(1)' && echo done",
		"env python3 -I -S -B -c 'print(1)'",
		"/usr/local/bin/../bin/python3 -I -S -B -c 'print(1)'",
		"python3 -I -S -B -c '" + strings.Repeat("x", (8<<10)+1) + "'",
		"python3 -I -S -B -c 'print(1)\nprint(2)'",
		"python3 -I -S -B -c \"print($x)\"",
	} {
		if _, _, ok := terminalBenchPythonInlineReviewTarget(command); ok {
			t.Errorf("accepted unsupported command %q", command[:min(len(command), 120)])
		}
	}
}

func TestTerminalBenchPythonMetadataRequest(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    map[string]any
	}{
		{"python3 -B /app/run.py", map[string]any{"op": "python_runtime_metadata", "executable": "python3", "path": "/app/run.py"}},
		{"python3 -I -S -B -c 'import example; print(example.__version__)'", map[string]any{
			"op": "python_inline_runtime_metadata", "executable": "python3", "source": "import example; print(example.__version__)",
		}},
		{"python3 -c 'print(1)'", nil},
		{"python3 -I -S -B -c 'print(1)' && echo done", nil},
	} {
		if got := terminalBenchPythonMetadataRequest(tc.command); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %#v, want %#v", tc.command, got, tc.want)
		}
	}
}
