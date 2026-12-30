package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPluginMarketBrowsingDuringRefresh(t *testing.T) {
	a, cached, _ := marketFixture(t, "2.0.0")
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		if strings.Contains(r.URL.Path, "/git/ref/") {
			return upgradeResponse([]byte(`{"object":{"sha":"` + cached.Revision + `"}}`)), nil
		}
		raw, _ := json.Marshal(cached.Catalog)
		return upgradeResponse(raw), nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := a.loadMarket(ctx, true); done <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	browsed := make(chan marketSnapshot, 1)
	go func() { snapshot, _, _ := a.loadMarket(ctx, false); browsed <- snapshot }()
	select {
	case snapshot := <-browsed:
		if snapshot.Revision != cached.Revision {
			t.Fatal("cached catalog lost during refresh")
		}
	case <-time.After(time.Second):
		t.Fatal("cached catalog blocked on network refresh")
	}
	wait, stop := context.WithCancel(ctx)
	stop()
	if _, _, err := a.loadMarket(wait, true); err != context.Canceled {
		t.Fatalf("waiting refresh ignored cancellation: %v", err)
	}
	close(release)
	if err := <-done; err != nil || calls.Load() != 2 {
		t.Fatalf("refresh failed or duplicated: calls=%d err=%v", calls.Load(), err)
	}
}

func TestPluginMarketRefreshFailureVisibleWithoutLosingCache(t *testing.T) {
	a, cached, _ := marketFixture(t, "2.0.0")
	cached.Fetched = time.Now().Unix() - 1200
	cacheMarket(t, a, cached)
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("rate limited"))}, nil
	})}
	r := request(a, "GET", "/api/plugin-market?refresh=1", nil)
	requireStatus(t, r, 200)
	var out struct {
		Revision                     string
		Stale                        bool
		Fetched, Checked, RetryAfter int64
		RefreshError                 string
		Plugins                      []map[string]any
	}
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Stale || out.Revision != cached.Revision || out.Fetched != cached.Fetched || out.Checked < time.Now().Unix()-5 || out.RetryAfter < 55 || out.RetryAfter > 60 || !strings.Contains(out.RefreshError, "HTTP 403") || len(out.Plugins) != 1 {
		t.Fatalf("lost refresh diagnostics or cached catalog: %s", r.Body)
	}
	// The diagnostic survives a later tab opening without another network request.
	got, stale, err := a.loadMarket(context.Background(), false)
	if err != nil || !stale || got.RefreshError != out.RefreshError || got.Fetched != cached.Fetched {
		t.Fatalf("fallback status not retained: %+v %v %v", got, stale, err)
	}
	// A successful refresh clears failure status and uses the new pinned commit.
	next := strings.Repeat("d", 40)
	raw, _ := json.Marshal(cached.Catalog)
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == "https://api.github.com/repos/"+marketRepository+"/git/ref/heads/main" {
			return upgradeResponse([]byte(`{"object":{"sha":"` + next + `"}}`)), nil
		}
		if r.URL.String() != marketRaw+next+"/catalog.json" {
			t.Fatalf("catalog request not revision pinned: %s", r.URL)
		}
		return upgradeResponse(raw), nil
	})}
	got, stale, err = a.loadMarket(context.Background(), true)
	if err != nil || stale || got.Revision != next || got.RefreshError != "" || got.Fetched <= cached.Fetched || got.Checked != got.Fetched {
		t.Fatalf("failed to recover: %+v %v %v", got, stale, err)
	}
}

func TestPluginMarketInvalidRefreshDisclosesValidationFailure(t *testing.T) {
	a, cached, _ := marketFixture(t, "2.0.0")
	next := strings.Repeat("e", 40)
	invalid := cached.Catalog
	invalid.Plugins = append([]marketPlugin{}, invalid.Plugins...)
	invalid.Plugins[0].Package = "../not-a-package.zip"
	raw, _ := json.Marshal(invalid)
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/git/ref/") {
			return upgradeResponse([]byte(`{"object":{"sha":"` + next + `"}}`)), nil
		}
		return upgradeResponse(raw), nil
	})}
	got, stale, err := a.loadMarket(context.Background(), true)
	if err != nil || !stale || got.Revision != cached.Revision || got.RefreshError == "" {
		t.Fatalf("invalid metadata must retain old catalog and explain failure: %+v %v %v", got, stale, err)
	}
	if err := validateMarket(got); err != nil {
		t.Fatal("failed refresh corrupted valid fallback", err)
	}
}

