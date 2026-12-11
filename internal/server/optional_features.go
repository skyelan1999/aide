//go:build !lean

package server

import "net/http"

// 长尾可选能力（默认构建始终编译进来）。
//
// 这些能力与核心代码耦合较深（消息中心被小秘提醒、VoIP 话机与助理工具直接引用，
// 移动采集被插件工作台桥接层当作原生能力宣告），因此这里只做「注册面 + 启动面」的
// 可裁剪切点：默认构建行为与拆分前完全一致，lean 构建下不注册路由、不启动后台服务。
// 详见 optional_features_lean.go。

// optionalFeatureEnabled 报告某个可选能力在当前构建中是否可用。
func optionalFeatureEnabled(name string) bool { return true }

// registerOptionalFeatureRoutes 注册长尾可选能力的路由。
func (a *App) registerOptionalFeatureRoutes(mux *http.ServeMux) {
	// 消息中心：设备通信、联系人、群组、文件传输与局域网语音。
	mux.HandleFunc("/api/messages/", a.messageAPI)
	// 移动采集：手机端扫码采集的来源接口。
	mux.HandleFunc("POST /mobile-capture/api", a.mobileCapturePhone)
}

// startOptionalFeatureServices 启动长尾可选能力的后台服务。
func (a *App) startOptionalFeatureServices() {
	a.startMessagesIfEnabled()
}

// registerVoiceOptionalRoutes 在默认构建下原样注册语音/SIP/话机联调路由，
// 路由 pattern 与处理器和拆分前逐字一致（清单见 routes_voice.go）。
func (a *App) registerVoiceOptionalRoutes(mux *http.ServeMux) {
	for _, route := range voiceOptionalRoutes {
		mux.HandleFunc(route.pattern, func(w http.ResponseWriter, r *http.Request) {
			route.handler(a, w, r)
		})
	}
}

// voiceFeatureGate 是语音/SIP/话机联调入口的构建闸门。
// 默认构建恒为 true：处理器行为与拆分前完全一致，连分支都不引入。
func (a *App) voiceFeatureGate(w http.ResponseWriter, feature string) bool { return true }

// optionalFeatureNames 返回当前构建缺失的可选能力，供 /api/config 以加法字段下发。
// 默认构建返回 nil，/api/config 载荷保持逐字节不变。
func optionalFeatureNames() []string { return nil }
