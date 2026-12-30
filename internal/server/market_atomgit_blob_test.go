package server

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func testMarketGitObject(raw []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d%c", len(raw), 0)
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

func testMarketJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMarketAtomGitBlobFallback(t *testing.T) {
	a, s, raw := marketFixture(t, "2.0.0")
	p := s.Catalog.Plugins[0]
	object := testMarketGitObject(raw)
	tree := testMarketJSON(t, map[string]any{"tree": []any{
		map[string]any{"path": p.Package, "type": "blob", "sha": object, "size": len(raw)},
	}, "truncated": false})
	blob := testMarketJSON(t, map[string]any{"sha": object, "size": len(raw), "encoding": "base64", "content": raw})
	var calls []string
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("market forwarded credentials")
		}
		calls = append(calls, r.URL.String())
		switch r.URL.String() {
		case marketRaw + s.Revision + "/" + p.Package:
			return nil, errors.New("GitHub unavailable")
		case marketFileURL(marketAtomGitRaw, s.Revision, p.Package):
			resp := upgradeResponse(nil)
			resp.StatusCode = http.StatusForbidden
			return resp, nil
		case marketAtomGitGitAPI + "trees/" + s.Revision + "?recursive=1&per_page=100&page=1":
			return upgradeResponse(tree), nil
		case marketAtomGitGitAPI + "blobs/" + object:
			return upgradeResponse(blob), nil
		}
		return nil, errors.New("unexpected request")
	})}
	got, err := a.marketPackage(context.Background(), s, p)
	if err != nil || !slices.Equal(got, raw) {
		t.Fatalf("fallback failed: %v", err)
	}
	want := []string{marketRaw + s.Revision + "/" + p.Package, marketFileURL(marketAtomGitRaw, s.Revision, p.Package),
		marketAtomGitGitAPI + "trees/" + s.Revision + "?recursive=1&per_page=100&page=1", marketAtomGitGitAPI + "blobs/" + object}
	if !slices.Equal(calls, want) {
		t.Fatalf("requests: %v", calls)
	}
	if _, err := a.marketPackage(context.Background(), s, p); err != nil || len(calls) != len(want) {
		t.Fatalf("verified cache not reused: %v, %v", err, calls)
	}
	if _, err := a.marketTree.blob(context.Background(), a.marketClient(), atomGitMarket, s.Revision, p); err != nil {
		t.Fatal(err)
	}
	if len(calls) != len(want)+1 || calls[len(calls)-1] != want[len(want)-1] {
		t.Fatalf("Git tree not reused: %v", calls)
	}
}

func TestMarketAtomGitBlobRejectsInvalidObjects(t *testing.T) {
	_, s, raw := marketFixture(t, "2.0.0")
	p := s.Catalog.Plugins[0]
	object := testMarketGitObject(raw)
	entry := func() map[string]any {
		return map[string]any{"path": p.Package, "type": "blob", "sha": object, "size": len(raw)}
	}
	blob := func() map[string]any {
		return map[string]any{"sha": object, "size": len(raw), "encoding": "base64", "content": raw}
	}
	for _, tc := range []struct {
		name string
		edit func(map[string]any, map[string]any, map[string]any)
	}{
		{"truncated tree", func(_ map[string]any, tree map[string]any, _ map[string]any) { tree["truncated"] = true }},
		{"missing path", func(e map[string]any, _, _ map[string]any) { e["path"] = "packages/other.zip" }},
		{"wrong type", func(e map[string]any, _, _ map[string]any) { e["type"] = "tree" }},

		{"invalid object", func(e map[string]any, _, _ map[string]any) { e["sha"] = "../other" }},
		{"duplicate path", func(e, tree, _ map[string]any) { tree["tree"] = []any{e, e} }},
		{"wrong blob sha", func(_, _ map[string]any, b map[string]any) { b["sha"] = strings.Repeat("b", 40) }},
		{"wrong blob size", func(_, _ map[string]any, b map[string]any) { b["size"] = 1 }},
		{"wrong encoding", func(_, _ map[string]any, b map[string]any) { b["encoding"] = "text" }},
		{"wrong content", func(_, _ map[string]any, b map[string]any) {
			c := slices.Clone(raw)
			c[0] ^= 1
			b["content"] = c
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := entry()
			tree := map[string]any{"tree": []any{e}, "truncated": false}
			b := blob()
			tc.edit(e, tree, b)
			treeData, blobData := testMarketJSON(t, tree), testMarketJSON(t, b)
			client := &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, "/trees/") {
					return upgradeResponse(treeData), nil
				}
				return upgradeResponse(blobData), nil
			})}
			if _, err := (&marketGitTreeCache{}).blob(context.Background(), client, atomGitMarket, s.Revision, p); err == nil {
				t.Fatal("invalid object accepted")
			}
		})
	}
}

func TestMarketAtomGitGitAPIScope(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{marketAtomGitGitAPI + "trees/" + sha + "?recursive=1&per_page=100&page=1", true},
		{marketAtomGitGitAPI + "blobs/" + sha, true},
		{marketAtomGitGitRef, true},
		{marketAtomGitGitRef + "&other=1", false},
		{marketAtomGitGitAPI + "trees/" + sha + "?recursive=0&per_page=100&page=1", false},
		{marketAtomGitGitAPI + "blobs/" + sha + "?x=1", false},
		{marketAtomGitGitAPI + "blobs/" + sha + "/other", false},
		{strings.Replace(marketAtomGitGitAPI, "skyelan/", "other/", 1) + "blobs/" + sha, false},
		{strings.Replace(marketAtomGitGitAPI, "https://", "http://", 1) + "blobs/" + sha, false},
	} {
		u, err := url.Parse(tc.url)
		if err != nil || officialMarketRequest(u) != tc.ok {
			t.Errorf("scope %s: %v", tc.url, err)
		}
	}
}

