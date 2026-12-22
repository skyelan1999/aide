package server

import "testing"

func TestTerminalBenchPythonReviewTarget(t *testing.T) {
	for _, tc := range []struct {
		command, executable, entry string
	}{
		{"python3 -B /app/compute.py", "python3", "/app/compute.py"},
		{"python3 -I -S -B /app/compute.py", "python3", "/app/compute.py"},
		{"/usr/local/bin/python3.11 -I -S -B ./jobs/run.py --count 2", "/usr/local/bin/python3.11", "/app/jobs/run.py"},
		{"python3 -I -S -B -c 'print(1)'", "", ""},
		{"python3 -I -S -B -m package", "", ""},
		{"python3 -I -S -B /tmp/run.py", "", ""},
		{"python3 -I -S -B", "", ""},
		{"python3 -I -S -B /app/run.py && echo done", "", ""},
		{"/usr/local/bin/python3.11 ./jobs/run.py --count 2", "/usr/local/bin/python3.11", "/app/jobs/run.py"},
		{"python3 /app/run.py", "python3", "/app/run.py"},
		{"python3 -c 'print(1)'", "", ""},
		{"python3 -m package", "", ""},
		{"python3 -I /app/run.py", "", ""},
		{"env python3 /app/run.py", "", ""},
		{"PYTHONPATH=/app python3 /app/run.py", "", ""},
		{"python3 /app/run.py && echo done", "", ""},
		{"python3 ../run.py", "", ""},
		{"/app/python3 /app/run.py", "", ""},
		{"python3 /tmp/run.py", "", ""},
		{"python3 /app/.hidden.py", "", ""},
	} {
		t.Run(tc.command, func(t *testing.T) {
			exe, entry, ok := terminalBenchPythonReviewTarget(tc.command)
			if exe != tc.executable || entry != tc.entry || ok != (tc.executable != "") {
				t.Fatalf("got %q %q %v", exe, entry, ok)
			}
		})
	}
}
