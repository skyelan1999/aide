package server

import (
	"reflect"
	"testing"
)

func TestBenchLocalExecutableReviewMetadata(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{"/app/bin/tool --help", []string{"/app/bin/tool", "/app/bin", "/app"}},
		{"./tool --help", []string{"/app/tool", "/app"}},
		{"/app/tool input.txt", []string{"/app/tool", "/app", "/app/input.txt"}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			got := terminalBenchReviewPathsWithDiagnostics(&Task{TerminalBenchBridgeRequired: true}, tc.command)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("metadata paths = %q, want %q", got, tc.want)
			}
		})
	}
	for _, command := range []string{
		"/tmp/tool --help", "/app/../tmp/tool --help", "/app/.hidden --help",
		"/app/id_rsa --help", "./tool \"$ARG\"", "./tool; echo done",
	} {
		for _, p := range terminalBenchReviewPathsWithDiagnostics(&Task{TerminalBenchBridgeRequired: true}, command) {
			if p == "/app/tool" || p == "/app/.hidden" || p == "/app/id_rsa" || p == "/tmp/tool" {
				t.Errorf("unexpected executable metadata for %q: %q", command, p)
			}
		}
	}
}
