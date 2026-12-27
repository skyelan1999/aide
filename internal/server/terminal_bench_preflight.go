package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Dry run the configured provider adapter and trial tool filter before creating
// a session. This never enables the bridge, resolves keys, or sends a model request.
func (a *App) terminalBenchPreflight(w http.ResponseWriter, r *http.Request) {
	if lanAuthorized(r) || !isLoopbackHost(r.Host) || r.Header.Get("Origin") != "" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		fail(w, http.StatusForbidden, errors.New("仅供本机 Harbor 客户端预检"))
		return
	}
	var in struct {
		Model      string   `json:"model"`
		Effort     string   `json:"reasoningEffort"`
		MCPServers []string `json:"mcpServers,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	servers, err := terminalBenchMCPNames(in.MCPServers)
	if err != nil || in.Model == "" || in.Effort == "" {
		fail(w, 400, errors.New("缺少模型或推理档位，或 MCP 声明无效"))
		return
	}
	choice := SessionModelSelection{Strategy: "auto", Profile: "default", Model: in.Model, ReasoningEffort: in.Effort}
	task := &Task{Model: in.Model, AgentToolsSet: true, AgentTools: []string{"run_shell", "read_file", "write_file", "search_text", "view_image", "trial_mcp"}, TerminalBenchBridgeRequired: true, MCPServers: servers, NetworkAccess: "enabled", BenchMetrics: &terminalBenchMetrics{}}
	a.mu.Lock()
	cfg, err := a.selectionSettingsLocked(choice)
	tools := filterTaskTools(task, a.executionToolsLocked(task, a.contextToolsFor(&Session{TerminalBenchBridgeRequired: true})))
	a.mu.Unlock()
	if err != nil || cfg.Model != in.Model || cfg.ReasoningEffort != in.Effort {
		fail(w, 409, errors.New("所选评测模型或档位不可用，请检查本机模型配置"))
		return
	}
	build := buildChatBody
	if usesOpenAIResponses(cfg) {
		build = buildResponsesBody
	}
	probe := build(cfg, []Message{{Role: "user", Content: "trial preflight"}}, ProfileParams{MaxTokens: 1024}, tools, true)
	body, err := json.Marshal(probe)
	if err != nil {
		fail(w, 500, errors.New("无法构造试次请求"))
		return
	}
	task.benchRequestProfile(body, cfg.Model, 1024)
	var offered []any
	if raw, ok := probe["tools"]; ok {
		// Responses flattens function names, so use the original filtered list.
		if raw != nil {
			offered = tools
		}
	}
	jsonOut(w, 200, map[string]any{"protocol": 2, "enabled": benchClientAllowed(r), "model": cfg.Model, "reasoningEffort": cfg.ReasoningEffort, "profiles": task.BenchMetrics.RequestProfiles, "tools": requestToolNames(offered), "maxCommandSeconds": maxTerminalBenchCommandTimeoutSec, "maxReadParallelism": maxParallelReadOnlyToolCalls})
}
