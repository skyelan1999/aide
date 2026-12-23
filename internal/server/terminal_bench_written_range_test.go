package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewDeduplicatesRangesCoveredByVerifiedWrite(t *testing.T) {
	const source = "/app/entry.py"
	body := "ENTRY_MARKER\n" + strings.Repeat("x", 12000) + "\nTAIL_MARKER\n"
	version := approvalFingerprint("source version")
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{
		Tool: "write_file", Args: mustJSON(map[string]any{"path": source, "content": body}),
		Result: "Harbor file verified " + source + " SHA256 " + approvalFingerprint(body),
	}}}
	addRange := func(mode string, offset, limit int, part string) {
		args := map[string]any{"path": source}
		if mode == "bytes" {
			args["byteOffset"], args["byteLimit"] = offset, limit
		} else {
			args["offset"], args["limit"] = offset, limit
		}
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(args),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=%s size=%d more=false\n%s",
				source, approvalFingerprint(part), version, mode, len(body), part)})
	}
	addRange("bytes", 0, 12288, body)
	addRange("lines", 0, 1, "ENTRY_MARKER\n")
	addRange("lines", 1, 2, strings.TrimPrefix(body, "ENTRY_MARKER\n"))
	addRange("lines", 4, 1, "OLDER_VERSION\n")
	task.ToolUses = append(task.ToolUses, benchDependencyRead("/app/dependency.py", "DEPENDENCY_MARKER"))
	evidence := terminalBenchReviewEvidence(task, "python /app/entry.py", func(ToolUse) bool { return true })
	if strings.Count(evidence, "ENTRY_MARKER") != 1 || !strings.Contains(evidence, "DEPENDENCY_MARKER") ||
		!strings.Contains(evidence, "OLDER_VERSION") {
		t.Fatalf("verified write and matching ranges duplicated or displaced evidence: marker=%d dependency=%v older=%v",
			strings.Count(evidence, "ENTRY_MARKER"), strings.Contains(evidence, "DEPENDENCY_MARKER"), strings.Contains(evidence, "OLDER_VERSION"))
	}
}

func TestBenchReviewDoesNotDeduplicateWithUnverifiedWrite(t *testing.T) {
	const source = "/app/entry.py"
	body := "SOURCE_MARKER\n"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "write_file", Args: mustJSON(map[string]any{"path": source, "content": body}),
			Result: "Harbor file verified " + source + " SHA256 " + approvalFingerprint(body)},
		{Tool: "read_file", Args: `{"path":"/app/entry.py","byteOffset":0,"byteLimit":100}`,
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=%d more=false\n%s",
				source, approvalFingerprint(body), approvalFingerprint("snapshot"), len(body), body)},
	}}
	evidence := terminalBenchReviewEvidence(task, "python /app/entry.py", func(u ToolUse) bool { return u.Tool != "write_file" })
	if !strings.Contains(evidence, "rangeSHA256=") {
		t.Fatal("unverified write removed the range evidence")
	}
}
