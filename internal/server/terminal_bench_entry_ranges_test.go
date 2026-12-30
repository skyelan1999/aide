package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestBenchPythonEntryReviewDoesNotSpendBudgetOnOverlappingRanges(t *testing.T) {
	const entry = "/app/check.py"
	var source strings.Builder
	for i := 0; source.Len() < 40000; i++ {
		fmt.Fprintf(&source, "# synthetic line %05d %s\n", i, strings.Repeat("x", 42))
	}
	source.WriteString("# UNIQUE_ENTRY_END\n")
	text := source.String()
	task := &Task{TerminalBenchBridgeRequired: true}
	for start := 0; start < len(text); start += 4096 {
		end := start + 12288
		if end > len(text) {
			end = len(text)
		}
		part := text[start:end]
		args := mustJSON(map[string]any{"path": entry, "byteOffset": start, "byteLimit": 12288})
		receipt := fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=%d nextByteOffset=%d more=%t\n%s", entry, approvalFingerprint(part), strings.Repeat("a", 64), len(text), end, end < len(text), part)
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: args, Result: receipt})
	}
	evidence := terminalBenchReviewEvidence(task, "python3 -I -S -B "+entry, func(ToolUse) bool { return true })
	covered := make([]bool, len(text))
	for _, use := range task.ToolUses {
		if !strings.Contains(evidence, use.Result) {
			continue
		}
		var args struct {
			ByteOffset int `json:"byteOffset"`
		}
		if err := json.Unmarshal([]byte(use.Args), &args); err != nil {
			t.Fatal(err)
		}
		_, body, _ := strings.Cut(use.Result, "\n")
		for i := args.ByteOffset; i < args.ByteOffset+len(body); i++ {
			covered[i] = true
		}
	}
	missing := 0
	for _, present := range covered {
		if !present {
			missing++
		}
	}
	if missing != 0 {
		t.Fatalf("overlapping reads displaced verified source bytes: missing=%d evidence bytes=%d", missing, len(evidence))
	}
	if dropped := terminalBenchRedundantEntryRanges(entry, task.ToolUses, func(ToolUse) bool { return false }); dropped != nil {
		t.Fatal("unverified ranges must not be discarded")
	}
	if dropped := terminalBenchRedundantEntryRanges(entry, task.ToolUses[1:], func(ToolUse) bool { return true }); dropped != nil {
		t.Fatal("incomplete coverage must not discard ranges")
	}
	old := task.ToolUses[0]
	old.Result = strings.Replace(old.Result, "snapshotID="+strings.Repeat("a", 64), "snapshotID="+strings.Repeat("b", 64), 1)
	versions := append(append([]ToolUse{}, task.ToolUses...), old)
	dropped := terminalBenchRedundantEntryRanges(entry, versions, func(use ToolUse) bool {
		return strings.Contains(use.Result, "snapshotID="+strings.Repeat("a", 64))
	})
	if dropped == nil || dropped.keep[old] || dropped.drop[old] || !dropped.keep[task.ToolUses[0]] {
		t.Fatal("only the verified current version may supersede old ranges")
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("review exceeded its byte limit")
	}
}
