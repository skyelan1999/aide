package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkbenchMarkdownPagePolicy(t *testing.T) {
	a := testApp(t)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequest(method, "/workbench-markdown/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s editor: status %d", method, rec.Code)
		}
		policy := rec.Header().Get("Content-Security-Policy")
		for _, rule := range []string{"img-src 'self' data: blob: https:", "connect-src 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(policy, rule) {
				t.Errorf("editor missing %s in %s", rule, policy)
			}
		}
		if method == http.MethodGet && !strings.Contains(rec.Body.String(), "workbench-markdown.js") {
			t.Error("editor did not serve the app shell")
		}
	}
	for _, path := range []string{"/", "/starmap.html", "/workbench-markdown.js"} {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if strings.Contains(rec.Header().Get("Content-Security-Policy"), "https:") {
			t.Errorf("%s unexpectedly permits remote images", path)
		}
	}
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/workbench-markdown/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("editor POST: status %d", rec.Code)
	}
}
