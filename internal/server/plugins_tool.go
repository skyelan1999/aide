package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// ===== 插件工具调用与结果归一化（自 plugins.go 拆出，内容与顺序不变）=====

// A PP tool can stream both an input snapshot and a complete replacement.
// Python execution still has its own, shorter computation deadline.
func pluginToolTimeout(id string) time.Duration {
	if id == "professional-project" || id == "pp-customer" || id == "pp-leadership" {
		return 30*time.Minute + 10*time.Second
	}
	return 310 * time.Second
}

// callPluginTool 调用启用插件的可执行工具。
// 协议 v1.2：声明 daemon:true 的插件走常驻 DaemonManager（IPC），其余保持 v1.1 短命进程（向后兼容）。
func (a *App) callPluginTool(pluginID, toolName string, args map[string]any) (any, error) {
	return a.callPluginToolContext(context.Background(), pluginID, toolName, args)
}

func (a *App) callPluginToolContext(parent context.Context, pluginID, toolName string, args map[string]any) (value any, callErr error) {
	if retiredNativeCapabilityPlugin(pluginID) {
		return nil, errNativeCapabilityPluginRetired
	}
	if pluginID == retiredOfficePluginID {
		return nil, errRetiredOfficePlugin
	}
	if pluginID == "computer-control" {
		return nil, errors.New("电脑控制已迁移为 Aide 内置能力")
	}
	// A missing argument map represents an empty JSON object for zero-argument tools.
	if args == nil {
		args = map[string]any{}
	}
	a.mu.Lock()
	inputErr := a.pluginInputErrorLocked(pluginID, toolName, args)
	a.mu.Unlock()
	if inputErr != nil {
		return nil, pluginPlanRejected(parent, inputErr)
	}
	started := time.Now()
	defer a.observeIncidentPanic(parent, incident{Module: "plugins", Phase: "call", Plugin: pluginID, Tool: toolName})
	defer func() {
		if callErr == nil && !incidentReportedFailure(value) {
			return
		}
		version := ""
		a.mu.Lock()
		for _, p := range a.pluginRegistry.Plugins {
			if p.ID == pluginID {
				version = p.Version
			}
		}
		a.mu.Unlock()
		event := incident{Module: "plugins", Phase: "call", Plugin: pluginID, PluginVersion: version, Tool: toolName}
		observed := callErr
		if observed == nil {
			event.Phase = "result-status"
			event.Code = "REPORTED_FAILURE"
			event.Severity = "error"
			observed = errors.New("plugin explicitly reported failure")
		}
		a.recordIncident(parent, event, observed, started)
	}()
	if a.executionEnvironment != nil {
		main := a.executionEnvironment.pool.parent
		main.mu.Lock()
		enabled := false
		for _, p := range main.pluginRegistry.Plugins {
			if p.ID == pluginID && p.Enabled {
				enabled = true
			}
		}
		denied := toolDeniedIn(main.settings.DisabledTools, toolName)
		main.mu.Unlock()
		if !enabled || denied || taskToolDenied(a.executionEnvironment.pool.task, toolName) {
			return nil, errors.New("parent project revoked this plugin/tool")
		}
		a.mu.Lock()
		privateFootprint := a.pluginFootprintLocked(pluginID, toolName, args)
		a.mu.Unlock()
		// A complete workspace/plugin-only contract is private to this runtime.
		// Unknown footprints keep the main shared lease rather than assuming safety.
		if privateFootprint.exclusive {
			release, err := main.pluginResources.acquire(parent, pluginFootprint{exclusive: true})
			if err != nil {
				return nil, err
			}
			defer release()
		}
	}

	parent, editorRelease := a.nativeEditorEnter(parent)
	defer editorRelease()
	if pluginID != "brdplan" || !nativeEditorReadTool(toolName) {
		if err := a.nativeEditorWriteError(); err != nil {
			return nil, err
		}
	}

	// Reserve the whole footprint first: a writer waiting for its own plugin
	// must already block later conflicting readers from other plugins. Every
	// nonexclusive footprint includes this plugin's exclusive state root, so
	// taking its FIFO after resource admission cannot invert the lock order.
	// Neither wait owns a handler process.
	a.mu.Lock()
	scope := a.pluginsPath
	epoch, workspace := a.wsRevision, a.pluginWorkspaceLocked()
	packageDigest := a.pluginPackageDigestLocked(pluginID)
	footprint := a.pluginFootprintLocked(pluginID, toolName, args)
	a.mu.Unlock()
	if err := parent.Err(); err != nil {
		return nil, pluginPlanRejected(parent, err)
	}
	releaseResources, err := a.pluginResources.acquire(parent, footprint)
	if err != nil {
		return nil, pluginPlanRejected(parent, err)
	}
	defer releaseResources()
	release, err := a.pluginCalls.acquire(parent, scope+"\x00"+pluginID)
	if err != nil {
		return nil, pluginPlanRejected(parent, err)
	}
	defer release()
	a.mu.Lock()
	changed := packageDigest != a.pluginPackageDigestLocked(pluginID) || a.pluginsPath != scope || a.wsRevision != epoch || a.pluginWorkspaceLocked() != workspace || !reflect.DeepEqual(footprint, a.pluginFootprintLocked(pluginID, toolName, args))
	enabled := false
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == pluginID {
			enabled = p.Enabled
			break
		}
	}
	denied := toolDeniedIn(a.settings.DisabledTools, toolName)
	a.mu.Unlock()
	if changed {
		return nil, pluginPlanRejected(parent, errors.New("工作区或插件资源声明已变化，排队调用未执行"))
	}
	if !enabled {
		return nil, pluginPlanRejected(parent, errors.New("插件已停用，操作未执行"))
	}
	if denied {
		return nil, pluginPlanRejected(parent, errors.New("插件工具已禁用，操作未执行"))
	}
	if err := parent.Err(); err != nil {
		return nil, pluginPlanRejected(parent, err)
	}
	if err := pluginPlanAdmission(parent); err != nil {
		return nil, err
	}
	parent = context.WithValue(parent, pluginWorkspaceContextKey{}, workspace)
	if a.daemons != nil && a.isDaemonPlugin(pluginID) {
		if pluginID == "terminal" && strings.HasPrefix(toolName, "terminal_") {
			terminal, err := a.terminalToolContext(parent, toolName, args)
			if err != nil {
				return nil, err
			}
			parent = context.WithValue(parent, terminalContextKey{}, terminal)
		}
		raw, err := a.daemons.CallContext(parent, pluginID, toolName, args)
		a.mu.Lock()
		stale := a.wsRevision != epoch || a.pluginWorkspaceLocked() != workspace || a.pluginsPath != scope
		a.mu.Unlock()
		if stale {
			return nil, pluginPlanRejected(parent, errors.New("工作区已变化，旧调用结果不再接受"))
		}
		return pluginResourceResult(footprint, workspace, raw, err)
	}
	a.mu.Lock()
	settings := map[string]any{}
	enabledPlugins := []map[string]any{}
	for _, p := range a.pluginRegistry.Plugins {
		pluginSettings := p.Settings
		if p.ID == "browser-control" && pluginID == "browser-control" && toolName == "browser_read" {
			if approvedURL, ok := parent.Value(browserReadApprovalKey{}).(string); ok && approvedURL != "" {
				if rawURL, _ := args["url"].(string); rawURL == approvedURL {
					if _, host, err := browserReadTarget(approvedURL); err == nil {
						pluginSettings = browserHostsWith(pluginSettingsOrEmpty(p.Settings), host)
					}
				}
			}
		}
		if p.Enabled && (footprint.exclusive || p.ID == pluginID) {
			enabledPlugins = append(enabledPlugins, map[string]any{"id": p.ID, "name": p.Name, "main": p.Main, "version": p.Version, "settings": pluginSettings})
		}
		if p.ID == pluginID {
			settings = pluginSettingsOrEmpty(pluginSettings)
		}
	}
	a.mu.Unlock()
	sourceSocket, closeSources, validateSources, sourceErr := a.startPluginSources(parent, pluginID, toolName)
	if sourceErr != nil {
		return nil, pluginPlanRejected(parent, sourceErr)
	}
	defer closeSources()
	req, err := json.Marshal(map[string]any{"plugin": pluginID, "tool": toolName, "args": args, "settings": settings, "enabledPlugins": enabledPlugins, "reservedTools": builtinToolNames(), "workspace": workspace, "sourceSocket": sourceSocket})
	if err != nil {
		return nil, err
	}
	outFile := filepath.Join(os.TempDir(), "aide-plugin-call-"+newID()+".json")
	if a.executionEnvironment != nil {
		outFile = filepath.Join(filepath.Dir(a.executionEnvironment.root), "call-"+newID()+".json")
	}
	defer os.Remove(outFile)
	ctx, cancel := context.WithTimeout(parent, pluginToolTimeout(pluginID))
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", pluginHostJS, "call-stdin", scope, outFile)
	if a.executionEnvironment != nil {
		var cleanup func()
		cmd, cleanup, err = a.executionEnvironment.command(ctx, []string{"call-stdin", scope, outFile}, nil)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	}
	cmd.Stdin = strings.NewReader(string(req))
	configurePluginProcess(cmd, true)
	if workspace != "" {
		cmd.Dir = workspace
	}
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	if bridgeToken := os.Getenv("AIDE_BROWSER_BRIDGE_TOKEN"); pluginID == "browser-control" && len(bridgeToken) >= 32 {
		cmd.Env = append(cmd.Env, "AIDE_BROWSER_BRIDGE_TOKEN="+bridgeToken)
	}
	if bridgeToken := os.Getenv("AIDE_COMPUTER_BRIDGE_TOKEN"); pluginID == "computer-control" && len(bridgeToken) >= 32 {
		cmd.Env = append(cmd.Env, "AIDE_COMPUTER_BRIDGE_TOKEN="+bridgeToken)
	}
	// 有界读取 stdout/stderr，防止坏插件狂写致 OOM（实际结果写入 outFile，此处仅用于排障）。
	pluginStdout := &limitedBytesWriter{limit: 64 << 10}
	pluginStderr := &limitedBytesWriter{limit: 64 << 10}
	cmd.Stdout = pluginStdout
	cmd.Stderr = pluginStderr
	if err := validateSources(); err != nil {
		return nil, pluginPlanRejected(parent, fmt.Errorf("%w，插件未执行", err))
	}
	runErr := cmd.Run()
	_ = killPluginProcess(cmd)
	if err := validateSources(); err != nil {
		// The handler may already have had side effects. Never classify a
		// discarded result as a skipped call or automatically replay it.
		return nil, fmt.Errorf("%w，%w", err, errPluginSourceOutcomeUnknown)
	}
	if ctx.Err() != nil && runErr != nil {
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		return nil, errors.New("插件工具执行超时")
	} else if runErr != nil {
		detail := strings.TrimSpace(pluginStderr.String())
		if detail == "" {
			detail = strings.TrimSpace(pluginStdout.String())
		}
		if detail == "" {
			detail = runErr.Error()
		}
		return nil, fmt.Errorf("插件宿主失败: %s", detail)
	}
	a.mu.Lock()
	staleWorkspace := a.wsRevision != epoch || a.pluginWorkspaceLocked() != workspace || a.pluginsPath != scope
	a.mu.Unlock()
	if staleWorkspace {
		return nil, pluginPlanRejected(parent, errors.New("工作区已变化，旧调用结果不再接受"))
	}
	b, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("工具结果读取失败: %w", err)
	}
	var result struct {
		OK         bool                   `json:"ok"`
		Result     any                    `json:"result"`
		Error      string                 `json:"error"`
		Diagnostic *pluginFailureMetadata `json:"diagnostic,omitempty"`
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return nil, errors.New("工具结果解析失败")
	}
	if !result.OK {
		return nil, &pluginCallFailure{message: result.Error, diagnostic: result.Diagnostic}
	}
	raw, err := pluginResourceResult(footprint, workspace, result.Result, nil)
	if err == nil && pluginID == "professional-project" {
		dir := filepath.Dir(sourceSocket)
		if toolName == "pp_status" {
			if m, ok := raw.(map[string]any); ok {
				if meta, ok := m["projectDraft"].(map[string]any); ok {
					err = a.receiveProjectDraft(parent, dir, meta)
					if err == nil {
						raw = map[string]any{"received": meta["size"]}
					}
				}
			}
		} else {
			err = a.bindProjectResult(parent, dir, toolName, raw)
			if download, ok := parent.Value(mcpPPDownloadKey{}).(*mcpPPDownload); ok && err == nil && toolName == "pp_open" {
				err = a.captureMCPPPAttachment(parent, dir, raw, download)
			}
		}
	}
	return raw, err
}

