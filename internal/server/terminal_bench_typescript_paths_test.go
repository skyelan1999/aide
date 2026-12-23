package server

import (
	"strings"
	"testing"
)

func TestTerminalBenchRelatedTypeScriptPaths(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/tsconfig.json", "{\"compilerOptions\":{\"baseUrl\":\".\",\"paths\":{\"@/*\":[\"./src/*\"]}}}"),
		benchDependencyRead("/app/src/components/ItemClient.tsx", "export const ItemClient = () => null;"),
	}}
	file := Change{Path: "/app/app/items/page.tsx", Content: "import { ItemClient } from '@/components/ItemClient';"}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 2 || got[0].Path != "/app/tsconfig.json" || got[1].Path != "/app/src/components/ItemClient.tsx" {
		t.Fatalf("TypeScript alias evidence missing: got %+v", got)
	}
}

func TestTerminalBenchRelatedTypeScriptJSONCAndTransitivePaths(t *testing.T) {
	config := `{
		// Source aliases
		"compilerOptions": {
			"baseUrl": ".",
			"paths": {
				"@/*": ["./src/*",],
				"@/special": ["./lib/special.ts"],
			},
		},
		"comment": "https://example.org/a/*b*/",
		/* Keep strings intact. */
	}`
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/src/other.ts", "export const other = 1;"),
		benchDependencyRead("/app/lib/special.ts", "export const special = 1;"),
		benchDependencyRead("/app/src/special.ts", "export const wrong = 1;"),
		benchDependencyRead("/app/src/component.tsx", "import { other } from '@/other';"),
		benchDependencyRead("/app/tsconfig.json", config),
	}}
	file := Change{Path: "/app/page.tsx", Content: "import '@/component'; import '@/special';"}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	paths := map[string]bool{}
	for _, item := range got {
		paths[item.Path] = true
	}
	for _, p := range []string{"/app/tsconfig.json", "/app/src/component.tsx", "/app/src/other.ts", "/app/lib/special.ts"} {
		if !paths[p] {
			t.Fatalf("missing %s in %+v", p, got)
		}
	}
	if len(got) != 4 || paths["/app/src/special.ts"] {
		t.Fatalf("less-specific mapping was used: %+v", got)
	}
}

func TestTerminalBenchTypeScriptPathsRequireVerifiedConfigAndModule(t *testing.T) {
	config := benchDependencyRead("/app/tsconfig.json", `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`)
	module := benchDependencyRead("/app/src/item.ts", "export const item = 1;")
	file := Change{Path: "/app/page.ts", Content: "import { item } from '@/item';"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{config, module}}
	for _, rejected := range []string{config.Args, module.Args} {
		got := terminalBenchRelatedFiles(task, file, func(use ToolUse) bool { return use.Args != rejected })
		for _, item := range got {
			if item.Path == "/app/src/item.ts" {
				t.Fatalf("unverified dependency was included: %+v", got)
			}
		}
	}
	file.Content = "const example = '@/item';"
	if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true }); len(got) != 0 {
		t.Fatalf("a string literal selected alias evidence: %+v", got)
	}
}

func TestTerminalBenchTypeScriptPathsRejectUnsafeMappings(t *testing.T) {
	file := Change{Path: "/app/page.ts", Content: "import '@/item';"}
	for _, target := range []string{"../src/*", "./src/../*", "/output/*", "./src/%2e%2e/*", "./src/\\\\*", "./src/*/*", "./src/?*"} {
		t.Run(target, func(t *testing.T) {
			config := mustJSON(map[string]any{"compilerOptions": map[string]any{"paths": map[string]any{"@/*": []string{target}}}})
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
				benchDependencyRead("/app/src/item.ts", "export const item = 1;"),
				benchDependencyRead("/output/item.ts", "export const item = 1;"),
				benchDependencyRead("/app/tsconfig.json", config),
			}}
			if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true }); len(got) != 0 {
				t.Fatalf("unsafe mapping selected evidence: %+v", got)
			}
		})
	}
}

func TestTerminalBenchTypeScriptPathsUseNearestObservedConfig(t *testing.T) {
	file := Change{Path: "/app/packages/web/page.ts", Content: "import '@/item';"}
	root := benchDependencyRead("/app/tsconfig.json", `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`)
	nested := benchDependencyRead("/app/packages/web/tsconfig.json", `{"compilerOptions":{"paths":{"@/*":["./lib/*"]}}}`)
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		root, nested,
		benchDependencyRead("/app/src/item.ts", "export const item = 1;"),
		benchDependencyRead("/app/packages/web/lib/item.ts", "export const item = 2;"),
		benchDependencyRead("/app/packages/other/tsconfig.json", `{"compilerOptions":{"paths":{"@/*":["./lib/*"]}}}`),
	}}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 2 || got[0].Path != "/app/packages/web/tsconfig.json" || got[1].Path != "/app/packages/web/lib/item.ts" {
		t.Fatalf("unexpected nearest config evidence: %+v", got)
	}
	got = terminalBenchRelatedFiles(task, file, func(use ToolUse) bool { return use.Args != nested.Args })
	if len(got) != 0 {
		t.Fatalf("unverified nearest config fell back to parent: %+v", got)
	}
}

func TestTerminalBenchTypeScriptPathsRejectIncompleteConfig(t *testing.T) {
	for _, config := range []string{
		`{"compilerOptions":{"paths":{"@/*":["./src/*"]}} /* unfinished`,
		`{"extends":"./base.json","compilerOptions":{"paths":{"@/*":["./src/*"]}}}`,
		`{"compilerOptions":{"baseUrl":"../other","paths":{"@/*":["./src/*"]}}}`,
		strings.Repeat(" ", 32<<10) + `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`,
	} {
		wanted := map[string]bool{}
		if terminalBenchAddTypeScriptTargets(wanted, "/app/tsconfig.json", config, map[string]bool{"@/item": true}) || len(wanted) != 0 {
			t.Fatalf("incomplete configuration selected targets")
		}
	}
}
