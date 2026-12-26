package server

import (
	"reflect"
	"testing"
)

func TestBenchPythonAssignedExecutableMetadata(t *testing.T) {
	tests := []struct {
		command string
		want    []string
	}{
		{"DEMO_USER=sample DEMO_MODE=read /usr/local/bin/python3.13 -I -B /app/tool.py inspect", []string{"/usr/local/bin/python3.13"}},
		{"PYTHONPATH=/usr/local/lib/python3.13/site-packages /usr/local/bin/python3.13 -P -S -B /app/tool.py inspect", []string{"/usr/local/bin/python3.13"}},
		{"DEMO_MODE=read python3 -I -S -B /app/tool.py", []string{"python3"}},
		{"PYTHONPATH=/tmp /usr/local/bin/python3.13 -P -S -B /app/tool.py", nil},
		{"LD_PRELOAD=/tmp/lib.so python3 /app/tool.py", nil},
		{"PATH=/tmp python3 /app/tool.py", nil},
		{"DEMO_MODE=read python3 /app/../outside.py", nil},
	}
	for _, tc := range tests {
		t.Run(tc.command, func(t *testing.T) {
			if got := terminalBenchExecutableNames(tc.command); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}
