//go:build !lean

package server

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOptionalAssetsServeFromOwnPrefixes(t *testing.T) {
	for name, set := range map[string]fs.FS{
		"drawio":          drawioAssets,
		"markdown-export": markdownExportAssets,
		"avatar-packs":    avatarPackAssets,
	} {
		entries, err := fs.ReadDir(set, "web")
		if err != nil || len(entries) == 0 {
			t.Fatalf("%s: optional tree is empty: %v", name, err)
		}
	}

	mux := http.NewServeMux()
	mountOptionalAssets(mux)
	for path, want := range map[string]string{
		"/vendor/drawio/favicon.ico":              "200",
		"/vendor/markdown-export/Courier.js":      "200",
		"/avatars/xiaomi-enhanced/art-audit.json": "200",
		"/vendor/drawio/missing.js":               "404",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got := rec.Result().StatusCode; got != http.StatusOK && want == "200" {
			t.Errorf("%s: status %d, want 200", path, got)
		}
		if want == "404" && rec.Result().StatusCode == http.StatusOK {
			t.Errorf("%s: status 200, want 404", path)
		}
	}
}

func TestDefaultBuildDoesNotInjectFeatureMeta(t *testing.T) {
	rec := httptest.NewRecorder()
	if serveFeatureBootstrap(rec, httptest.NewRequest(http.MethodGet, "/", nil)) {
		t.Fatal("default build must serve index.html untouched")
	}
}

func TestDefaultBuildHasNoAssetFeaturesFlag(t *testing.T) {
	if features := optionalAssetFeatures(); len(features) != 0 {
		t.Fatalf("default build must not advertise missing assets: %v", features)
	}
}
