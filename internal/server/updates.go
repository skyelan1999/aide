package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var releaseTagPattern = regexp.MustCompile(`^v([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)-RC([0-9]+)$`)
var displayVersionPattern = regexp.MustCompile(`^v?([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)[ -]RC([0-9]+)$`)
var updatePackageIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var updateImageIDPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

const updatePackageMaxBytes = 2 << 30

type updateSlot struct {
	Version     string `json:"version,omitempty"`
	Tag         string `json:"tag,omitempty"`
	ImageRef    string `json:"imageRef,omitempty"`
	ImageID     string `json:"imageId,omitempty"`
	Platform    string `json:"platform,omitempty"`
	PackageID   string `json:"packageId,omitempty"`
	ImageSHA256 string `json:"imageSha256,omitempty"`
}

type updateOperation struct {
	ID        string `json:"id"`
	Target    string `json:"target"`
	Status    string `json:"status"`
	Progress  int    `json:"progress,omitempty"`
	Message   string `json:"message,omitempty"`
	CreatedAt string `json:"createdAt"`
}

type updateSlotsState struct {
	Version     int                   `json:"version"`
	ActiveSlot  string                `json:"activeSlot"`
	Slots       map[string]updateSlot `json:"slots"`
	Pending     *updateOperation      `json:"pending,omitempty"`
	Download    *updateOperation      `json:"download,omitempty"`
	LastMessage string                `json:"lastMessage,omitempty"`
	UpdatedAt   string                `json:"updatedAt,omitempty"`
}

type updatePackageManifest struct {
	Format       string `json:"format"`
	Version      int    `json:"version"`
	ReleaseTag   string `json:"releaseTag"`
	Platform     string `json:"platform"`
	ImageArchive string `json:"imageArchive"`
	ImageID      string `json:"imageId"`
}

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