func TestPluginMarketOversizedReadmeExplainsBytesAndRecovers(t *testing.T) {
	a, cached, _ := marketFixture(t, "2.0.0")
	next := strings.Repeat("c", 40)
	entry := cached.Catalog.Plugins[0]
	// 11,107 three-byte UTF-8 characters + four bytes = the published failure.
	readme := strings.Repeat("终", 11107) + "xxxx"
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://api.github.com/repos/" + marketRepository + "/git/ref/heads/main":
			return upgradeResponse([]byte(`{"object":{"sha":"` + next + `"}}`)), nil
		case marketFileURL(marketAtomGitRaw, next, "catalog.json"), marketFileURL(marketGiteeRaw, next, "catalog.json"):
			return nil, fmt.Errorf("mirror offline")
		case marketRaw + next + "/catalog.json":
			entry.Readme = readme
			raw, _ := json.Marshal(marketCatalog{SchemaVersion: 1, Plugins: []marketPlugin{entry}})
			return upgradeResponse(raw), nil
		default:
			t.Fatalf("unexpected market request: %s", r.URL)
			return nil, nil
		}
	})}
	refresh := func() (out struct {
		Revision, RefreshError string
		Stale                  bool
		Plugins                []marketPlugin
	}) {
		t.Helper()
		r := request(a, "GET", "/api/plugin-market?refresh=1", nil)
		requireStatus(t, r, 200)
		if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return
	}
	bad := refresh()
	const expected = "官方市场插件 market-fixture：使用说明（readme）过长：33325 字节，上限 32768 字节"
	if !bad.Stale || bad.Revision != cached.Revision || len(bad.Plugins) != 1 ||
		bad.Plugins[0].ID != entry.ID || !strings.Contains(bad.RefreshError, expected) || strings.Contains(bad.RefreshError, "终") {
		t.Fatalf("bad refresh lost a safe diagnostic or cache: %+v", bad)
	}
	readme = strings.Repeat("终", 10922) + "xx" // exactly 32 KiB
	good := refresh()
	if good.Stale || good.Revision != next || good.RefreshError != "" || len(good.Plugins) != 1 || len(good.Plugins[0].Readme) != 32768 {
		t.Fatalf("valid replacement failed to refresh: stale=%v revision=%q error=%q", good.Stale, good.Revision, good.RefreshError)
	}
}

func TestPluginMarketValidationDoesNotEchoInvalidIdentifier(t *testing.T) {
	_, snapshot, _ := marketFixture(t, "2.0.0")
	snapshot.Catalog.Plugins[0].ID = "<b>arbitrary metadata</b>"
	if err := validateMarket(snapshot); err == nil || err.Error() != "官方市场第 1 条：插件 ID 无效" {
		t.Fatalf("unsafe or missing diagnostic: %v", err)
	}
}

