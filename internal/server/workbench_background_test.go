//go:build !lean

// 星图页与 backdrop CSP 只在完整构建存在；lean 用 starmap 旗标隐藏入口（见 starmap_assets_test.go）。

package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkbenchBackgroundAssetPolicy(t *testing.T) {
	a := testApp(t)
	for _, path := range []string{"/", "/workbench-background.js", "/workbench.css", "/starmap.html", "/starmap.html?backdrop=1&anything=1"} {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		policy := rec.Header().Get("Content-Security-Policy")
		for _, rule := range []string{"img-src 'self' data: blob:", "media-src 'self' blob:", "script-src 'self' 'wasm-unsafe-eval'", "connect-src 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(policy, rule) {
				t.Errorf("%s missing %s", path, rule)
			}
		}
		if strings.Contains(policy, "https:") || strings.Contains(policy, "unsafe-inline") || strings.Contains(policy, "script-src 'self' blob:") {
			t.Errorf("unexpected remote or executable source in %s", policy)
		}
	}
}

func TestStarMapBackdropOnlyAllowsSameOriginFrame(t *testing.T) {
	a := testApp(t)
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/starmap.html?backdrop=1", nil))
	if rec.Code != 200 {
		t.Fatalf("backdrop: status %d", rec.Code)
	}
	policy := rec.Header().Get("Content-Security-Policy")
	for _, rule := range []string{"frame-ancestors 'self'", "default-src 'self'", "style-src 'self'", "connect-src 'self'"} {
		if !strings.Contains(policy, rule) {
			t.Errorf("missing %s in: %s", rule, policy)
		}
	}
	if strings.Contains(policy, "unsafe-inline") || strings.Contains(policy, "https:") || strings.Contains(policy, "frame-ancestors *") {
		t.Fatalf("overbroad backdrop policy: %s", policy)
	}
}
