//go:build !lean

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 默认构建必须把两条长尾能力的路由挂上，且不向 /api/config 宣告缺失能力。
func TestDefaultBuildRegistersOptionalFeatureRoutes(t *testing.T) {
	if !optionalFeatureEnabled("message-center") || !optionalFeatureEnabled("mobile-capture") {
		t.Fatal("default build must enable optional features")
	}
	if names := optionalFeatureNames(); len(names) != 0 {
		t.Fatalf("default build must not advertise missing features, got %v", names)
	}
	mux := http.NewServeMux()
	(&App{}).registerOptionalFeatureRoutes(mux)
	cases := []struct {
		method, path, pattern string
	}{
		{http.MethodGet, "/api/messages/state", "/api/messages/"},
		{http.MethodPost, "/mobile-capture/api", "POST /mobile-capture/api"},
	}
	for _, c := range cases {
		_, pattern := mux.Handler(httptest.NewRequest(c.method, c.path, nil))
		if pattern != c.pattern {
			t.Errorf("%s %s: pattern %q, want %q", c.method, c.path, pattern, c.pattern)
		}
	}
}

// 默认构建的语音/SIP/话机联调闸门必须恒开，且不宣告任何缺失能力，
// 保证 /api/config 与 HTML meta 不因 lean 改造出现新字段。
func TestDefaultBuildKeepsVoiceFeaturesEnabled(t *testing.T) {
	for _, feature := range []string{"voice", "voip", "assistant-sip", "assistant-realtime"} {
		if !optionalFeatureEnabled(feature) {
			t.Fatalf("default build must enable %q", feature)
		}
	}
	if !(&App{}).voiceFeatureGate(httptest.NewRecorder(), "voip") {
		t.Fatal("default build voice gate must always pass")
	}
	for _, feature := range optionalFeatureNames() {
		switch feature {
		case "voice", "voip", "assistant-sip", "assistant-realtime":
			t.Fatalf("default build must not advertise missing voice feature %q", feature)
		}
	}
}
