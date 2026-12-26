package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSourceIdleTimeout(t *testing.T) {
	if sourceIdleTimeout > 30*time.Second {
		t.Fatal("slow failover")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if r.URL.Path == "/stall" {
			<-r.Context().Done()
			return
		}
		// Total duration exceeds the idle budget. Each byte advances the timer.
		for range 8 {
			time.Sleep(40 * time.Millisecond)
			_, _ = w.Write([]byte{1})
			w.(http.Flusher).Flush()
		}
	}))
	defer srv.Close()
	for _, p := range []string{"/stall", "/progress"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+p, nil)
		resp, err := downloadWithIdleTimeout(srv.Client(), req, 200*time.Millisecond)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		expired := ctx.Err() != nil
		cancel()
		if expired || (p == "/stall" && err == nil) || (p == "/progress" && (err != nil || len(raw) != 8)) {
			t.Fatalf("idle deadline %s: %v, bytes=%d, parent expired=%v", p, err, len(raw), expired)
		}
	}
}

func TestMarketDomesticScope(t *testing.T) {
	rev := strings.Repeat("1", 40)
	for _, s := range []string{marketGiteeRef, marketGiteeRaw + rev + "/catalog.json", marketGiteeRaw + rev + "/packages/p/test.zip"} {
		u, _ := url.Parse(s)
		if !officialMarketRequest(u) {
			t.Fatalf("blocked %s", s)
		}
		for _, raw := range []string{strings.Replace(s, "gitee.com", "gitee.com.invalid", 1), s + "?user=x", strings.Replace(s, "gitee.com/skyelan/", "gitee.com/other/", 1), strings.Replace(s, rev, "main", 1), strings.Replace(s, "https://", "https://user@", 1), s + "/../catalog.json"} {
			bad, _ := url.Parse(raw)
			if raw != s && officialMarketRequest(bad) {
				t.Fatalf("allowed %s", raw)
			}
		}
	}
}

func TestMarketDomesticFileRedirect(t *testing.T) {
	rev := strings.Repeat("1", 40)
	for _, file := range []string{"catalog.json", "packages/codex-bridge/pkg.zip"} {
		origin := marketGiteeRaw + rev + "/" + file
		signed := strings.Replace(origin, "gitee.com", "raw.giteeusercontent.com", 1) + "?signature=demo%3D"
		u, _ := url.Parse(signed)
		if officialMarketRequest(u) || !pluginResolvedIPAllowed(u.Host, net.ParseIP("198.18.7.1")) {
			t.Fatal("CDN requires a redirect and must support the official TUN policy")
		}
		for _, target := range []string{signed, origin, strings.Split(signed, "?")[0], signed + "&user=1", signed + "&signature=x",
			strings.Replace(signed, rev, strings.Repeat("2", 40), 1), strings.Replace(signed, file, "packages/different.zip", 1),
			strings.Replace(signed, "https:", "http:", 1), strings.Replace(signed, "raw.", "other.", 1)} {
			calls := 0
			rt := pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				res := upgradeResponse([]byte("ok"))
				res.Request = r
				if calls == 1 {
					res.StatusCode = 302
					res.Header = http.Header{"Location": []string{target}}
				}
				return res, nil
			})
			tr := officialMarketTransport{direct: rt, proxied: rt, proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}
			a := &App{pluginUpdateClient: &http.Client{Transport: tr}}
			body, err := pluginFetch(context.Background(), a.marketClient(), origin, 10)
			if target == signed {
				if err != nil || calls != 2 || string(body) != "ok" {
					t.Fatalf("official redirect: %d calls, %v", calls, err)
				}
			} else if err == nil || calls != 1 {
				t.Fatalf("unexpected redirect followed %s", target)
			}
		}
	}
}

func TestMarketDomesticFallbackKeepsRevision(t *testing.T) {
	a, s, zip := marketFixture(t, "2.0.0")
	p := s.Catalog.Plugins[0]
	catalog, _ := json.Marshal(s.Catalog)
	var calls []string
	corrupt := true
	client := &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		u := r.URL.String()
		calls = append(calls, u)
		switch u {
		case marketRESTRef:
			return upgradeResponse([]byte(fmt.Sprintf(`{"object":{"sha":%q}}`, s.Revision))), nil
		case marketRaw + s.Revision + "/catalog.json":
			return upgradeResponse([]byte("<html>login</html>")), nil
		case marketGiteeRaw + s.Revision + "/catalog.json":
			return upgradeResponse(catalog), nil
		case marketRaw + s.Revision + "/" + p.Package:
			return upgradeResponse(make([]byte, len(zip))), nil
		case marketGiteeRaw + s.Revision + "/" + p.Package:
			if corrupt {
				return upgradeResponse([]byte("bad")), nil
			}
			return upgradeResponse(zip), nil
		default:
			return nil, errors.New("unexpected URL")
		}
	})}
	a.pluginUpdateClient = client
	actual, err := fetchOfficialCatalog(t.Context(), client, marketSnapshot{})
	if err != nil || actual.Revision != s.Revision || !actual.GitHubConfirmed || actual.Source != "gitee.com" {
		t.Fatalf("%v, calls %v", err, calls)
	}
	if _, err = a.marketPackage(t.Context(), actual, p); err == nil {
		t.Fatal("corrupt ZIP accepted")
	}
	corrupt = false
	for range 2 {
		data, err := a.marketPackage(t.Context(), actual, p)
		if err != nil || !bytes.Equal(zip, data) {
			t.Fatalf("%v, calls %v", err, calls)
		}
	}
	paths := []string{marketRaw + s.Revision + "/" + p.Package, marketGiteeRaw + s.Revision + "/" + p.Package}
	want := []string{marketRESTRef, marketRaw + s.Revision + "/catalog.json", marketGiteeRaw + s.Revision + "/catalog.json"}
	want = append(append(want, paths...), paths...)
	if !slices.Equal(calls, want) {
		t.Fatal(calls)
	}
}