// Optional real public metadata acceptance; no plugins or packages are installed.
// The caller supplies a separately downloaded commit-pinned catalog and SHA.
func TestPluginMarketExternalCatalogMetadata(t *testing.T) {
	file := os.Getenv("AIDE_TEST_PUBLIC_MARKET_CATALOG")
	if file == "" {
		t.Skip("optional public metadata snapshot")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var catalog marketCatalog
	if err = json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	s := marketSnapshot{Revision: os.Getenv("AIDE_TEST_PUBLIC_MARKET_REVISION"), Catalog: catalog}
	if err = validateMarket(s); err != nil {
		t.Fatal(err)
	}
	for _, p := range catalog.PrivateListings {
		if p.Package != "" || p.SHA256 != "" || p.Bytes != 0 {
			t.Fatalf("private package exposed: %s", p.ID)
		}
	}
	t.Logf("validated %d public and %d private metadata listings at %s; no packages fetched", len(catalog.Plugins), len(catalog.PrivateListings), s.Revision)
}

func TestPluginMarketScreenshotRepositoryBoundary(t *testing.T) {
	p := marketPlugin{Source: "https://github.com/skyelan1999/aide-pkg-Fixture"}
	commit := strings.Repeat("a", 40)
	pinned := p
	pinned.Source += "/tree/" + commit
	if !marketScreenshotAllowed(pinned, "https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/"+commit+"/docs/shot.png") {
		t.Fatal("rejected screenshot matching source commit")
	}
	if marketScreenshotAllowed(pinned, "https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/"+strings.Repeat("b", 40)+"/docs/shot.png") {
		t.Fatal("accepted screenshot from another source commit")
	}

	for _, image := range []string{"https://raw.githubusercontent.com/skyelan1999/aide-pkg-shop/main/screenshots/fixture.png", "https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/" + commit + "/docs/evidence/light.png"} {
		if !marketScreenshotAllowed(p, image) {
			t.Fatal("rejected official screenshot", image)
		}
	}
	for _, image := range []string{
		"https://raw.githubusercontent.com/another/aide-pkg-Fixture/" + commit + "/shot.png",
		"https://raw.githubusercontent.com/skyelan1999/another-repo/" + commit + "/shot.png",
		"https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/main/shot.png",
		"https://raw.githubusercontent.com.evil.test/skyelan1999/aide-pkg-Fixture/" + commit + "/shot.png",
		"https://user@raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/" + commit + "/shot.png",
		"https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/" + commit + "/../shot.png",
		"https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/" + commit + "/%2e%2e/shot.png",
		"https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/" + commit + "/shot.png?token=secret",
		"https://raw.githubusercontent.com/skyelan1999/aide-pkg-Fixture/" + commit + "/shot.png#fragment",
		"https://raw.githubusercontent.com:443/skyelan1999/aide-pkg-Fixture/" + commit + "/shot.png",
	} {
		if marketScreenshotAllowed(p, image) {
			t.Fatal("accepted screenshot outside boundary", image)
		}
	}
}

// Optional interactive QA server, bound only to localhost and seeded entirely
// with synthetic listings. It has no production credentials, models or projects.
func TestPluginMarketRefreshBrowserHost(t *testing.T) {
	dir := os.Getenv("AIDE_MARKET_BROWSER_EVIDENCE")
	if dir == "" {
		t.Skip("opt-in interactive marketplace QA")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a, cached, _ := marketFixture(t, "2.0.0")
	var phase atomic.Int32
	next := strings.Repeat("c", 40)
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		if phase.Load() == 2 {
			return &http.Response{StatusCode: 403, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("offline fixture"))}, nil
		}
		if strings.Contains(r.URL.Path, "/git/ref/") {
			return upgradeResponse([]byte(`{"object":{"sha":"` + next + `"}}`)), nil
		}
		value := cached.Catalog
		value.Plugins = append([]marketPlugin{}, value.Plugins...)
		value.Plugins[0].Version = "3.0.0"
		raw, _ := json.Marshal(value)
		return upgradeResponse(raw), nil
	})}
	mux := http.NewServeMux()
	mux.Handle("/", a.Handler())
	mux.HandleFunc("POST /__market-test/{state}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("state") {
		case "next":
			phase.Store(1)
		case "offline":
			phase.Store(2)
		case "recover":
			phase.Store(1)
		default:
			http.Error(w, "unknown fixture state", 400)
			return
		}
		a.marketMu.Lock()
		cacheMarket(t, a, marketSnapshot{Revision: cached.Revision, Fetched: 1, Catalog: cached.Catalog})
		a.marketMu.Unlock()
		w.WriteHeader(204)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	stop := filepath.Join(dir, "browser.stop")
	_ = os.Remove(stop)
	if err := atomicJSON(filepath.Join(dir, "browser.json"), map[string]string{"url": srv.URL, "token": a.token}); err != nil {
		t.Fatal(err)
	}
	t.Log("isolated browser fixture ready; metadata stays in private evidence directory")
	deadline := time.Now().Add(8 * time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(stop); err == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("interactive browser fixture timed out")
}

