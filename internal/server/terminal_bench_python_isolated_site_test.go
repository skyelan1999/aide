package server

import (
	"reflect"
	"testing"
)

func TestTerminalBenchPythonIsolatedSiteMetadata(t *testing.T) {
	for _, command := range []string{
		"python3 -I -B /app/tool.py inspect",
		"/usr/local/bin/python3.13 -I -B ./tool.py inspect",
		"python3 -I -B /app/tool.py alpha && python3 -I -B /app/tool.py beta",
	} {
		executable := "python3"
		if command[0] == '/' {
			executable = "/usr/local/bin/python3.13"
		}
		want := map[string]any{"op": "python_runtime_metadata", "executable": executable, "path": "/app/tool.py"}
		if got := terminalBenchPythonMetadataRequest(command); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %#v, want %#v", command, got, want)
		}
	}
}

func TestTerminalBenchPythonIsolatedSiteRejectsUncertainTargets(t *testing.T) {
	for _, command := range []string{
		"python3 -I -B -c 'print(1)'", "python3 -I -B -m package",
		"python3 -I -B /tmp/tool.py", "python3 -I -B /app/tool.py | cat",
		"python3 -I -B /app/tool.py && python3 -B /app/tool.py",
		"PYTHONPATH=/tmp python3 -I -B /app/tool.py",
	} {
		if got := terminalBenchPythonMetadataRequest(command); got != nil {
			t.Errorf("%q: unexpected request %#v", command, got)
		}
	}
}
