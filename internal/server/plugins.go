package server

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed plugin_host.js
var pluginHostJS string

const (
	pluginsDirName    = "plugins"
	pluginSurfaceFN   = "surface.json"
	maxPlugins        = 50
	maxPluginCode     = 256 << 10
	maxPluginBundle   = 24 << 20
	maxPluginExpanded = 64 << 20
	maxPluginFiles    = 256
	pluginRunTimeout  = 10 * time.Second
)

var pluginIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// PluginWorkbenchViewer grants the manual workbench a same-origin WebSocket
// viewer channel. The plugin only supplies a loopback port; the host owns the
// ticket, origin and CSP allowance, and the viewer never receives the Aide token.
type PluginWorkbenchViewer struct {
	Protocol int `json:"protocol"`
}

type PluginWorkbench struct {
	ProfessionalWorkflow bool `json:"professionalWorkflow,omitempty"`
	Microphone           bool `json:"microphone,omitempty"`
	OnDeviceSpeech       bool `json:"onDeviceSpeech,omitempty"`
	Geolocation          bool `json:"geolocation,omitempty"`

	HostComponent   string                           `json:"hostComponent,omitempty"`
	ProjectMessages bool                             `json:"projectMessages,omitempty"`
	MobileCapture   bool                             `json:"mobileCapture,omitempty"`
	Viewer          *PluginWorkbenchViewer           `json:"viewer,omitempty"`
	Windows         map[string]PluginWorkbenchWindow `json:"windows,omitempty"`
	TerminalOutput  int                              `json:"terminalOutput,omitempty"`
	FileHandler     *PluginFileHandler               `json:"fileHandler,omitempty"`
	FileAccess      *PluginWorkbenchFileAccess       `json:"fileAccess,omitempty"`
	FileExtensions  []string                         `json:"fileExtensions,omitempty"`
	CloseBehavior   string                           `json:"closeBehavior,omitempty"`
	Tools           []string                         `json:"tools,omitempty"`
	Protocol        int                              `json:"protocol"`
	Entry           string                           `json:"entry"`
	Title           string                           `json:"title"`
	Standalone      *bool                            `json:"standalone,omitempty"`
}

type PluginManifest struct {
	ToolRouting     *pluginToolRouting     `json:"toolRouting,omitempty"`
	AssistantAgent  *PluginAssistantAgent  `json:"assistantAgent,omitempty"`
	ProviderSupport *PluginProviderSupport `json:"providerSupport,omitempty"`
	ModelRouter     *PluginModelRouter     `json:"modelRouter,omitempty"`

	Workbench      *PluginWorkbench `json:"workbench,omitempty"`
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Description    string           `json:"description,omitempty"`
	Version        string           `json:"version,omitempty"`
	Author         string           `json:"author,omitempty"`
	Main           string           `json:"main"`
	Enabled        bool             `json:"enabled"`
	AutoStart      *bool            `json:"autoStart,omitempty"` // 常驻插件随 Aide 启动；nil 保持旧版默认开启
	Daemon         bool             `json:"daemon,omitempty"`    // 协议 v1.2：常驻守护插件
	Settings       map[string]any   `json:"settings,omitempty"`
	SettingsSchema map[string]any   `json:"settingsSchema,omitempty"`
	InstalledAt    string           `json:"installedAt"`
	UpdateURL      string           `json:"updateURL,omitempty"`
	BundleSHA256   string           `json:"bundleSHA256,omitempty"`
	PackageSHA256  string           `json:"packageSHA256,omitempty"`
	UpdatedAt      string           `json:"updatedAt,omitempty"`
	UpgradeBackup  string           `json:"upgradeBackup,omitempty"`

	// Written by the host only after the native component verifies the paired core.
	ManagedLicenseCore bool `json:"managedLicenseCore,omitempty"`
}

type pluginRegistry struct {
	Version         int              `json:"version"`
	Plugins         []PluginManifest `json:"plugins"`
	RemovedBuiltins []string         `json:"removedBuiltins,omitempty"`
}

const retiredOfficePluginID = "office"

var errRetiredOfficePlugin = errors.New("Office 插件已退役，请使用 Aide 内置的 Office 文档功能")