// Public Terminal release histories can exceed 8 KiB; retain a bounded text budget.
func TestPluginMarketChangelogHistoryBudget(t *testing.T) {
	_, snapshot, _ := marketFixture(t, "2.0.0")
	for _, size := range []int{15205, 32768, 32769} {
		snapshot.Catalog.Plugins[0].Changelog = strings.Repeat("x", size)
		err := validateMarket(snapshot)
		if (err == nil) != (size <= 32768) {
			t.Fatalf("changelog %d bytes: %v", size, err)
		}
	}
	snapshot.Catalog.Plugins[0].Changelog = "valid"
	snapshot.Catalog.Plugins[0].Name = strings.Repeat("x", 161)
	if validateMarket(snapshot) == nil {
		t.Fatal("other metadata limits must remain enforced")
	}
}

func marketGitFixture(lines ...string) []byte {
	var out strings.Builder
	out.WriteString("001e# service=git-upload-pack\n0000")
	for _, line := range lines {
		fmt.Fprintf(&out, "%04x%s", len(line)+4, line)
	}
	out.WriteString("0000")
	return []byte(out.String())
}

func TestPluginMarketGitMainRef(t *testing.T) {
	main := strings.Repeat("a", 40)
	old := strings.Repeat("b", 40)
	ours := main + " refs/heads/main\n"
	other := old + " refs/heads/preview\n"
	good := marketGitFixture(old+" HEAD\x00symref=HEAD:refs/heads/preview\n", other, ours)
	if got, err := marketGitMainRef(good); err != nil || got != main {
		t.Fatalf("did not choose exact advertised main ref: %q, %v", got, err)
	}
	for _, raw := range [][]byte{
		[]byte("<html>opaque gateway response</html>"),
		good[:len(good)-1],
		append(append([]byte(nil), good...), 'x'),
		marketGitFixture(other),
		marketGitFixture(ours, ours),
		marketGitFixture(strings.Repeat("g", 40) + " refs/heads/main\n"),
		marketGitFixture(old + " refs/heads/main-old\n"),
	} {
		if got, err := marketGitMainRef(raw); err == nil || got != "" {
			t.Fatalf("accepted malformed or wrong branch advertisement: %q", raw)
		}
	}
	if file := os.Getenv("AIDE_TEST_PUBLIC_MARKET_GIT_REF"); file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := marketGitMainRef(raw); err != nil || got != os.Getenv("AIDE_TEST_PUBLIC_MARKET_REVISION") {
			t.Fatalf("public advertisement reference did not match expected commit: %q, %v", got, err)
		}
	}
}

func TestPluginMarketRateLimitedRefreshRevalidatesPinnedCatalogAndZip(t *testing.T) {
	for _, code := range []int{403, 429} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			a, cached, bundle := marketFixture(t, "2.0.0")
			next := strings.Repeat("d", 40)
			entry := cached.Catalog.Plugins[0]
			var requested []string
			a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || !officialMarketRequest(r.URL) || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Fatal("market fallback left the official read-only boundary")
				}
				requested = append(requested, r.URL.String())
				switch r.URL.String() {
				case marketRESTRef:
					return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("rate limited"))}, nil
				case marketGitRef:
					return upgradeResponse(marketGitFixture(next + " refs/heads/main\n")), nil
				case marketRaw + next + "/catalog.json":
					raw, _ := json.Marshal(cached.Catalog)
					return upgradeResponse(raw), nil
				case marketRaw + next + "/" + entry.Package:
					return upgradeResponse(bundle), nil
				default:
					t.Fatalf("request was not pinned to the fallback commit: %s", r.URL)
					return nil, nil
				}
			})}
			fresh, stale, err := a.loadMarket(context.Background(), true)
			if err != nil || stale || fresh.Revision != next || fresh.RefreshError != "" {
				t.Fatalf("using the backup reference failed: stale=%v rev=%s err=%v", stale, fresh.Revision, err)
			}
			got, err := a.marketPackage(context.Background(), fresh, entry)
			if err != nil || string(got) != string(bundle) || len(requested) != 4 {
				t.Fatalf("fallback lost ZIP integrity or made unexpected requests: %v", err)
			}
		})
	}
}
