package server

import (
	"reflect"
	"testing"
)

func TestTerminalBenchPythonInlineEnvironmentMetadata(t *testing.T) {
	want := map[string]any{"op": "python_runtime_metadata", "executable": "/usr/local/bin/python3.13", "path": "/app/tools/gateway.py"}
	for _, command := range []string{
		"SERVICE_USER=demo SERVICE_KEY='sample' /usr/local/bin/python3.13 -B /app/tools/gateway.py inspect",
		"SERVICE_USER=demo PYTHONPATH=/usr/local/lib/python3.13/site-packages /usr/local/bin/python3.13 -P -S -B /app/tools/gateway.py inspect",
		"/usr/local/bin/python3.13 -P -S -B /app/tools/gateway.py inspect",
	} {
		if got := terminalBenchPythonMetadataRequest(command); !reflect.DeepEqual(got, want) {
			t.Errorf("metadata target missing for literal invocation: got %#v, want %#v", got, want)
		}
	}
}

func TestTerminalBenchPythonInlineEnvironmentRejectsUncertainTargets(t *testing.T) {
	for _, command := range []string{
		"PATH=/tmp /usr/local/bin/python3.13 -B /app/tools/gateway.py",
		"SERVICE_USER=one SERVICE_USER=two /usr/local/bin/python3.13 -B /app/tools/gateway.py",
		"PYTHONPATH=/usr/local/lib/python3.13/site-packages python3 -P -S -B /app/tools/gateway.py",
		"PYTHONPATH= /usr/local/bin/python3.13 -P -S -B /app/tools/gateway.py",
		"PYTHONHOME=/tmp /usr/local/bin/python3.13 -B /app/tools/gateway.py",
		"LD_PRELOAD=/tmp/lib.so /usr/local/bin/python3.13 -B /app/tools/gateway.py",
		"PYTHONPATH=/tmp /usr/local/bin/python3.13 -P -S -B /app/tools/gateway.py",
		"PYTHONPATH=/usr/local/lib/python3.12/site-packages /usr/local/bin/python3.13 -P -S -B /app/tools/gateway.py",
		"PYTHONPATH=/usr/local/lib/python3.13/site-packages /usr/local/bin/python3.13 -B /app/tools/gateway.py",
		"SERVICE_KEY=$VALUE /usr/local/bin/python3.13 -B /app/tools/gateway.py",
		"SERVICE_USER=demo /usr/local/bin/python3.13 -B /outside/gateway.py",
		"SERVICE_USER=demo /usr/local/bin/python3.13 -B /app/tools/gateway.py | cat",
	} {
		if got := terminalBenchPythonMetadataRequest(command); got != nil {
			t.Errorf("accepted uncertain target: %#v", got)
		}
	}
}
