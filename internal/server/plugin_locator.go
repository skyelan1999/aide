package server

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const maxPluginPanelItems = 256

// A snapshot describes only the sending client's panel at submit time. The
// registry alone determines installation, enabled state, order and actions.
type pluginPanelSnapshot struct {
	View  string            `json:"view"`
	Items map[string]string `json:"items,omitempty"`
}

// Describe the card relative to its scroll container. "Offscreen" alone can
// be mistaken for a hidden panel or a window on a different monitor.
func (s *pluginPanelSnapshot) cardAtSend(id string) string {
	if s != nil {
		switch s.View {
		case "market":
			return "当时在插件市场，请切到已安装"
		case "skill":
			return "当时在 Skill 视图，请切到插件的已安装列表"
		case "closed":
			return "当时插件面板未展开"
		case "installed":
			state, listed := s.Items[id]
			if !listed {
				return "当时的已安装列表没有此卡片，可刷新列表"
			}
			switch state {
			case "in_view":
				return "当时卡片至少部分可见"
			case "below":
				return "已安装列表已打开，卡片在可视区域下方，向下滚动即可看到"
			case "above":
				return "已安装列表已打开，卡片在可视区域上方，向上滚动即可看到"
			case "offscreen":
				return "已安装列表已打开，卡片在列表可视范围外，可滚动查找"
			case "filtered":
				return "已安装列表的搜索条件隐藏了卡片，清空搜索或改搜插件 ID"
			}
		}
	}
	return "未知，无法判断当时界面状态"
}

// Only focus short, standalone UI questions. In particular, a request to
// diagnose or change the product must retain its normal development tools.
func pluginLocationQuestion(task *Task, prompt, mode string) bool {
	if task == nil || mode != "chat" || task.AgentToolsSet || task.TerminalBenchBridgeRequired ||
		task.AgentDepth != 0 || task.FileAppliedFrom != "" || len(task.Attachments) != 0 || len(task.Steers) != 0 {
		return false
	}
	q := strings.TrimRight(strings.ToLower(strings.TrimSpace(prompt)), "。？?！!.")
	if utf8.RuneCountInString(q) > 80 || strings.ContainsAny(q, "\n；;，,。:：?？") ||
		!hasFocusTerm(q, "插件", "plugin", "plug-in") {
		return false
	}
	if hasFocusTerm(strings.ReplaceAll(q, "已安装", ""), "市场", "目录", "路径", "代码", "源码", "原因", "修", "排查", "实现", "开发", "调试", "编译", "测试", "报错",
		"安装", "重装", "卸载", "启用", "升级", "运行", "帮我打开", "权限", "命令", "工具调用", "market", "directory", "path", "debug", "fix", "source", "code",
		"implement", "why", "install", "reinstall", "test", "run", "and") {
		return false
	}
	return hasFocusTerm(q, "没看见", "没看到", "看不见", "看不到", "找不到", "没找到", "不显示", "在哪", "哪里打开", "怎么打开", "怎么找", "定位插件",
		"where", "can't find", "can't see", "not showing", "not visible", "how to open")
}

const pluginLocationHint = "用户要找插件入口。用 route_plugins 传 installedOnly=true 和插件 ID 或名称，优先使用上轮已确认的对象。目标不明时问名称。根据最新回执简短说明卡片位置，优先引导点击回复下方的定位按钮，再按 entry 操作。以 cardAtSend 为准，勿猜测缓存、窗口或刷新问题。无需读文件、查市场或操作电脑。"

// With a terminal, read-only location result the next response can review
// the complete evidence and answer in one pass. Do not move a custom review
// or one covering any other work ahead of its normal checkpoint.
func pluginLocationReviewReady(task *Task) bool {
	if !task.OmitDefaultPlan || task.AgentPlan != nil || len(task.Files) != 0 || len(task.ToolUses) == 0 ||
		taskExecutionPolicy(task).CompletionInstruction != completionInstruction || !agentReviewNeeded(task) {
		return false
	}
	for _, use := range task.ToolUses {
		var receipt struct{ View string }
		if use.Who == "sub" || use.Tool != "route_plugins" || json.Unmarshal([]byte(use.Result), &receipt) != nil || receipt.View != "installed" {
			return false
		}
	}
	return true
}

