package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestTerminalBenchReviewSnapshotIgnoresOnlyGeneratedReadGuidance(t *testing.T) {
	const file = "/app/source.txt"
	const content = "first line\nsecond line"
	for _, kind := range []string{"full", "bytes", "lines"} {
		t.Run(kind, func(t *testing.T) {
			snapshot := benchFileSnapshot{Exists: true, Version: "v1", Content: content, Hash: approvalFingerprint(content)}
			header := "Harbor file " + file + " SHA256 " + snapshot.Hash
			if kind != "full" {
				snapshot.RangeKind = kind
				header = fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=%s size=100 more=false",
					file, snapshot.Hash, approvalFingerprint(snapshot.Version), kind)
			}
			raw := header + "\n" + content
			guided := raw + "\n\n" + repeatedToolResultGuidance("read_file", raw, 3)
			for _, tc := range []struct {
				name, receipt string
				want          bool
			}{
				{"raw", raw, true},
				{"generated guidance", guided, true},
				{"arbitrary suffix", raw + "\n\n[系统提示] unverified", false},
				{"altered guidance", guided + " changed", false},
				{"changed content", strings.Replace(raw, "second line", "changed", 1), false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					use := ToolUse{Tool: "read_file", Result: tc.receipt}
					if got := terminalBenchReviewSnapshotMatches(use, file, snapshot); got != tc.want {
						t.Fatalf("snapshot match = %v, want %v", got, tc.want)
					}
				})
			}
		})
	}
}

func TestTerminalBenchRepeatedReadRevalidatesGuidedReceipt(t *testing.T) {
	const file = "/app/source.txt"
	const content = "first"
	snapshot := benchFileSnapshot{Exists: true, Version: "range:v1", RangeKind: "bytes",
		Content: content, Hash: approvalFingerprint(content)}
	raw := fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=10 nextByteOffset=5 more=true\n%s",
		file, snapshot.Hash, approvalFingerprint(snapshot.Version), content)
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{
		Tool: "read_file", Args: `{"path":"/app/source.txt","byteOffset":0,"byteLimit":5}`,
		Result: raw + "\n\n" + repeatedToolResultGuidance("read_file", raw, 3),
	}}}
	ranges := map[string]any{"byteOffset": int64(0), "byteLimit": int64(5)}
	got := terminalBenchRepeatedReadGuidance(task, file, ranges, func(use ToolUse) bool {
		return terminalBenchReviewSnapshotMatches(use, file, snapshot)
	})
	if !strings.Contains(got, "重复读取已抑制") || !strings.Contains(got, "nextByteOffset=5") {
		t.Fatalf("verified receipt did not suppress a duplicate: %q", got)
	}
	snapshot.Content = "other"
	snapshot.Hash = approvalFingerprint(snapshot.Content)
	if got := terminalBenchRepeatedReadGuidance(task, file, ranges, func(use ToolUse) bool {
		return terminalBenchReviewSnapshotMatches(use, file, snapshot)
	}); got != "" {
		t.Fatalf("changed snapshot suppressed a fresh read: %q", got)
	}
}
