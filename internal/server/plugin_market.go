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
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const marketRepository = "skyelan1999/aide-pkg-shop"
const marketUpdatePrefix = "https://github.com/" + marketRepository + "/tree/main/plugins/"

type marketInstallReceipt struct {
	SHA256 string
	ID     string
}

const marketRaw = "https://raw.githubusercontent.com/" + marketRepository + "/"
const marketRESTRef = "https://api.github.com/repos/" + marketRepository + "/git/ref/heads/main"
const marketGitRefPath = "/" + marketRepository + ".git/info/refs"
const marketGitRefQuery = "service=git-upload-pack"
const marketGitRef = "https://github.com" + marketGitRefPath + "?" + marketGitRefQuery

//go:embed plugin-market/catalog.json
var shippedMarket []byte

var marketSHA = regexp.MustCompile(`^[a-f0-9]{64}$`)
var marketRevision = regexp.MustCompile(`^[a-f0-9]{40}$`)
var marketVersion = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,3}(?:[ -][A-Za-z0-9.-]+)?$`)

type marketCommerce struct {
	Status      string            `json:"status"`
	Model       string            `json:"model"`
	PriceLabel  string            `json:"priceLabel"`
	PurchaseURL string            `json:"purchaseURL,omitempty"`
	PublicKeys  map[string]string `json:"publicKeys,omitempty"`
}
type marketPlugin struct {
	SourceCompatibility *marketSourceCompatibility `json:"sourceCompatibility,omitempty"`
	Routing             *pluginRouteMetadata       `json:"routing,omitempty"`
	Distribution        string                     `json:"distribution,omitempty"`
	Commerce            *marketCommerce            `json:"commerce,omitempty"`
	Dependencies        []string                   `json:"dependencies"`
	ID                  string                     `json:"id"`
	Kind                string                     `json:"kind"`
	Name                string                     `json:"name"`
	Description         string                     `json:"description"`
	Version             string                     `json:"version"`
	Author              string                     `json:"author"`
	Category            string                     `json:"category"`
	Icon                string                     `json:"icon"`
	Package             string                     `json:"package"`
	SHA256              string                     `json:"sha256"`
	Bytes               int64                      `json:"bytes"`
	MinAideVersion      string                     `json:"minAideVersion"`
	Platforms           []string                   `json:"platforms"`
	Features            []string                   `json:"features"`
	Permissions         string                     `json:"permissions"`
	TrustNotice         string                     `json:"trustNotice"`
	Source              string                     `json:"source"`
	License             string                     `json:"license"`
	Readme              string                     `json:"readme"`
	Screenshots         []string                   `json:"screenshots"`
	Changelog           string                     `json:"changelog"`
}
type marketCatalog struct {
	SchemaVersion   int            `json:"schemaVersion"`
	Title           string         `json:"title"`
	SourceCommit    string         `json:"sourceCommit"`
	Plugins         []marketPlugin `json:"plugins"`
	PrivateListings []marketPlugin `json:"privateListings,omitempty"`
}

func (c marketCatalog) entries() []marketPlugin {
	return append(append([]marketPlugin{}, c.Plugins...), c.PrivateListings...)
}

type marketSnapshot struct {
	Checked      int64         `json:"checked,omitempty"`
	RefreshError string        `json:"refreshError,omitempty"`
	Revision     string        `json:"revision"`
	Fetched      int64         `json:"fetched"`
	Catalog      marketCatalog `json:"catalog"`
}

func validateMarket(s marketSnapshot) error {
	entries := s.Catalog.entries()
	if !marketRevision.MatchString(s.Revision) || s.Catalog.SchemaVersion != 1 || len(entries) > 200 || len(entries) == 0 {
		return errors.New("官方市场目录版本无效")
	}
	seen := map[string]bool{}
	for i, p := range entries {
		// Only show a syntactically valid ID, not rejected catalog strings.
		if !pluginIDPattern.MatchString(p.ID) {
			return fmt.Errorf("官方市场第 %d 条：插件 ID 无效", i+1)
		}
		if seen[p.ID] {
			return fmt.Errorf("官方市场插件 %s：插件 ID 重复", p.ID)
		}
		if err := validateMarketPlugin(p); err != nil {
			return fmt.Errorf("官方市场插件 %s：%w", p.ID, err)
		}
		seen[p.ID] = true
	}
	return nil
}

func validateMarketPlugin(p marketPlugin) error {
	if p.Kind != "plugin" {
		return errors.New("条目类型无效（kind）")
	}
	if p.Name == "" {
		return errors.New("名称为空（name）")
	}
	if !marketVersion.MatchString(p.Version) {
		return errors.New("版本格式无效（version）")
	}
	if !marketVersion.MatchString(p.MinAideVersion) {
		return errors.New("最低 Aide 版本格式无效（minAideVersion）")
	}
	for _, field := range []struct {
		label string
		size  int
		limit int
	}{
		{"名称（name）", len(p.Name), 160},
		{"简介（description）", len(p.Description), 4096},
		{"使用说明（readme）", len(p.Readme), 32768},
		{"权限说明（permissions）", len(p.Permissions), 4096},
		{"信任说明（trustNotice）", len(p.TrustNotice), 4096},
		{"更新日志（changelog）", len(p.Changelog), 32768},
	} {
		if field.size > field.limit {
			return fmt.Errorf("%s过长：%d 字节，上限 %d 字节", field.label, field.size, field.limit)
		}
	}
	for _, field := range []struct {
		label string
		size  int
		limit int
	}{
		{"依赖说明（dependencies）", len(p.Dependencies), 16},
		{"能力（features）", len(p.Features), 16},
		{"平台（platforms）", len(p.Platforms), 3},
		{"截图（screenshots）", len(p.Screenshots), 6},
	} {
		if field.size > field.limit {
			return fmt.Errorf("%s过多：%d 项，上限 %d 项", field.label, field.size, field.limit)
		}
	}
	if c := p.SourceCompatibility; c != nil {
		if !marketVersion.MatchString(c.MinAideVersion) {
			return errors.New("源码兼容版本格式无效（sourceCompatibility.minAideVersion）")
		}
		if len(c.Features) == 0 || len(c.Features) > 16 {
			return errors.New("源码兼容能力必须为 1 到 16 项（sourceCompatibility.features）")
		}
		seen := map[string]bool{}
		for i, f := range c.Features {
			if len(f) == 0 || len(f) > 80 || seen[f] || strings.ContainsAny(f, " \t\r\n\x00") {
				return fmt.Errorf("第 %d 项源码兼容能力无效（sourceCompatibility.features）", i+1)
			}
			seen[f] = true
		}
	}
	if err := validatePluginRouting(p.Routing); err != nil {
		return fmt.Errorf("路由信息无效（routing）：%w", err)
	}
	if err := validateMarketDistribution(p); err != nil {
		return err
	}
	if p.Distribution != "private" && (path.Clean(p.Package) != p.Package || !strings.HasPrefix(p.Package, "packages/"+p.ID+"/") || !strings.HasSuffix(p.Package, ".zip") || strings.ContainsAny(p.Package, "\\:?#%") || strings.Contains(p.Package, "..")) {
		return errors.New("安装包路径无效（package）")
	}
	if len(p.Source) > 2048 || !strings.HasPrefix(p.Source, "https://github.com/skyelan1999/") {
		return errors.New("源码地址无效（source）")
	}
	for i, image := range p.Screenshots {
		if !marketScreenshotAllowed(p, image) {
			return fmt.Errorf("第 %d 项截图地址无效（screenshots）", i+1)
		}
	}
	for i, dependency := range p.Dependencies {
		if len(dependency) > 512 {
			return fmt.Errorf("第 %d 项依赖说明（dependencies）过长：%d 字节，上限 512 字节", i+1, len(dependency))
		}
	}
	return nil
}

// Screenshot metadata may live in the shop or the listing's own official
// repository. Plugin-owned screenshots must be commit-pinned; accepting an
// arbitrary raw.githubusercontent.com path would expand the catalog boundary.
func marketScreenshotAllowed(p marketPlugin, raw string) bool {
	if len(raw) > 1024 || strings.ContainsAny(raw, "%\\\r\n\x00") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "raw.githubusercontent.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "skyelan1999" {
		return false
	}
	for _, v := range parts {
		if v == "" || v == "." || v == ".." {
			return false
		}
	}
	if parts[1] == "aide-pkg-shop" {
		return true
	}
	source, err := url.Parse(p.Source)
	if err != nil || source.Scheme != "https" || source.Host != "github.com" || source.User != nil || source.RawQuery != "" || source.Fragment != "" {
		return false
	}
	sourceParts := strings.Split(strings.Trim(source.Path, "/"), "/")
	if len(sourceParts) != 2 && len(sourceParts) != 4 {
		return false
	}
	if sourceParts[0] != parts[0] || sourceParts[1] != parts[1] || !marketRevision.MatchString(parts[2]) {
		return false
	}
	if len(sourceParts) == 4 {
		return sourceParts[2] == "tree" && sourceParts[3] == parts[2]
	}
	return true
}

func (a *App) marketRoot() (*os.Root, error) {
	root, err := os.OpenRoot(a.dataPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err = root.MkdirAll("cache/plugin-market", 0700); err != nil {
		return nil, err
	}
	return root.OpenRoot("cache/plugin-market")
}

// The generic plug-in updater must not use a forward proxy for arbitrary
// sources. An administrator may opt in to the process proxy for the official
// market only, where HTTPS hosts and repository paths are fixed.
const marketUseEnvProxy = "AIDE_OFFICIAL_MARKET_USE_ENV_PROXY"

func officialMarketRequest(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" || u.ForceQuery || u.RawPath != "" {
		return false
	}
	if u.Host == "github.com" {
		return u.Path == marketGitRefPath && u.RawQuery == marketGitRefQuery
	}
	if u.RawQuery != "" {
		return false
	}
	switch u.Host {
	case "api.github.com":
		return u.Path == "/repos/"+marketRepository+"/git/ref/heads/main"
	case "raw.githubusercontent.com":
		prefix := "/" + marketRepository + "/"
		if !strings.HasPrefix(u.Path, prefix) || path.Clean(u.Path) != u.Path {
			return false
		}
		revision, file, ok := strings.Cut(strings.TrimPrefix(u.Path, prefix), "/")
		return ok && marketRevision.MatchString(revision) && (file == "catalog.json" ||
			(strings.HasPrefix(file, "packages/") && strings.HasSuffix(file, ".zip")))
	}
	return false
}

type officialMarketTransport struct {
	direct, proxied http.RoundTripper
	proxy           func(*http.Request) (*url.URL, error)
}

func (t officialMarketTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !officialMarketRequest(req.URL) {
		return nil, errors.New("官方市场代理请求超出官方 HTTPS 目录")
	}
	proxy, err := t.proxy(req)
	if err != nil {
		return nil, err
	}
	if proxy == nil {
		// Honor NO_PROXY without dropping the ordinary direct dial policy.
		return t.direct.RoundTrip(req)
	}
	return t.proxied.RoundTrip(req)
}

var officialMarketProxyTransport = func() *http.Transport {
	p := http.DefaultTransport.(*http.Transport).Clone()
	p.Proxy = http.ProxyFromEnvironment
	return p
}()

func (a *App) marketClient() *http.Client {
	base := a.pluginUpdateClient
	if base == nil {
		base = newPluginUpdateClient()
	}
	c := *base
	if a.pluginUpdateClient == nil && os.Getenv(marketUseEnvProxy) == "1" {
		c.Transport = officialMarketTransport{direct: c.Transport, proxied: officialMarketProxyTransport, proxy: http.ProxyFromEnvironment}
	}
	prior := base.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !officialMarketRequest(req.URL) {
			return errors.New("市场下载不能离开官方目录主机")
		}
		if prior != nil {
			return prior(req, via)
		}
		if len(via) > 4 {
			return errors.New("重定向次数过多")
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

func (a *App) loadMarket(ctx context.Context, refresh bool) (marketSnapshot, bool, error) {
	a.marketMu.Lock()
	defer a.marketMu.Unlock()
	var cached marketSnapshot
	root, err := a.marketRoot()
	if err != nil {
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
		return cached, false, nil
	}
	// Browsing must not wait for GitHub: render a validated snapshot first.
	if !refresh && cached.Revision != "" {
		return cached, true, nil
	}
	client := a.marketClient()
	revision, err := marketDiscoverRevision(ctx, client)
	var fresh marketSnapshot
	if err == nil {
		fresh.Revision = revision
		raw, err = pluginFetch(ctx, client, marketRaw+fresh.Revision+"/catalog.json", 2<<20)
		if err == nil {
			err = json.Unmarshal(raw, &fresh.Catalog)
		}
		if err == nil {
			err = validateMarket(fresh)
		}
	}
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
		if f != "provider-browser-balance-v1" && f != "map-image-document-v1" && f != "provider-account-quota-v1" && f != "plugin-tool-images-v1" && f != "skill-library-v1" && f != "plugin-authoring-v1" && f != "private-plugin-v1" && f != "terminal-workbench-v1" && f != "terminal-ssh-workspace-v1" && f != "terminal-communications-v1" && f != "terminal-relay-v1" {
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
			item["contentDiffers"] = local.Version == p.Version && local.PackageSHA256 != "" && local.PackageSHA256 != p.SHA256
		}
		entries = append(entries, item)
	}
	retryAfter := int64(0)
	if snapshot.RefreshError != "" {
		retryAfter = max(int64(0), 60-(time.Now().Unix()-snapshot.Checked))
	}
	jsonOut(w, 200, map[string]any{"plugins": entries, "revision": snapshot.Revision, "sourceCommit": snapshot.Catalog.SourceCommit, "stale": stale, "fetched": snapshot.Fetched, "checked": snapshot.Checked, "refreshError": snapshot.RefreshError, "retryAfter": retryAfter, "repository": "https://github.com/" + marketRepository, "workspace": ws, "workspaceRevision": revision})
}
func (a *App) marketPackage(ctx context.Context, s marketSnapshot, p marketPlugin) ([]byte, error) {
	if p.Distribution == "private" {
		return nil, errors.New("付费包不通过公开目录下载，请使用授权安装")
	}
	a.marketMu.Lock()
	defer a.marketMu.Unlock()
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
	if b, e := skillReadCache(root, name, maxPluginBundle); e == nil && matches(b) {
		if err := validateMarketPackage(b, p); err != nil {
			return nil, err
		}
		return b, nil
	}
	// The cache boundary limits retained ZIPs; a verified download can still be served.
	directory, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	infos, e := directory.Readdir(-1)
	directory.Close()
	if e != nil {
		return nil, e
	}
	count := 0
	var used int64
	for _, i := range infos {
		if strings.HasSuffix(i.Name(), ".zip") {
			count++
			used += i.Size()
		}
	}
	cacheHasRoom := count < 64 && used+p.Bytes <= 256<<20
	b, err := pluginFetch(ctx, a.marketClient(), marketRaw+s.Revision+"/"+p.Package, maxPluginBundle)
	if err != nil {
		return nil, err
	}
	if !matches(b) {
		return nil, errors.New("官方插件包摘要或大小不匹配，未安装")
	}
	if err := validateMarketPackage(b, p); err != nil {
		return nil, err
	}
	if cacheHasRoom {
		if err = skillCacheWrite(root, name, b); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func validateMarketPackage(b []byte, p marketPlugin) error {
	manifest, _, err := parsePluginBundle(b)
	if err != nil {
		return err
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
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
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
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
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
