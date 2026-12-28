package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// ===== 插件安装、启停与删除（自 plugins.go 拆出，内容与顺序不变）=====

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
	if err := validateToolRouting(manifest.ToolRouting); err != nil {
		return PluginManifest{}, nil, err
	}
	if manifest.ToolRouting != nil && manifest.ToolRouting.Skill && (len(packageFiles["SKILL.md"]) == 0 || len(packageFiles["SKILL.md"]) > maxPluginSkill || !utf8.Valid(packageFiles["SKILL.md"])) {
		return PluginManifest{}, nil, errors.New("插件需提供不超过 16 KiB 的 UTF-8 格式 SKILL.md")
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
	reportPluginProgress(r.Context(), "waiting", 0, 0)
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	a.mu.Lock()
	guardErr := managementGuardLocked(a, r)
	a.mu.Unlock()
	if guardErr != nil {
		fail(w, 409, guardErr)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBundledPlugin+(128<<10))
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		fail(w, 400, fmt.Errorf("插件包上传失败或超过 96 MiB: %w", err))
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
	raw, err := io.ReadAll(io.LimitReader(f, maxBundledPlugin+1))
	if err != nil || len(raw) > maxBundledPlugin {
		fail(w, 400, errors.New("插件 ZIP 包超过 96 MiB"))
		return
	}
	reportPluginProgress(r.Context(), "verifying", 0, 0)
	pkg, err := parseInstallArchive(raw)
	manifest, packageFiles := pkg.manifest, pkg.files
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
	reportPluginProgress(r.Context(), "staging", 0, 0)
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
	_, marketInstall := r.Context().Value(marketInstallReceipt{}).(marketInstallReceipt)
	reportPluginProgress(r.Context(), "preparing", 0, 0)
	if err = pkg.prepare(r.Context(), &manifest, marketInstall, archiveHash(raw)); err != nil {
		fail(w, 409, err)
		return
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
		reportPluginProgress(r.Context(), "checking", 0, 0)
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
	reportPluginProgress(r.Context(), "applying", 0, 0)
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
