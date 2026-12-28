package server

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestTerminalBenchPromptOutputMetadata(t *testing.T) {
	task := &Task{
		TerminalBenchBridgeRequired: true,
		Prompt:                      "Write /app/out/b.npz and /app/out/a.npz. Read /app/input.json. Ignore /app/elsewhere/c.npz.",
	}
	command := "python3 -I -S -B /app/main.py --config /app/input.json --output /app/out"
	want := []string{"/app/main.py", "/app/input.json", "/app/out", "/app/out/a.npz", "/app/out/b.npz"}
	if got := terminalBenchReviewPathsWithDiagnostics(task, command); !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata candidates = %q, want %q", got, want)
	}
}

func TestTerminalBenchPromptOutputMetadataBoundaries(t *testing.T) {
	const prompt = "Write /app/out/a.txt, /app/out/nested/b.txt, /app/out/../secret.txt, /app/out/id_rsa and /app/other/c.txt."
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{"tool --output /app/out", []string{"/app/out/a.txt", "/app/out/nested/b.txt"}},
		{"tool --outdir out", []string{"/app/out/a.txt", "/app/out/nested/b.txt"}},
		{"tool --unknown /app/out", nil},
		{"tool --output /app/out && other", nil},
		{"tool --output ../out", nil},
		{"tool --output /shared/out", nil},
		{"tool -- --output /app/out", nil},
	} {
		t.Run(tc.command, func(t *testing.T) {
			if got := terminalBenchPromptOutputPaths(prompt, tc.command, nil); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("metadata candidates = %q, want %q", got, tc.want)
			}
		})
	}
	task := &Task{Prompt: prompt}
	if got := terminalBenchReviewPathsWithDiagnostics(task, "tool --output /app/out"); len(got) != 1 {
		t.Fatalf("non-Harbor task gained candidates: %q", got)
	}
}

func TestTerminalBenchPromptOutputMetadataLimit(t *testing.T) {
	var prompt strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&prompt, "/app/out/file%02d.txt ", i)
	}
	got := terminalBenchPromptOutputPaths(prompt.String(), "tool --output /app/out", []string{"/app/out"})
	if len(got) != 16 || got[0] != "/app/out" || got[1] != "/app/out/file00.txt" || got[15] != "/app/out/file14.txt" {
		t.Fatalf("unexpected bounded candidates: %q", got)
	}
}
