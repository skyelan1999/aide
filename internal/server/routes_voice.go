package server

import (
	"net/http"
)

// registerVoiceRoutes 注册语音、助理通话与人格相关路由。
//
// 人格（/api/persona*、/api/personality*）不是语音专属能力，两种构建都保留。
// 语音/SIP/话机联调走 voiceOptionalRoutes 表，由 registerVoiceOptionalRoutes
// 按构建变体注册：默认构建注册真实处理器，lean 构建注册显式 404。
// 路由表只有这一份，两个构建的注册面与测试都从这里派生，避免清单漂移。
func (a *App) registerVoiceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/persona/unlock", a.personaUnlock)
	mux.HandleFunc("POST /api/persona/save", a.personaSave)
	mux.HandleFunc("POST /api/persona/reset", a.personaReset)
	mux.HandleFunc("GET /api/persona", a.personaGet)
	mux.HandleFunc("GET /api/personas", a.personasList)
	mux.HandleFunc("POST /api/personas/active", a.personasActive)
	mux.HandleFunc("GET /api/personality", a.personalityGet)
	mux.HandleFunc("PUT /api/personality", a.personalitySave)
	mux.HandleFunc("POST /api/personality/reset", a.personalityReset)
	mux.HandleFunc("POST /api/personality/rollback", a.personalityRollback)
	mux.HandleFunc("POST /api/personality/evolve", a.personalityEvolve)
	a.registerVoiceOptionalRoutes(mux)
}

// voiceOptionalRoute 是一条可选语音能力路由：pattern 与拆分前逐字相同，
// feature 是 lean 构建对外宣告的能力名（同时进入 404 响应体、
// /api/config 的 assetFeatures 与 aide-build-features meta）。
type voiceOptionalRoute struct {
	pattern string
	feature string
	handler func(*App, http.ResponseWriter, *http.Request)
}

// voiceOptionalRoutes 覆盖小秘语音、语音合成、音色克隆、语音历史、
// SIP 状态/回拨与话机联调。助理实时通话（/api/sessions/{id}/assistant-call*）
// 注册在 routes_sessions.go，不在这张表里，由 assistant_realtime.go 的
// 入口闸门负责 lean 剔除。
var voiceOptionalRoutes = []voiceOptionalRoute{
	{"GET /api/voip/settings", "voip", (*App).voipSettingsAPI},
	{"PUT /api/voip/settings", "voip", (*App).voipSettingsAPI},
	{"GET /api/voip/socket", "voip", (*App).voipCallSocket},
	{"GET /api/voip/host", "voip", (*App).voipHostSocket},
	{"GET /api/assistant-sip/status", "assistant-sip", (*App).assistantSIPStatus},
	{"POST /api/assistant-sip/callback-settings", "assistant-sip", (*App).sipCallbackSettings},
	{"POST /api/assistant-sip/calls", "assistant-sip", (*App).sipCallControl},
	{"POST /api/assistant-sip/opening", "assistant-sip", (*App).sipIncomingOpening},
	{"POST /api/assistant-sip/callbacks/claim", "assistant-sip", (*App).claimSIPCallback},
	{"POST /api/assistant-sip/callbacks/report", "assistant-sip", (*App).sipCallbackReport},
	{"POST /api/assistant-sip/callbacks/release", "assistant-sip", (*App).releaseSIPCallback},
	{"POST /api/voice-filter", "voice", (*App).voiceFilter},
	{"POST /api/voice-narrate", "voice", (*App).voiceNarrate},
	{"POST /api/tts/synthesize", "voice", (*App).ttsSynthesize},
	{"GET /api/tts/catalog", "voice", (*App).ttsCatalog},
	{"POST /api/tts/catalog", "voice", (*App).ttsCatalog},
	{"POST /api/tts/models", "voice", (*App).discoverTTSModels},
	{"POST /api/tts/colloquialize", "voice", (*App).ttsColloquialize},
	// ── 少样本音色克隆 + 性格推断（#36）──
	{"POST /api/voice-sample/upload", "voice", (*App).voiceSampleUpload},
	{"GET /api/voice-samples", "voice", (*App).voiceSamplesList},
	{"DELETE /api/voice-sample/{id}", "voice", (*App).voiceSampleDelete},
	{"GET /api/voice-sample/{id}/audio", "voice", (*App).voiceSampleAudio},
	{"POST /api/voice-samples/wipe", "voice", (*App).voiceSamplesWipe},
	{"POST /api/voice-clone/create", "voice", (*App).voiceCloneCreate},
	{"POST /api/voice-personality/infer", "voice", (*App).voicePersonalityInfer},
	{"POST /api/voice-personality/adopt", "voice", (*App).voicePersonalityAdopt},
	{"GET /api/voice-history", "voice", (*App).voiceHistory},
	{"DELETE /api/voice-history", "voice", (*App).voiceHistoryClear},
	{"POST /api/voice-history/enable", "voice", (*App).voiceHistoryEnable},
	{"POST /api/voice-history/unlock", "voice", (*App).voiceHistoryUnlock},
	{"POST /api/voice-history/lock", "voice", (*App).voiceHistoryLock},
	{"POST /api/voice-history/change-password", "voice", (*App).voiceHistoryChangePassword},
	{"POST /api/voice-history/disable", "voice", (*App).voiceHistoryDisable},
}
