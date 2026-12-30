package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func marketResponseStatus(status int) *http.Response {
	r := upgradeResponse(nil)
	r.StatusCode = status
	return r
}

// No installation. Use an empty disposable download cache and the real Gitee
// endpoints, with the first two hosts failing as observed on the Windows path.
func TestMarketGiteeLive(t *testing.T) {
	if os.Getenv("AIDE_TEST_LIVE_MARKET_GITEE") != "1" {
		t.Skip("opt in to a public ZIP download")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	client := newPluginUpdateClient()
	client.Timeout = 0
	direct := client.Transport
	client.Transport = pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.github.com", "raw.githubusercontent.com":
			return nil, errors.New("simulated upstream outage")
		case "api.atomgit.com", "atomgit.com":
			return marketResponseStatus(429), nil
		case "gitee.com", "raw.giteeusercontent.com":
			resp, err := direct.RoundTrip(r)
			if resp != nil {
				t.Log(r.URL.Host, r.URL.Path, resp.StatusCode)
			}
			return resp, err
		default:
			return nil, errors.New("unexpected destination")
		}
	})
	a := &App{dataPath: t.TempDir(), pluginUpdateClient: client}
	s, err := fetchOfficialCatalog(ctx, a.marketClient(), marketSnapshot{})
	if err != nil || s.Source != "gitee.com" || s.GitHubConfirmed {
		t.Fatalf("%s: %v", s.Source, err)
	}
	verified := 0
	for _, p := range s.Catalog.entries() {
		if p.ID != "terminal" && p.ID != "professional-project" {
			continue
		}
		raw, err := a.marketPackage(ctx, s, p)
		if err != nil {
			t.Fatal(err)
		}
		t.Log("verified", p.ID, p.Version, len(raw), p.SHA256)
		verified++
	}
	if verified != 2 {
		t.Fatal("expected both normal and bundled packages")
	}
}

func TestMarketGiteeFallbackPinned(t *testing.T) {
	for _, status := range []int{404, 429, 403} {
		a, s, zip := marketFixture(t, "2.0.0")
		p := s.Catalog.Plugins[0]
		var calls []string
		gh := marketFileURL(marketRaw, s.Revision, p.Package)
		at := marketFileURL(marketAtomGitRaw, s.Revision, p.Package)
		ge := marketFileURL(marketGiteeRaw, s.Revision, p.Package)
		tree := marketAtomGitGitAPI + "trees/" + s.Revision + "?recursive=1&per_page=100&page=1"
		a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
			u := r.URL.String()
			calls = append(calls, u)
			switch u {
			case marketRESTRef:
				return upgradeResponse(testMarketJSON(t, map[string]any{"object": map[string]string{"sha": s.Revision}})), nil
			case marketFileURL(marketRaw, s.Revision, "catalog.json"), gh:
				return nil, context.DeadlineExceeded
			case marketFileURL(marketAtomGitRaw, s.Revision, "catalog.json"), at:
				return marketResponseStatus(status), nil
			case tree:
				return marketResponseStatus(429), nil
			case marketFileURL(marketGiteeRaw, s.Revision, "catalog.json"):
				return upgradeResponse(testMarketJSON(t, s.Catalog)), nil
			case ge:
				return upgradeResponse(zip), nil
			default:
				t.Fatal(u)
				return nil, nil
			}
		})}
		actual, err := fetchOfficialCatalog(t.Context(), a.marketClient(), marketSnapshot{})
		if err != nil || !actual.GitHubConfirmed || actual.Source != "gitee.com" || actual.Revision != s.Revision {
			t.Fatalf("catalog %v %v", calls, err)
		}
		calls = nil
		for range 2 {
			b, err := a.marketPackage(t.Context(), actual, p)
			if err != nil || !bytes.Equal(b, zip) {
				t.Fatal(err)
			}
		}
		want := []string{gh, at}
		if status == 403 {
			want = append(want, tree)
		}
		if !slices.Equal(calls, append(want, ge)) {
			t.Fatal(calls)
		}
	}
}

func TestMarketGiteeLargePackageAndDigest(t *testing.T) {
	a, s, zip := marketFixture(t, "2.0.0")
	p := s.Catalog.Plugins[0]
	object := testMarketGitObject(zip)
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		if !officialMarketRequest(r.URL) {
			t.Fatal(r.URL)
		}
		switch r.URL.String() {
		case marketFileURL(marketRaw, s.Revision, p.Package):
			return marketResponseStatus(404), nil
		case marketFileURL(marketAtomGitRaw, s.Revision, p.Package):
			return marketResponseStatus(429), nil
		case marketFileURL(marketGiteeRaw, s.Revision, p.Package):
			return marketResponseStatus(403), nil
		case marketGiteeGitAPI + "trees/" + s.Revision + "?recursive=1":
			return upgradeResponse(testMarketJSON(t, map[string]any{"tree": []any{map[string]any{"path": p.Package, "sha": object, "type": "blob", "size": p.Bytes}}})), nil
		case marketGiteeGitAPI + "blobs/" + object:
			return upgradeResponse(testMarketJSON(t, map[string]any{"sha": object, "size": p.Bytes, "encoding": "base64", "content": base64.StdEncoding.EncodeToString(zip)})), nil
		default:
			t.Fatal(r.URL)
			return nil, nil
		}
	})}
	bad := p
	bad.SHA256 = strings.Repeat("0", 64)
	if _, err := a.marketPackage(t.Context(), s, bad); err == nil || !strings.Contains(err.Error(), "gitee.com") || !strings.Contains(err.Error(), "429") {
		t.Fatalf("missing diagnostics: %v", err)
	}
	if raw, err := a.marketPackage(t.Context(), s, p); err != nil || !bytes.Equal(raw, zip) {
		t.Fatal(err)
	}
}

func TestMarketGiteeRedirectScope(t *testing.T) {
	sha := strings.Repeat("a", 40)
	from, _ := url.Parse(marketFileURL(marketGiteeRaw, sha, "packages/test/a.zip"))
	cdn := "https://raw.giteeusercontent.com" + from.Path + "?signature=test"
	u, _ := url.Parse(cdn)
	if officialMarketRequest(u) || !marketFileRedirect(from, u) {
		t.Fatal("CDN must only be accepted as a pinned redirect")
	}
	for _, bad := range []string{cdn + "&key=x", cdn + "&signature=y", strings.Replace(cdn, sha, "main", 1), strings.Replace(cdn, "a.zip", "b.zip", 1), strings.Replace(cdn, ".com/", ".com.invalid/", 1), strings.Replace(cdn, "https:", "http:", 1)} {
		target, _ := url.Parse(bad)
		if marketFileRedirect(from, target) {
			t.Fatal(bad)
		}
	}
}

func TestMarketCancelStopsFallback(t *testing.T) {
	a, s, _ := marketFixture(t, "2.0.0")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	requests := 0
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		cancel()
		return nil, context.Canceled
	})}
	if _, err := a.marketPackage(ctx, s, s.Catalog.Plugins[0]); !errors.Is(err, context.Canceled) || requests != 1 {
		t.Fatalf("cancelled download: %d requests, err %v", requests, err)
	}
}
