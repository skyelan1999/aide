package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

// ===== 市场包下载与安装（自 plugin_market.go 拆出，内容与顺序不变）=====

// Coalesce the same ZIP without blocking catalog refreshes or other downloads.
func (a *App) lockMarketDownload(ctx context.Context, digest string) (func(), error) {
	for {
		a.marketDownloadMu.Lock()
		if a.marketDownloads == nil {
			a.marketDownloads = make(map[string]chan struct{})
		}
		if done, ok := a.marketDownloads[digest]; ok {
			a.marketDownloadMu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		a.marketDownloads[digest] = done
		a.marketDownloadMu.Unlock()
		return func() {
			a.marketDownloadMu.Lock()
			delete(a.marketDownloads, digest)
			close(done)
			a.marketDownloadMu.Unlock()
		}, nil
	}
}

func (a *App) marketPackage(ctx context.Context, s marketSnapshot, p marketPlugin) ([]byte, error) {
	if p.Distribution == "private" {
		return nil, errors.New("付费包不通过公开目录下载，请使用授权安装")
	}
	limit := int64(maxPluginBundle)
	if p.BundledPackage != nil {
		limit = maxBundledPlugin
	}
	if p.Bytes <= 0 || p.Bytes > limit || !marketSHA.MatchString(p.SHA256) {
		return nil, errors.New("官方插件包信息无效")
	}
	unlock, err := a.lockMarketDownload(ctx, p.SHA256)
	if err != nil {
		return nil, err
	}
	defer unlock()
	root, err := a.marketRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := p.SHA256 + ".zip"
	matches := func(b []byte) bool {
		sum := sha256.Sum256(b)
		return int64(len(b)) == p.Bytes && hex.EncodeToString(sum[:]) == p.SHA256
	}
	if b, e := skillReadCache(root, name, limit); e == nil && matches(b) {
		reportPluginProgress(ctx, "verifying", 0, 0)
		if err := validateMarketPackage(b, p); err != nil {
			return nil, err
		}
		return b, nil
	}
	client := a.marketClient()
	var b []byte
	var failures error
	type attempt struct {
		source marketMirror
		parts  bool
	}
	queue := make([]attempt, 0, 5)
	for _, source := range marketSources {
		queue = append(queue, attempt{source, source.gitAPI != "" && p.Bytes > marketPartBytes})
	}
	// A mirror may have the ZIP while its parts are still synchronizing.
	// Prefer all parts sources first, then try each whole ZIP once.
	if p.Bytes > marketPartBytes {
		for _, source := range marketSources {
			if source.gitAPI != "" {
				queue = append(queue, attempt{source, false})
			}
		}
	}
	for len(queue) > 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		next := queue[0]
		queue = queue[1:]
		source := next.source
		if next.parts {
			other := atomGitMarket
			if source == atomGitMarket {
				other = giteeMarket
			}
			b, err = source.fetchParts(ctx, client, s.Revision, p, other)
		} else {
			b, err = a.fetchMarketZIP(ctx, client, source, s.Revision, p, limit)
		}
		if err == nil && !matches(b) {
			err = errors.New("官方插件包摘要或大小不匹配，未安装")
		}
		if err == nil {
			break
		}
		failures = errors.Join(failures, fmt.Errorf("%s：%w", source.host, err))
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, failures
	}
	reportPluginProgress(ctx, "verifying", 0, 0)
	if err := validateMarketPackage(b, p); err != nil {
		return nil, err
	}
	// The cache boundary limits retained ZIPs; a verified download can still be served.
	a.marketCacheMu.Lock()
	defer a.marketCacheMu.Unlock()
	directory, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	infos, err := directory.Readdir(-1)
	directory.Close()
	if err != nil {
		return nil, err
	}
	count := 0
	var used int64
	for _, i := range infos {
		if strings.HasSuffix(i.Name(), ".zip") {
			count++
			used += i.Size()
		}
	}
	if count < 64 && used+p.Bytes <= 256<<20 {
		if err = skillCacheWrite(root, name, b); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func validateMarketPackage(b []byte, p marketPlugin) error {
	pkg, err := parseInstallArchive(b)
	manifest := pkg.manifest
	if err != nil {
		return err
	}
	if (p.BundledPackage != nil) != (pkg.core != nil) || pkg.core != nil && (archiveHash(pkg.client) != p.clientSHA256 || int64(len(pkg.client)) != p.clientBytes) {
		return errCoreBundle
	}
	if manifest.ID != p.ID || manifest.Version != p.Version {
		return errors.New("插件包 ID 或版本与目录不符")
	}
	return nil
}

type marketDownloadIdentity struct {
	Version string
	SHA256  string
}

func (a *App) marketSelected(ctx context.Context, id, revision string, download *marketDownloadIdentity) (marketSnapshot, marketPlugin, error) {
	s, _, err := a.loadMarket(ctx, false)
	if err != nil {
		return s, marketPlugin{}, err
	}
	// Installation remains pinned to the reviewed snapshot. A read-only download
	// may use the current official snapshot if the reviewed bytes are unchanged.
	if s.Revision != revision && (download == nil || !marketRevision.MatchString(revision)) {
		return s, marketPlugin{}, errors.New("市场目录已更新，请刷新并重新确认")
	}
	for _, p := range s.Catalog.entries() {
		if p.ID == id && p.ID != retiredOfficePluginID {
			if download != nil && (p.Version != download.Version || p.SHA256 != download.SHA256) {
				return s, marketPlugin{}, errors.New("插件版本或摘要已变化，请重新确认")
			}
			return s, p, nil
		}
	}
	return s, marketPlugin{}, errors.New("官方目录中没有此插件")
}
func (a *App) marketDownload(w http.ResponseWriter, r *http.Request) {
	if err := retiredNativeCapabilityPluginError(r.PathValue("id")); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	if r.PathValue("id") == retiredOfficePluginID {
		fail(w, http.StatusGone, errRetiredOfficePlugin)
		return
	}
	if r.PathValue("id") == "computer-control" {
		fail(w, http.StatusGone, errors.New("电脑控制已整合到 Aide，不再单独分发"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pluginInstallTimeout(r.PathValue("id"), 90*time.Second))
	defer cancel()
	query := r.URL.Query()
	version, digest := query.Get("version"), query.Get("sha256")
	var reviewed *marketDownloadIdentity
	if version != "" || digest != "" {
		reviewed = &marketDownloadIdentity{Version: version, SHA256: digest}
	}
	s, p, err := a.marketSelected(ctx, r.PathValue("id"), query.Get("revision"), reviewed)
	if err != nil {
		fail(w, 409, err)
		return
	}
	if p.Distribution == "private" {
		fail(w, 403, errors.New("付费包不提供公开下载，请在详情中授权安装"))
		return
	}
	raw, err := a.marketPackage(ctx, s, p)
	if err != nil {
		fail(w, 502, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="aide-pkg-%s-v%s.zip"`, p.ID, strings.ReplaceAll(p.Version, " ", "-")))
	w.Header().Set("X-Content-SHA256", p.SHA256)
	w.Write(raw)
}
func (a *App) marketInstall(w http.ResponseWriter, r *http.Request) {
	if err := retiredNativeCapabilityPluginError(r.PathValue("id")); err != nil {
		fail(w, http.StatusGone, err)
		return
	}
	if r.PathValue("id") == retiredOfficePluginID {
		fail(w, http.StatusGone, errRetiredOfficePlugin)
		return
	}
	if r.PathValue("id") == "computer-control" {
		fail(w, http.StatusGone, errors.New("电脑控制已整合到 Aide，不再通过插件市场单独安装"))
		return
	}
	if !a.marketInstallMu.TryLock() {
		fail(w, 409, errors.New("已有市场安装正在处理"))
		return
	}
	defer a.marketInstallMu.Unlock()
	var in struct {
		Revision          string              `json:"revision"`
		Version           string              `json:"version"`
		SHA256            string              `json:"sha256"`
		Workspace         string              `json:"workspace"`
		WorkspaceRevision uint64              `json:"workspaceRevision"`
		License           signedPluginLicense `json:"license"`
	}
	var privateBundle []byte
	var inputErr error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		privateBundle, inputErr = readPrivateInstall(w, r, &in)
	} else {
		inputErr = decode(w, r, &in)
	}
	if err := inputErr; err != nil {
		fail(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pluginInstallTimeout(r.PathValue("id"), 2*time.Minute))
	defer cancel()
	a.mu.Lock()
	ws, rev, scope := a.wsID(), a.wsRevision, a.pluginsPath
	base := a.managementBaseLocked("plugins", r.PathValue("id"))
	lockGeneration := a.loadLockStateLocked().Gen
	a.mu.Unlock()
	guard := func() error {
		if err := managementGuardLocked(a, r); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		lock := a.loadLockStateLocked()
		if lock.Locked || lock.Gen != lockGeneration {
			return errors.New("工作台已锁定或锁定状态变化，请重新确认")
		}
		if sandboxMode(a.settings.SandboxMode) == "read-only" {
			return errors.New("只读沙箱不能安装插件")
		}
		if in.Workspace != ws || in.WorkspaceRevision != rev || a.wsID() != ws || a.wsRevision != rev || a.pluginsPath != scope {
			return errors.New("工作空间已变化，请重新确认")
		}
		if a.managementBaseLocked("plugins", r.PathValue("id")) != base {
			return errors.New("插件状态已变化，请刷新后重试")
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

	s, p, err := a.marketSelected(ctx, r.PathValue("id"), in.Revision, nil)
	if err != nil {
		fail(w, 409, err)
		return
	}
	if p.SHA256 != in.SHA256 || p.Version != in.Version {
		fail(w, 409, errors.New("插件版本或摘要已变化，请重新确认"))
		return
	}
	if ok, reason := marketCompatibleForRuntime(p, a.buildVersion, a.buildRuntimeMode); !ok {
		fail(w, 409, errors.New(reason))
		return
	}
	var raw []byte
	if p.Distribution == "private" {
		if p.Commerce == nil || p.Commerce.Status != "available" {
			fail(w, 403, errors.New("插件尚未开放授权安装"))
			return
		}
		raw = privateBundle
		a.marketMu.Lock()
		device, identityErr := a.pluginLicenseDevice()
		a.marketMu.Unlock()
		if identityErr != nil {
			fail(w, 500, identityErr)
			return
		}
		err = verifyPrivateBundle(p, in.License, device, raw)
	} else if len(privateBundle) != 0 {
		err = errors.New("公开插件不接受私有包上传")
	} else {
		raw, err = a.marketPackage(ctx, s, p)
	}
	if err != nil {
		code := 502
		if p.Distribution == "private" {
			code = 403
		}
		fail(w, code, err)
		return
	}
	if p.Distribution == "private" {
		reportPluginProgress(ctx, "verifying", 0, 0)
		sum := sha256.Sum256(raw)
		p.SHA256 = hex.EncodeToString(sum[:])
		p.Bytes = int64(len(raw))
	}

	a.mu.Lock()
	err = guard()
	_, installed := func() (PluginManifest, bool) {
		for _, x := range a.pluginRegistry.Plugins {
			if x.ID == p.ID {
				return x, true
			}
		}
		return PluginManifest{}, false
	}()
	a.mu.Unlock()
	if err != nil {
		fail(w, 409, err)
		return
	}
	ctx = context.WithValue(ctx, managementGuardKey{}, guard)
	ctx = context.WithValue(ctx, marketInstallReceipt{}, marketInstallReceipt{SHA256: p.SHA256, ID: p.ID})
	result := httptest.NewRecorder()
	if installed {
		ctx = context.WithValue(ctx, managementBundleKey{}, raw)
		body, _ := json.Marshal(map[string]string{"sha256": p.SHA256})
		req, _ := http.NewRequestWithContext(ctx, "POST", "/api/plugins/"+p.ID+"/upgrade", bytes.NewReader(body))
		req.SetPathValue("id", p.ID)
		a.upgradePlugin(result, req)
	} else {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, e := form.CreateFormFile("bundle", "plugin.zip")
		if e != nil {
			fail(w, 500, e)
			return
		}
		_, _ = part.Write(raw)
		_ = form.Close()
		req, _ := http.NewRequestWithContext(ctx, "POST", "/api/plugins/bundle", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		a.uploadPluginBundle(result, req)
	}
	for k, values := range result.Header() {
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(result.Code)
	_, _ = w.Write(result.Body.Bytes())
}
