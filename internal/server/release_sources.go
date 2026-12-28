package server

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	githubReleases     = "https://api.github.com/repos/skyelan1999/aide/releases?per_page=20"
	atomgitReleases    = "https://api.atomgit.com/api/v5/repos/skyelan/aide/releases?per_page=20"
	githubReleaseRoot  = "https://github.com/skyelan1999/aide/releases"
	atomgitReleaseRoot = "https://atomgit.com/skyelan/aide/releases"
)

type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
	backup             string
}

func releaseDownloadURLs(asset releaseAsset) []string {
	urls := []string{asset.BrowserDownloadURL}
	if asset.backup != "" {
		urls = append(urls, asset.backup)
	}
	return urls
}

func (a *App) releaseClient() *http.Client {
	var c http.Client
	if a.updateHTTPClient != nil {
		c = *a.updateHTTPClient
	}
	prior := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		u := req.URL
		if len(via) > 5 || u.Scheme != "https" || u.User != nil || u.Port() != "" {
			return errors.New("升级地址重定向无效")
		}
		switch u.Host {
		case "objects.githubusercontent.com", "release-assets.githubusercontent.com":
			if via[0].URL.Host != "github.com" {
				return errors.New("升级包来源无效")
			}
		case "atomgit.com", "github.com":
			if u.Host != via[0].URL.Host || u.Path != via[0].URL.Path {
				return errors.New("升级包地址不匹配")
			}
		default:
			return errors.New("升级地址离开官方源")
		}
		if prior != nil {
			return prior(req, via)
		}
		return nil
	}
	return &c
}

// Only consult the mirror index when the authoritative index is unavailable.
// A slower or differently dated mirror must never change the selected version.
func (a *App) officialReleases(ctx context.Context) ([]githubRelease, error) {
	client := a.releaseClient()
	endpoints := []string{githubReleases, atomgitReleases}
	if a.updateAPIBase != "" {
		endpoints = []string{a.updateAPIBase}
	}
	var failures error
	for _, endpoint := range endpoints {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		list, err := fetchReleases(c, client, endpoint)
		cancel()
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		releases := verifiedReleases(list, endpoint == atomgitReleases)
		if len(releases) > 0 {
			return releases, nil
		}
	}
	return nil, failures
}

func verifiedReleases(list []githubRelease, domestic bool) []githubRelease {
	root := githubReleaseRoot
	if domestic {
		root = atomgitReleaseRoot
	}
	var out []githubRelease
	seen := make(map[string]bool)
	for _, r := range list {
		if r.Draft || seen[r.TagName] || !releaseTagPattern.MatchString(r.TagName) {
			continue
		}
		page := root + "/tag/" + r.TagName
		if domestic && r.HTMLURL == "" {
			r.HTMLURL = page
		}
		if r.HTMLURL != page {
			continue
		}
		assets := r.Assets
		r.Assets = nil
		for _, asset := range assets {
			if !isLauncherAsset(asset.Name, r.TagName) && !isUpdateBundleAsset(asset.Name, r.TagName) {
				continue
			}
			path := "/download/" + r.TagName + "/" + asset.Name
			if asset.BrowserDownloadURL != root+path {
				continue
			}
			if asset.Digest != "" && (!strings.HasPrefix(asset.Digest, "sha256:") || !marketSHA.MatchString(strings.TrimPrefix(asset.Digest, "sha256:"))) {
				continue
			}
			// A backup download of an upstream asset must match GitHub's digest.
			if !domestic && asset.Digest != "" {
				asset.backup = atomgitReleaseRoot + path
			}
			r.Assets = append(r.Assets, asset)
		}
		if domestic && len(r.Assets) == 0 {
			continue
		}
		seen[r.TagName] = true
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return versionLess(out[j].TagName, out[i].TagName) })
	return out
}
