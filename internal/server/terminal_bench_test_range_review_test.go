package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchTestReviewPrioritizesObservedRangeDependency(t *testing.T) {
	const dependency = "/app/src/large.ts"
	body := "/*" + strings.Repeat("x", 11900) + "*/\nexport const marker = 'RANGED_DEPENDENCY';\n"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/tests/example.test.ts", "import { value } from '../src/entry';"),
		benchDependencyRead("/app/src/entry.ts", "import { marker } from './large'; export const value = marker;"),
		{Tool: "read_file", Args: mustJSON(map[string]any{"path": dependency, "byteOffset": 0, "byteLimit": 12288}),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=%d nextByteOffset=%d more=true\n%s",
				dependency, approvalFingerprint(body), approvalFingerprint("snapshot"), 20000, len(body), body)},
	}}
	for i := 0; i < 4; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/noise/%d.ts", i), strings.Repeat("x", 21000)))
	}
	evidence := terminalBenchReviewEvidence(task, "npm test -- tests/example.test.ts", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "RANGED_DEPENDENCY") {
		t.Fatal("observed dependency range was displaced by unrelated source")
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("review evidence exceeded its byte budget")
	}
}

func TestBenchTestReviewRangeSnapshotOrdering(t *testing.T) {
	const source = "/app/src/large.ts"
	const child = "/app/src/child.ts"
	prefix := "import { child } from './child';\n" + strings.Repeat("p", 100)
	continuation := "CONTINUATION_MARKER"
	rangeRead := func(offset int, body, snapshot, hash string) ToolUse {
		return ToolUse{
			Tool: "read_file",
			Args: mustJSON(map[string]any{"path": source, "byteOffset": offset, "byteLimit": 1024}),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=1024\n%s",
				source, hash, snapshot, body),
		}
	}
	snapshot := approvalFingerprint("snapshot")
	for _, tc := range []struct {
		name, prefixHash, continuationSnapshot string
		childFirst, continuationFirst          bool
	}{
		{"same snapshot", approvalFingerprint(prefix), snapshot, true, true},
		{"different snapshot", approvalFingerprint(prefix), approvalFingerprint("other"), true, false},
		{"invalid prefix hash", approvalFingerprint("bad"), snapshot, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
				benchDependencyRead("/app/tests/example.test.ts", "import '../src/large';"),
				rangeRead(0, prefix, snapshot, tc.prefixHash),
				rangeRead(len(prefix), continuation, tc.continuationSnapshot, approvalFingerprint(continuation)),
				benchDependencyRead(child, "CHILD_MARKER"),
				benchDependencyRead("/app/aaa/noise.ts", "NOISE_MARKER"),
			}}
			evidence := terminalBenchReviewEvidence(task, "npm test -- tests/example.test.ts", func(ToolUse) bool { return true })
			noise := strings.Index(evidence, "NOISE_MARKER")
			childAt := strings.Index(evidence, "CHILD_MARKER")
			continuationAt := strings.Index(evidence, "CONTINUATION_MARKER")
			if noise < 0 || childAt < 0 || continuationAt < 0 {
				t.Fatal("fixture evidence missing")
			}
			if (childAt < noise) != tc.childFirst || (continuationAt < noise) != tc.continuationFirst {
				t.Fatalf("unexpected ordering: child=%d continuation=%d noise=%d", childAt, continuationAt, noise)
			}
		})
	}
}