// loadPlugins reads only explicitly installed workspace plugins. The host does
// not seed source checkouts or install plugins from its image/environment.
func (a *App) loadPlugins() error {
	a.pluginsPath = filepath.Join(a.workPath, pluginsDirName)
	a.pluginRegistry = pluginRegistry{Version: 1, Plugins: []PluginManifest{}}
	b, err := os.ReadFile(filepath.Join(a.pluginsPath, "registry.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &a.pluginRegistry); err != nil {
		return fmt.Errorf("解析 plugins/registry.json: %w", err)
	}
	if err := a.recoverPluginUpgrades(); err != nil {
		return err
	}
	for i := range a.pluginRegistry.Plugins {
		if retiredNativeCapabilityPlugin(a.pluginRegistry.Plugins[i].ID) {
			continue
		}
		if a.pluginRegistry.Plugins[i].ID == retiredOfficePluginID {
			a.pluginRegistry.Plugins[i].Enabled = false
		}
	}
	return nil
}

func (a *App) savePluginRegistry() error {
	if err := os.MkdirAll(a.pluginsPath, 0755); err != nil {
		return err
	}
	return atomicJSON(filepath.Join(a.pluginsPath, "registry.json"), a.pluginRegistry)
}

// runPluginHost 以协议 v1 宿主加载全部启用插件，聚合 surface（LIM-26：10s 超时）。
// 慢进程（exec node，最长 10s）在 a.mu 之外执行：仅在 a.mu 内快照启用插件列表/路径，
// node 结束后再用短锁把 surface 写回。调用方不得持有 a.mu（本函数会自行取放）。
func (a *App) runPluginHost(ctx context.Context) {
	a.mu.Lock()
	enabled := []map[string]any{}
	for _, p := range a.pluginRegistry.Plugins {
		if p.Enabled {
			enabled = append(enabled, map[string]any{"id": p.ID, "name": p.Name, "main": p.Main, "version": p.Version, "settings": p.Settings})
		}
	}
	pluginsPath := a.pluginsPath
	a.mu.Unlock()

	if len(enabled) == 0 {
		empty, _ := json.Marshal(map[string]any{"generatedAt": time.Now().UTC().Format(time.RFC3339Nano), "plugins": []any{}})
		a.mu.Lock()
		a.pluginSurface = empty
		a.mu.Unlock()
		return
	}
	listJSON, _ := json.Marshal(map[string]any{"plugins": enabled, "reservedTools": builtinToolNames()})
	surfacePath := filepath.Join(pluginsPath, pluginSurfaceFN)
	cctx, cancel := context.WithTimeout(ctx, pluginRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "node", "-e", pluginHostJS, "run", pluginsPath, string(listJSON), surfacePath)
	if a.executionEnvironment != nil {
		var cleanup func()
		var err error
		cmd, cleanup, err = a.executionEnvironment.command(cctx, []string{"run", pluginsPath, string(listJSON), surfacePath}, nil)
		if err != nil {
			return
		}
		defer cleanup()
		configurePluginProcess(cmd, true)
	}
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	if err := cmd.Run(); err != nil {
		a.recordIncident(ctx, incident{Module: "plugins", Phase: "load-host"}, err, time.Time{})
		// Keep the in-memory surface. A persisted result may predate retirement.
		return
	}
	if b, err := os.ReadFile(surfacePath); err == nil && len(b) <= 2<<20 {
		a.mu.Lock()
		a.pluginSurface = b
		a.mu.Unlock()
		var loaded struct {
			Plugins []struct {
				ID         string                 `json:"id"`
				Version    string                 `json:"version"`
				Error      string                 `json:"error"`
				Diagnostic *pluginFailureMetadata `json:"diagnostic,omitempty"`
			} `json:"plugins"`
		}
		if err := json.Unmarshal(b, &loaded); err != nil {
			a.recordIncident(ctx, incident{Module: "plugins", Phase: "surface-decode"}, err, time.Time{})
		} else {
			for _, p := range loaded.Plugins {
				if p.Error != "" {
					a.recordIncident(ctx, incident{Module: "plugins", Phase: "load-plugin", Plugin: p.ID, PluginVersion: p.Version}, &pluginCallFailure{message: p.Error, diagnostic: p.Diagnostic}, time.Time{})
				}
			}
		}
	}
}

func (a *App) validatePluginCode(code string) (string, error) {
	if len(code) > maxPluginCode {
		return "", errors.New("插件代码超过 256 KiB 限制")
	}
	dir, err := os.MkdirTemp("", "aide-validate-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "index.js")
	if err := os.WriteFile(file, []byte(code), 0644); err != nil {
		return "", err
	}
	return a.validatePluginFile(file)
}

// Validate bundles in their complete staged directory so relative imports and
// __dirname resolve exactly as they do after installation. Single-file uploads
// still use an isolated temporary directory through validatePluginCode.
func (a *App) validatePluginFile(file string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), pluginRunTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "node", "-e", pluginHostJS, "validate", file).Output()
	if err != nil && ctx.Err() != nil {
		return "", errors.New("插件校验超时")
	}
	if err != nil {
		return "", fmt.Errorf("插件校验失败: %s", strings.TrimSpace(string(out)))
	}
	var result struct {
		OK         bool                   `json:"ok"`
		Name       string                 `json:"name"`
		Error      string                 `json:"error"`
		Diagnostic *pluginFailureMetadata `json:"diagnostic,omitempty"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return "", errors.New("插件校验结果无法解析")
	}
	if !result.OK {
		return "", errors.New(result.Error)
	}
	return result.Name, nil
}

// The installed tab, management list and chat locator share registry order.
func inInstalledPluginPanel(id string) bool {
	return id != "computer-control" && id != retiredOfficePluginID && !retiredNativeCapabilityPlugin(id)
}

func (a *App) listPlugins(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	items := make([]map[string]any, 0, len(a.pluginRegistry.Plugins))
	for _, p := range a.pluginRegistry.Plugins {
		if !inInstalledPluginPanel(p.ID) {
			continue
		}
		items = append(items, map[string]any{
			"id": p.ID, "name": p.Name, "description": p.Description, "version": p.Version,
			"author": p.Author, "enabled": p.Enabled, "installedAt": p.InstalledAt, "daemon": p.Daemon,
			"autoStart": pluginAutoStart(p),
			"error":     a.pluginError(p.ID), "settings": pluginSettingsOrEmpty(p.Settings),
			"updateURL": pluginUpdateSource(p), "updatedAt": p.UpdatedAt, "upgradeBackup": p.UpgradeBackup,
			"settingsSchema": a.pluginSettingsSchema(p.ID, p.SettingsSchema),
			"workbench":      p.Workbench,
		})
	}
	jsonOut(w, 200, map[string]any{"plugins": items, "professionalWorkflow": a.pwAvailableLocked(), "modelRouter": a.modelRouterStatusLocked()})
}

// pluginSettingsSchema reads the schema from the installed plugin manifest so
// custom plugins can ship their own editor template without changing the host.
func (a *App) pluginSettingsSchema(id string, fallback map[string]any) map[string]any {
	if !pluginIDPattern.MatchString(id) {
		return map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": true}
	}
	paths := []string{filepath.Join(a.pluginsPath, id, "manifest.json")}
	for _, path := range paths {
		pluginDir, dirErr := os.Lstat(filepath.Dir(path))
		manifestInfo, manifestErr := os.Lstat(path)
		if dirErr != nil || !pluginDir.IsDir() || manifestErr != nil || !manifestInfo.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil || len(b) > 128<<10 {
			continue
		}
		var manifest PluginManifest
		if json.Unmarshal(b, &manifest) == nil && manifest.ID == id && manifest.SettingsSchema != nil {
			encoded, marshalErr := json.Marshal(manifest.SettingsSchema)
			kind, _ := manifest.SettingsSchema["type"].(string)
			if marshalErr == nil && len(encoded) <= 32<<10 && kind == "object" {
				return manifest.SettingsSchema
			}
		}
	}
	if fallback != nil {
		encoded, err := json.Marshal(fallback)
		if err == nil && len(encoded) <= 32<<10 {
			if kind, _ := fallback["type"].(string); kind == "object" {
				return fallback
			}
		}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": true}
}

func pluginSettingsOrEmpty(settings map[string]any) map[string]any {
	if settings == nil {
		return map[string]any{}
	}
	return settings
}

// updatePluginSettings saves non-secret, workspace-local settings for one plugin.
func (a *App) updatePluginSettings(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	id := r.PathValue("id")
	if err := retiredNativeCapabilityPluginError(id); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	if id == retiredOfficePluginID {
		fail(w, http.StatusGone, errRetiredOfficePlugin)
		return
	}
	var in struct {
		Settings map[string]any `json:"settings"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	if in.Settings == nil {
		fail(w, 400, errors.New("插件设置必须是 JSON 对象"))
		return
	}
	encoded, err := json.Marshal(in.Settings)
	if err != nil || len(encoded) > 32<<10 {
		fail(w, 400, errors.New("插件设置不能超过 32 KiB"))
		return
	}
	if id == "computer-control" {
		fail(w, http.StatusGone, errors.New("电脑控制设置已迁移到 Aide 设置"))
		return
	}
	a.mu.Lock()
	index := -1
	for i := range a.pluginRegistry.Plugins {
		if a.pluginRegistry.Plugins[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		a.mu.Unlock()
		fail(w, 404, errors.New("插件不存在"))
		return
	}
	p := &a.pluginRegistry.Plugins[index]
	p.Settings = in.Settings
	isDaemon, mainPath := a.daemonManifestSnapshotLocked(id)
	enabled := p.Enabled
	settings := p.Settings
	if err := a.savePluginRegistry(); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.mu.Unlock()

	var restartError string
	if isDaemon && enabled && a.daemons != nil {
		if err := a.daemons.RestartWithSettings(id, mainPath, settings); err != nil {
			restartError = err.Error()
		}
	}
	a.runPluginHost(context.Background())
	result := map[string]any{"id": id, "settings": settings}
	if restartError != "" {
		result["restartError"] = restartError
	}
	jsonOut(w, 200, result)
}

func (a *App) pluginError(id string) string {
	var surface struct {
		Plugins []struct {
			ID         string                 `json:"id"`
			Error      string                 `json:"error"`
			Diagnostic *pluginFailureMetadata `json:"diagnostic,omitempty"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(a.pluginSurface, &surface); err != nil {
		return ""
	}
	for _, p := range surface.Plugins {
		if p.ID == id {
			return p.Error
		}
	}
	return ""
}
