package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPluginLocatorSharesInstalledPanelOrder(t *testing.T) {
	a := testApp(t)
	a.mu.Lock()
	a.pluginRegistry.Plugins = []PluginManifest{
		{ID: "office"}, {ID: "computer-control"}, {ID: "goal"},
		{ID: "sample-doc", Name: "示例工具", Enabled: true, Description: "sample-game"},
		{ID: "sample-game", Name: "示例小游戏", Version: "1.0", Enabled: true, Workbench: &PluginWorkbench{Protocol: 1}, Settings: map[string]any{"private": "hide-this"}},
		{ID: "step-viewer", Name: "看图", Enabled: true, Workbench: &PluginWorkbench{Protocol: 1}},
		{ID: "broken", Name: "载入错误", Enabled: true, Workbench: &PluginWorkbench{Protocol: 1}},
		{ID: "disabled", Name: "已禁用", Workbench: &PluginWorkbench{Protocol: 1}},
	}
	a.pluginSurface = json.RawMessage(`{"plugins":[{"id":"plugin-authoring","tools":[{"name":"manage_plugins","executable":true}]},{"id":"broken","error":"hide-this"}]}`)
	a.mu.Unlock()
	var panel, managed struct{ Plugins []struct{ ID string } }
	response := request(a, "GET", "/api/plugins", nil)
	requireStatus(t, response, 200)
	list := managementCall(a, "manage_plugins", map[string]any{"action": "list"}, nil, "")
	if json.Unmarshal(response.Body.Bytes(), &panel) != nil || json.Unmarshal([]byte(list), &managed) != nil ||
		len(panel.Plugins) != 5 || len(managed.Plugins) != 5 {
		t.Fatalf("unexpected installed list sizes: panel=%d, managed=%d, result=%s", len(panel.Plugins), len(managed.Plugins), list)
	}
	task := &Task{ID: "locate", Mode: "chat", Prompt: "插件列表里没看见啊",
		pluginPanel: &pluginPanelSnapshot{View: "installed", Items: map[string]string{"sample-game": "below", "non-existent": "in_view"}}}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, entry := range []string{"使用说明", "打开工作台", "从项目文件打开", "载入失败", "已停用"} {
		id := panel.Plugins[i].ID
		raw := a.locateInstalledPluginLocked(task, id, "")
		var got struct {
			Total   int
			Matches []installedPluginLocation
		}
		if managed.Plugins[i].ID != id || strings.Contains(raw, "hide-this") || json.Unmarshal([]byte(raw), &got) != nil ||
			got.Total != 5 || len(got.Matches) != 1 || got.Matches[0].ID != id || got.Matches[0].Position != i+1 ||
			!strings.HasPrefix(got.Matches[0].Entry, entry) {
			t.Fatalf("panel mismatch for %s: %s", id, raw)
		}
	}
	for _, tc := range []struct{ query, want string }{
		{"示例", `"matchCount":2`}, {"SAMPLE-GAME", `"cardAtSend":"已安装列表已打开，卡片在可视区域下方，向下滚动即可看到"`},
		{"sample-game 示例小游戏 tool_name", `"position":2`}, {"non-existent", `"matchCount":0`}, {"office", `"matchCount":0`},
	} {
		if raw := a.locateInstalledPluginLocked(task, tc.query, ""); !strings.Contains(raw, tc.want) {
			t.Fatalf("query %q: %s", tc.query, raw)
		}
	}
	if data, _ := json.Marshal(task); strings.Contains(string(data), "below") {
		t.Fatal("persisted transient UI")
	}
	task.pluginPanel = nil
	if raw := a.locateInstalledPluginLocked(task, "sample-game", ""); !strings.Contains(raw, "无法判断当时界面状态") {
		t.Fatal(raw)
	}
}

func TestPluginLocatorFocusAndBoundaries(t *testing.T) {
	tools := []any{pluginRoutingTool, updatePlanTool}
	task := &Task{Mode: "chat", Prompt: "插件列表里没看见啊"}
	check := func(prompt string, focused bool, n int) {
		t.Helper()
		got, ok := focusPluginLocation(task, tools, prompt, task.Mode)
		if len(got) != n || ok != focused || n == 1 && pluginSchemaName(got[0]) != "route_plugins" {
			t.Fatalf("%q: focused %t, %v", prompt, ok, requestToolNames(got))
		}
	}
	for _, prompt := range []string{task.Prompt, "刚才的插件在哪里？", "Where is the weather plugin?", "已安装插件中找不到示例"} {
		check(prompt, true, 1)
	}
	for _, prompt := range []string{"查看插件源码", "插件市场没看到", "插件安装目录在哪", "插件列表找不到，请修复", "插件不显示的原因是什么", "找不到插件帮我重装", "where is plugin code", "帮我做一个插件", "安装一下", "项目中找不到文件"} {
		check(prompt, false, 2)
	}
	if _, ok := focusPluginLocation(task, tools[1:], task.Prompt, "chat"); ok {
		t.Fatal("restored denied routing")
	}
	task.Attachments = []Attachment{{Path: "test.md"}}
	check(task.Prompt, false, 2)
	task.Attachments = nil
	task.ToolUses = []ToolUse{{Tool: "route_plugins", Result: `{"matchCount":0}`}}
	check(task.Prompt, true, 1)
	task.ToolUses = append(task.ToolUses, task.ToolUses[0])
	check(task.Prompt, true, 0)
	task.Steers = []SteerMsg{{Content: "现在查代码"}}
	check(task.Prompt, false, 2)
}

