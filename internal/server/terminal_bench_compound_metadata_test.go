package server

import (
	"reflect"
	"testing"
)

func TestBenchCompoundDiagnosticMetadata(t *testing.T) {
	command := "pwd; stat -c '%F %a %n' /app/fixture /app/fixture/data.txt; sha256sum /app/fixture/data.txt; if [ -e /app/fixture/optional.txt ]; then stat /app/fixture/optional.txt; fi"
	if got, want := terminalBenchReviewPaths(command), []string{"/app/fixture", "/app/fixture/data.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("paths: got %q, want %q", got, want)
	}
	if got, want := terminalBenchExecutableNames(command), []string{"stat", "sha256sum"}; !reflect.DeepEqual(got, want) {
		t.Errorf("executables: got %q, want %q", got, want)
	}
}

func TestBenchCompoundDiagnosticMetadataBoundaries(t *testing.T) {
	for _, tc := range []struct {
		command string
		paths   []string
		prefix  int
	}{
		{"stat -c '%F;%a' /app/fixture/data.txt && sha256sum /app/fixture/data.txt", []string{"/app/fixture/data.txt"}, 2},
		{"stat /app/fixture/data.txt; cd /tmp; sha256sum /app/other.txt; if [ -e x ]; then true; fi", []string{"/app/fixture/data.txt"}, 1},
		{"cd /tmp; stat /app/fixture/data.txt; if [ -e x ]; then true; fi", nil, 0},
		{"stat /app/.env /etc/passwd /app/key.pem; if [ -e x ]; then true; fi", nil, 1},
		{"stat relative.txt; if [ -e x ]; then true; fi", nil, 1},
		{"stat /app/fixture/data.txt | sha256sum; if [ -e x ]; then true; fi", nil, 0},
		{"env PATH=/tmp stat /app/fixture/data.txt; if [ -e x ]; then true; fi", nil, 0},
		{"stat \"$FILE\"; if [ -e x ]; then true; fi", nil, 0},
		{"if true; then stat /app/fixture/data.txt; fi", nil, 0},
	} {
		t.Run(tc.command, func(t *testing.T) {
			if got := terminalBenchReviewPaths(tc.command); !reflect.DeepEqual(got, tc.paths) {
				t.Errorf("paths: got %q, want %q", got, tc.paths)
			}
			if got := len(terminalBenchDiagnosticPrefix(tc.command)); got != tc.prefix {
				t.Errorf("prefix length: got %d, want %d", got, tc.prefix)
			}
		})
	}
}
