package server

import (
	"archive/zip"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"reflect"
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
	PackageSHA256  string           `json:"packageSHA256,omitempty"`
	UpdatedAt      string           `json:"updatedAt,omitempty"`
	UpgradeBackup  string           `json:"upgradeBackup,omitempty"`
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

func (a *App) listPlugins(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	items := make([]map[string]any, 0, len(a.pluginRegistry.Plugins))
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == "computer-control" || p.ID == retiredOfficePluginID || retiredNativeCapabilityPlugin(p.ID) {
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

func (a *App) uploadPlugin(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	var in struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
		Author      string `json:"author"`
		Code        string `json:"code"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		fail(w, 400, errors.New("请填写插件名称"))
		return
	}
	if len([]rune(in.Name)) > 32 {
		fail(w, 400, errors.New("插件名称最长 32 个字符"))
		return
	}
	if in.ID == "" {
		in.ID = "p-" + newID()[:8]
	}
	if !pluginIDPattern.MatchString(in.ID) {
		fail(w, 400, errors.New("插件 id 只能含字母、数字、-、_，长度 1–64"))
		return
	}
	if err := retiredNativeCapabilityPluginError(in.ID); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	if in.ID == retiredOfficePluginID {
		fail(w, http.StatusGone, errRetiredOfficePlugin)
		return
	}
	if in.ID == "computer-control" {
		fail(w, http.StatusGone, errors.New("电脑控制已整合到 Aide，不再作为独立插件安装"))
		return
	}
	a.mu.Lock()
	if len(a.pluginRegistry.Plugins) >= maxPlugins {
		a.mu.Unlock()
		fail(w, 400, fmt.Errorf("插件最多 %d 个", maxPlugins))
		return
	}
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == in.ID {
			a.mu.Unlock()
			fail(w, 409, errors.New("插件 id 已存在"))
			return
		}
	}
	if a.pluginsPath == "" {
		a.pluginsPath = filepath.Join(a.workPath, pluginsDirName)
	}
	dir := filepath.Join(a.pluginsPath, in.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	pluginName, err := a.validatePluginCode(in.Code)
	if err != nil {
		a.mu.Unlock()
		_ = os.RemoveAll(dir)
		fail(w, 400, err)
		return
	}
	if in.Name == "" {
		in.Name = pluginName
	}
	manifest := PluginManifest{ID: in.ID, Name: in.Name, Description: in.Description, Version: in.Version, Author: in.Author, Main: "index.js", Enabled: true, InstalledAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(in.Code), 0644); err != nil {
		a.mu.Unlock()
		_ = os.RemoveAll(dir)
		fail(w, 500, err)
		return
	}
	if err := atomicJSON(filepath.Join(dir, "manifest.json"), manifest); err != nil {
		a.mu.Unlock()
		_ = os.RemoveAll(dir)
		fail(w, 500, err)
		return
	}
	a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins, manifest)
	if err := a.savePluginRegistry(); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	// 慢进程（runPluginHost 聚合 surface，node 最长 10s）放 a.mu 之外执行。
	a.mu.Unlock()
	a.runPluginHost(context.Background())
	a.mu.Lock()
	errText := a.pluginError(in.ID)
	a.mu.Unlock()
	jsonOut(w, 201, map[string]any{"id": in.ID, "name": in.Name, "enabled": true, "error": errText})
}

func parsePluginBundle(raw []byte) (PluginManifest, map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return PluginManifest{}, nil, fmt.Errorf("插件 ZIP 包无法读取: %w", err)
	}
	if len(zr.File) == 0 || len(zr.File) > maxPluginFiles {
		return PluginManifest{}, nil, fmt.Errorf("插件包文件数必须为 1–%d", maxPluginFiles)
	}
	files := make(map[string][]byte, len(zr.File))
	manifestPath := ""
	var expanded int64
	for _, entry := range zr.File {
		name := strings.ReplaceAll(entry.Name, "\\", "/")
		if entry.FileInfo().IsDir() {
			continue
		}
		if entry.Mode()&os.ModeSymlink != 0 || name == "" || strings.HasPrefix(name, "/") || pathpkg.Clean(name) != name || strings.Contains(name, ":") {
			return PluginManifest{}, nil, errors.New("插件包包含不安全路径")
		}
		for _, part := range strings.Split(name, "/") {
			if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
				return PluginManifest{}, nil, errors.New("插件包包含不允许的路径")
			}
		}
		if strings.HasPrefix(name, "__MACOSX/") || pathpkg.Base(name) == ".DS_Store" {
			continue
		}
		if _, duplicate := files[name]; duplicate {
			return PluginManifest{}, nil, fmt.Errorf("插件包存在重复文件: %s", name)
		}
		if entry.UncompressedSize64 > 16<<20 || expanded+int64(entry.UncompressedSize64) > maxPluginExpanded {
			return PluginManifest{}, nil, errors.New("插件包解压后超过限制（单文件 16 MiB，合计 64 MiB）")
		}
		reader, openErr := entry.Open()
		if openErr != nil {
			return PluginManifest{}, nil, openErr
		}
		contents, readErr := io.ReadAll(io.LimitReader(reader, int64(entry.UncompressedSize64)+1))
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || uint64(len(contents)) != entry.UncompressedSize64 {
			return PluginManifest{}, nil, fmt.Errorf("插件包文件读取失败: %s", name)
		}
		expanded += int64(len(contents))
		files[name] = contents
		if pathpkg.Base(name) == "manifest.json" {
			if manifestPath != "" {
				return PluginManifest{}, nil, errors.New("插件包必须只有一个 manifest.json")
			}
			manifestPath = name
		}
	}
	if manifestPath == "" {
		return PluginManifest{}, nil, errors.New("插件包缺少 manifest.json")
	}
	root := pathpkg.Dir(manifestPath)
	packageFiles := make(map[string][]byte, len(files))
	for name, contents := range files {
		rel := name
		if root != "." {
			if !strings.HasPrefix(name, root+"/") {
				return PluginManifest{}, nil, fmt.Errorf("插件包内容必须位于同一目录: %s", name)
			}
			rel = strings.TrimPrefix(name, root+"/")
		}
		packageFiles[rel] = contents
	}
	var manifest PluginManifest
	manifestBytes := packageFiles["manifest.json"]
	if len(manifestBytes) == 0 || json.Unmarshal(manifestBytes, &manifest) != nil {
		return PluginManifest{}, nil, errors.New("插件 manifest.json 无效")
	}
	if !pluginIDPattern.MatchString(manifest.ID) || strings.TrimSpace(manifest.Name) == "" || len([]rune(manifest.Name)) > 32 {
		return PluginManifest{}, nil, errors.New("manifest 必须包含合法 id 和 1–32 字的 name")
	}
	main := strings.ReplaceAll(manifest.Main, "\\", "/")
	if main == "" || strings.HasPrefix(main, "/") || pathpkg.Clean(main) != main || !strings.HasSuffix(main, ".js") || strings.Contains(main, ":") {
		return PluginManifest{}, nil, errors.New("manifest.main 必须是插件包内的相对 .js 路径")
	}
	for _, part := range strings.Split(main, "/") {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return PluginManifest{}, nil, errors.New("manifest.main 路径无效")
		}
	}
	code := packageFiles[main]
	if len(code) == 0 || len(code) > maxPluginCode {
		return PluginManifest{}, nil, errors.New("插件入口缺失或超过 256 KiB")
	}
	if manifest.AssistantAgent != nil && manifest.AssistantAgent.Protocol != 1 {
		return PluginManifest{}, nil, errors.New("unsupported assistant agent protocol")
	}
	if manifest.Workbench != nil {
		if manifest.Workbench.ProfessionalWorkflow && manifest.ID != "professional-workflow" {
			return PluginManifest{}, nil, errors.New("professionalWorkflow 为 ProfessionalWorkflow 专用宿主能力")
		}
		if err := validatePluginWorkbench(manifest.Workbench); err != nil {
			return PluginManifest{}, nil, err
		}
		page := packageFiles[manifest.Workbench.Entry]
		if len(page) == 0 || len(page) > maxWorkbenchHTML {
			return PluginManifest{}, nil, errors.New("插件工作台 HTML 缺失或超过 2 MiB")
		}
		for _, window := range manifest.Workbench.Windows {
			if window.Kind == "viewer" && (manifest.ID != "terminal" || manifest.Workbench.Viewer == nil) {
				return PluginManifest{}, nil, errors.New("viewer window is reserved for Terminal with a viewer grant")
			}
			if page := packageFiles[window.Entry]; len(page) == 0 || len(page) > maxWorkbenchHTML {
				return PluginManifest{}, nil, errors.New("workbench window HTML is missing or exceeds 2 MiB")
			}
		}
	}
	if err := validatePluginModelRouter(manifest.ModelRouter, packageFiles); err != nil {
		return PluginManifest{}, nil, err
	}
	if err := validatePluginProviderSupport(manifest.ProviderSupport, packageFiles); err != nil {
		return PluginManifest{}, nil, err
	}
	manifest.Main = main
	return manifest, packageFiles, nil
}

// uploadPluginBundle installs a self-contained ZIP package with a manifest, JS
// entry point, and optional resources such as Python scripts. It never runs pip.
func (a *App) uploadPluginBundle(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	a.mu.Lock()
	guardErr := managementGuardLocked(a, r)
	a.mu.Unlock()
	if guardErr != nil {
		fail(w, 409, guardErr)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPluginBundle)
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		fail(w, 400, fmt.Errorf("插件包上传失败或超过 24 MiB: %w", err))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	f, _, err := r.FormFile("bundle")
	if err != nil {
		fail(w, 400, errors.New("请选择插件 ZIP 包"))
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxPluginBundle+1))
	if err != nil || len(raw) > maxPluginBundle {
		fail(w, 400, errors.New("插件 ZIP 包超过 24 MiB"))
		return
	}
	manifest, packageFiles, err := parsePluginBundle(raw)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if err := retiredNativeCapabilityPluginError(manifest.ID); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	if manifest.ID == retiredOfficePluginID {
		fail(w, http.StatusGone, errRetiredOfficePlugin)
		return
	}
	main := manifest.Main
	if a.pluginsPath == "" {
		a.pluginsPath = filepath.Join(a.workPath, pluginsDirName)
	}
	if err := os.MkdirAll(a.pluginsPath, 0755); err != nil {
		fail(w, 500, err)
		return
	}
	stage, err := os.MkdirTemp(a.pluginsPath, ".install-")
	if err != nil {
		fail(w, 500, err)
		return
	}
	defer os.RemoveAll(stage)
	for rel, contents := range packageFiles {
		if rel == "manifest.json" {
			continue
		}
		dest := filepath.Join(stage, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			fail(w, 500, err)
			return
		}
		mode := os.FileMode(0644)
		if strings.HasSuffix(rel, ".py") {
			mode = 0644
		}
		if err := os.WriteFile(dest, contents, mode); err != nil {
			fail(w, 500, err)
			return
		}
	}
	manifest.Main = main
	if receipt, ok := r.Context().Value(marketInstallReceipt{}).(marketInstallReceipt); ok {
		if receipt.ID != manifest.ID {
			fail(w, 400, errors.New("市场包标识不匹配"))
			return
		}
		manifest.PackageSHA256 = receipt.SHA256
		manifest.UpdateURL = marketUpdatePrefix + manifest.ID
	}
	manifest.Enabled = true
	manifest.InstalledAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := writeInstalledPluginManifest(stage, manifest, packageFiles); err != nil {
		fail(w, 500, err)
		return
	}
	if _, err := a.validatePluginFile(filepath.Join(stage, filepath.FromSlash(main))); err != nil {
		fail(w, 400, err)
		return
	}
	if _, market := r.Context().Value(marketInstallReceipt{}).(marketInstallReceipt); market {
		probe, err := os.MkdirTemp("", "aide-market-probe-")
		if err != nil {
			fail(w, 500, err)
			return
		}
		defer os.RemoveAll(probe)
		if err = copyPluginForUpgrade(stage, filepath.Join(probe, manifest.ID)); err != nil {
			fail(w, 400, err)
			return
		}
		a.mu.Lock()
		entries := append([]PluginManifest(nil), a.pluginRegistry.Plugins...)
		before := append([]byte(nil), a.pluginSurface...)
		a.mu.Unlock()
		entries = append(entries, manifest)
		after, err := a.probePluginUpgrade(r.Context(), probe, manifest.ID, entries)
		if err == nil {
			err = validatePluginUpgradeDependents(before, after, manifest.ID)
		}
		if err != nil {
			fail(w, 400, err)
			return
		}
	}
	a.mu.Lock()
	if err := managementGuardLocked(a, r); err != nil {
		a.mu.Unlock()
		fail(w, 409, err)
		return
	}
	if len(a.pluginRegistry.Plugins) >= maxPlugins {
		a.mu.Unlock()
		fail(w, 400, fmt.Errorf("插件最多 %d 个", maxPlugins))
		return
	}
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == manifest.ID {
			a.mu.Unlock()
			fail(w, 409, errors.New("插件 id 已存在"))
			return
		}
	}
	destination := filepath.Join(a.pluginsPath, manifest.ID)
	if err := os.Rename(stage, destination); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins, manifest)
	if err := a.savePluginRegistry(); err != nil {
		a.pluginRegistry.Plugins = a.pluginRegistry.Plugins[:len(a.pluginRegistry.Plugins)-1]
		_ = os.RemoveAll(destination)
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.mu.Unlock()
	a.runPluginHost(context.Background())
	// Importing already enables the plugin. Start its daemon just as an explicit
	// enable does, so a new workbench does not require an off/on toggle.
	if manifest.Daemon && a.daemons != nil {
		_ = a.daemons.StartWithPath(manifest.ID, filepath.Join(destination, manifest.Main))
	}
	jsonOut(w, 201, map[string]any{"id": manifest.ID, "name": manifest.Name, "enabled": true})
}

func (a *App) togglePlugin(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	id := r.PathValue("id")
	if err := retiredNativeCapabilityPluginError(id); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	if id == retiredOfficePluginID {
		fail(w, http.StatusGone, errRetiredOfficePlugin)
		return
	}
	if id == "computer-control" {
		fail(w, http.StatusGone, errors.New("电脑控制已整合到 Aide，不再作为独立插件管理"))
		return
	}
	// a.mu 内只做注册表快速变更与持久化；daemon 启停与 surface 聚合（慢进程）放锁外。
	a.mu.Lock()
	if err := managementGuardLocked(a, r); err != nil {
		a.mu.Unlock()
		fail(w, 409, err)
		return
	}
	found := false
	var wantStart bool
	var wantStop bool
	var mainPath string
	for i := range a.pluginRegistry.Plugins {
		if a.pluginRegistry.Plugins[i].ID == id {
			a.pluginRegistry.Plugins[i].Enabled = in.Enabled
			found = true
			if a.daemons != nil {
				if isD, mp := a.daemonManifestSnapshotLocked(id); isD {
					mainPath = mp
					if in.Enabled {
						wantStart = true
					} else {
						wantStop = true
					}
				}
			}
			break
		}
	}
	if !found {
		a.mu.Unlock()
		fail(w, 404, errors.New("插件不存在"))
		return
	}
	if err := a.savePluginRegistry(); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.mu.Unlock()

	if wantStop {
		_ = a.daemons.Stop(id)
	}
	if wantStart {
		_ = a.daemons.StartWithPath(id, mainPath)
	}
	a.runPluginHost(context.Background())
	a.mu.Lock()
	errText := a.pluginError(id)
	a.mu.Unlock()
	jsonOut(w, 200, map[string]any{"id": id, "enabled": in.Enabled, "error": errText})
}

func pluginAutoStart(p PluginManifest) bool {
	return p.AutoStart == nil || *p.AutoStart
}

// updatePluginAutoStart controls the next Aide launch without changing the
// plugin's enabled state or stopping a daemon that is already running.
func (a *App) updatePluginAutoStart(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	id := r.PathValue("id")
	if err := retiredNativeCapabilityPluginError(id); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := managementGuardLocked(a, r); err != nil {
		fail(w, 409, err)
		return
	}
	for i := range a.pluginRegistry.Plugins {
		p := &a.pluginRegistry.Plugins[i]
		if p.ID != id {
			continue
		}
		if !p.Daemon {
			fail(w, 409, errors.New("仅声明 daemon 的插件支持后台自启动管理"))
			return
		}
		value := in.Enabled
		previous := p.AutoStart
		p.AutoStart = &value
		if err := a.savePluginRegistry(); err != nil {
			p.AutoStart = previous
			fail(w, 500, err)
			return
		}
		jsonOut(w, 200, map[string]any{"id": id, "autoStart": value})
		return
	}
	fail(w, 404, errors.New("插件不存在"))
}

func (a *App) deletePlugin(w http.ResponseWriter, r *http.Request) {
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	id := r.PathValue("id")
	if err := retiredNativeCapabilityPluginError(id); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	// a.mu 内只做注册表快速删除与持久化；daemon 停止与 surface 聚合（慢进程）放锁外。
	a.mu.Lock()
	if err := managementGuardLocked(a, r); err != nil {
		a.mu.Unlock()
		fail(w, 409, err)
		return
	}
	found := false
	needStop := false
	for i := range a.pluginRegistry.Plugins {
		if a.pluginRegistry.Plugins[i].ID == id {
			a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins[:i], a.pluginRegistry.Plugins[i+1:]...)
			found = true
			if a.daemons != nil && a.isDaemonPlugin(id) {
				needStop = true
			}
			break
		}
	}
	if !found {
		a.mu.Unlock()
		fail(w, 404, errors.New("插件不存在"))
		return
	}
	pluginsPath := a.pluginsPath
	if id == "browser-control" || id == "computer-control" || id == "markdown-history" || id == "archive-tools" || id == "plugin-authoring" {
		a.pluginRegistry.RemovedBuiltins = append(a.pluginRegistry.RemovedBuiltins, id)
	}
	if err := a.savePluginRegistry(); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	a.mu.Unlock()

	if needStop {
		_ = a.daemons.Stop(id) // 终止常驻进程并释放端口
	}
	_ = os.RemoveAll(filepath.Join(pluginsPath, id))
	a.runPluginHost(context.Background())
	jsonOut(w, 200, map[string]bool{"ok": true})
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
	sourceSocket, closeSources, sourcesCurrent, sourceErr := a.startPluginSources(parent)
	if sourceErr != nil {
		return nil, sourceErr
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
	ctx, cancel := context.WithTimeout(parent, 310*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", pluginHostJS, "call", scope, string(req), outFile)
	if a.executionEnvironment != nil {
		var cleanup func()
		cmd, cleanup, err = a.executionEnvironment.command(ctx, []string{"call", scope, string(req), outFile}, nil)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	}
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
	runErr := cmd.Run()
	_ = killPluginProcess(cmd)
	if !sourcesCurrent() {
		return nil, pluginPlanRejected(parent, errors.New("文件来源已变化，旧调用结果不再接受"))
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
	return pluginResourceResult(footprint, workspace, result.Result, nil)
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
				proposals = append(proposals, prop)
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
