package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchReviewKeepsSmallSourcesAfterOversizedCandidate(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for _, f := range []struct{ path, body string }{
		{"/app/a.ts", strings.Repeat("a", 30000)},
		{"/app/b.ts", strings.Repeat("b", 22000)},
		{"/app/z.ts", "export const finalValue = 1;"},
	} {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(f.path, f.body))
	}
	evidence := terminalBenchReviewEvidence(task, "cat /app/a.ts /app/b.ts /app/z.ts", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "export const finalValue = 1;") {
		t.Fatal("a large preceding source displaced a smaller relevant source")
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("evidence exceeded byte limit")
	}
}

func TestBenchReviewPrioritizesTestImportDependencies(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for i := 0; i < 4; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/aaa/%d.ts", i), strings.Repeat("x", 15000)))
	}
	files := []struct{ path, body string }{
		{"/app/tests/feature.test.ts", "import { value } from '../src/entry';\nexpect(value).toBe(1);"},
		{"/app/src/entry.ts", "import { value } from './value';\nexport { value };"},
		{"/app/src/value.ts", "export const value = 1;"},
	}
	for _, f := range files {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(f.path, f.body))
	}
	evidence := terminalBenchReviewEvidence(task, "npm test -- tests/feature.test.ts", func(ToolUse) bool { return true })
	for _, f := range files {
		if !strings.Contains(evidence, f.body) {
			t.Errorf("test dependency source missing: %s", f.path)
		}
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("evidence exceeded byte limit")
	}
}

func TestBenchTestReviewEntriesAreLiteralAndBounded(t *testing.T) {
	for _, tc := range []struct {
		command string
		count   int
	}{
		{"npm test -- tests/a.test.ts ./src/b.spec.tsx", 2},
		{"pnpm run test -- /app/tests/a.test.ts", 1},
		{"vitest run tests/a.test.ts", 1},
		{"node /app/node_modules/vitest/vitest.mjs run tests/a.test.ts", 1},
		{"node node_modules/vitest/vitest.mjs run tests/a.test.ts", 1},
		{"node /app/scripts/check.mjs tests/a.test.ts", 0},
		{"yarn test -- ../outside.test.ts", 0},
		{"npm test -- /output/outside.test.ts", 0},
		{"npm test -- 'tests/*.test.ts'", 0},
		{"npm test -- tests/a.test.ts && echo done", 0},
		{"npm test -- $TEST_PATH", 0},
	} {
		if got := terminalBenchTestReviewEntries(tc.command); len(got) != tc.count {
			t.Errorf("%q: got %v", tc.command, got)
		}
	}
}

func TestBenchTestReviewDoesNotExposeUnverifiedSources(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/tests/feature.test.ts", "import { value } from '../src/value';"),
		benchDependencyRead("/app/src/value.ts", "export const value = 1;"),
		{Tool: "run_shell", Args: `{"command":"touch /app/marker"}`, Result: "exit code: 0\n"},
	}}
	evidence := terminalBenchReviewEvidence(task, "npm test -- tests/feature.test.ts", func(u ToolUse) bool { return !strings.Contains(u.Args, "value.ts") })
	if strings.Contains(evidence, "export const value = 1;") {
		t.Fatal("unverified dependency was included")
	}
}

func TestBenchTestReviewPrioritizesConfigImports(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/aaa/%d.ts", i), strings.Repeat("x", 1000)))
	}
	files := []struct{ path, body string }{
		{"/app/vite.config.ts", "import { setup } from './src/setup';\nexport default { setup };"},
		{"/app/src/setup.ts", "export const setup = 1;"},
		{"/app/tests/feature.test.ts", "test('value', () => {});"},
	}
	for _, f := range files {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(f.path, f.body))
	}
	ev := terminalBenchReviewEvidence(task, "node /app/node_modules/vitest/vitest.mjs run tests/feature.test.ts", func(ToolUse) bool { return true })
	for _, f := range files {
		if !strings.Contains(ev, f.body) {
			t.Errorf("test configuration source missing: %s", f.path)
		}
	}
}

