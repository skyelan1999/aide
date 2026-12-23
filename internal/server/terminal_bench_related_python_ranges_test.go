package server

import (
	"fmt"
	"strings"
	"testing"
)

func benchRelatedByteRange(p, content, snapshot string, start, size int) ToolUse {
	end := start + len(content)
	return ToolUse{
		Tool: "read_file",
		Args: mustJSON(map[string]any{"path": p, "byteOffset": start, "byteLimit": 12288}),
		Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=%d nextByteOffset=%d more=%t\n%s",
			p, approvalFingerprint(content), snapshot, size, end, end < size, content),
	}
}

func TestBenchRelatedPythonImports(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/pkg/leaf.py", "value = 1\n"),
		benchDependencyRead("/app/pkg/helper.py", "from .leaf import value\n"),
		benchDependencyRead("/app/pkg/unrelated.py", "value = 2\n"),
	}}
	file := Change{Path: "/app/pkg/main.py", Content: "from .helper import value\n"}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 2 || got[0].Path != "/app/pkg/helper.py" || got[1].Path != "/app/pkg/leaf.py" {
		t.Fatalf("missing verified Python imports: %+v", got)
	}
}

func TestBenchRelatedPythonRangesRequireCompleteCurrentEvidence(t *testing.T) {
	const p = "/app/pkg/helper.py"
	body := "from .leaf import value\n#" + strings.Repeat("x", 15000) + "\n"
	version := approvalFingerprint("current snapshot")
	first := benchRelatedByteRange(p, body[:10000], version, 0, len(body))
	last := benchRelatedByteRange(p, body[10000:], version, 10000, len(body))
	leaf := benchDependencyRead("/app/pkg/leaf.py", "value = 1\n")
	file := Change{Path: "/app/pkg/main.py", Content: "from .helper import value\n"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{first, last, leaf}}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 2 || got[0].Path != p || got[0].Content != body ||
		got[0].Hash != approvalFingerprint(body) || got[1].Path != "/app/pkg/leaf.py" {
		t.Fatalf("complete range evidence missing: %d files", len(got))
	}
	cases := []struct {
		name   string
		uses   []ToolUse
		verify func(ToolUse) bool
	}{
		{"missing tail", []ToolUse{first, leaf}, func(ToolUse) bool { return true }},
		{"changed version", []ToolUse{first, benchRelatedByteRange(p, body[10000:], approvalFingerprint("other"), 10000, len(body)), leaf}, func(ToolUse) bool { return true }},
		{"gap", []ToolUse{first, benchRelatedByteRange(p, body[10001:], version, 10001, len(body)), leaf}, func(ToolUse) bool { return true }},
		{"overlap", []ToolUse{first, benchRelatedByteRange(p, body[9999:], version, 9999, len(body)), leaf}, func(ToolUse) bool { return true }},
		{"unverified tail", []ToolUse{first, last, leaf}, func(u ToolUse) bool { return !strings.Contains(u.Args, "10000") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task.ToolUses = tc.uses
			if got := terminalBenchRelatedFiles(task, file, tc.verify); len(got) != 0 {
				t.Fatalf("incomplete or stale evidence was included: %d files", len(got))
			}
		})
	}
}

func TestBenchRelatedPythonContinuedRangeAndTampering(t *testing.T) {
	const p = "/app/helper.py"
	body := "value = 1\n#" + strings.Repeat("x", 14000) + "\n"
	version := approvalFingerprint("current snapshot")
	first := benchRelatedByteRange(p, body[:10000], version, 0, len(body))
	last := benchRelatedByteRange(p, body[10000:], version, 10000, len(body))
	last.Args = mustJSON(map[string]any{"path": p, "byteOffset": 0, "byteLimit": 12288})
	last.Result = strings.Replace(last.Result, " more=false", " continued=true requestedByteOffset=0 servedByteOffset=10000 more=false", 1)
	file := Change{Path: "/app/main.py", Content: "import helper\n"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{first, last}}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 1 || got[0].Content != body {
		t.Fatal("continued byte range was not reconstructed")
	}
	task.ToolUses[1].Result = strings.Replace(last.Result, approvalFingerprint(body[10000:]), approvalFingerprint("tampered"), 1)
	if got = terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true }); len(got) != 0 {
		t.Fatal("tampered range was accepted")
	}
}

func TestBenchRelatedPythonPromptInputRanges(t *testing.T) {
	const p = "/app/input.py"
	body := "value = 1\n#" + strings.Repeat("x", 14000) + "\n"
	version := approvalFingerprint("current snapshot")
	task := &Task{TerminalBenchBridgeRequired: true, Prompt: "Use /app/input.py to create the output.", ToolUses: []ToolUse{
		benchRelatedByteRange(p, body[:10000], version, 0, len(body)),
		benchRelatedByteRange(p, body[10000:], version, 10000, len(body)),
	}}
	got := terminalBenchRelatedFiles(task, Change{Path: "/app/output.txt", Content: "result"}, func(ToolUse) bool { return true })
	if len(got) != 1 || got[0].Path != p || got[0].Content != body {
		t.Fatal("complete verified prompt input was omitted")
	}
}
