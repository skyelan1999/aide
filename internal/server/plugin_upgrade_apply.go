package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// ===== 升级探测、依赖校验与应用（自 plugin_upgrade.go 拆出，内容与顺序不变）=====

func (a *App) probePluginUpgrade(ctx context.Context, root, id string, entries []PluginManifest) ([]byte, error) {
	list := []map[string]any{}
	for _, p := range entries {
		if p.ID != id {
			if !p.Enabled {
				continue
			}
			if err := os.Symlink(filepath.Join(a.pluginsPath, p.ID), filepath.Join(root, p.ID)); err != nil {
				return nil, err
			}
		}
		list = append(list, map[string]any{"id": p.ID, "name": p.Name, "main": p.Main, "settings": p.Settings})
	}
	encoded, _ := json.Marshal(map[string]any{"plugins": list, "reservedTools": builtinToolNames()})
	out := filepath.Join(root, "surface.json")
	cctx, cancel := context.WithTimeout(ctx, pluginRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "node", "-e", pluginHostJS, "run", root, string(encoded), out)
	configurePluginProcess(cmd, true)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	log := &limitedBytesWriter{limit: 64 << 10}
	cmd.Stdout = log
	cmd.Stderr = log
	err := cmd.Run()
	_ = killPluginProcess(cmd)
	if err != nil {
		return nil, errors.New("新版插件加载失败或超时，原插件未替换")
	}
	raw, err := os.ReadFile(out)
	if err != nil || len(raw) > 2<<20 {
		return nil, errors.New("新版插件未返回有效能力清单")
	}
	var surface struct {
		Plugins []struct {
			ID    string `json:"id"`
			Error string `json:"error"`
		} `json:"plugins"`
	}
	if json.Unmarshal(raw, &surface) != nil {
		return nil, errors.New("新版插件能力清单无效")
	}
	found := false
	for _, p := range surface.Plugins {
		if p.ID == id {
			found = true
			if p.Error != "" {
				return nil, fmt.Errorf("新版插件加载失败：%s", p.Error)
			}
		}
	}
	if !found {
		return nil, errors.New("新版插件未被加载")
	}
	return raw, nil
}

// A provider update must not silently break a previously healthy consumer.
func validatePluginUpgradeDependents(before, after []byte, target string) error {
	type item struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	var oldSurface, newSurface struct {
		Plugins []item `json:"plugins"`
	}
	if json.Unmarshal(after, &newSurface) != nil {
		return errors.New("新版插件能力清单无效")
	}
	_ = json.Unmarshal(before, &oldSurface)
	healthy := map[string]bool{}
	for _, p := range oldSurface.Plugins {
		healthy[p.ID] = p.Error == ""
	}
	for _, p := range newSurface.Plugins {
		if p.ID != target && healthy[p.ID] && p.Error != "" {
			return fmt.Errorf("新版插件影响依赖插件 %s：%s", p.ID, p.Error)
		}
	}
	return nil
}

// Use the same numeric/prerelease ordering as catalog compatibility, ignoring build metadata.
func pluginVersionDowngrade(oldVersion, newVersion string) bool {
	return marketVersionOlder(strings.SplitN(newVersion, "+", 2)[0], strings.SplitN(oldVersion, "+", 2)[0])
}

