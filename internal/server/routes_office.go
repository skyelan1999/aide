package server

import (
	"net/http"
)

// registerOfficeRoutes 注册Office 与批注相关路由。
// 自 server.go buildHandler 原样拆出，注册内容与顺序不变。
func (a *App) registerOfficeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/office/preview", a.officePagePreview)
	mux.HandleFunc("GET /api/office/xlsx", a.officeXlsxView)
	mux.HandleFunc("PUT /api/office/xlsx", a.officeXlsxEdit)
	mux.HandleFunc("GET /api/office/docx/comments", a.officeDocxCommentsGet)
	mux.HandleFunc("POST /api/office/docx/comments", a.officeDocxCommentsWrite)
	mux.HandleFunc("PUT /api/office/docx/comments", a.officeDocxCommentsWrite)
}
