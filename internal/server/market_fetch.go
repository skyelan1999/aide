package server

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Official catalogs and bundles must remain bound to a single reviewed commit.

func (a *App) marketClient() *http.Client {
	base := a.pluginUpdateClient
	if base == nil {
		base = newPluginUpdateClient()
	}
	c := *base
	if a.pluginUpdateClient == nil {
		// The caller bounds the operation. Use a progress timeout for large ZIPs.
		c.Timeout = 0
	}
	if a.pluginUpdateClient == nil && marketProxyEnabled() {
		c.Transport = officialMarketTransport{direct: c.Transport, proxied: officialMarketProxyTransport, proxy: http.ProxyFromEnvironment}
	}
	prior := base.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) != 1 || !marketFileRedirect(via[0].URL, req.URL) {
			return errors.New("市场下载不能离开官方目录地址")
		}
		if prior != nil {
			return prior(req, via)
		}
		return nil
	}
	return &c
}

// Git advertises public refs independently of the anonymous REST quota. Read
// only its fixed read-only advertisement, never fetch packfiles or execute git.
func marketGitMainRef(raw []byte) (string, error) {
	const service = "001e# service=git-upload-pack\n0000"
	const invalid = "官方市场 Git 引用无效"
	if !bytes.HasPrefix(raw, []byte(service)) {
		return "", errors.New(invalid)
	}
	packet := raw[len(service):]
	main := ""
	for len(packet) >= 4 {
		if bytes.Equal(packet[:4], []byte("0000")) {
			if len(packet) == 4 && main != "" {
				return main, nil
			}
			break
		}
		size, err := strconv.ParseUint(string(packet[:4]), 16, 16)
		if err != nil || size < 4 || size > uint64(len(packet)) {
			break
		}
		data := strings.TrimSuffix(string(packet[4:size]), "\n")
		line, _, _ := strings.Cut(data, "\x00") // first ref can advertise capabilities
		sha, ref, ok := strings.Cut(line, " ")
		if ok && ref == "refs/heads/main" {
			if main != "" || !marketRevision.MatchString(sha) {
				break
			}
			main = sha
		}
		packet = packet[size:]
	}
	return "", errors.New(invalid)
}