type updateAsset struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type onlineRelease struct {
	Tag       string `json:"tag"`
	Version   string `json:"version"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	AssetName string `json:"assetName"`
	AssetURL  string `json:"assetUrl"`
	Published string `json:"publishedAt,omitempty"`
}

func (a *App) updateRuntimeMode() string {
	if os.Getenv("AIDE_INSTALLATION_KIND") != "source" && a.buildRuntimeMode == "release-image" {
		return "release-image"
	}
	return "source"
}

func (a *App) requireReleaseUpdateRuntime(w http.ResponseWriter) bool {
	if a.updateRuntimeMode() == "release-image" {
		return true
	}
	fail(w, http.StatusConflict, errors.New("当前由源代码启动；源码更新无需应用内升级。A/B 槽与宿主升级代理仅适用于 Release 镜像"))
	return false
}

func (a *App) checkUpdates(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	base := a.updateAPIBase
	if base == "" {
		base = "https://api.github.com/repos/skyelan1999/aide/releases?per_page=20"
	}
	client := a.updateHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	releases, err := fetchReleases(ctx, client, base)
	if err != nil {
		fail(w, http.StatusBadGateway, fmt.Errorf("检查更新失败：%w", err))
		return
	}
	var latest *githubRelease
	for i := range releases {
		if !releases[i].Draft && releaseTagPattern.MatchString(releases[i].TagName) {
			latest = &releases[i]
			break
		}
	}
	if latest == nil {
		fail(w, http.StatusBadGateway, errors.New("官方 Release 列表中没有可识别的版本"))
		return
	}
	if !isGitHubURL(latest.HTMLURL) {
		fail(w, http.StatusBadGateway, errors.New("Release 页面地址无效"))
		return
	}
	current := a.version
	_, currentKnown := parseReleaseVersion(current)
	latestVersion := strings.TrimPrefix(latest.TagName, "v")
	assets := make([]updateAsset, 0, 3)
	for _, asset := range latest.Assets {
		if (!isLauncherAsset(asset.Name, latest.TagName) && !isUpdateBundleAsset(asset.Name, latest.TagName)) || !isGitHubURL(asset.BrowserDownloadURL) {
			continue
		}
		assets = append(assets, updateAsset{Name: asset.Name, URL: asset.BrowserDownloadURL})
	}
	onlineReleases := make([]onlineRelease, 0, len(releases))
	for _, release := range releases {
		if release.Draft || !releaseTagPattern.MatchString(release.TagName) || !isGitHubURL(release.HTMLURL) {
			continue
		}
		assetName, assetURL := releaseBundleForPlatform(release, runtimePlatform())
		if assetURL == "" {
			continue
		}
		onlineReleases = append(onlineReleases, onlineRelease{Tag: release.TagName, Version: strings.TrimPrefix(release.TagName, "v"), Name: release.Name, URL: release.HTMLURL, AssetName: assetName, AssetURL: assetURL, Published: release.PublishedAt})
	}
	notes := latest.Body
	if len(notes) > 24000 {
		notes = notes[:24000]
	}
	jsonOut(w, http.StatusOK, map[string]any{
		"currentVersion":  current,
		"runtimeMode":     a.updateRuntimeMode(),
		"latestVersion":   latestVersion,
		"updateAvailable": !currentKnown || versionLess(current, latestVersion),
		"currentAhead":    currentKnown && versionLess(latestVersion, current),
		"releaseURL":      latest.HTMLURL,
		"releaseNotes":    notes,
		"publishedAt":     latest.PublishedAt,
		"assets":          assets,
		"onlineReleases":  onlineReleases,
	})
}

func releaseBundleForPlatform(release githubRelease, platform string) (string, string) {
	arch := strings.TrimPrefix(platform, "linux/")
	if arch != "arm64" && arch != "amd64" {
		return "", ""
	}
	wanted := []string{"aide-" + release.TagName + "-update-linux-" + arch + ".zip", "aide-" + release.TagName + "-full-linux-" + arch + ".zip"}
	for _, name := range wanted {
		for _, asset := range release.Assets {
			if asset.Name == name && isGitHubURL(asset.BrowserDownloadURL) {
				return name, asset.BrowserDownloadURL
			}
		}
	}
	return "", ""
}

func fetchReleases(ctx context.Context, client *http.Client, endpoint string) ([]githubRelease, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return nil, errors.New("更新源地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "aide-update-checker")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("更新服务返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 1<<20 {
		return nil, errors.New("更新服务响应过大")
	}
	var releases []githubRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, errors.New("更新服务响应格式无效")
	}
	return releases, nil
}

func isGitHubURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "github.com") && u.User == nil
}

func isLauncherAsset(name, tag string) bool {
	if !strings.HasPrefix(name, "aide-"+tag+"-") || !strings.HasSuffix(name, ".zip") {
		return false
	}
	if name == "aide-"+tag+"-full-linux-arm64.zip" || name == "aide-"+tag+"-full-linux-amd64.zip" {
		return true
	}
	for _, platform := range []string{"macos-arm64", "windows-arm64", "ubuntu-arm64"} {
		if name == "aide-"+tag+"-"+platform+".zip" {
			return true
		}
	}
	return false
}

func isUpdateBundleAsset(name, tag string) bool {
	return name == "aide-"+tag+"-update-linux-arm64.zip" || name == "aide-"+tag+"-update-linux-amd64.zip" ||
		name == "aide-"+tag+"-full-linux-arm64.zip" || name == "aide-"+tag+"-full-linux-amd64.zip"
}

type parsedVersion struct {
	parts [5]int
}

func parseReleaseVersion(raw string) (parsedVersion, bool) {
	m := displayVersionPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 3 {
		return parsedVersion{}, false
	}
	fields := strings.Split(m[1], ".")
	var out parsedVersion
	for i, field := range fields {
		v, err := strconv.Atoi(field)
		if err != nil {
			return parsedVersion{}, false
		}
		out.parts[i] = v
	}
	out.parts[4], _ = strconv.Atoi(m[2])
	return out, true
}

func versionLess(current, latest string) bool {
	c, okC := parseReleaseVersion(current)
	l, okL := parseReleaseVersion(latest)
	if !okC || !okL {
		return false
	}
	for i := range c.parts {
		if c.parts[i] != l.parts[i] {
			return c.parts[i] < l.parts[i]
		}
	}
	return false
}

func (a *App) updateStatePath() string {
	return filepath.Join(a.dataPath, "updates", "slots.json")
}

func (a *App) updatePackagesPath() string {
	return filepath.Join(a.dataPath, "updates", "packages")
}

func (a *App) loadUpdateStateLocked() (updateSlotsState, error) {
	path := a.updateStatePath()
	b, err := os.ReadFile(path)
	if err == nil {
		var state updateSlotsState
		if json.Unmarshal(b, &state) != nil || state.Version != 1 || (state.ActiveSlot != "A" && state.ActiveSlot != "B") || state.Slots == nil {
			return updateSlotsState{}, errors.New("软件升级槽状态损坏，请保留 /data/updates/slots.json 后修复")
		}
		return state, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return updateSlotsState{}, err
	}
	version := a.version
	state := updateSlotsState{Version: 1, ActiveSlot: "A", Slots: map[string]updateSlot{
		"A": {Version: version, Tag: versionToReleaseTag(version), ImageRef: "", Platform: runtimePlatform()},
		"B": {},
	}}
	return state, nil
}

func versionToReleaseTag(version string) string {
	version = strings.TrimSpace(version)
	if m := displayVersionPattern.FindStringSubmatch(version); len(m) == 3 {
		return "v" + m[1] + "-RC" + m[2]
	}
	return ""
}

func runtimePlatform() string {
	arch := runtime.GOARCH
	if arch == "arm64" || arch == "amd64" {
		return "linux/" + arch
	}
	return "linux/unknown"
}

func (a *App) saveUpdateStateLocked(state updateSlotsState) error {
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := os.MkdirAll(filepath.Dir(a.updateStatePath()), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp := a.updateStatePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, a.updateStatePath())
}
