package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewDeduplicatesIdenticalServedRanges(t *testing.T) {
	const source = "/app/source.py"
	const dependency = "/app/dependency.py"
	body := "SOURCE_MARKER" + strings.Repeat("s", 9000)
	version := approvalFingerprint("source version")
	task := &Task{TerminalBenchBridgeRequired: true}
	for _, limit := range []int{9500, 10000, 10500, 11000, 11500, 12000} {
		task.ToolUses = append(task.ToolUses, ToolUse{
			Tool: "read_file", Args: mustJSON(map[string]any{"path": source, "byteOffset": 0, "byteLimit": limit}),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=%d nextByteOffset=%d more=false\n%s",
				source, approvalFingerprint(body), version, len(body), len(body), body),
		})
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": dependency}),
		Result: "Harbor file " + dependency + " SHA256 " + approvalFingerprint("DEPENDENCY_MARKER") + "\nDEPENDENCY_MARKER"})
	evidence := terminalBenchReviewEvidence(task, "python /app/source.py", func(ToolUse) bool { return true })
	if strings.Count(evidence, "SOURCE_MARKER") != 1 || !strings.Contains(evidence, "DEPENDENCY_MARKER") {
		t.Fatal("identical served ranges displaced other review evidence")
	}
}

func TestBenchReviewKeepsDifferentRangeVersions(t *testing.T) {
	const p = "/app/source.py"
	task := &Task{TerminalBenchBridgeRequired: true}
	for i, body := range []string{"FIRST_VERSION", "SECOND_VERSION"} {
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file",
			Args: mustJSON(map[string]any{"path": p, "byteOffset": 0, "byteLimit": 100 + i}),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=%d nextByteOffset=%d more=false\n%s",
				p, approvalFingerprint(body), approvalFingerprint(body+" version"), len(body), len(body), body)})
	}
	evidence := terminalBenchReviewEvidence(task, "python /app/source.py", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "FIRST_VERSION") || !strings.Contains(evidence, "SECOND_VERSION") {
		t.Fatal("different file versions were merged")
	}
}

func TestBenchReviewDeduplicatesLinesCoveredByVerifiedBytePrefix(t *testing.T) {
	const source = "/app/source.py"
	version := approvalFingerprint("source version")
	lines := make([]string, 10)
	for i := range lines {
		lines[i] = fmt.Sprintf("LINE_%02d_%s\n", i, strings.Repeat("x", 900))
	}
	body := strings.Join(lines, "")
	task := &Task{TerminalBenchBridgeRequired: true}
	add := func(mode string, start, limit int, content string) {
		args := map[string]any{"path": source}
		if mode == "bytes" {
			args["byteOffset"], args["byteLimit"] = start, limit
		} else {
			args["offset"], args["limit"] = start, limit
		}
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(args),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=%s size=%d more=false\n%s",
				source, approvalFingerprint(content), version, mode, len(body), content)})
	}
	add("bytes", 0, 12288, body)
	for limit := 4; limit <= 10; limit++ {
		add("lines", 0, limit, strings.Join(lines[:limit], ""))
	}
	add("lines", 1, 8, strings.Join(lines[1:9], ""))
	add("lines", 2, 1, "MISMATCHED_LINE\n")
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: `{"path":"/app/dep.py"}`,
		Result: "Harbor file /app/dep.py SHA256 " + approvalFingerprint("DEPENDENCY") + "\nDEPENDENCY"})
	evidence := terminalBenchReviewEvidence(task, "python /app/source.py", func(ToolUse) bool { return true })
	if strings.Count(evidence, "LINE_00_") != 1 || strings.Count(evidence, "LINE_01_") != 1 ||
		!strings.Contains(evidence, "MISMATCHED_LINE") || !strings.Contains(evidence, "DEPENDENCY") {
		t.Fatal("covered line ranges displaced the dependency")
	}
	evidence = terminalBenchReviewEvidence(task, "python /app/source.py", func(u ToolUse) bool {
		return !strings.Contains(u.Args, "byteOffset")
	})
	if !strings.Contains(evidence, "range=lines") {
		t.Fatal("unverified byte prefix removed line evidence")
	}
}
