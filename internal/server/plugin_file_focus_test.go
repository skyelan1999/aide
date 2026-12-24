package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPluginFileFocus(t *testing.T) {
	p := PluginManifest{ID: "planner", Enabled: true, Workbench: &PluginWorkbench{Protocol: 1, FileExtensions: []string{".plan"}}, ToolRouting: &pluginToolRouting{
		pluginRouteMetadata: pluginRouteMetadata{Keywords: []string{"PlanCloud"}, Extensions: []string{".plan"}},
		Groups:              []pluginToolGroup{{Tools: []string{"plan_open", "plan_save"}}},
		FileFocus:           &pluginFileFocus{ReadTools: []string{"plan_open"}, Keywords: []string{"PlanCloud"}},
	}}
	app := &App{}
	app.pluginRegistry.Plugins = []PluginManifest{p}
	task := &Task{PluginRoutes: []string{"planner"}, pluginRouteToolNames: map[string]bool{"plan_open": true, "plan_save": true}}
	tools := []any{pluginRoutingTool}
	for _, name := range []string{"plan_open", "plan_save", "read_proposal", "run_shell", "update_plan"} {
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": name}})
	}
	check := func(prompt string, offered []any, focused bool, expected ...int) {
		t.Helper()
		out, ok := app.focusFileToolsLocked(task, offered, prompt)
		want := offered
		if focused {
			want = nil
			for _, i := range expected {
				want = append(want, tools[i])
			}
		}
		if ok != focused || !reflect.DeepEqual(out, want) {
			t.Fatalf("%s focused %v: %v, want %v", prompt, ok, requestToolNames(out), requestToolNames(want))
		}
	}
	check("只读写一份 demo.plan", tools, true, 0, 1, 2)
	check("查看提案并分步执行 demo.plan", tools, true, 0, 1, 2, 3, 5)
	check("只读 PlanCloud", tools, true, 0, 1)
	check("更新 demo.plan", tools[:2], true, 0, 1)
	for _, s := range []string{"generic", "run_shell with a.plan", "a.plan 和 b.docx", "shell b.plan", "a.plans"} {
		check(s, tools, false)
	}
	check("demo.plan", tools[1:], false)
	check("demo.plan", tools[:1], false)
	task.Attachments = []Attachment{{Path: "test.PLAN"}}
	check("read only", tools, true, 0, 1)
	task.Attachments = append(task.Attachments, Attachment{Path: "a.txt"})
	check("read only", tools, false)
	task.Attachments = nil
	task.AgentToolsSet = true
	check("demo.plan", tools, false)
	task.AgentToolsSet = false
	task.pluginRouteFocus = "other"
	check("demo.plan", tools, false)
	task.pluginRouteFocus = ""
	task.ToolUses = []ToolUse{{Tool: "route_plugins"}}
	check("demo.plan", tools, false)
	task.ToolUses = nil
	app.pluginRegistry.Plugins[0].Enabled = false
	check("demo.plan", tools, false)
	app.pluginRegistry.Plugins = []PluginManifest{p, p}
	check("demo.plan", tools, false)
	if err := validateToolRouting(p.ToolRouting); err != nil {
		t.Fatal(err)
	}
	p.ToolRouting.FileFocus.ReadTools = []string{"run_shell"}
	if validateToolRouting(p.ToolRouting) == nil {
		t.Fatal("accepted ungrouped tool")
	}
	p.ToolRouting.FileFocus.ReadTools = []string{"plan_open"}
	p.ToolRouting.FileFocus.Keywords = []string{"file"}
	if validateToolRouting(p.ToolRouting) == nil {
		t.Fatal("accepted undeclared keyword")
	}
}

func TestPluginFileFocusWorkflowPolicyOnce(t *testing.T) {
	a := &App{}
	policy := defaultExecutionPolicy(60)
	policy.AgentInstruction = "custom task policy"
	preview := &ContextPreview{fileFocused: true, Instruction: policy.AgentInstruction, Messages: []Message{{Role: "system"}, {Role: "user", Content: policy.AgentInstruction}}}
	a.applyWorkflowContextWithPolicy(preview, "workflow", "auto", policy)
	if strings.Count(preview.Messages[0].Content+preview.Messages[1].Content, policy.AgentInstruction) != 1 {
		t.Fatal("duplicated or lost the configured policy")
	}
}

func TestPluginFileFocusReviewsNewWorkWithoutReplayingPlaceholderPlan(t *testing.T) {
	preview := &ContextPreview{fileFocused: true, Tools: []any{pluginRoutingTool}}
	task := &Task{ToolUses: []ToolUse{{Tool: "plan_open"}}}
	task.seedInitialPlan(preview)
	if !task.OmitDefaultPlan || task.AgentPlan != nil || !agentReviewNeeded(task) {
		t.Fatal("focused read should review its evidence without a placeholder plan")
	}
	task.AgentReviewDone, task.AgentReviewCount, task.AgentReviewToolCount = true, 1, 1
	if agentReviewNeeded(task) {
		t.Fatal("repeated a review with no new tools or plan changes")
	}
	b, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	var restored Task
	if err = json.Unmarshal(b, &restored); err != nil || !restored.OmitDefaultPlan || restored.AgentPlan != nil {
		t.Fatalf("checkpoint lost plan state: %v", err)
	}
	restored.ToolUses = append(restored.ToolUses, ToolUse{Tool: "plan_open"})
	if !agentReviewNeeded(&restored) {
		t.Fatal("new work was not reviewed")
	}
	realPlan := &AgentPlan{Items: []AgentPlanItem{{Step: "read details", Status: "pending"}}}
	task.AgentPlan = realPlan
	task.seedInitialPlan(preview)
	if task.AgentPlan != realPlan || !agentReviewNeeded(task) {
		t.Fatal("ignored a real unfinished plan")
	}
	for _, p := range []*ContextPreview{{}, {fileFocused: true, Tools: []any{map[string]any{"type": "function", "function": map[string]any{"name": "update_plan"}}}}} {
		regular := &Task{}
		regular.seedInitialPlan(p)
		if regular.OmitDefaultPlan || regular.AgentPlan == nil || len(regular.AgentPlan.Items) != 3 {
			t.Fatal("missing normal initial plan")
		}
	}
}
