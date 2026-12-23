package server

import "testing"

func TestTerminalBenchTestDiscoveryIncludesVerifiedTest(t *testing.T) {
	const config = "/app/vite.config.ts"
	const testPath = "/app/src/lib/workflow.test.ts"
	const testContent = "import { expect, test } from 'vitest';\ntest('value', () => expect(1).toBe(1));"
	written := ToolUse{Tool: "write_file", Args: mustJSON(map[string]string{"path": testPath, "content": testContent}),
		Result: "Harbor file verified " + testPath + " SHA256 " + approvalFingerprint(testContent)}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		written, benchDependencyRead("/app/src/lib/unrelated.test.ts", "unrelated"),
	}}
	file := Change{Path: config, Content: "export default { test: { include: ['tests/**/*.test.ts', 'src/lib/workflow.test.ts'] } }"}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 1 || got[0].Path != testPath || got[0].Content != testContent {
		t.Fatalf("verified test discovery input missing: %+v", got)
	}
	if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return false }); len(got) != 0 {
		t.Fatalf("unverified test included: %+v", got)
	}
	file.Path = "/app/other.config.ts"
	if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true }); len(got) != 0 {
		t.Fatalf("unrelated configuration selected test: %+v", got)
	}
}

func TestTerminalBenchTestDiscoveryPathsAreBounded(t *testing.T) {
	wanted := map[string]bool{}
	content := `export default {
	  test: { coverage: { include: ['src/coverage.test.ts'] }, /* } */ include: ["./src/a.spec.ts", 'src/b.test.tsx',
	    '../outside.test.ts', '/app/absolute.test.ts', 'src/**/*.test.ts',
	    'src/not-a-test.ts', 'src/../escape.test.ts'] },
	  other: { include: ['src/unrelated.test.ts'] }
	}`
	terminalBenchAddTestIncludes(wanted, "/app/config/vitest.config.mts", content)
	if len(wanted) != 2 || !wanted["/app/config/src/a.spec.ts"] || !wanted["/app/config/src/b.test.tsx"] {
		t.Fatalf("unexpected test paths: %+v", wanted)
	}
	for _, config := range []string{"/app/other.config.ts", "/other/vite.config.ts"} {
		got := map[string]bool{}
		terminalBenchAddTestIncludes(got, config, content)
		if len(got) != 0 {
			t.Fatalf("unexpected paths for %s: %+v", config, got)
		}
	}
}

func TestTerminalBenchTestDiscoveryPreservesChangedConfigEvidence(t *testing.T) {
	oldTest := "/app/src/old.test.ts"
	newTest := "/app/src/new.test.ts"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead(oldTest, "old test"), benchDependencyRead(newTest, "new test"),
	}}
	file := Change{Path: "/app/vite.config.ts", Before: `export default { test: { include: ['src/old.test.ts'] } }`,
		Content: `export default { test: { include: ['src/new.test.ts'] } }`}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 2 {
		t.Fatalf("expected before and after test evidence, got %+v", got)
	}
}
