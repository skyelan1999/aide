package server

import (
	"reflect"
	"testing"
)

func TestTerminalBenchPythonAliasMetadataRequest(t *testing.T) {
	for _, executable := range []string{"python", "/usr/local/bin/python", "/usr/bin/python"} {
		command := executable + " /app/tool.py inspect"
		want := map[string]any{"op": "python_runtime_metadata", "executable": executable, "path": "/app/tool.py"}
		if got := terminalBenchPythonMetadataRequest(command); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %#v, want %#v", command, got, want)
		}
	}
	for _, command := range []string{
		"/tmp/python /app/tool.py", "python2 /app/tool.py", "python /outside/tool.py",
		"export PYTHONPATH=/tmp; python /app/tool.py", "python /app/tool.py | cat",
	} {
		if got := terminalBenchPythonMetadataRequest(command); got != nil {
			t.Errorf("accepted uncertain command %q: %#v", command, got)
		}
	}
}