func TestBenchReviewPrioritizesObservedDefaultVitestSources(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for i := 0; i < 20; i++ {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/aaa/%d.ts", i), strings.Repeat("x", 1500)))
	}
	files := []struct{ path, body string }{
		{"/app/package.json", `{"scripts":{"test":"vitest run"}}`},
		{"/app/vite.config.ts", "export default { test: {} };"},
		{"/app/tests/example.test.ts", "import { value } from '../src/example';\ntest('value', () => value);"},
		{"/app/src/example.ts", "import { inner } from './inner';\nexport const value = inner;"},
		{"/app/src/inner.ts", "export const inner = 1;"},
	}
	for _, f := range files {
		task.ToolUses = append(task.ToolUses, benchDependencyRead(f.path, f.body))
	}
	evidence := terminalBenchReviewEvidence(task, "npm test -- --no-file-parallelism --no-cache", func(ToolUse) bool { return true })
	for _, f := range files {
		if !strings.Contains(evidence, f.body) {
			t.Errorf("default test source missing: %s", f.path)
		}
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("evidence exceeded byte limit")
	}
}

func TestBenchDefaultVitestCandidatesRequireObservedScript(t *testing.T) {
	sources := map[string]string{
		"/app/package.json":                   `{"scripts":{"test":"vitest run"}}`,
		"/app/tests/example.test.ts":          "import { value } from '../src/value';",
		"/app/src/value.ts":                   "export const value = 1;",
		"/app/node_modules/pkg/other.test.ts": "unrelated",
	}
	got := terminalBenchTestReviewDependencies("npm test", sources)
	if _, ok := got["/app/tests/example.test.ts"]; !ok {
		t.Fatal("observed default test was not selected")
	}
	if _, ok := got["/app/src/value.ts"]; !ok {
		t.Fatal("observed test dependency was not selected")
	}
	if _, ok := got["/app/node_modules/pkg/other.test.ts"]; ok {
		t.Fatal("dependency package test was selected")
	}
	for _, script := range []string{`{"scripts":{"test":"node custom.js"}}`, `{"scripts":{"test":"vitest run && other"}}`, `{}`} {
		sources["/app/package.json"] = script
		if _, ok := terminalBenchTestReviewDependencies("npm test", sources)["/app/tests/example.test.ts"]; ok {
			t.Fatalf("unverified default discovery for %s", script)
		}
	}
}

func TestBenchReviewInvalidReadDoesNotDiscardEarlierSources(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/package.json", `{"scripts":{"test":"vitest run"}}`),
		benchDependencyRead("/app/tests/example.test.ts", "import { value } from '../src/value';"),
		benchDependencyRead("/app/src/value.ts", "export const value = 1;"),
		{Tool: "read_file", Args: `{"path":"/usr/local/lib/tool.js"}`, Result: "read rejected"},
	}}
	evidence := terminalBenchReviewEvidence(task, "npm test", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, "export const value = 1;") {
		t.Fatal("a rejected read discarded previously observed source")
	}
	if strings.Contains(evidence, "/usr/local/lib/tool.js") {
		t.Fatal("invalid path was included as evidence")
	}
}

func TestBenchReviewPrioritizesPackageScriptUnderBytePressure(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	manifest := `{"scripts":{"test":"vitest run","pretest":"node setup.js"},"description":"` + strings.Repeat("m", 1500) + `"}`
	task.ToolUses = append(task.ToolUses, benchDependencyRead("/app/package.json", manifest))
	var imports strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&imports, "import './module%d';\n", i)
		body := fmt.Sprintf("export const value%d = 1;\n/*%s*/", i, strings.Repeat("x", 6900))
		task.ToolUses = append(task.ToolUses, benchDependencyRead(fmt.Sprintf("/app/tests/module%d.ts", i), body))
	}
	task.ToolUses = append(task.ToolUses, benchDependencyRead("/app/tests/feature.test.ts", imports.String()))
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"touch /app/marker"}`, Result: "exit code: 0\n"})
	evidence := terminalBenchReviewEvidence(task, "npm test -- tests/feature.test.ts", func(ToolUse) bool { return true })
	if !strings.Contains(evidence, manifest) {
		t.Fatal("the verified package script was displaced by test dependencies")
	}
	if len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatal("evidence exceeded byte limit")
	}
	evidence = terminalBenchReviewEvidence(task, "npm test -- tests/feature.test.ts", func(use ToolUse) bool {
		return !strings.Contains(use.Args, "package.json")
	})
	if strings.Contains(evidence, manifest) {
		t.Fatal("an unverified package script was included")
	}
}
