package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestTerminalBenchNodeReviewPrioritizesObservedDependencies(t *testing.T) {
	uses := []ToolUse{
		benchDependencyRead("/app/node_modules/demo/bin/check", "require('../lib/check.js');"),
		benchDependencyRead("/app/node_modules/demo/lib/check.js", "module.exports = require('./_check.js');"),
		benchDependencyRead("/app/node_modules/demo/lib/_check.js", "export const check = 1;"),
	}
	for i := 0; i < 5; i++ {
		uses = append(uses, benchDependencyRead(fmt.Sprintf("/app/a%d.js", i), strings.Repeat("x", 12000)))
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	command := "NODE_DISABLE_COMPILE_CACHE=1 /usr/local/bin/node /app/node_modules/demo/bin/check --check"
	evidence := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true })
	for _, p := range []string{"/app/node_modules/demo/bin/check", "/app/node_modules/demo/lib/check.js", "/app/node_modules/demo/lib/_check.js"} {
		if !strings.Contains(evidence, "file "+p+"\n") {
			t.Fatalf("observed dependency %s missing from bounded review evidence", p)
		}
	}
}

func TestTerminalBenchNodeReviewIncludesVerifiedPrefixes(t *testing.T) {
	const entry = "/app/node_modules/demo/bin/check"
	const direct = "/app/node_modules/demo/lib/check.js"
	const nested = "/app/node_modules/demo/lib/_check.js"
	uses := []ToolUse{benchDependencyRead(entry, "require('../lib/check.js');")}
	for _, item := range []struct{ path, body string }{
		{direct, "module.exports = require('./_check.js');"},
		{nested, "const marker = 'NESTED_PREFIX';"},
	} {
		uses = append(uses, ToolUse{Tool: "read_file",
			Args: mustJSON(map[string]any{"path": item.path, "byteOffset": 0, "byteLimit": 12288}),
			Result: fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=bytes size=%d nextByteOffset=%d more=true\n%s",
				item.path, approvalFingerprint(item.body), approvalFingerprint("snapshot"), 100000, len(item.body), item.body)})
	}
	for i := 0; i < 5; i++ {
		uses = append(uses, benchDependencyRead(fmt.Sprintf("/app/a%d.js", i), strings.Repeat("x", 12000)))
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	command := "/usr/local/bin/node " + entry + " --check"
	evidence := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "module.exports = require('./_check.js');") || !strings.Contains(evidence, "NESTED_PREFIX") {
		t.Fatal("verified dependency prefixes were omitted")
	}
	evidence = terminalBenchReviewEvidence(task, command, func(use ToolUse) bool {
		return !strings.Contains(use.Args, direct)
	})
	if strings.Contains(evidence, "NESTED_PREFIX") {
		t.Fatal("followed an unverified dependency")
	}
}

func TestTerminalBenchNodeReviewRejectsAmbiguousCommandsAndPaths(t *testing.T) {
	for _, command := range []string{
		`node -e 'require("./check.js")'`,
		"node /app/check.js && echo done",
		"PATH=/tmp node /app/check.js",
		"node /output/check.js",
		"node /app/../output/check.js",
		"node /app/id_rsa",
	} {
		if _, ok := terminalBenchNodeReviewTarget(command); ok {
			t.Errorf("unexpected evidence target for %q", command)
		}
	}
	const entry = "/app/bin/check"
	sources := map[string]terminalBenchNodeSource{
		entry:              {content: "require('../../output/other.js');", use: ToolUse{}},
		"/output/other.js": {content: "export const outside = 1;", use: ToolUse{}},
	}
	if len(terminalBenchNodeReviewDependencies(entry, sources, func(ToolUse) bool { return true })) != 0 {
		t.Fatal("followed an import outside the trial root")
	}
}