// Call with a.mu held, after normal tool filtering. Never add an unavailable
// router. A miss permits one refined search. Steering restores normal routing.
func focusPluginLocation(task *Task, tools []any, prompt, mode string) ([]any, bool) {
	if !pluginLocationQuestion(task, prompt, mode) {
		return tools, false
	}
	for _, schema := range tools {
		if pluginSchemaName(schema) != "route_plugins" {
			continue
		}
		attempts := 0
		for _, use := range task.ToolUses {
			if use.Who == "sub" || use.Tool != "route_plugins" {
				continue
			}
			attempts++
			var result struct {
				MatchCount int `json:"matchCount"`
			}
			if attempts >= 2 || json.Unmarshal([]byte(use.Result), &result) == nil && result.MatchCount > 0 {
				return nil, true
			}
		}
		return []any{schema}, true
	}
	return tools, false
}

type installedPluginLocation struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Position   int    `json:"position"`
	Enabled    bool   `json:"enabled"`
	LoadFailed bool   `json:"loadFailed"`
	Entry      string `json:"entry"`
	CardAtSend string `json:"cardAtSend"`
}

func installedPluginEntry(p PluginManifest, failed bool) string {
	switch {
	case !p.Enabled:
		return "已停用，需用户启用"
	case failed:
		return "载入失败，查看错误详情"
	case p.Workbench == nil || p.Workbench.Protocol != 1:
		return "使用说明，无独立工作台"
	case p.ID == "step-viewer" || p.ID == "video-preview": // AidePluginGuide.fileFirst
		return "从项目文件打开"
	default:
		return "打开工作台"
	}
}

// Match exact IDs before names, then allow the same partial query that the
// installed tab accepts. Keep registry order within a tier, including ties.
func pluginLocationRank(p PluginManifest, q string) int {
	switch {
	case strings.EqualFold(q, p.ID):
		return 4
	case strings.EqualFold(q, p.Name):
		return 3
	case routeContains(q, p.ID) || routeContains(q, p.Name):
		return 2
	case strings.Contains(strings.ToLower(p.Name+" "+p.Description+" "+p.ID), q):
		return 1
	}
	return 0
}

func (a *App) locateInstalledPluginLocked(task *Task, query, installID string) string {
	if installID != "" {
		return "已安装列表定位为只读操作，不能同时指定 installId"
	}
	if !validRouteQuery(query) {
		return "请提供一个插件名称或 ID"
	}
	if task.WorkspaceID != "" && task.WorkspaceID != a.wsID() {
		return "错误：工作区已变化"
	}
	q := strings.ToLower(strings.TrimSpace(query))
	total, best, count := 0, 0, 0
	matches := []installedPluginLocation{}
	failed := a.pluginRoutingSchemasLocked().failed
	for _, p := range a.pluginRegistry.Plugins {
		if !inInstalledPluginPanel(p.ID) {
			continue
		}
		total++
		rank := pluginLocationRank(p, q)
		if rank == 0 || rank < best {
			continue
		}
		if rank > best {
			best, count, matches = rank, 0, matches[:0]
		}
		count++
		if len(matches) < 5 {
			matches = append(matches, installedPluginLocation{
				ID: p.ID, Name: p.Name, Version: p.Version, Position: total, Enabled: p.Enabled,
				LoadFailed: failed[p.ID], Entry: installedPluginEntry(p, failed[p.ID]), CardAtSend: task.pluginPanel.cardAtSend(p.ID),
			})
		}
	}
	b, _ := json.Marshal(map[string]any{
		"view": "installed", "total": total, "matchCount": count, "matches": matches,
		"note": "插件 → 已安装，position 是未筛选时的序号。cardAtSend 仅指发送时。可点回复下方的定位按钮或搜索 ID，再按 entry 操作。多项需澄清，未匹配时核对名称。查询不会打开或运行插件。",
	})
	return string(b)
}