// A plugin may describe a proposed edit, but only Aide can confirm that the
// target was written. Never include the proposal body or arbitrary result keys.
func pluginChangeReceipt(prop, result map[string]any) string {
	raw, ok := result["changeReceipt"].(map[string]any)
	if !ok || prop["type"] != "file" {
		return ""
	}
	source := "workspace"
	if id, _ := prop["source"].(string); id != "" {
		source = "source:" + id
	}
	out := map[string]any{"state": "pending_approval", "path": prop["path"], "fileSource": source}
	for _, key := range []string{"baseHash", "baseDeliveryRevision", "deliveryRevision"} {
		switch v := raw[key].(type) {
		case string:
			if len(v) <= 256 {
				out[key] = v
			}
		case float64, int:
			out[key] = v
		}
	}
	for _, key := range []string{"items", "records"} {
		entries, _ := raw[key].([]any)
		var compact []map[string]any
		for _, entry := range entries {
			if len(compact) >= 50 {
				out["truncated"] = true
				break
			}
			item, _ := entry.(map[string]any)
			row := map[string]any{}
			for _, field := range []string{"field", "kind", "id", "action", "count", "scheme", "node", "baseRevision", "truncated"} {
				switch v := item[field].(type) {
				case string, float64, int, bool:
					row[field] = v
				}
			}
			for _, field := range []string{"ids", "keys"} {
				values, _ := item[field].([]any)
				var labels []string
				for _, v := range values {
					if s, ok := v.(string); ok && len(s) <= 120 && len(labels) < 50 {
						labels = append(labels, s)
					}
				}
				if len(labels) > 0 {
					row[field] = labels
				}
			}
			if len(row) > 0 {
				compact = append(compact, row)
			}
		}
		if len(compact) > 0 {
			out[key] = compact
		}
	}
	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > 4096 {
		return "变更明细较长，请核对待审提案。"
	}
	return "变更提案（待审批） " + string(encoded)
}

