package server

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestTerminalBenchReviewPaths(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{"compiler -o result.bin ./input.src /output/report.txt", []string{"/app/result.bin", "/app/input.src", "/output/report.txt"}},
		{"compiler --output result input.src input.src", []string{"/app/result", "/app/input.src"}},
		{"compiler ../secret.txt /etc/passwd /app/.env /app/id_rsa /app/key.pem", nil},
		{"cd /app && compiler input.src", nil},
		{"env compiler input.src", nil},
		{"compiler -Cother input.src", nil},
		{"compiler \"$FILE\" input.src", nil},
		{"compiler *.src", nil},
		{"FOO=bar compiler input.src", nil},
	} {
		t.Run(tc.command, func(t *testing.T) {
			if got := terminalBenchReviewPaths(tc.command); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	command := "compiler " + strings.Repeat("input.src ", 2)
	for i := 0; i < 30; i++ {
		command += "file" + strconv.Itoa(i) + ".src "
	}
	if got := terminalBenchReviewPaths(command); len(got) != 16 {
		t.Fatalf("expected bounded list, got %d", len(got))
	}
}
