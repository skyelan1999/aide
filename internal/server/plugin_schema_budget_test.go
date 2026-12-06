package server

import (
	"strings"
	"testing"
)

func budgetTestSchema(name, padding string) any {
	return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": padding, "parameters": map[string]any{"type": "object"}}}
}

func TestPluginSchemaBudgetUsesWholeCapabilityPacks(t *testing.T) {
	core := budgetTestSchema("read_file", "core")
	first := budgetTestSchema("first_tool", strings.Repeat("a", 18<<10))
	second := budgetTestSchema("second_tool", strings.Repeat("b", 10<<10))
	seen := map[string]bool{"read_file": true}
	used := 0
	out := appendPluginSchemaPack([]any{core}, []any{first, first}, seen, &used, nil)
	out = appendPluginSchemaPack(out, []any{second}, seen, &used, nil)
	if len(out) != 2 || pluginSchemaName(out[1]) != "first_tool" || seen["second_tool"] {
		t.Fatalf("budget did not retain one deduplicated pack: %#v", out)
	}

	oversizedPack := []any{budgetTestSchema("part_one", strings.Repeat("x", 15<<10)), budgetTestSchema("part_two", strings.Repeat("y", 15<<10))}
	out = appendPluginSchemaPack(out, oversizedPack, seen, &used, nil)
	if seen["part_one"] || seen["part_two"] {
		t.Fatal("partial capability pack was exposed")
	}
}

func TestExecutionEnvironmentPluginSchemasRespectBudget(t *testing.T) {
	a := &App{executionEnvironment: &executionEnvironment{}}
	a.pluginRegistry.Plugins = []PluginManifest{{ID: "large", Enabled: true}, {ID: "small", Enabled: true}}
	a.pluginSurface = []byte(`{"plugins":[{"id":"large","tools":[{"name":"large_tool","executable":true,"description":"` + strings.Repeat("z", pluginSchemaContextBudget) + `"}]},{"id":"small","tools":[{"name":"small_tool","executable":true}]}]}`)
	task := &Task{Mode: "chat"}
	core := []any{pluginRoutingTool, budgetTestSchema("read_file", "")}
	out := a.routedPluginSchemasLocked(task, core, "anything")
	if len(out) != 3 || pluginSchemaName(out[2]) != "small_tool" {
		t.Fatalf("execution environment lost core tools or exceeded budget: %#v", out)
	}
}
