package server

import (
	"net/http"
)

// registerDebugRoutes 注册调试与诊断相关路由。
// 自 server.go buildHandler 原样拆出，注册内容与顺序不变。
func (a *App) registerDebugRoutes(mux *http.ServeMux) {
	// ── 外部 AI 诊断接口（独立鉴权，见 serveDebug）──
	mux.HandleFunc("GET /api/debug/overview", a.debugOverview)
	mux.HandleFunc("GET /api/debug/sessions", a.debugSessions)
	mux.HandleFunc("GET /api/debug/sessions/{id}/runs/{run}", a.debugRunDetail)
	mux.HandleFunc("GET /api/debug/sessions/{id}/runs/{run}/dataflow", a.debugSessionDataflowDump)
	mux.HandleFunc("GET /api/debug/sessions/{id}/runs/{run}/events", a.debugRunEvents)
	mux.HandleFunc("GET /api/debug/errors", a.debugErrors)
	mux.HandleFunc("GET /api/debug/stats", a.tokenStatsHandler)
	mux.HandleFunc("POST /api/debug/actions/ping-provider", a.debugPingProvider)
	mux.HandleFunc("POST /api/debug/actions/diagnostic-bundle", a.debugDiagnosticBundle)
	mux.HandleFunc("GET /api/debug/audit", a.debugAudit)
	mux.HandleFunc("GET /api/debug/audit/export", a.debugAuditExport)
	mux.HandleFunc("POST /api/debug/admin/token", a.debugAdminToken)
	mux.HandleFunc("POST /api/debug/admin/revoke", a.debugAdminRevoke)
	mux.HandleFunc("POST /api/debug/admin/toggle", a.debugAdminToggle)
}
