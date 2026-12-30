package server

import (
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/http"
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

const marketAtomGitRepository = "skyelan/aide-pkg-shop"
const marketAtomGitAPI = "https://api.atomgit.com/api/v5/repos/" + marketAtomGitRepository + "/"
const marketAtomGitRef = marketAtomGitAPI + "branches/main"
const marketAtomGitRaw = marketAtomGitAPI + "raw/"
const marketAtomGitRefPath = "/" + marketAtomGitRepository + ".git/info/refs"
const marketAtomGitGitRef = "https://atomgit.com" + marketAtomGitRefPath + "?" + marketGitRefQuery

const marketGiteeRepository = "skyelan/aide-pkg-shop"
const marketGiteeRef = "https://gitee.com/api/v5/repos/" + marketGiteeRepository + "/branches/main"
const marketGiteeRaw = "https://gitee.com/" + marketGiteeRepository + "/raw/"
const marketGiteeGitRefPath = "/" + marketGiteeRepository + ".git/info/refs"
const marketGiteeGitRef = "https://gitee.com" + marketGiteeGitRefPath + "?" + marketGitRefQuery
const marketGiteeGitAPI = "https://gitee.com/api/v5/repos/" + marketGiteeRepository + "/git/"

type marketMirror struct {
	host, raw, ref, gitRef, gitAPI string
}

var atomGitMarket = marketMirror{"atomgit.com", marketAtomGitRaw, marketAtomGitRef, marketAtomGitGitRef, marketAtomGitGitAPI}
var giteeMarket = marketMirror{"gitee.com", marketGiteeRaw, marketGiteeRef, marketGiteeGitRef, marketGiteeGitAPI}
var marketSources = [...]marketMirror{{host: "github.com", raw: marketRaw}, atomGitMarket, giteeMarket}

// AtomGit serves files through its API, with the commit supplied as a ref.
func marketFileURL(base, revision, file string) string {
	if base == marketAtomGitRaw {
		return base + file + "?ref=" + revision
	}
	return base + revision + "/" + file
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
	BundledPackage      *marketBundle `json:"bundledPackage,omitempty"`
	clientSHA256        string
	clientBytes         int64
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
	items := append(append([]marketPlugin{}, c.Plugins...), c.PrivateListings...)
	for i := range items {
		items[i] = items[i].delivery()
	}
	return items
}

type marketSnapshot struct {
	GitHubConfirmed bool          `json:"githubConfirmed,omitempty"`
	Source          string        `json:"source,omitempty"`
	Checked         int64         `json:"checked,omitempty"`
	RefreshError    string        `json:"refreshError,omitempty"`
	Revision        string        `json:"revision"`
	Fetched         int64         `json:"fetched"`
	Catalog         marketCatalog `json:"catalog"`
}

func validateMarket(s marketSnapshot) error {
	entries := append(append([]marketPlugin{}, s.Catalog.Plugins...), s.Catalog.PrivateListings...)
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
	if err := p.validateBundle(); err != nil {
		return err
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

// Only the fixed official market may use the configured process proxy.
// Setting this to 0 disables proxy use for the market as well.
const marketUseEnvProxy = "AIDE_OFFICIAL_MARKET_USE_ENV_PROXY"

func marketProxyEnabled() bool {
	switch os.Getenv(marketUseEnvProxy) {
	case "0":
		return false
	case "1":
		return true
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func marketFileAllowed(file string) bool {
	return path.Clean(file) == file && (file == "catalog.json" ||
		(strings.HasPrefix(file, "packages/") && strings.HasSuffix(file, ".zip")))
}

func officialMarketRequest(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" || u.ForceQuery || u.RawPath != "" {
		return false
	}
	if u.Host == "github.com" {
		return u.Path == marketGitRefPath && u.RawQuery == marketGitRefQuery
	}
	if u.Host == "gitee.com" {
		if u.Path == marketGiteeGitRefPath {
			return u.RawQuery == marketGitRefQuery
		}
		if u.Path == "/api/v5/repos/"+marketGiteeRepository+"/branches/main" {
			return u.RawQuery == ""
		}
		git := "/api/v5/repos/" + marketGiteeRepository + "/git/"
		if sha, ok := strings.CutPrefix(u.Path, git+"trees/"); ok {
			return marketRevision.MatchString(sha) && u.RawQuery == "recursive=1"
		}
		if sha, ok := strings.CutPrefix(u.Path, git+"blobs/"); ok {
			return marketRevision.MatchString(sha) && u.RawQuery == ""
		}
	}
	if u.Host == "atomgit.com" {
		return u.Path == marketAtomGitRefPath && u.RawQuery == marketGitRefQuery
	}
	if u.Host == "api.github.com" {
		return u.Path == "/repos/"+marketRepository+"/git/ref/heads/main" && u.RawQuery == ""
	}
	if (u.Host == "raw.githubusercontent.com" || u.Host == "gitee.com") && u.RawQuery == "" {
		prefix := "/" + marketRepository + "/"
		if u.Host == "gitee.com" {
			prefix = "/" + marketGiteeRepository + "/raw/"
		}
		if !strings.HasPrefix(u.Path, prefix) {
			return false
		}
		rev, file, ok := strings.Cut(strings.TrimPrefix(u.Path, prefix), "/")
		return ok && marketRevision.MatchString(rev) && (marketFileAllowed(file) || u.Host == "gitee.com" && marketPartFile.MatchString(file))
	}
	if u.Host != "api.atomgit.com" {
		return false
	}
	prefix := "/api/v5/repos/" + marketAtomGitRepository + "/"
	if !strings.HasPrefix(u.Path, prefix) {
		return false
	}
	route := strings.TrimPrefix(u.Path, prefix)
	if route == "branches/main" {
		return u.RawQuery == ""
	}
	if strings.HasPrefix(route, "raw/") {
		file := strings.TrimPrefix(route, "raw/")
		q, err := url.ParseQuery(u.RawQuery)
		return err == nil && len(q) == 1 && len(q["ref"]) == 1 &&
			marketRevision.MatchString(q.Get("ref")) && (marketFileAllowed(file) || marketPartFile.MatchString(file))
	}
	if strings.HasPrefix(route, "git/blobs/") {
		return u.RawQuery == "" && marketRevision.MatchString(strings.TrimPrefix(route, "git/blobs/"))
	}
	if strings.HasPrefix(route, "git/trees/") {
		if !marketRevision.MatchString(strings.TrimPrefix(route, "git/trees/")) {
			return false
		}
		q, err := url.ParseQuery(u.RawQuery)
		page, e := strconv.Atoi(q.Get("page"))
		return err == nil && e == nil && page >= 1 && page <= 100 &&
			len(q) == 3 && len(q["page"]) == 1 && len(q["recursive"]) == 1 && len(q["per_page"]) == 1 &&
			q.Get("recursive") == "1" && q.Get("per_page") == "100"
	}
	return false
}

// Gitee issues a signed redirect for raw files. Never accept the CDN as a
// starting URL, or allow that redirect to change the pinned revision or file.
func marketFileRedirect(from, to *url.URL) bool {
	if !officialMarketRequest(from) || from.Host != "gitee.com" || !strings.HasPrefix(from.Path, "/"+marketGiteeRepository+"/raw/") {
		return false
	}
	if to == nil || to.Scheme != "https" || to.Host != "raw.giteeusercontent.com" || to.User != nil ||
		to.Fragment != "" || to.RawPath != "" || to.Path != from.Path || len(to.RawQuery) > 1536 {
		return false
	}
	q, err := url.ParseQuery(to.RawQuery)
	return err == nil && len(q) == 1 && len(q["signature"]) == 1 && q.Get("signature") != ""
}

type officialMarketTransport struct {
	direct, proxied http.RoundTripper
	proxy           func(*http.Request) (*url.URL, error)
}

func (t officialMarketTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	signed := req.Response != nil && req.Response.Request != nil && marketFileRedirect(req.Response.Request.URL, req.URL)
	if req.Method != http.MethodGet || (!officialMarketRequest(req.URL) && !signed) {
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
	resp, err := t.proxied.RoundTrip(req)
	if err != nil && req.Context().Err() == nil {
		// A stale configured proxy must not prevent a direct official download.
		return t.direct.RoundTrip(req)
	}
	return resp, err
}

var officialMarketProxyTransport = func() *http.Transport {
	p := http.DefaultTransport.(*http.Transport).Clone()
	p.Proxy = http.ProxyFromEnvironment
	p.DialContext = (&net.Dialer{Timeout: 6 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	p.TLSHandshakeTimeout = 8 * time.Second
	p.ResponseHeaderTimeout = 10 * time.Second
	return p
}()
