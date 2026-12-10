package server

import (
	"errors"
	"net/http"
	"strings"
)

// voiceReplyGender 归一化回复音色，非法值回落 female。
func voiceReplyGender(g string) string {
	if g == "male" || g == "female" {
		return g
	}
	return "female"
}

// ttsProviderName 归一化 TTS 引擎名，空=auto。
func ttsProviderName(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "openai":
		return "openai"
	case "qwen":
		return "qwen"
	case "mimo", "mimo-tts":
		return "mimo"
	case "edge", "edge-tts", "edgetts":
		return "edge"
	case "sherpa", "local", "offline", "sherpa-onnx":
		return "sherpa"
	case "webspeech", "browser", "web":
		return "webspeech"
	case "clone", "voice-clone", "cloned":
		return "clone"
	default:
		return "auto"
	}
}

// ttsRateVal 归一化语速倍率，非法值回退 1.0。
func ttsRateVal(r float64) float64 {
	if r < 0.5 || r > 2.0 {
		return 1.0
	}
	return r
}

// cloneBackendName 归一化克隆后端标识，空=默认 openai。
func cloneBackendName(b string) string {
	switch strings.ToLower(strings.TrimSpace(b)) {
	case "gpt-sovits", "gpt_sovits", "gptsovits":
		return "gpt-sovits"
	case "indextts2", "index-tts2", "indextts":
		return "indextts2"
	case "cosyvoice2", "cosyvoice":
		return "cosyvoice2"
	case "openvoice":
		return "openvoice"
	case "", "openai":
		return "openai"
	default:
		return strings.ToLower(strings.TrimSpace(b))
	}
}

// voiceFilter 语音小秘：把浏览器 Web Speech API 的转写文本交给小秘 agent 分析决策。
// 小秘结合记忆与上下文判断 send（对 aide 的指令，直接发到当前会话）/ ignore（背景声）/ standby（与人闲聊退下）。
// Model failures return an error; transcription is never implicit dispatch authority.
func (a *App) voiceFilter(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text           string `json:"text"`
		Context        string `json:"context"`
		AvatarFeedback bool   `json:"avatarFeedback,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		jsonOut(w, 200, map[string]any{"action": "ignore", "text": "", "reason": "空文本"})
		return
	}
	a.mu.Lock()
	cfg, cfgErr := a.xiaomiModelConfigLocked()
	va := a.voiceAgent
	as := a.findAssistantSessionLocked() // #62：语音输入与文字消息走同一把密码门
	a.mu.Unlock()
	// Apply the same password gate before model errors or fallback can record
	// speech or return a send decision, including when no voice agent exists.
	if as == nil || !a.isAssistantUnlocked(as.ID) {
		jsonOut(w, 200, map[string]any{"action": "locked", "text": "", "reason": "小秘已锁定，请在小秘会话中解锁"})
		return
	}
	if cfgErr != nil {
		fail(w, 423, cfgErr)
		return
	}
	if cfg.BaseURL == "" || cfg.Model == "" || va == nil {
		fail(w, 503, errors.New("助理模型尚未配置，未执行或转交任务"))
		return
	}
	// #62 修复：语音输入与文字消息走同一把密码门（assistantUnlocked），与 unlockAssistantSession 一致。
	// voice-history 的加密锁定（va.encStatus）仅用于设置页历史查看，与此处独立。
	if as == nil || !a.isAssistantUnlocked(as.ID) {
		jsonOut(w, 200, map[string]any{"action": "locked", "text": "", "reason": "小秘已锁定，请在小秘会话中解锁"})
		return
	}

	// #62 升级：语音也走小秘 agentic 自主决策管线（与文字同一循环）。
	// Inject the selected model credential; failed decisions never dispatch raw speech.
	dec, aerr := a.runAssistantAgenticLoop(r.Context(), cfg, text, in.Context, "voice", in.AvatarFeedback)
	if aerr != nil {
		fail(w, 503, errors.New("助理模型调用失败，未执行或转交任务"))
		return
	}

	// agentic 决策映射回既有 voice-filter 前端契约（send/ask/standby/ignore）
	entry := decisionToVoiceEntry(dec, text)
	if entry.Action == "send" && strings.TrimSpace(entry.Text) == "" {
		entry.Text = text
	}
	// 回写 voice-history.json（向后兼容设置页时间线），并归位到 assistant 会话
	va.mu.Lock()
	if !va.encrypted || len(va.key) > 0 {
		va.history = append(va.history, entry)
		if len(va.history) > voiceHistoryMax {
			va.history = va.history[len(va.history)-voiceHistoryMax:]
		}
		va.persistLocked()
	}
	va.mu.Unlock()
	a.mu.Lock()
	a.recordAgenticExchangeLocked(text, dec, "voice")
	a.mu.Unlock()
	jsonOut(w, 200, entry)
}

// voiceHistory 返回小秘决策时间线。加密且未解锁时只回状态、不返回任何内容。
func (a *App) voiceHistory(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	va := a.voiceAgent
	a.mu.Unlock()
	if va == nil {
		jsonOut(w, 200, map[string]any{"encrypted": false, "unlocked": true, "history": []VoiceHistoryEntry{}})
		return
	}
	st := va.encStatus()
	if enc, _ := st["encrypted"].(bool); enc {
		if unlocked, _ := st["unlocked"].(bool); !unlocked {
			jsonOut(w, 200, map[string]any{"encrypted": true, "unlocked": false})
			return
		}
	}
	st["history"] = va.historyDesc()
	jsonOut(w, 200, st)
}

// voiceHistoryClear 清空小秘历史（保留长期记忆文件）。加密态须先解锁。
func (a *App) voiceHistoryClear(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	va := a.voiceAgent
	a.mu.Unlock()
	if va != nil {
		if err := va.clearHistory(); err != nil {
			status := 500
			if errors.Is(err, errVoiceHistoryLocked) {
				status = 403
			}
			fail(w, status, err)
			return
		}
	}
	jsonOut(w, 200, map[string]bool{"ok": true})
}

func (a *App) voiceHistoryEnable(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	a.mu.Lock()
	va := a.voiceAgent
	a.mu.Unlock()
	if va == nil {
		fail(w, 500, errors.New("小秘未初始化"))
		return
	}
	if err := va.enable(in.Password); err != nil {
		fail(w, 400, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "encrypted": true, "unlocked": true})
}

func (a *App) voiceHistoryUnlock(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	a.mu.Lock()
	va := a.voiceAgent
	a.mu.Unlock()
	if va == nil {
		fail(w, 500, errors.New("小秘未初始化"))
		return
	}
	if err := va.unlock(in.Password); err != nil {
		fail(w, 401, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "encrypted": true, "unlocked": true})
}

func (a *App) voiceHistoryLock(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	va := a.voiceAgent
	a.mu.Unlock()
	if va != nil {
		va.lock()
	}
	jsonOut(w, 200, map[string]any{"ok": true, "encrypted": true, "unlocked": false})
}

func (a *App) voiceHistoryChangePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	a.mu.Lock()
	va := a.voiceAgent
	a.mu.Unlock()
	if va == nil {
		fail(w, 500, errors.New("小秘未初始化"))
		return
	}
	if err := va.changePassword(in.OldPassword, in.NewPassword); err != nil {
		fail(w, 400, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true})
}

func (a *App) voiceHistoryDisable(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	a.mu.Lock()
	va := a.voiceAgent
	a.mu.Unlock()
	if va == nil {
		fail(w, 500, errors.New("小秘未初始化"))
		return
	}
	if err := va.disable(in.Password); err != nil {
		fail(w, 400, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "encrypted": false, "unlocked": true})
}