// normalizePluginResult 归一化插件工具结果：文本摘要 + 提案列表。
func normalizePluginResult(raw any) (string, []map[string]any) {
	text := "插件工具已执行。"
	proposals := []map[string]any{}
	collect := func(v any) {
		switch t := v.(type) {
		case string:
			if t != "" {
				text = t
			}
		case map[string]any:
			if prop, ok := t["proposal"].(map[string]any); ok {
				pluginProposalSource(prop)
				proposals = append(proposals, prop)
				if note := pluginChangeReceipt(prop, t); note != "" {
					text = note
				}
			} else if s, ok := t["text"].(string); ok {
				text = sourceReceipt(t) + s
				// Keep actual PDF coverage even when text normalization would
				// otherwise discard the plugin's structured result.
				if _, pdf := t["pages"]; pdf {
					meta := map[string]any{}
					for _, key := range []string{"url", "pages", "fromPage", "toPage", "pagesRead", "nextPage", "truncated", "lastPageComplete"} {
						if value, exists := t[key]; exists {
							meta[key] = value
						}
					}
					if encoded, err := json.Marshal(meta); err == nil {
						text = sourceReceipt(t) + "【PDF读取元数据】" + string(encoded) + "\n" + s
					}
				}
			} else {
				// Preserve structured status/results for the model. Do not dump
				// binary screenshot data into a text-only tool message.
				summary := make(map[string]any, len(t))
				for k, v := range t {
					if k == "images" && t["protocol"] == "plugin-tool-images-v1" {
						summary["imageNotice"] = "图像以独立视觉证据传递；仅支持 plugin-tool-images-v1 的视觉请求可见。旧宿主或纯文本模型不能据此声称已看图。"
						continue
					}
					if k == "imageBase64" {
						summary["imageNotice"] = "截图已返回；当前文本工具结果不包含图像，不能据此声称已看见屏幕。"
						continue
					}
					summary[k] = v
				}
				if b, err := json.Marshal(summary); err == nil {
					text = string(b)
				}
			}
		}
	}
	if list, ok := raw.([]any); ok {
		for _, item := range list {
			collect(item)
		}
	} else {
		collect(raw)
	}
	if len(proposals) > 0 {
		text += "（含 " + fmt.Sprint(len(proposals)) + " 条提案，等待用户批准）"
	}
	return text, proposals
}

