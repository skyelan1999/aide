package server

import (
	"net/http"
)

// registerMiscRoutes 注册常量路径与未归类路由相关路由。
// 自 server.go buildHandler 原样拆出，注册内容与顺序不变。
func (a *App) registerMiscRoutes(mux *http.ServeMux) {
	mux.HandleFunc(localMCPAdminPath, a.localMCPAdmin)
	mux.HandleFunc(localMCPAuditPath, a.localMCPAdmin)
	mux.HandleFunc(localMCPAuditExportPath, a.localMCPAdmin)
}
