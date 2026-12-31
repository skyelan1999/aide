package server

import (
	"path"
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

func TestTerminalBenchReviewCoqOutputs(t *testing.T) {
	want := []string{"/app/Main.v", "/app/Main.vo", "/app/Main.vos", "/app/Main.vok", "/app/Main.glob", "/app/.Main.aux", "/app/.lia.cache", "/app/.nia.cache"}
	got := terminalBenchReviewPaths("coqc -q -vok -noglob -native-compiler no -Q . Top Main.v")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := terminalBenchReviewPaths("coqc -Q /app Top /app/Main.v"); !reflect.DeepEqual(got, want) {
		t.Fatalf("explicit workspace root: got %q, want %q", got, want)
	}
	for _, command := range []string{
		"coqc -Q /app/.. Top Main.v", "coqc -Q /etc Top Main.v", "coqc -Q /app/.private Top Main.v",
		"coqc -o elsewhere.vo Main.v", "coqc -unknown Main.v",
		"coqc ../Main.v", "coqc Main.v && echo done", "coqc \"$FILE\"",
		"coqc -native-compiler yes Main.v",
	} {
		got := terminalBenchReviewPaths(command)
		for _, p := range got {
			if strings.HasPrefix(path.Base(p), ".") {
				t.Errorf("%q unexpectedly inferred %q", command, p)
			}
		}
	}
}