func (a *App) pluginSurfaceHandler(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pluginSurface) == 0 {
		jsonOut(w, 200, map[string]any{"generatedAt": "", "plugins": []any{}})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write(a.pluginSurface)
}

func builtinToolNames() []string {
	names := []string{}
	tools := append(append([]any{}, builtinTools...), executionEnvironmentTools...)
	tools = append(tools, computerControlToolSchemas()...)
	for _, tool := range tools {
		if entry, ok := tool.(map[string]any); ok {
			if fn, ok := entry["function"].(map[string]any); ok {
				if name, ok := fn["name"].(string); ok {
					names = append(names, name)
				}
			}
		}
	}
	return names
}

// Mutable installation state belongs to registry.json. Signed PW assets must
// retain their exact package bytes for both first installation and upgrades.
func writeInstalledPluginManifest(directory string, manifest PluginManifest, files map[string][]byte) error {
	if manifest.ID == "professional-workflow" && manifest.Workbench != nil && manifest.Workbench.ProfessionalWorkflow {
		raw := files["manifest.json"]
		if len(raw) == 0 {
			return errors.New("PW signed package manifest missing")
		}
		if err := os.WriteFile(filepath.Join(directory, "manifest.json"), raw, 0644); err != nil {
			return err
		}
		_, err := loadPWRuntime(directory)
		return err
	}
	return atomicJSON(filepath.Join(directory, "manifest.json"), manifest)
}
