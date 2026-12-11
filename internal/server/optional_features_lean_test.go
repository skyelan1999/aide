//go:build lean

package server

import (
	"context"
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

// lean 构建必须把语音能力宣告为缺失（/api/config assetFeatures 与
// aide-build-features meta 都由 optionalFeatureNames 派生）。
func TestLeanBuildAdvertisesMissingVoiceFeatures(t *testing.T) {
	names := strings.Join(optionalFeatureNames(), ",")
	for _, want := range []string{"voice", "voip", "assistant-sip", "assistant-realtime"} {
		if !strings.Contains(names, want) {
			t.Errorf("lean build must advertise missing feature %q, got %q", want, names)
		}
	}
}

// 助理实时通话的路由注册在 routes_sessions.go，lean 只能靠入口闸门剔除。
// 闸门必须先于任何 App 状态访问，因此零值 App 上调用也必须安全返回 404，
// 不得向上游拨号或创建 goroutine。
func TestLeanBuildRejectsAssistantRealtimeEntrypoints(t *testing.T) {
	a := &App{}
	handlers := map[string]http.HandlerFunc{
		"GET /api/sessions/{id}/assistant-call":        a.assistantRealtimeStatus,
		"GET /api/sessions/{id}/assistant-call/socket": a.assistantRealtimeSocket,
	}
	for name, handler := range handlers {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/api/sessions/s1/assistant-call", nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", name, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"feature":"assistant-realtime"`) || !strings.Contains(body, `"lean":true`) {
			t.Errorf("%s: body %q must carry assistant-realtime lean marker", name, body)
		}
	}
}

// 即使路由被绕过，SIP/VoIP 处理器自身也必须在 lean 下拒绝，
// 且不能先读状态（零值 App 直接调用即验证这一点）。
func TestLeanBuildRejectsSIPAndVoIPHandlers(t *testing.T) {
	a := &App{}
	handlers := map[string]struct {
		feature string
		handler http.HandlerFunc
	}{
		"voipSettingsAPI":     {"voip", a.voipSettingsAPI},
		"voipHostSocket":      {"voip", a.voipHostSocket},
		"voipCallSocket":      {"voip", a.voipCallSocket},
		"assistantSIPStatus":  {"assistant-sip", a.assistantSIPStatus},
		"sipIncomingOpening":  {"assistant-sip", a.sipIncomingOpening},
		"sipCallbackSettings": {"assistant-sip", a.sipCallbackSettings},
		"sipCallControl":      {"assistant-sip", a.sipCallControl},
		"claimSIPCallback":    {"assistant-sip", a.claimSIPCallback},
		"sipCallbackReport":   {"assistant-sip", a.sipCallbackReport},
		"releaseSIPCallback":  {"assistant-sip", a.releaseSIPCallback},
	}
	for name, tc := range handlers {
		rec := httptest.NewRecorder()
		tc.handler(rec, httptest.NewRequest(http.MethodPost, "/api/lean-gate", nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", name, rec.Code)
		}
		if body := rec.Body.String(); !strings.Contains(body, `"feature":"`+tc.feature+`"`) {
			t.Errorf("%s: body %q must carry feature %q", name, body, tc.feature)
		}
	}
}

// 模型工具面同样不能再宣告 SIP 回拨工具。
func TestLeanBuildDropsSIPCallbackTools(t *testing.T) {
	if tools := (&App{}).sipCallbackTools(context.Background()); len(tools) != 0 {
		t.Fatalf("lean build must not advertise SIP callback tools, got %v", tools)
	}
}
