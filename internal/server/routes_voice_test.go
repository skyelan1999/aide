package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// requireVoiceFeature 跳过依赖被裁语音路由的用例。
// 只用于语音与核心能力混编的测试文件：文件里其余用例在 lean 下照常运行。
func requireVoiceFeature(t *testing.T) {
	t.Helper()
	if !optionalFeatureEnabled("voice") {
		t.Skip("lean 构建未编入语音路由，该用例只断言完整构建行为")
	}
}

// requireAssistantRealtimeFeature 跳过依赖助理实时通话入口的用例
// （/api/sessions/{id}/assistant-call*，注册在 routes_sessions.go，lean 由
// assistant_realtime.go 的入口闸门 404）。与 requireVoiceFeature 分开：
// 文字/语音路由和实时通话 socket 是两条不同的能力线，标记不混用。
func requireAssistantRealtimeFeature(t *testing.T) {
	t.Helper()
	if !optionalFeatureEnabled("assistant-realtime") {
		t.Skip("lean 构建未编入助理实时通话，该用例只断言完整构建行为")
	}
}

// voiceRouteRequest 把 "METHOD /path/{id}" 形式的路由 pattern 还原成一个
// 可匹配的具体请求，供默认与 lean 两种构建共用同一份断言。
func voiceRouteRequest(t *testing.T, pattern string) *http.Request {
	t.Helper()
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		t.Fatalf("voice route pattern %q has no method", pattern)
	}
	path = strings.ReplaceAll(path, "{id}", "sample-1")
	return httptest.NewRequest(method, path, nil)
}

// TestVoiceRoutesMatchBuildVariant 用同一张 voiceOptionalRoutes 表验证两种构建：
// 默认构建必须注册真实处理器（pattern 逐字一致），lean 构建必须显式 404 并
// 带上能力名与 lean 标记。人格路由不属于语音能力，两种构建都必须保留。
func TestVoiceRoutesMatchBuildVariant(t *testing.T) {
	lean := !optionalFeatureEnabled("voice")
	mux := http.NewServeMux()
	(&App{}).registerVoiceRoutes(mux)
	for _, route := range voiceOptionalRoutes {
		req := voiceRouteRequest(t, route.pattern)
		if !lean {
			_, pattern := mux.Handler(req)
			if pattern != route.pattern {
				t.Errorf("default build: %s registered as %q", route.pattern, pattern)
			}
			continue
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("lean build: %s status %d, want 404", route.pattern, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"feature":"`+route.feature+`"`) || !strings.Contains(body, `"lean":true`) {
			t.Errorf("lean build: %s body %q must carry feature %q and lean marker", route.pattern, body, route.feature)
		}
	}
	for _, pattern := range []string{
		"GET /api/persona", "GET /api/personas", "POST /api/persona/unlock",
		"GET /api/personality", "PUT /api/personality", "POST /api/personality/evolve",
	} {
		req := voiceRouteRequest(t, pattern)
		_, registered := mux.Handler(req)
		if registered != pattern {
			t.Errorf("persona route %s must stay registered in every build, got %q", pattern, registered)
		}
	}
}
