//go:build lean

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLeanBuildServesExplicit404ForOptionalPrefixes(t *testing.T) {
	mux := http.NewServeMux()
	mountOptionalAssets(mux)
	for _, path := range []string{
		"/vendor/drawio/index.html",
		"/vendor/markdown-export/Courier.js",
		"/avatars/xiaomi-enhanced/art-audit.json",
		"/starmap.html",
		"/starmap.css",
		"/starmap-topics.js",
		"/starmap-icon.svg",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, rec.Code)
		}
	}
	features := strings.Join(optionalAssetFeatures(), ",")
	if features == "" {
		t.Fatal("lean build must advertise missing assets")
	}
	for _, want := range []string{"starmap"} {
		if !strings.Contains(features, want) {
			t.Errorf("lean build must advertise missing asset %q, got %q", want, features)
		}
	}
}

// lean 下 index.html 必须同步携带缺失能力 meta：前端首屏脚本执行时 /api/config 还未返回。
func TestLeanBuildInjectsFeatureMeta(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if !serveFeatureBootstrap(rec, req) {
		t.Fatal("lean build must intercept the HTML shell")
	}
	body := rec.Body.String()
	for _, want := range []string{`name="aide-build-features"`, "message-center", "mobile-capture", "drawio", "markdown-pdf", "avatar-packs", "starmap"} {
		if !strings.Contains(body, want) {
			t.Errorf("index shell missing %q", want)
		}
	}
	if !strings.Contains(body, "</head>") {
		t.Fatal("injection must keep the head terminator")
	}
}
