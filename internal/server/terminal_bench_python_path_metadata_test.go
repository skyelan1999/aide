package server

import (
	"reflect"
	"testing"
)

func TestTerminalBenchPythonPathsWithDataAssignments(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{"MODE=local python3 -B /app/tool.py /app/input.json", []string{"/app/tool.py", "/app/input.json"}},
		{"python3 -B /app/tool.py /app/input.json", []string{"/app/tool.py", "/app/input.json"}},
		{"PATH=/tmp python3 -B /app/tool.py /app/input.json", nil},
		{"MODE=$(cat /app/value) python3 -B /app/tool.py /app/input.json", nil},
		{"MODE=local python3 -B /app/tool.py /app/../private", []string{"/app/tool.py"}},
	} {
		if got := terminalBenchReviewPaths(tc.command); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.command, got, tc.want)
		}
	}
}