func (m marketMirror) revision(ctx context.Context, client *http.Client) (string, error) {
	// Gitee's REST branch lookup can consume the entire remaining tool budget.
	if m == giteeMarket {
		quick, cancel := context.WithTimeout(ctx, 3*time.Second)
		raw, err := pluginFetch(quick, client, m.gitRef, 512<<10)
		cancel()
		if err == nil {
			if sha, err := marketGitMainRef(raw); err == nil {
				return sha, nil
			}
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	var branch struct {
		Commit struct {
			ID  string `json:"id"`
			SHA string `json:"sha"`
		}
	}
	ref, err := pluginFetch(ctx, client, m.ref, 1<<20)
	if err != nil {
		var status pluginFetchHTTPStatus
		if m != giteeMarket && errors.As(err, &status) && (status == http.StatusForbidden || status == http.StatusTooManyRequests) {
			// The public Git ref advertisement can remain available when the
			// anonymous REST quota is exhausted. It never fetches packfiles.
			fallback, backupErr := pluginFetch(ctx, client, m.gitRef, 512<<10)
			if backupErr == nil {
				if sha, parseErr := marketGitMainRef(fallback); parseErr == nil {
					return sha, nil
				}
			}
			return "", fmt.Errorf("国内市场目录接口 HTTP %d，备用引用未能验证", status)
		}
		return "", err
	}
	if json.Unmarshal(ref, &branch) != nil {
		return "", errors.New("国内市场快照无效")
	}
	if branch.Commit.ID != "" {
		branch.Commit.SHA = branch.Commit.ID
	}
	if !marketRevision.MatchString(branch.Commit.SHA) {
		return "", errors.New("国内市场快照无效")
	}
	return branch.Commit.SHA, nil
}

func marketDiscoverRevision(ctx context.Context, client *http.Client) (string, error) {
	ref, err := pluginFetch(ctx, client, marketRESTRef, 1<<20)
	if err != nil {
		var status pluginFetchHTTPStatus
		if !errors.As(err, &status) || (status != http.StatusForbidden && status != http.StatusTooManyRequests) {
			return "", err
		}
		fallback, backupErr := pluginFetch(ctx, client, marketGitRef, 512<<10)
		if backupErr == nil {
			if sha, parseErr := marketGitMainRef(fallback); parseErr == nil {
				return sha, nil
			}
		}
		// Do not include untrusted response text in UI or the cached diagnostic.
		return "", fmt.Errorf("GitHub 目录接口 HTTP %d，备用引用未能验证", status)
	}
	var head struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if json.Unmarshal(ref, &head) != nil || !marketRevision.MatchString(head.Object.SHA) {
		return "", errors.New("官方市场快照无效")
	}
	return head.Object.SHA, nil
}

func fetchOfficialCatalog(ctx context.Context, client *http.Client, cached marketSnapshot) (marketSnapshot, error) {
	// Leave both mirrors a turn under the 15s plugin tool deadline.
	primary, cancel := context.WithTimeout(ctx, 6*time.Second)
	rev, err := marketDiscoverRevision(primary, client)
	read := func(c context.Context, source marketMirror, revision string, confirmed bool) (marketSnapshot, error) {
		snapshot := marketSnapshot{Revision: revision, Source: source.host, GitHubConfirmed: confirmed}
		b, err := pluginFetch(c, client, marketFileURL(source.raw, revision, "catalog.json"), 2<<20)
		if err == nil {
			err = json.Unmarshal(b, &snapshot.Catalog)
		}
		if err == nil {
			err = validateMarket(snapshot)
		}
		return snapshot, err
	}
	if err == nil {
		var snapshot marketSnapshot
		snapshot, err = read(primary, marketSources[0], rev, true)
		if err == nil {
			cancel()
			return snapshot, nil
		}
	}
	cancel()
	// A confirmed upstream commit is binding on both mirrors. With GitHub
	// offline, do not let a delayed main displace an already confirmed cache.
	failures := fmt.Errorf("GitHub：%w", err)
	for _, mirror := range marketSources[1:] {
		if ctx.Err() != nil {
			return marketSnapshot{}, ctx.Err()
		}
		budget := 4 * time.Second
		if mirror == giteeMarket {
			budget = sourceIdleTimeout
		}
		attempt, stop := context.WithTimeout(ctx, budget)
		candidate, confirmed := rev, rev != ""
		var mirrorErr error
		if !confirmed {
			candidate, mirrorErr = mirror.revision(attempt, client)
			if mirrorErr == nil && (cached.GitHubConfirmed || cached.Source == "github.com") {
				if cached.Revision != candidate {
					mirrorErr = errors.New("无法确认 GitHub 最新提交，备份版本与已验证目录不同，保留原目录")
				} else {
					confirmed = true
				}
			}
		}
		var snapshot marketSnapshot
		if mirrorErr == nil {
			snapshot, mirrorErr = read(attempt, mirror, candidate, confirmed)
		}
		stop()
		if mirrorErr == nil {
			return snapshot, nil
		}
		failures = errors.Join(failures, fmt.Errorf("%s：%w", mirror.host, mirrorErr))
	}
	if ctx.Err() != nil {
		return marketSnapshot{}, ctx.Err()
	}
	return marketSnapshot{}, failures
}

func (a *App) loadMarket(ctx context.Context, refresh bool) (marketSnapshot, bool, error) {
	a.marketMu.Lock()
	var cached marketSnapshot
	root, err := a.marketRoot()
	if err != nil {
		a.marketMu.Unlock()
		return cached, false, err
	}
	defer root.Close()
	raw, err := skillReadCache(root, "catalog.json", 2<<20)
	if err == nil {
		if json.Unmarshal(raw, &cached) != nil || validateMarket(cached) != nil {
			cached = marketSnapshot{}
		}
	}
	if cached.Revision == "" {
		_ = json.Unmarshal(shippedMarket, &cached)
		if validateMarket(cached) != nil {
			cached = marketSnapshot{}
		}
	}
	age := time.Now().Unix() - cached.Fetched
	if !refresh && cached.RefreshError == "" && cached.Fetched > 0 && age >= 0 && age < 600 {
		a.marketMu.Unlock()
		return cached, false, nil
	}
	// Browsing must not wait for the network: render a validated snapshot first.
	if !refresh && cached.Revision != "" {
		a.marketMu.Unlock()
		return cached, true, nil
	}
	// Refresh once at a time, without holding the cache lock during network I/O.
	// Cached browsing, installation and licensing can proceed during a refresh.
	if pending := a.marketRefresh; pending != nil {
		a.marketMu.Unlock()
		select {
		case <-pending:
			return a.loadMarket(ctx, false)
		case <-ctx.Done():
			return cached, false, ctx.Err()
		}
	}
	pending := make(chan struct{})
	a.marketRefresh = pending
	a.marketMu.Unlock()
	fresh, err := fetchOfficialCatalog(ctx, a.marketClient(), cached)
	a.marketMu.Lock()
	defer a.marketMu.Unlock()
	defer func() {
		a.marketRefresh = nil
		close(pending)
	}()
	if err != nil {
		if cached.Revision != "" {
			// Keep a validated catalog available, but do not hide why it could
			// not be refreshed or pretend that an unsuccessful attempt was a sync.
			cached.Checked = time.Now().Unix()
			cached.RefreshError = err.Error()
			if feedback, encodeErr := json.Marshal(cached); encodeErr == nil {
				_ = skillCacheWrite(root, "catalog.json", feedback)
			}
			return cached, true, nil
		}
		return cached, false, err
	}
	fresh.Fetched = time.Now().Unix()
	fresh.Checked = fresh.Fetched
	raw, _ = json.Marshal(fresh)
	if err = skillCacheWrite(root, "catalog.json", raw); err != nil {
		return cached, false, err
	}
	return fresh, false, nil
}

// Compare numeric release components, then prerelease tokens (including legacy " RC2").
func marketCompare(a, b string) (int, bool) {
	parse := func(v string) ([]int, []string, bool) {
		v = strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(v, "v")), " ", "-")
		pieces := strings.SplitN(v, "-", 2)
		core := strings.Split(pieces[0], ".")
		if len(core) < 2 || len(core) > 4 {
			return nil, nil, false
		}
		out := make([]int, 4)
		for i, s := range core {
			n, e := strconv.Atoi(s)
			if e != nil || n < 0 {
				return nil, nil, false
			}
			out[i] = n
		}
		var pre []string
		if len(pieces) > 1 {
			pre = regexp.MustCompile(`[a-z]+|[0-9]+`).FindAllString(strings.ToLower(pieces[1]), -1)
			if len(pre) == 0 {
				return nil, nil, false
			}
		}
		return out, pre, true
	}
	x, xp, ok := parse(a)
	y, yp, valid := parse(b)
	if !ok || !valid {
		return 0, false
	}
	for i := range x {
		if x[i] < y[i] {
			return -1, true
		}
		if x[i] > y[i] {
			return 1, true
		}
	}
	if len(xp) == 0 && len(yp) > 0 {
		return 1, true
	}
	if len(yp) == 0 && len(xp) > 0 {
		return -1, true
	}
	for i := 0; i < len(xp) && i < len(yp); i++ {
		if xp[i] == yp[i] {
			continue
		}
		xn, xe := strconv.Atoi(xp[i])
		yn, ye := strconv.Atoi(yp[i])
		if xe == nil && ye == nil {
			if xn < yn {
				return -1, true
			}
			return 1, true
		}
		if xe == nil {
			return -1, true
		}
		if ye == nil {
			return 1, true
		}
		if xp[i] < yp[i] {
			return -1, true
		}
		return 1, true
	}
	if len(xp) < len(yp) {
		return -1, true
	}
	if len(xp) > len(yp) {
		return 1, true
	}
	return 0, true
}
func marketVersionOlder(a, b string) bool { n, ok := marketCompare(a, b); return ok && n < 0 }
func marketCompatible(p marketPlugin, version string) (bool, string) {
	for _, f := range p.Features {
		if f != bundledCoreFeature && f != "provider-browser-balance-v1" && f != "map-image-document-v1" && f != "provider-account-quota-v1" && f != "plugin-tool-images-v1" && f != "skill-library-v1" && f != "plugin-authoring-v1" && f != "private-plugin-v1" && f != "terminal-workbench-v1" && f != "terminal-ssh-workspace-v1" && f != "terminal-communications-v1" && f != "terminal-relay-v1" {
			return false, "当前 Aide 不支持此插件所需能力"
		}
	}
	if version != "dev" {
		compare, valid := marketCompare(version, p.MinAideVersion)
		if !valid || compare < 0 {
			return false, "需要 Aide " + p.MinAideVersion + " 或更新版本"
		}
	}
	return true, ""
}
func (a *App) marketCatalogAPI(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	snapshot, stale, err := a.loadMarket(ctx, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		fail(w, 502, err)
		return
	}
	a.mu.Lock()
	installed := map[string]PluginManifest{}
	for _, p := range a.pluginRegistry.Plugins {
		installed[p.ID] = p
	}
	version := a.buildVersion
	ws, revision := a.wsID(), a.wsRevision
	a.mu.Unlock()
	entries := []map[string]any{}
	for _, p := range snapshot.Catalog.entries() {
		if p.ID == "computer-control" || p.ID == retiredOfficePluginID || retiredNativeCapabilityPlugin(p.ID) {
			continue
		}
		compatible, reason := marketCompatibleForRuntime(p, version, a.buildRuntimeMode)
		b, _ := json.Marshal(p)
		item := map[string]any{}
		_ = json.Unmarshal(b, &item)
		item["official"] = true
		item["compatible"] = compatible
		if baseOK, _ := marketCompatible(p, version); compatible && !baseOK {
			item["compatibilityMode"] = "source-capabilities"
		}
		item["incompatibility"] = reason
		if p.Distribution != "private" {
			query := url.Values{"revision": {snapshot.Revision}, "version": {p.Version}, "sha256": {p.SHA256}}
			item["downloadURL"] = "/api/plugin-market/" + p.ID + "/download?" + query.Encode()
		}
		if local, ok := installed[p.ID]; ok {
			item["installedVersion"] = local.Version
			item["enabled"] = local.Enabled
			item["updateAvailable"] = marketVersionOlder(local.Version, p.Version)
			item["newerInstalled"] = marketVersionOlder(p.Version, local.Version)
			item["contentDiffers"] = local.Version == p.Version && local.archiveDigest() != "" && local.archiveDigest() != p.SHA256
		}
		entries = append(entries, item)
	}
	retryAfter := int64(0)
	if snapshot.RefreshError != "" {
		retryAfter = max(int64(0), 60-(time.Now().Unix()-snapshot.Checked))
	}
	jsonOut(w, 200, map[string]any{"plugins": entries, "catalogSource": snapshot.Source, "revision": snapshot.Revision, "sourceCommit": snapshot.Catalog.SourceCommit, "stale": stale, "fetched": snapshot.Fetched, "checked": snapshot.Checked, "refreshError": snapshot.RefreshError, "retryAfter": retryAfter, "repository": "https://github.com/" + marketRepository, "workspace": ws, "workspaceRevision": revision})
}
