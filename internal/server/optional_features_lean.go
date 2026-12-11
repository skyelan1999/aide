//go:build lean

package server

import "net/http"

// lean 构建下的长尾可选能力：消息中心与移动采集不注册真实路由、不启动后台服务。
//
// 为什么不做源码级剔除：messageCenter / mobileCapture 两个类型被核心文件直接引用
// （assistant_watch.go 的小秘提醒、voip.go 的局域网语音校验、
// plugin_workbench_bridge.go 的桥接字段与 plugin_workbench_native.go 的能力判定），
// 整文件 build tag 化会把裁剪成本扩散到核心，因此只裁「注册面 + 启动面 + 前端入口」。

// optionalFeatureEnabled 报告某个可选能力在当前构建中是否可用。
func optionalFeatureEnabled(name string) bool { return false }

// optionalFeatureMissing 统一返回 404，并在响应体里带上机器可读的能力名，
// 便于前端与测试区分「精简构建未编入」和「路径确实不存在」。
func optionalFeatureMissing(w http.ResponseWriter, feature string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":"该功能在精简构建中不可用","feature":"` + feature + `","lean":true}`))
}

// registerOptionalFeatureRoutes 在 lean 构建下用显式 404 占住可选能力的入口，
// 避免静态资源兜底把移动采集页当作可用页面发出去。
func (a *App) registerOptionalFeatureRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/messages/", func(w http.ResponseWriter, r *http.Request) {
		optionalFeatureMissing(w, "message-center")
	})
	mux.HandleFunc("POST /mobile-capture/api", func(w http.ResponseWriter, r *http.Request) {
		optionalFeatureMissing(w, "mobile-capture")
	})
	mux.HandleFunc("/mobile-capture.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<!doctype html><html lang=\"zh-CN\"><meta charset=\"utf-8\"><title>功能不可用</title><body style=\"font:15px system-ui;padding:2rem;line-height:1.6\"><h1 style=\"font-size:1.1rem\">该功能在精简构建中不可用</h1><p>当前 aide 为 lean 构建，未编入移动采集。请改用完整构建。</p>"))
	})
}

// startOptionalFeatureServices 在 lean 构建下不启动任何可选后台服务
// （消息中心默认会监听局域网端口，这里保持静默）。
func (a *App) startOptionalFeatureServices() {}

// optionalFeatureNames 返回当前构建缺失的可选能力，供 /api/config 以加法字段下发；
// 前端据此隐藏消息中心入口与通知设置页，避免请求打到 404。
func optionalFeatureNames() []string { return []string{"message-center", "mobile-capture"} }