// syncPluginUpdateSource performs a read-only update check. Official market
// entries are compared from the signed catalog; custom HTTPS sources are
// downloaded and validated without changing the installed plugin or registry.
func (a *App) syncPluginUpdateSource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a.mu.Lock()
	var old PluginManifest
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id {
			old = p
			break
		}
	}
	a.mu.Unlock()
	if old.ID == "" {
		fail(w, 404, errors.New("插件不存在"))
		return
	}
	source := pluginUpdateSource(old)
	if source == officialPluginPrefix+id {
		source = marketUpdatePrefix + id
	}
	if source == "" {
		jsonOut(w, 200, map[string]any{"id": id, "updateAvailable": false, "currentVersion": old.Version})
		return
	}
	if _, err := pluginUpdateURL(source); err != nil {
		fail(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	update := map[string]any{"id": id, "name": old.Name, "currentVersion": old.Version, "source": source}
	available := false
	if source == marketUpdatePrefix+id {
		// Batch checks refresh the catalog once through /api/plugin-market?refresh=1.
		// Reuse that validated snapshot here instead of downloading it again for
		// every installed plugin while holding marketMu.
		snapshot, _, err := a.loadMarket(ctx, false)
		if err != nil {
			fail(w, 502, err)
			return
		}
		found := false
		for _, entry := range snapshot.Catalog.entries() {
			if entry.ID != id {
				continue
			}
			found = true
			if compatible, reason := marketCompatibleForRuntime(entry, a.buildVersion, a.buildRuntimeMode); !compatible {
				fail(w, 409, errors.New(reason))
				return
			}
			update["name"], update["version"], update["description"], update["sha256"] = entry.Name, entry.Version, entry.Description, entry.SHA256
			available = strings.TrimSpace(old.Version) == "" || marketVersionOlder(old.Version, entry.Version) || (old.Version == entry.Version && old.archiveDigest() != "" && entry.SHA256 != "" && !strings.EqualFold(old.archiveDigest(), entry.SHA256))
			break
		}
		if !found {
			fail(w, 404, errors.New("官方市场未收录此插件"))
			return
		}
	} else {
		client := a.pluginUpdateClient
		if client == nil {
			client = newPluginUpdateClient()
		}
		raw, err := pluginFetch(ctx, client, source, pluginDownloadLimit(id))
		if err != nil {
			fail(w, 502, err)
			return
		}
		pkg, err := parseInstallArchive(raw)
		manifest := pkg.manifest
		if err != nil {
			fail(w, 400, err)
			return
		}
		if manifest.ID != id {
			fail(w, 400, errors.New("升级包插件 ID 与当前插件不一致"))
			return
		}
		digest := sha256.Sum256(raw)
		sum := hex.EncodeToString(digest[:])
		update["name"], update["version"], update["description"], update["sha256"] = manifest.Name, manifest.Version, manifest.Description, sum
		available = strings.TrimSpace(old.Version) == "" || marketVersionOlder(old.Version, manifest.Version) || (old.Version == manifest.Version && old.archiveDigest() != "" && !strings.EqualFold(old.archiveDigest(), sum))
	}
	jsonOut(w, 200, map[string]any{"id": id, "updateAvailable": available, "currentVersion": old.Version, "update": update})
}

func (a *App) upgradePlugin(w http.ResponseWriter, r *http.Request) {
	if err := retiredNativeCapabilityPluginError(r.PathValue("id")); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	if r.PathValue("id") == retiredOfficePluginID {
		fail(w, http.StatusGone, errRetiredOfficePlugin)
		return
	}
	if !a.pluginUpgradeMu.TryLock() {
		fail(w, 409, errors.New("已有插件正在升级，请稍后重试"))
		return
	}
	defer a.pluginUpgradeMu.Unlock()
	var in struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxBundledPlugin+(128<<10))
		if err := r.ParseMultipartForm(2 << 20); err != nil {
			fail(w, 400, errors.New("本地升级包上传失败或超过96 MiB"))
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		f, _, err := r.FormFile("bundle")
		if err != nil {
			fail(w, 400, errors.New("请选择插件ZIP升级包"))
			return
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, maxBundledPlugin+1))
		if err != nil || len(raw) == 0 || len(raw) > maxBundledPlugin {
			fail(w, 400, errors.New("本地升级包无效或过大"))
			return
		}
		in.SHA256 = r.FormValue("sha256")
		r = r.WithContext(context.WithValue(r.Context(), managementBundleKey{}, raw))
	} else if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	id := r.PathValue("id")
	a.mu.Lock()
	if err := managementGuardLocked(a, r); err != nil {
		a.mu.Unlock()
		fail(w, 409, err)
		return
	}
	scope, epoch := a.pluginsPath, a.wsRevision
	marketBase, marketGen, marketWS := a.managementBaseLocked("plugins", id), a.loadLockStateLocked().Gen, a.wsID()
	var old PluginManifest
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id {
			old = p
			break
		}
	}
	a.mu.Unlock()
	if old.ID == "" {
		fail(w, 404, errors.New("插件不存在"))
		return
	}
	localBundle, hasLocalBundle := r.Context().Value(managementBundleKey{}).([]byte)
	source := strings.TrimSpace(in.URL)
	if source == "" {
		source = pluginUpdateSource(old)
	}
	if source == officialPluginPrefix+id {
		source = marketUpdatePrefix + id
	}
	if source == "" && !hasLocalBundle {
		fail(w, 400, errors.New("请先填写插件的 HTTPS ZIP 升级地址"))
		return
	}
	if !hasLocalBundle {
		if _, err := pluginUpdateURL(source); err != nil {
			fail(w, 400, err)
			return
		}
	}
	// The installed-list upgrade button must retain the same market revocation boundary.
	if source == marketUpdatePrefix+id && !hasLocalBundle {
		parent := r.Context()
		prior, _ := parent.Value(managementGuardKey{}).(func() error)
		guard := func() error {
			if err := parent.Err(); err != nil {
				return err
			}
			if prior != nil {
				if err := prior(); err != nil {
					return err
				}
			}
			lock := a.loadLockStateLocked()
			if lock.Locked || lock.Gen != marketGen || sandboxMode(a.settings.SandboxMode) == "read-only" {
				return errors.New("锁定或只读状态不能更新市场插件")
			}
			if a.wsID() != marketWS || a.wsRevision != epoch || a.pluginsPath != scope || a.managementBaseLocked("plugins", id) != marketBase {
				return errors.New("工作空间或插件已变化，请重新确认")
			}
			return nil
		}
		a.mu.Lock()
		err := guard()
		a.mu.Unlock()
		if err != nil {
			fail(w, 409, err)
			return
		}
		r = r.WithContext(context.WithValue(parent, managementGuardKey{}, guard))
	}
	expected := strings.ToLower(strings.TrimSpace(in.SHA256))
	if expected != "" {
		if b, err := hex.DecodeString(expected); err != nil || len(b) != 32 {
			fail(w, 400, errors.New("SHA-256 必须为 64 位十六进制摘要"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), pluginInstallTimeout(id, 5*time.Minute))
	defer cancel()
	downloadCtx, downloadCancel := context.WithTimeout(ctx, pluginInstallTimeout(id, 2*time.Minute))
	defer downloadCancel()
	client := a.pluginUpdateClient
	if client == nil {
		client = newPluginUpdateClient()
	}
	var raw []byte
	var err error
	if hasLocalBundle {
		raw = localBundle
		source = old.UpdateURL
	} else if source == marketUpdatePrefix+id {
		var snapshot marketSnapshot
		snapshot, _, err = a.loadMarket(downloadCtx, true)
		if err == nil {
			found := false
			for _, entry := range snapshot.Catalog.entries() {
				if entry.ID != id {
					continue
				}
				found = true
				if compatible, reason := marketCompatibleForRuntime(entry, a.buildVersion, a.buildRuntimeMode); !compatible {
					err = errors.New(reason)
					break
				}
				raw, err = a.marketPackage(downloadCtx, snapshot, entry)
				break
			}
			if !found {
				err = errors.New("官方市场未收录此插件")
			}
		}
	} else {
		raw, err = pluginFetch(withPluginDownloadProgress(downloadCtx, 0), client, source, pluginDownloadLimit(id))
	}
	if err != nil {
		fail(w, 502, err)
		return
	}
	reportPluginProgress(ctx, "verifying", 0, 0)
	digest := sha256.Sum256(raw)
	sum := hex.EncodeToString(digest[:])
	if expected != "" && expected != sum {
		fail(w, 400, errors.New("插件包 SHA-256 校验不通过，原插件未替换"))
		return
	}
	pkg, err := parseInstallArchive(raw)
	manifest, files := pkg.manifest, pkg.files
	if err != nil {
		fail(w, 400, err)
		return
	}
	if manifest.ID != id {
		fail(w, 400, errors.New("升级包插件 ID 与当前插件不一致"))
		return
	}
	if len(manifest.Version) > 128 {
		fail(w, 400, errors.New("插件版本号过长"))
		return
	}
	if old.Version != "" && strings.TrimSpace(manifest.Version) == "" {
		fail(w, 400, errors.New("升级包缺少版本号"))
		return
	}
	if pluginVersionDowngrade(old.Version, manifest.Version) {
		fail(w, 400, errors.New("升级包版本低于当前版本，未执行替换"))
		return
	}
	_, marketInstall := r.Context().Value(marketInstallReceipt{}).(marketInstallReceipt)
	reportPluginProgress(ctx, "preparing", 0, 0)
	if err = pkg.prepare(ctx, &manifest, marketInstall || !hasLocalBundle && source == marketUpdatePrefix+id, sum); err != nil {
		fail(w, 409, err)
		return
	}
	reportPluginProgress(ctx, "waiting", 0, 0)
	a.pluginLifecycle.Lock()
	defer a.pluginLifecycle.Unlock()
	release, err := a.pluginResources.acquire(ctx, pluginFootprint{exclusive: true})
	if err != nil {
		fail(w, 409, errors.New("等待插件调用结束时已取消或超时"))
		return
	}
	defer release()
	a.mu.Lock()
	index := -1
	for i, p := range a.pluginRegistry.Plugins {
		if p.ID == id {
			index = i
			if !reflect.DeepEqual(old, p) {
				index = -1
			}
			break
		}
	}
	if err := managementGuardLocked(a, r); err != nil {
		a.mu.Unlock()
		fail(w, 409, err)
		return
	}
	changed := a.pluginsPath != scope || a.wsRevision != epoch
	a.mu.Unlock()
	if changed || index < 0 {
		fail(w, 409, errors.New("工作区或插件已变化，请刷新后重试"))
		return
	}
	if old.archiveDigest() == sum && old.UpdateURL == source && old.ManagedLicenseCore == manifest.ManagedLicenseCore {
		jsonOut(w, 200, map[string]any{"id": id, "version": old.Version, "unchanged": true})
		return
	}
	info, err := os.Lstat(filepath.Join(scope, id))
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		fail(w, 400, errors.New("当前插件目录无效，未执行替换"))
		return
	}
	wasRunning := false
	if a.daemons != nil {
		a.daemons.mu.Lock()
		proc := a.daemons.procs[id]
		a.daemons.mu.Unlock()
		if proc != nil {
			status := proc.statusSnapshot()
			wasRunning = status == dsRunning || status == dsBackoff
		}
		if err = a.daemons.Stop(id); err != nil {
			fail(w, 500, err)
			return
		}
	}
	restartOld := func() {
		if wasRunning && a.daemons != nil {
			_ = a.daemons.StartWithSettings(id, filepath.Join(scope, id, old.Main), old.Settings)
		}
	}
	reportPluginProgress(ctx, "staging", 0, 0)
	stage, err := os.MkdirTemp(scope, ".upgrade-stage-")
	if err != nil {
		restartOld()
		fail(w, 500, err)
		return
	}
	defer os.RemoveAll(stage)
	candidate := filepath.Join(stage, id)
	if err = copyPluginForUpgrade(filepath.Join(scope, id), candidate); err == nil {
		err = writePluginCandidate(candidate, files)
	}
	if err != nil {
		restartOld()
		fail(w, 400, err)
		return
	}
	manifest.Enabled = old.Enabled
	manifest.AutoStart = old.AutoStart
	manifest.Settings = old.Settings
	manifest.InstalledAt = old.InstalledAt
	manifest.UpdateURL = source
	if manifest.BundleSHA256 == "" {
		manifest.PackageSHA256 = sum
	}
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	manifest.UpgradeBackup = ".upgrade-backup-" + id + "-" + newID()
	if err = writeInstalledPluginManifest(candidate, manifest, files); err != nil {
		restartOld()
		fail(w, 500, err)
		return
	}
	a.mu.Lock()
	entries := append([]PluginManifest(nil), a.pluginRegistry.Plugins...)
	beforeSurface := append([]byte(nil), a.pluginSurface...)
	a.mu.Unlock()
	entries[index] = manifest
	reportPluginProgress(ctx, "checking", 0, 0)
	surface, err := a.probePluginUpgrade(ctx, stage, id, entries)
	if err == nil {
		err = validatePluginUpgradeDependents(beforeSurface, surface, id)
	}
	if err != nil {
		restartOld()
		fail(w, 400, err)
		return
	}
	if ctx.Err() != nil {
		restartOld()
		fail(w, 409, errors.New("升级已取消，原插件未替换"))
		return
	}
	if _, statErr := os.Lstat(filepath.Join(scope, manifest.UpgradeBackup)); !errors.Is(statErr, os.ErrNotExist) {
		restartOld()
		fail(w, 500, errors.New("无法创建独立的插件升级备份"))
		return
	}
	journal := pluginUpgradeJournal{id, manifest.UpgradeBackup, filepath.Base(stage), sum, old}
	journalBytes, _ := json.MarshalIndent(journal, "", "  ")
	if len(journalBytes) > 128<<10 {
		restartOld()
		fail(w, 400, errors.New("插件升级恢复记录过大，原插件未替换"))
		return
	}
	journalPath := filepath.Join(scope, ".upgrade-journal-"+id+".json")
	if err = atomicJSON(journalPath, journal); err != nil {
		restartOld()
		fail(w, 500, err)
		return
	}
	destination := filepath.Join(scope, id)
	backup := filepath.Join(scope, journal.Backup)
	a.mu.Lock()
	if err := managementGuardLocked(a, r); err != nil {
		a.mu.Unlock()
		_ = os.Remove(journalPath)
		restartOld()
		fail(w, 409, err)
		return
	}
	registrySnapshot, _ := json.Marshal(a.pluginRegistry)
	a.mu.Unlock()
	// Once swapping begins finish the transaction even if the client disconnects.
	a.mu.Lock()
	changed = a.pluginsPath != scope || a.wsRevision != epoch
	guardErr := managementGuardLocked(a, r)
	a.mu.Unlock()
	if changed || guardErr != nil {
		_ = os.Remove(journalPath)
		restartOld()
		fail(w, 409, errors.New("工作区已变化，原插件未替换"))
		return
	}
	reportPluginProgress(ctx, "applying", 0, 0)
	if err = os.Rename(destination, backup); err == nil {
		err = atomicJSON(filepath.Join(backup, ".aide-upgrade-registry.json"), json.RawMessage(registrySnapshot))
	}
	if err == nil {
		err = os.Rename(candidate, destination)
	}
	if err == nil && manifest.Enabled && manifest.Daemon && (wasRunning || !old.Daemon) && a.daemons != nil {
		err = a.daemons.StartWithSettings(id, filepath.Join(destination, manifest.Main), manifest.Settings)
	}
	if err == nil {
		a.mu.Lock()
		if a.pluginsPath != scope || a.wsRevision != epoch {
			err = errors.New("工作区已变化")
		}
		if err == nil {
			a.pluginRegistry.Plugins[index] = manifest
			err = a.savePluginRegistry()
			if err != nil {
				a.pluginRegistry.Plugins[index] = old
			}
			if err == nil && manifest.Enabled {
				a.pluginSurface = surface
			}
		}
		a.mu.Unlock()
	}
	if err != nil {
		if a.daemons != nil {
			_ = a.daemons.Stop(id)
		}
		a.mu.Lock()
		recoverErr := a.recoverPluginUpgrades()
		a.mu.Unlock()
		restartOld()
		if recoverErr != nil {
			fail(w, 500, fmt.Errorf("升级失败，自动恢复未完成：%v", recoverErr))
			return
		}
		fail(w, 500, errors.New("升级失败，已恢复原插件"))
		return
	}
	// Keep old files and its registry snapshot as a recoverable rollback set.
	_ = os.Remove(journalPath)
	a.runPluginHost(context.Background())
	jsonOut(w, 200, map[string]any{"id": id, "version": manifest.Version, "previousVersion": old.Version, "updatedAt": manifest.UpdatedAt, "backup": journal.Backup, "enabled": manifest.Enabled})
}
