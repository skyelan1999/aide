//go:build lean

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// lean 构建：消息中心与移动采集的路由必须显式 404（含移动采集页，不能被静态兜底发出）。
func TestLeanBuildRejectsOptionalFeatureRoutes(t *testing.T) {
	if optionalFeatureEnabled("message-center") || optionalFeatureEnabled("mobile-capture") {
		t.Fatal("lean build must disable optional features")
	}
	names := strings.Join(optionalFeatureNames(), ",")
	for _, want := range []string{"message-center", "mobile-capture"} {
		if !strings.Contains(names, want) {
			t.Errorf("lean build must advertise missing feature %q, got %q", want, names)
		}
	}
	mux := http.NewServeMux()
	(&App{}).registerOptionalFeatureRoutes(mux)
	cases := []struct{ method, path, marker string }{
		{http.MethodGet, "/api/messages/state", "message-center"},
		{http.MethodPost, "/mobile-capture/api", "mobile-capture"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: status %d, want 404", c.method, c.path, rec.Code)
		}
		if body := rec.Body.String(); !strings.Contains(body, c.marker) || !strings.Contains(body, `"lean":true`) {
			t.Errorf("%s %s: body %q must carry lean marker %q", c.method, c.path, body, c.marker)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mobile-capture.html", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /mobile-capture.html: status %d, want 404", rec.Code)
	}
}

// lean 构建不启动消息中心后台服务：a.messages 必须保持 nil。
func TestLeanBuildSkipsOptionalServices(t *testing.T) {
	a := &App{}
	a.startOptionalFeatureServices()
	if a.messages != nil {
		t.Fatal("lean build must not start the message center service")
	}
}
