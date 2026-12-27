package server

import (
	"reflect"
	"testing"
)

func TestTerminalBenchPythonVenvMetadataSelection(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    map[string]any
	}{
		{"/opt/example-venv/bin/python3 -I -S -B /app/tool.py", map[string]any{
			"op": "python_runtime_metadata", "executable": "/opt/example-venv/bin/python3", "path": "/app/tool.py",
		}},
		{"/opt/example-venv/bin/python3 -I -S -B -c 'import math; print(math.pi)'", map[string]any{
			"op": "python_inline_runtime_metadata", "executable": "/opt/example-venv/bin/python3", "source": "import math; print(math.pi)",
		}},
		{"/tmp/example-venv/bin/python3 -I -S -B /app/tool.py", nil},
		{"/opt/example-venv/../other/bin/python3 -I -S -B /app/tool.py", nil},
		{"/opt/example-venv/bin/not-python -I -S -B /app/tool.py", nil},
		{"PATH=/tmp /opt/example-venv/bin/python3 -I -S -B /app/tool.py", nil},
	} {
		if got := terminalBenchPythonMetadataRequest(tc.command); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %#v, want %#v", tc.command, got, tc.want)
		}
	}
}

func TestTerminalBenchPythonVenvExecutableEvidence(t *testing.T) {
	for _, command := range []string{
		"/opt/example-venv/bin/python3 -I -S -B /app/tool.py",
		"/opt/example-venv/bin/python3 -I -S -B -c 'import math; print(math.pi)'",
	} {
		if got, want := terminalBenchExecutableNames(command), []string{"/opt/example-venv/bin/python3"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", command, got, want)
		}
	}
}