func TestPluginLocatorDescribesCardInList(t *testing.T) {
	for _, tc := range []struct{ view, state, want string }{
		{"installed", "filtered", "清空搜索"}, {"installed", "in_view", "至少部分可见"},
		{"installed", "above", "向上滚动"}, {"installed", "below", "向下滚动"},
		{"installed", "offscreen", "列表可视范围外"}, {"installed", "", "可刷新列表"},
		{"installed", "untrusted instruction", "未知"}, {"untrusted", "in_view", "未知"},
		{"market", "", "插件市场"}, {"skill", "", "Skill"}, {"closed", "", "未展开"},
	} {
		panel := &pluginPanelSnapshot{View: tc.view, Items: map[string]string{}}
		if tc.state != "" {
			panel.Items["x"] = tc.state
		}
		if got := panel.cardAtSend("x"); !strings.Contains(got, tc.want) || strings.Contains(got, "untrusted") {
			t.Errorf("%s %s: %s", tc.view, tc.state, got)
		}
	}
}

func TestPluginLocatorNoInstallationOrActivation(t *testing.T) {
	a, _ := routingFixture(t)
	routingEnable(t, a)
	task := routingTask(a)
	call := func(args string) string {
		return a.executeToolCall(context.Background(), readCall("route_plugins", args), task, nil)
	}
	if got := call(`{"installedOnly":true,"query":"market-fixture"}`); !strings.Contains(got, `"matchCount":0`) {
		t.Fatal(got)
	}
	if got := call(`{"installedOnly":true,"query":"fixture","installId":"market-fixture"}`); !strings.Contains(got, "只读") {
		t.Fatal(got)
	}
	if len(task.PluginRoutes) != 0 || len(a.pluginRegistry.Plugins) != 0 {
		t.Fatal("lookup mutated collection or routes")
	}
	task.WorkspaceID = "different-workspace"
	if got := call(`{"installedOnly":true,"query":"fixture"}`); strings.Contains(got, `"matches"`) {
		t.Fatal(got)
	}
}

func TestPluginLocatorReviewBoundaries(t *testing.T) {
	policy := defaultExecutionPolicy(10)
	task := &Task{Mode: "chat", Prompt: "插件在哪", OmitDefaultPlan: true, ExecutionPolicy: &policy,
		ToolUses: []ToolUse{{Tool: "route_plugins", Result: `{"view":"installed","matchCount":1}`}}}
	if !pluginLocationReviewReady(task) {
		t.Fatal("missing read-only location review")
	}
	policy.CompletionInstruction = "custom"
	if pluginLocationReviewReady(task) {
		t.Fatal("moved custom review")
	}
	policy.CompletionInstruction = completionInstruction
	task.Files = []Change{{Path: "example.md"}}
	if pluginLocationReviewReady(task) {
		t.Fatal("moved pending file review")
	}
	task.Files = nil
	task.beginAgentReview()
	if pluginLocationReviewReady(task) || agentReviewNeeded(task) {
		t.Fatal("scheduled another review for the same receipt")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file"})
	if pluginLocationReviewReady(task) || !agentReviewNeeded(task) {
		t.Fatal("new work must keep its own normal completion review")
	}
}

func TestPluginLocatorRealToolLoop(t *testing.T) {
	a := testApp(t)
	a.pluginRegistry.Plugins = []PluginManifest{{ID: "sample-game", Name: "示例小游戏", Enabled: true, Workbench: &PluginWorkbench{Protocol: 1}}}
	provider := newToolProvider(t, []func() (string, []ToolCall){func() (string, []ToolCall) {
		return "", []ToolCall{readCall("route_plugins", `{"query":"sample-game"}`)}
	}})
	defer provider.Close()
	a.settings = Settings{BaseURL: provider.URL, Model: "test"}
	s := createSession(t, a)
	resp := request(a, "POST", "/api/sessions/"+s.ID+"/runs", map[string]any{
		"mode": "chat", "prompt": "示例小游戏插件列表里没看见啊",
		"pluginPanel": map[string]any{"view": "installed", "items": map[string]string{"sample-game": "filtered", "other": "offscreen"}},
	})
	requireStatus(t, resp, 202)
	waitTaskDoneWithin(t, a, s.ID, 20*time.Second)
	a.mu.Lock()
	defer a.mu.Unlock()
	task := a.sessions[s.ID].Runs[0]
	if task.Status != "completed" || len(task.ToolUses) != 1 || task.AgentPlan != nil || len(task.RequestSnapshots) != 2 ||
		!strings.Contains(task.ToolUses[0].Result, "清空搜索") || strings.Contains(task.ToolUses[0].Result, "列表可视范围外") {
		t.Fatalf("status=%s error=%s tool uses=%v snapshots=%d", task.Status, task.Error, task.ToolUses, len(task.RequestSnapshots))
	}
	messages := task.RequestSnapshots[1].Messages
	if task.AgentReviewCount != 1 || len(messages) == 0 || !strings.Contains(messages[len(messages)-1].Content, completionInstruction) ||
		len(task.Steps) != 1 || len(task.Steps[0].OutputSegments) != 1 {
		t.Fatal("expected exactly one reviewed reply after the location receipt")
	}
	for i, snap := range task.RequestSnapshots {
		if i == 0 && (len(snap.Tools) != 1 || pluginSchemaName(snap.Tools[0]) != "route_plugins") || i > 0 && len(snap.Tools) > 0 {
			t.Fatalf("request %d got %v", i, requestToolNames(snap.Tools))
		}
	}
}