func TestMarketAtomGitGitRefFallback(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		for _, valid := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/valid=%t", status, valid), func(t *testing.T) {
				var calls []string
				client := &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
					calls = append(calls, r.URL.String())
					if r.URL.String() == marketAtomGitRef {
						resp := upgradeResponse(nil)
						resp.StatusCode = status
						return resp, nil
					}
					if valid {
						return upgradeResponse(marketGitFixture(sha + " refs/heads/main\n")), nil
					}
					return upgradeResponse([]byte("<html>gateway error</html>")), nil
				})}
				got, err := atomGitMarket.revision(context.Background(), client)
				if !slices.Equal(calls, []string{marketAtomGitRef, marketAtomGitGitRef}) || valid && (err != nil || got != sha) || !valid && err == nil {
					t.Fatalf("revision=%s err=%v calls=%v", got, err, calls)
				}
			})
		}
	}
}

func TestMarketAtomGitGitRefLive(t *testing.T) {
	if os.Getenv("AIDE_TEST_LIVE_MARKET") != "1" {
		t.Skip("set AIDE_TEST_LIVE_MARKET=1 for public network test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	rev, err := atomGitMarket.revision(ctx, (&App{}).marketClient())
	if err != nil || !marketRevision.MatchString(rev) {
		t.Fatalf("AtomGit main: %s, %v", rev, err)
	}
	t.Logf("AtomGit main verified: %s", rev)
}

// Opt in to a real public AtomGit download without installing or changing user data.
func TestMarketAtomGitBlobLive(t *testing.T) {
	if os.Getenv("AIDE_TEST_LIVE_MARKET") != "1" {
		t.Skip("set AIDE_TEST_LIVE_MARKET=1 for public network test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client := (&App{}).marketClient()
	rev, err := atomGitMarket.revision(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := pluginFetch(ctx, client, marketFileURL(marketAtomGitRaw, rev, "catalog.json"), 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	var c marketCatalog
	if err := json.Unmarshal(catalog, &c); err != nil {
		t.Fatal(err)
	}
	remaining := map[string]bool{"pp-customer": true, "pp-leadership": true, "professional-project": true}
	var cache marketGitTreeCache
	for _, p := range c.entries() {
		if !remaining[p.ID] {
			continue
		}
		delete(remaining, p.ID)
		t.Run(p.ID, func(t *testing.T) {
			raw, err := cache.blob(ctx, client, atomGitMarket, rev, p)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(raw)
			if int64(len(raw)) != p.Bytes || hex.EncodeToString(sum[:]) != p.SHA256 {
				t.Fatal("live package differs from catalog")
			}
			if err := validateMarketPackage(raw, p); err != nil {
				t.Fatal(err)
			}
			t.Logf("AtomGit public Git object verified, %s, %d bytes", p.ID, len(raw))
		})
	}
	if len(remaining) != 0 {
		t.Fatalf("packages missing from live catalog: %v", remaining)
	}
}

func TestMarketAtomGitTreePagination(t *testing.T) {
	revision := strings.Repeat("a", 40)
	object := strings.Repeat("b", 40)
	p := marketPlugin{Package: "packages/example/example.zip"}
	first := make([]map[string]any, 100)
	for i := range first {
		first[i] = map[string]any{"path": fmt.Sprintf("other/%d", i), "type": "blob", "sha": object}
	}
	pages := [][]map[string]any{first, {{"path": p.Package, "type": "blob", "sha": object}}}
	var calls []string
	client := &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		page := len(calls) - 1
		if page >= len(pages) {
			return nil, errors.New("unexpected page")
		}
		return upgradeResponse(testMarketJSON(t, map[string]any{"tree": pages[page]})), nil
	})}
	var cache marketGitTreeCache
	for range 2 {
		got, err := cache.object(t.Context(), client, atomGitMarket, revision, p)
		if err != nil || got != object {
			t.Fatalf("object %s, err %v", got, err)
		}
	}
	want := []string{
		marketAtomGitGitAPI + "trees/" + revision + "?recursive=1&per_page=100&page=1",
		marketAtomGitGitAPI + "trees/" + revision + "?recursive=1&per_page=100&page=2",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("pages %v", calls)
	}
}

// Exercise the actual AtomGit raw API without installing or changing user data.
func TestMarketAtomGitRawLive(t *testing.T) {
	if os.Getenv("AIDE_TEST_LIVE_MARKET") != "1" {
		t.Skip("set AIDE_TEST_LIVE_MARKET=1 for public network test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	client := (&App{}).marketClient()
	revision, err := atomGitMarket.revision(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pluginFetch(ctx, client, marketFileURL(marketAtomGitRaw, revision, "catalog.json"), 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	var catalog marketCatalog
	if err = json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	for _, p := range catalog.Plugins {
		if p.Bytes <= 0 || p.Bytes > 1<<20 {
			continue
		}
		data, err := pluginFetch(ctx, client, marketFileURL(marketAtomGitRaw, revision, p.Package), p.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if int64(len(data)) != p.Bytes || hex.EncodeToString(sum[:]) != p.SHA256 {
			t.Fatal("raw package differs from catalog")
		}
		if err := validateMarketPackage(data, p); err != nil {
			t.Fatal(err)
		}
		t.Logf("AtomGit raw package verified at %s, %s", revision, p.ID)
		return
	}
	t.Fatal("no small public package in catalog")
}
