package server

import (
	"path/filepath"
	"slices"
	"strings"
)

// File focus changes the request payload only. It is never a permission grant
// or an enforcement mechanism for read-only sources.
type pluginFileFocus struct {
	ReadTools []string `json:"readTools"`
	Keywords  []string `json:"keywords,omitempty"`
}

func hasFocusTerm(query string, terms ...string) bool {
	for _, term := range terms {
		if routeContains(query, term) {
			return true
		}
	}
	return false
}

func (p PluginManifest) matchesFileFocus(query string) bool {
	if !p.Enabled || p.Workbench == nil || p.Workbench.Protocol != 1 || p.ToolRouting == nil || p.ToolRouting.FileFocus == nil || p.discovery() == nil {
		return false
	}
	registered := false
	for _, ext := range p.ToolRouting.Extensions {
		if slices.Contains(p.Workbench.FileExtensions, ext) {
			registered = true
			if routeContains(query, ext) {
				return true
			}
		}
	}
	return registered && hasFocusTerm(query, p.ToolRouting.FileFocus.Keywords...)
}

// Only project an unambiguous, opted-in file workflow. Keep the full eligible
// surface in the loop so explicit discovery can expand it on the next round.
// Caller holds a.mu, as for routedPluginSchemasLocked.
func (a *App) focusFileToolsLocked(task *Task, tools []any, prompt string) ([]any, bool) {
	if task == nil || task.AgentToolsSet || a.executionEnvironment != nil || task.TerminalBenchBridgeRequired || task.pluginRouteFocus != "" || len(task.pluginRouteToolNames) == 0 {
		return tools, false
	}
	for _, use := range task.ToolUses {
		if use.Tool == "route_plugins" {
			return tools, false
		}
	}
	query := pluginDocumentQuery(prompt, task.Attachments)
	var owner *PluginManifest
	for i := range a.pluginRegistry.Plugins {
		p := &a.pluginRegistry.Plugins[i]
		if p.matchesFileFocus(query) {
			if owner != nil {
				return tools, false
			}
			owner = p
		}
	}
	if owner == nil || !slices.Contains(task.PluginRoutes, owner.ID) {
		return tools, false
	}
	for _, file := range task.Attachments {
		if file.Directory || !slices.Contains(owner.Workbench.FileExtensions, strings.ToLower(filepath.Ext(file.Path))) {
			return tools, false
		}
	}
	// Do not displace another explicitly requested plugin or file editor.
	for _, p := range a.pluginRegistry.Plugins {
		if p.Enabled && p.ID != owner.ID && (routeContains(prompt, p.ID) || routeContains(prompt, p.Name) || p.Workbench != nil && hasFocusTerm(prompt, p.Workbench.FileExtensions...)) {
			return tools, false
		}
	}
	if hasFocusTerm(prompt, ".docx", ".pptx", ".pdf", ".xlsx", ".csv", ".md", ".py", ".sh", ".txt", "https://", "http://", "浏览器", "联网", "搜索网页", "运行脚本", "执行脚本", "终端", "运行以下命令", "使用命令", "用命令行", "命令行运行", "shell", "bash", "python", "browser", "web search", "导出到", "发送邮件") {
		return tools, false
	}
	readOnly := hasFocusTerm(strings.ReplaceAll(prompt, "只读写", ""), "只读", "仅查看", "仅查询", "read-only", "read only", "do not write") && !hasFocusTerm(prompt, "另存为", "提案", "修改后", "保存到", "导出", "export")
	// A dedicated file operation has its own proposal receipt. The general
	// planning and prior-proposal tools are useful for a wider workflow only.
	keep := map[string]bool{
		"route_plugins": true, "ask_user": true, "read_skill": true, "avatar_cue": true,
		"read_proposal": hasFocusTerm(prompt, "read_proposal", "已有提案", "之前的提案", "上次提案", "审阅提案", "查看提案", "previous proposal"),
		"update_plan":   hasFocusTerm(prompt, "update_plan", "分步执行", "维护计划", "进度计划", "制定计划", "先规划", "任务计划", "分阶段", "step by step", "execution plan"),
	}
	focus := owner.ToolRouting.FileFocus
	for _, group := range owner.ToolRouting.Groups {
		for _, name := range group.Tools {
			if task.pluginRouteToolNames[name] && (!readOnly || slices.Contains(focus.ReadTools, name)) {
				keep[name] = true
			}
		}
	}
	out := make([]any, 0, len(keep))
	router, reader := false, false
	for _, schema := range tools {
		name := pluginSchemaName(schema)
		if !keep[name] {
			if name == "" || routeContains(prompt, name) {
				return tools, false
			}
			continue
		}
		router = router || name == "route_plugins"
		reader = reader || slices.Contains(focus.ReadTools, name)
		out = append(out, schema)
	}
	if !router || !reader {
		return tools, false
	}
	return out, true
}