func TestReleaseSourcesMatchTagPlatformAndDigest(t *testing.T) {
	old, latest := "v0.1.19.0-RC6", "v0.1.19.0-RC10"
	digest := "sha256:" + strings.Repeat("c", 64)
	release := func(root, tag, hash string) githubRelease {
		name := "aide-" + tag + "-full-linux-arm64.zip"
		return githubRelease{TagName: tag, HTMLURL: root + "/tag/" + tag, Assets: []releaseAsset{{Name: name, BrowserDownloadURL: root + "/download/" + tag + "/" + name, Digest: hash}}}
	}
	for _, mode := range []string{"github", "upstream offline", "upstream empty", "untrusted mirror", "bad digest"} {
		t.Run(mode, func(t *testing.T) {
			var calls []string
			app := &App{updateHTTPClient: &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
				calls = append(calls, r.URL.String())
				var entries []githubRelease
				switch r.URL.String() {
				case githubReleases:
					if mode == "github" {
						entries = []githubRelease{release(githubReleaseRoot, old, digest), release(githubReleaseRoot, latest, digest)}
					} else if mode != "upstream empty" {
						return nil, errors.New("offline")
					}
				case giteeReleases:
					entries = []githubRelease{release(giteeReleaseRoot, old, digest)}
					entries[0].HTMLURL = ""
					if mode == "untrusted mirror" {
						entries[0].Assets[0].BrowserDownloadURL = "https://other.invalid/pkg.zip"
					}
					if mode == "bad digest" {
						entries[0].Assets[0].Digest = "invalid"
					}
				default:
					t.Fatal(r.URL)
				}
				b, _ := json.Marshal(entries)
				return upgradeResponse(b), nil
			})}}
			got, err := app.officialReleases(t.Context())
			if mode == "github" {
				if err != nil || len(got) != 2 || got[0].TagName != latest || !slices.Equal(calls, []string{githubReleases}) {
					t.Fatalf("%v %v %+v", err, calls, got)
				}
				asset := got[0].Assets[0]
				path := "/download/" + latest + "/" + asset.Name
				if asset.Digest != digest || !slices.Equal(releaseDownloadURLs(asset), []string{githubReleaseRoot + path, giteeReleaseRoot + path}) {
					t.Fatal(asset)
				}
				return
			}
			if !slices.Equal(calls, []string{githubReleases, giteeReleases}) {
				t.Fatal(calls)
			}
			if mode == "untrusted mirror" || mode == "bad digest" {
				if len(got) != 0 {
					t.Fatal(got)
				}
			} else if err != nil || len(got) != 1 || got[0].TagName != old || !strings.HasPrefix(got[0].Assets[0].BrowserDownloadURL, giteeReleaseRoot) {
				t.Fatalf("%v %+v", err, got)
			}
		})
	}
}

func TestMarketMirrorCannotReplaceConfirmedSnapshot(t *testing.T) {
	a, s, _ := marketFixture(t, "2.0.0")
	s.Source = "github.com"
	cacheMarket(t, a, s)
	var calls []string
	mirror := strings.Repeat("9", 40)
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		switch r.URL.String() {
		case marketRESTRef:
			return nil, errors.New("github offline")
		case marketGiteeRef:
			return upgradeResponse([]byte(fmt.Sprintf(`{"commit":{"sha":%q}}`, mirror))), nil
		case marketGiteeRaw + mirror + "/catalog.json":
			raw, _ := json.Marshal(s.Catalog)
			return upgradeResponse(raw), nil
		default:
			t.Fatal(r.URL)
			return nil, nil
		}
	})}
	got, stale, err := a.loadMarket(t.Context(), true)
	if err != nil || !stale || got.Revision != s.Revision || got.RefreshError == "" || !slices.Equal(calls, []string{marketRESTRef, marketGiteeRef}) {
		t.Fatalf("stale=%v err=%v calls=%v", stale, err, calls)
	}
	// A first-time user without a confirmed snapshot can still use the mirror.
	first, err := fetchOfficialCatalog(t.Context(), a.marketClient(), marketSnapshot{})
	if err != nil || first.Source != "gitee.com" || first.GitHubConfirmed || first.Revision != mirror {
		t.Fatalf("first mirror refresh: %v %s", err, first.Revision)
	}
}
