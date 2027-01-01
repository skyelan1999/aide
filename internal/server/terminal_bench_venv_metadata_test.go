package server

import (
	"reflect"
	"strings"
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

func TestTerminalBenchPythonVenvRunPathMetadata(t *testing.T) {
	const exe = "/opt/demo/bin/python3"
	const prefix = exe + " -I -S -B -c "
	const source = `import sys,runpy; sys.path.append("/opt/demo/lib/python3.12/site-packages"); sys.argv[0]="/app/job.py"; runpy.run_path(sys.argv[0], run_name="__main__")`
	const command = prefix + "'" + source + "' --input /app/data.txt"
	want := map[string]any{"op": "python_runtime_metadata", "executable": exe, "path": "/app/job.py"}
	if got := terminalBenchPythonMetadataRequest(command); !reflect.DeepEqual(got, want) {
		t.Errorf("runtime metadata = %v, want an isolated script request", got)
	}
	if entry, ok := terminalBenchPythonSourceEntry(command); !ok || entry != "/app/job.py" {
		t.Error("missing literal entry for source review")
	}
	for _, cmd := range []string{
		"PATH=/tmp " + command,
		command + " && other",
		command + " | cat",
		"python3 -I -S -B -c '" + source + "'",
		exe + " -I -B -c '" + source + "'",
		"/opt/other/bin/python3 -I -S -B -c '" + source + "'",
		"/opt/demo/bin/python3.11 -I -S -B -c '" + source + "'",
		prefix + "'" + strings.Replace(source, "/app/job.py", "/app/../job.py", 1) + "'",
		prefix + "'" + strings.Replace(source, "/app/job.py", "/app/.private/job.py", 1) + "'",
		prefix + "'" + strings.Replace(source, "/app/job.py", "/output/job.py", 1) + "'",
		prefix + "'" + strings.Replace(source, "sys.argv[0],", "sys.argv[1],", 1) + "'",
		prefix + "'" + strings.Replace(source, `"/app/job.py"`, `"/app/" + name`, 1) + "'",
		prefix + "'" + strings.Replace(source, "__main__", "other", 1) + "'",
		prefix + "'" + source + "; print(1)'",
		prefix + "'" + source + "' " + strings.Repeat("a ", 32),
	} {
		if _, ok := terminalBenchPythonSourceEntry(cmd); ok {
			t.Errorf("ambiguous command selected an entry: %q", cmd)
		}
		if got := terminalBenchPythonMetadataRequest(cmd); got != nil && got["op"] == "python_runtime_metadata" {
			t.Errorf("unexpected script metadata for %q", cmd)
		}
	}
}
