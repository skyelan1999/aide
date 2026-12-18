package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewRelativeArguments(t *testing.T) {
	tests := []struct {
		command string
		path    string
		want    int
	}{
		{"cc -o output src.c", "/app/src.c", 0},
		{"cc -o output ./src.c", "/app/src.c", 0},
		{"cc -o output 'src/main.c'", "/app/src/main.c", 0},
		{"cc -o output src.c", "/app/src.c.bak", 5},
		{"cc -o output ../src.c", "/app/src.c", 5},
		{"cd src && cc main.c", "/app/main.c", 5},
		{"cc -o output \"$SOURCE\"", "/app/src.c", 5},
	}
	for _, tt := range tests {
		t.Run(tt.command+" "+tt.path, func(t *testing.T) {
			if got := terminalBenchReviewFilePriority(tt.path, tt.command, nil, false); got != tt.want {
				t.Fatalf("priority = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestBenchReviewRelativeEntrypoint(t *testing.T) {
	read := func(path, content string) ToolUse {
		return ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": path}),
			Result: "Harbor file " + path + " SHA256 " + approvalFingerprint(content) + "\n" + content}
	}
	task := &Task{TerminalBenchBridgeRequired: true}
	task.ToolUses = append(task.ToolUses, read("/app/src.c", "current source"))
	// A shell execution may change the file, so the older read needs a live check.
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"cc -c other.c"}`, Result: "exit code: 0\n"})
	for i := 0; i < 12; i++ {
		task.ToolUses = append(task.ToolUses, read(fmt.Sprintf("/app/a/%02d.txt", i), strings.Repeat("x", 6000)))
	}
	evidence := terminalBenchReviewEvidence(task, "cc -o output src.c", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "current source") {
		t.Fatal("relative entrypoint was displaced by unrelated evidence")
	}
	evidence = terminalBenchReviewEvidence(task, "cc -o output src.c", func(use ToolUse) bool {
		return !strings.Contains(use.Args, "src.c")
	})
	if strings.Contains(evidence, "current source") {
		t.Fatal("unverified source was retained")
	}
}
