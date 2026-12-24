package server

import (
	"reflect"
	"testing"
)

func TestTerminalBenchPythonSequenceMetadataRequest(t *testing.T) {
	want := map[string]any{"op": "python_runtime_metadata", "executable": "python3", "path": "/app/tool.py"}
	for _, command := range []string{
		"export SERVICE_USER=demo; python3 /app/tool.py inspect alpha; python3 /app/tool.py inspect beta",
		"export SERVICE_USER=demo SERVICE_PASS=sample && python3 /app/tool.py inspect alpha",
		"python3 /app/tool.py inspect alpha && python3 /app/tool.py inspect beta",
		"python3 -B /app/tool.py alpha; python3 -B ./tool.py beta",
	} {
		if got := terminalBenchPythonMetadataRequest(command); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %#v, want static metadata request %#v", command, got, want)
		}
	}
}

func TestTerminalBenchPythonSequenceRejectsUncertainTargets(t *testing.T) {
	for _, command := range []string{
		"export PATH=/tmp; python3 /app/tool.py",
		"export PYTHONPATH=/tmp; python3 /app/tool.py",
		"export LD_PRELOAD=/tmp/lib.so; python3 /app/tool.py",
		"export BASH_ENV=/tmp/start; python3 /app/tool.py",
		"export NAME; python3 /app/tool.py",
		"export NAME=$VALUE; python3 /app/tool.py",
		"cd /app && python3 tool.py",
		"python3 /app/tool.py; python3 /app/other.py",
		"python3 /app/tool.py; python3 -B /app/tool.py",
		"python3 /app/tool.py || python3 /app/tool.py",
		"python3 /app/tool.py | cat",
		"python3 /app/tool.py > /app/output",
		"python3 /app/tool.py; echo done",
		"python3 /app/tool.py; python3 /app/../outside.py",
		"python3 -c 'print(1)'; python3 /app/tool.py",
		"python3 /app/tool.py; python3 /app/tool.py; python3 /app/tool.py; python3 /app/tool.py; python3 /app/tool.py",
	} {
		if _, _, ok := terminalBenchPythonSequenceReviewTarget(command); ok {
			t.Errorf("accepted uncertain sequence %q", command)
		}
	}
}
