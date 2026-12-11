//go:build lean

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLeanBuildServesExplicit404ForOptionalPrefixes(t *testing.T) {
	mux := http.NewServeMux()
	mountOptionalAssets(mux)
	for _, path := range []string{
		"/vendor/drawio/index.html",
		"/vendor/markdown-export/Courier.js",
		"/avatars/xiaomi-enhanced/art-audit.json",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, rec.Code)
		}
	}
	if features := optionalAssetFeatures(); len(features) == 0 {
		t.Fatal("lean build must advertise missing assets")
	}
}
