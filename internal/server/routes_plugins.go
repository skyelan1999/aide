package server

import (
	"net/http"
)

// registerPluginRoutes 注册插件与插件市场相关路由。
// 自 server.go buildHandler 原样拆出，注册内容与顺序不变。
func (a *App) registerPluginRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/plugin-routing", a.pluginRoutingAPI)
	mux.HandleFunc("PUT /api/plugin-routing", a.pluginRoutingAPI)
	mux.HandleFunc("GET /api/plugin-routing/search", a.pluginRoutingSearch)
	mux.HandleFunc("GET /api/plugin-market", a.marketCatalogAPI)
	mux.HandleFunc("GET /api/plugin-license/center", a.pluginLicenseCenter)
	mux.HandleFunc("POST /api/plugin-license/center", a.pluginLicenseCenter)
	mux.HandleFunc("POST /api/plugin-license/device", a.pluginLicenseDeviceAPI)
	mux.HandleFunc("POST /api/plugin-market/{id}/install", withPluginProgress(a.marketInstall))
	mux.HandleFunc("GET /api/plugin-market/{id}/download", a.marketDownload)
	mux.HandleFunc("GET /api/plugins/file-handlers", a.listPluginFileHandlers)
	mux.HandleFunc("GET /api/plugins", a.listPlugins)
	mux.HandleFunc("POST /api/plugins", a.uploadPlugin)
	mux.HandleFunc("POST /api/plugins/bundle", withPluginProgress(a.uploadPluginBundle))
	mux.HandleFunc("PUT /api/plugins/{id}", a.togglePlugin)
	mux.HandleFunc("GET /api/plugins/{id}/guide", a.pluginGuide)
	mux.HandleFunc("POST /api/plugins/{id}/workbench/open", a.openPluginWorkbench)
	mux.HandleFunc("POST /api/plugins/{id}/workbench/{instance}/call", a.callWorkbenchBridge)
	mux.HandleFunc("GET /api/plugins/terminal/workbench/{instance}/terminal-output", a.streamTerminalOutput)
	mux.HandleFunc("POST /api/plugins/{id}/workbench/{instance}/renew", a.renewWorkbenchBridge)
	mux.HandleFunc("DELETE /api/plugins/{id}/workbench/{instance}", a.closeWorkbenchBridge)
	mux.HandleFunc("GET /plugin-workbench/{ticket}", a.servePluginWorkbench)
	mux.HandleFunc("GET /plugin-window/{ticket}", a.servePluginWindow)
	mux.HandleFunc("GET /plugin-viewer/{ticket}/websockify", a.servePluginViewer)
	mux.HandleFunc("GET /plugin-viewer/{ticket}/window", a.servePluginViewerWindow)
	mux.HandleFunc("POST /api/plugins/{id}/editor/open", a.openNativeEditor)
	mux.HandleFunc("DELETE /api/plugins/brdplan/editor/{ticket}", a.closeNativeEditor)
	mux.HandleFunc("GET /plugin-editor/{ticket}/{asset...}", a.serveNativeEditor)
	mux.HandleFunc("POST /plugin-editor/{ticket}/{asset...}", a.serveNativeEditor)
	mux.HandleFunc("PUT /api/plugins/{id}/settings", a.updatePluginSettings)
	mux.HandleFunc("PUT /api/plugins/{id}/autostart", a.updatePluginAutoStart)
	mux.HandleFunc("POST /api/plugins/{id}/source/sync", a.syncPluginUpdateSource)
	mux.HandleFunc("POST /api/plugins/{id}/upgrade", withPluginProgress(a.upgradePlugin))
	mux.HandleFunc("DELETE /api/plugins/{id}", a.deletePlugin)
	mux.HandleFunc("GET /api/plugin-surface", a.pluginSurfaceHandler)
	mux.HandleFunc("GET /api/plugins/daemons", a.listDaemons)
	mux.HandleFunc("POST /api/plugins/daemons/{id}/start", a.daemonStartHandler)
	mux.HandleFunc("POST /api/plugins/daemons/{id}/stop", a.daemonStopHandler)
	mux.HandleFunc("POST /api/plugins/daemons/{id}/restart", a.daemonRestartHandler)
	mux.HandleFunc("GET /api/plugins/daemons/{id}/events", a.daemonEventsHandler)
}
