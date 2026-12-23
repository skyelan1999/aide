package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestTerminalBenchNodeReviewKeepsDirectDependencyWithinBudget(t *testing.T) {
	const entry = "/app/node_modules/demo/bin/check"
	const direct = "/app/node_modules/demo/lib/check.js"
	const nested = "/app/node_modules/demo/lib/_check.js"
	uses := []ToolUse{
		benchDependencyRead(entry, "require('../lib/check.js');"),
		benchDependencyRead(direct, "module.exports = require('./_check.js');"),
	}
	for i := 0; i < 5; i++ {
		body := strings.Repeat("x", 12000)
		if i == 0 {
			body = "const marker = 'NESTED';\n" + body[:12000-len("const marker = 'NESTED';\n")]
		}
		uses = append(uses, ToolUse{
			Tool: "read_file",
			Args: mustJSON(map[string]any{"path": nested, "byteOffset": i * 12000, "byteLimit": 12000}),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=100000 nextByteOffset=%d more=true\n%s",
				nested, approvalFingerprint(body), approvalFingerprint("snapshot"), (i+1)*12000, body),
		})
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	evidence := terminalBenchReviewEvidence(task, "node "+entry, func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "module.exports = require('./_check.js');") {
		t.Fatal("direct dependency was displaced by large transitive file ranges")
	}
	if !strings.Contains(evidence, "const marker = 'NESTED';") {
		t.Fatal("the transitive dependency prefix was displaced by later ranges")
	}
}

func TestTerminalBenchNodeReviewKeepsDependenciesBeforeEntryRanges(t *testing.T) {
	const entry = "/app/bin/check"
	const direct = "/app/lib/check.js"
	uses := []ToolUse{benchDependencyRead(direct, "export const DIRECT = 1;")}
	for i := 0; i < 5; i++ {
		body := strings.Repeat("x", 12000)
		if i == 0 {
			prefix := "require('../lib/check.js');\n"
			body = prefix + body[:12000-len(prefix)]
		}
		uses = append(uses, ToolUse{
			Tool: "read_file",
			Args: mustJSON(map[string]any{"path": entry, "byteOffset": i * 12000, "byteLimit": 12000}),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=100000 nextByteOffset=%d more=true\n%s",
				entry, approvalFingerprint(body), approvalFingerprint("snapshot"), (i+1)*12000, body),
		})
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	evidence := terminalBenchReviewEvidence(task, "node "+entry, func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "export const DIRECT = 1;") {
		t.Fatal("entry ranges displaced the direct dependency")
	}
}
