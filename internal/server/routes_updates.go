package server

import (
	"net/http"
)

// registerUpdateRoutes 注册更新与版本相关路由。
// 自 server.go buildHandler 原样拆出，注册内容与顺序不变。
func (a *App) registerUpdateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/updates", a.checkUpdates)
	mux.HandleFunc("GET /api/updates/slots", a.updateSlots)
	mux.HandleFunc("POST /api/updates/packages", a.uploadUpdatePackage)
	mux.HandleFunc("POST /api/updates/online", a.installUpdateOnline)
	mux.HandleFunc("POST /api/updates/switch", a.switchUpdateSlot)
	mux.HandleFunc("GET /api/updates/agent", a.updateAgentCommand)
	mux.HandleFunc("POST /api/updates/agent/progress", a.updateAgentProgress)
	mux.HandleFunc("POST /api/updates/agent/result", a.updateAgentResult)
	mux.HandleFunc("POST /api/updates/agent/sync", a.updateAgentSync)
	mux.HandleFunc("GET /api/updates/agent/packages/{id}", a.downloadUpdatePackage)
}
