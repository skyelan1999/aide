package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func (a *App) updateSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Settings
		TTSModelRefInput           *string                     `json:"ttsModelRef,omitempty"`
		VoiceModelProviderIDInput  *string                     `json:"voiceModelProviderId,omitempty"`
		TTSModelProviderIDInput    *string                     `json:"ttsModelProviderId,omitempty"`
		TTSModelKeyIDInput         *string                     `json:"ttsModelKeyId,omitempty"`
		TTSRoleStyleInput          *string                     `json:"ttsRoleStyle,omitempty"`
		AssistantCallModelRefInput *string                     `json:"assistantCallModelRef,omitempty"`
		AssistantCallVoiceInput    *string                     `json:"assistantCallVoice,omitempty"`
		AgentManagementInput       *AgentManagementPermissions `json:"agentManagement,omitempty"`
		NetworkSaverInput          *NetworkSaverSettings       `json:"networkSaver,omitempty"`
		AssistantAutoReviewInput   *bool                       `json:"assistantAutoReview,omitempty"`
		ModelInput                 *string                     `json:"model,omitempty"`
		ActiveModelInput           *string                     `json:"activeModel,omitempty"`
		ProviderKeyWrites          []providerKeyWrite          `json:"providerKeyWrites,omitempty"`
		TTSExpressivenessInput     *float64                    `json:"ttsExpressiveness,omitempty"`
		TTSBrowserFallback         *bool                       `json:"ttsBrowserFallback,omitempty"`
		ClearOpenAITTSKey          bool                        `json:"clearOpenAITTSKey"`
		ClearTTSKey                bool                        `json:"clearTTSKey"`
		ClearKey                   bool                        `json:"clearKey"`
		VoiceReplyEnabled          *bool                       `json:"voiceReplyEnabled,omitempty"`
		AccessibilityAutoRead      *bool                       `json:"accessibilityAutoRead,omitempty"`
		AccessibilityHostPort      *int                        `json:"accessibilityHostPort,omitempty"`
		ComputerControlEnabled     *bool                       `json:"computerControlEnabled,omitempty"`
		ComputerControlAllowedApps *[]string                   `json:"computerControlAllowedApps,omitempty"`
		SkillLibraryInput          *SkillLibrarySettings       `json:"skillLibrary,omitempty"`
		VoiceReplyGender           string                      `json:"voiceReplyGender,omitempty"`
		// 账户：外层同名字段覆盖内嵌 Settings（与 VoiceReplyEnabled 同模式），以便区分"未传"与"传空/0"
		UserName         *string `json:"userName,omitempty"`
		LockTimeoutSec   *int    `json:"lockTimeoutSec,omitempty"`
		VoiceInputDevice *string `json:"voiceInputDevice,omitempty"`
		OldPassword      string  `json:"oldPassword,omitempty"`
		NewPassword      string  `json:"newPassword,omitempty"`
		// 外部 AI 调试接口：总开关用指针区分"未传/传 false"；白名单 nil=保留
		DebugAccessEnabled *bool    `json:"debugAccessEnabled,omitempty"`
		DebugAllowOrigins  []string `json:"debugAllowOrigins,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	switch in.ReasoningEffort {
	case "", "auto", "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
	default:
		fail(w, 400, errors.New("无效推理强度"))
		return
	}
	switch in.Settings.SandboxMode {
	case "", "read-only", "workspace-write", "danger-full-access":
	default:
		fail(w, 400, errors.New("无效沙箱模式"))
		return
	}
	switch in.Settings.VoiceDefaultSendMode {
	case "", "queue", "insert":
	default:
		fail(w, 400, errors.New("无效语音发送模式"))
		return
	}
	switch in.Settings.VoiceInsertSensitivity {
	case "", "conservative", "normal", "aggressive":
	default:
		fail(w, 400, errors.New("无效语音插队敏感度"))
		return
	}
	defer a.syncMessageAccount()
	modelsOmitted := in.Models == nil
	// 前端部分更新（如仅切换 activeModel）时，用已存值补全后再校验
	a.mu.Lock()
	defer a.mu.Unlock()
	in.Settings.KVCache = a.settings.KVCache
	in.Settings.kvCache = a.kvCache
	if in.BaseURL == "" {
		in.BaseURL = a.settings.BaseURL
	}
	if in.ModelInput != nil {
		in.Settings.Model = *in.ModelInput
	}
	if in.ActiveModelInput != nil {
		in.Settings.ActiveModel = *in.ActiveModelInput
	}
	if modelsOmitted && in.ModelInput == nil && in.ActiveModelInput == nil {
		// A settings patch unrelated to model selection (for example only
		// reasoningEffort) must retain the active model as well as its list.
		in.Settings.Model = a.settings.Model
		in.Settings.ActiveModel = a.settings.ActiveModel
	}
	legacyBaseURLChanged := in.BaseURL != "" && in.BaseURL != a.settings.BaseURL
	oldProviders := append([]ModelProvider(nil), a.settings.ModelProviders...)
	if in.ModelProviders == nil {
		in.ModelProviders = append([]ModelProvider(nil), a.settings.ModelProviders...)
		// Older clients only send baseURL. Keep that API compatible by applying
		// an explicit endpoint change to the default provider they implicitly use.
		if legacyBaseURLChanged {
			for i := range in.ModelProviders {
				if in.ModelProviders[i].ID == "default" {
					in.ModelProviders[i].BaseURL = in.BaseURL
					break
				}
			}
		}
	}
	if len(in.ModelProviders) == 0 {
		in.ModelProviders = []ModelProvider{{ID: "default", Name: "DeepSeek / 自定义", BaseURL: in.BaseURL, Protocol: "openai-compatible", Keys: []ModelProviderKey{{ID: "legacy", Label: "API Key"}}, ActiveKeyID: "legacy"}}
	}
	if len(in.Models) == 0 && len(a.settings.Models) > 0 {
		in.Models = append([]ModelRef(nil), a.settings.Models...)
	}
	for i := range in.Models {
		if in.Models[i].ProviderID == "" {
			in.Models[i].ProviderID = "default"
		}
	}
	// 模型 API Key 不再明文落 settings.json：非空→加密入 vault；空+clearKey→删 vault；空未 clear→保持现状。
	switch {
	case strings.TrimSpace(in.APIKey) != "":
		if !a.vaultIsUnlocked() {
			fail(w, 400, errVaultLocked)
			return
		}
		if err := a.storeModelAPIKeyPlaintextLocked(in.APIKey); err != nil {
			fail(w, 500, errors.New("模型凭据未能安全保存"))
			return
		}
	case in.ClearKey:
		if err := a.clearModelAPIKeyLocked(); err != nil {
			fail(w, 500, errors.New("模型凭据未能安全删除"))
			return
		}
	}
	in.Settings.APIKey = "" // 永不把明文写回 settings.json
	if in.Models == nil {
		in.Models = a.settings.Models
	}
	providers, providerErr := normalizeModelProviders(in.ModelProviders)
	if providerErr != nil {
		fail(w, 400, providerErr)
		return
	}
	in.ModelProviders = providers
	if in.DisabledTools == nil {
		in.DisabledTools = a.settings.DisabledTools
	}
	if in.ReasoningEffort == "" {
		in.ReasoningEffort = a.settings.ReasoningEffort
	}
	if in.VoiceAssistantName == "" {
		in.VoiceAssistantName = a.settings.VoiceAssistantName
	}
	if in.Settings.VoiceDefaultSendMode == "" {
		in.Settings.VoiceDefaultSendMode = a.settings.VoiceDefaultSendMode
	}
	if in.Settings.VoiceInsertSensitivity == "" {
		in.Settings.VoiceInsertSensitivity = a.settings.VoiceInsertSensitivity
	}
	// 人格状态由专用接口管理，settings PUT 不覆盖：保留当前活动人格与每人格自定义密文
	in.Settings.ActivePersona = a.settings.ActivePersona
	in.Settings.PersonaCiphers = a.settings.PersonaCiphers
	in.Settings.PersonaEnabled = a.settings.PersonaEnabled
	if in.AgentManagementInput != nil {
		in.Settings.AgentManagement = *in.AgentManagementInput
	} else {
		in.Settings.AgentManagement = a.settings.AgentManagement
	}
	if in.NetworkSaverInput != nil {
		in.Settings.NetworkSaver = *in.NetworkSaverInput
	} else {
		in.Settings.NetworkSaver = a.settings.NetworkSaver
	}
	if in.AssistantAutoReviewInput != nil {
		in.Settings.AssistantAutoReview = *in.AssistantAutoReviewInput
	} else {
		in.Settings.AssistantAutoReview = a.settings.AssistantAutoReview
	}
	if in.VoiceReplyEnabled != nil {
		in.Settings.VoiceReplyEnabled = *in.VoiceReplyEnabled
	} else {
		in.Settings.VoiceReplyEnabled = a.settings.VoiceReplyEnabled
	}
	if in.VoiceReplyVerbosity == "" {
		in.Settings.VoiceReplyVerbosity = a.settings.VoiceReplyVerbosity
	}
	if in.VoiceReplyGender == "" {
		in.Settings.VoiceReplyGender = a.settings.VoiceReplyGender
	} else {
		in.Settings.VoiceReplyGender = in.VoiceReplyGender
	}
	if in.AccessibilityAutoRead != nil {
		in.Settings.AccessibilityAutoRead = *in.AccessibilityAutoRead
	} else {
		in.Settings.AccessibilityAutoRead = a.settings.AccessibilityAutoRead
	}
	if in.AccessibilityHostPort != nil {
		if *in.AccessibilityHostPort < 1 || *in.AccessibilityHostPort > 65535 {
			fail(w, 400, errors.New("宿主机端口必须在 1 到 65535 之间"))
			return
		}
		in.Settings.AccessibilityHostPort = *in.AccessibilityHostPort
	} else {
		in.Settings.AccessibilityHostPort = a.settings.AccessibilityHostPort
	}
	// 调试接口：令牌哈希只由 /api/debug/admin/* 管理，普通 PUT 永不覆盖；
	// 白名单未传则保留；总开关用指针判定。关闭时立即清空令牌哈希（无凭据残留）。
	in.Settings.DebugTokenHash = a.settings.DebugTokenHash
	in.Settings.DebugTokenCreatedAt = a.settings.DebugTokenCreatedAt
	in.Settings.DebugTokenExpiresAt = a.settings.DebugTokenExpiresAt
	if in.DebugAllowOrigins != nil {
		in.Settings.DebugAllowOrigins = in.DebugAllowOrigins
	} else {
		in.Settings.DebugAllowOrigins = a.settings.DebugAllowOrigins
	}
	if in.DebugAccessEnabled != nil {
		in.Settings.DebugAccessEnabled = *in.DebugAccessEnabled
	} else {
		in.Settings.DebugAccessEnabled = a.settings.DebugAccessEnabled
	}
	if !in.Settings.DebugAccessEnabled {
		in.Settings.DebugTokenHash = ""
		in.Settings.DebugTokenCreatedAt = ""
		in.Settings.DebugTokenExpiresAt = ""
	}
	// 账户字段：未传则保留已存值；密码哈希永远不接受前端直传，只经 OldPassword/NewPassword 流程变更
	if in.UserName == nil {
		in.Settings.UserName = a.settings.UserName
	} else {
		in.Settings.UserName = strings.TrimSpace(*in.UserName)
	}
	if in.LockTimeoutSec != nil {
		sec := *in.LockTimeoutSec
		if sec < 0 {
			sec = 0
		}
		if sec > 86400 {
			sec = 86400
		}
		in.Settings.LockTimeoutSec = sec
	} else {
		in.Settings.LockTimeoutSec = a.settings.LockTimeoutSec
	}
	in.Settings.RemoteAccessEnabled = a.settings.RemoteAccessEnabled
	if in.ComputerControlEnabled != nil {
		in.Settings.ComputerControlEnabled = *in.ComputerControlEnabled
	} else {
		in.Settings.ComputerControlEnabled = a.settings.ComputerControlEnabled
	}
	if in.ComputerControlAllowedApps != nil {
		apps, err := normalizeComputerControlApps(*in.ComputerControlAllowedApps)
		if err != nil {
			fail(w, 400, err)
			return
		}
		in.Settings.ComputerControlAllowedApps = apps
	} else {
		in.Settings.ComputerControlAllowedApps = a.settings.ComputerControlAllowedApps
	}
	in.Settings.ComputerControlMigrated = a.settings.ComputerControlMigrated || in.ComputerControlEnabled != nil || in.ComputerControlAllowedApps != nil
	if in.SkillLibraryInput != nil {
		nativeSettings, err := normalizeSkillLibrarySettings(*in.SkillLibraryInput)
		if err != nil {
			fail(w, 400, err)
			return
		}
		in.Settings.SkillLibrary = nativeSettings
	} else {
		in.Settings.SkillLibrary = a.settings.SkillLibrary
	}
	in.Settings.SkillLibraryMigrated = a.settings.SkillLibraryMigrated || in.SkillLibraryInput != nil
	if in.Settings.RemoteAccessEnabled && in.Settings.LockTimeoutSec <= 0 {
		fail(w, 400, errors.New("局域网授权开启时，锁屏时间必须大于0"))
		return
	}
	in.Settings.UserPasswordHash = a.settings.UserPasswordHash
	// 局部 PUT（仅改某一项）不携带以下字段，未传一律保留已存值，避免性格启用态/沙箱/轮次/设备被静默重置。
	in.Settings.Personalities = a.settings.Personalities
	in.Settings.PersonaCipher = a.settings.PersonaCipher
	// 小秘模型由独立接口管理；普通设置 PUT 未传这些字段时保留原值。
	in.Settings.XiaomiModelSource = a.settings.XiaomiModelSource
	in.Settings.XiaomiBaseURL = a.settings.XiaomiBaseURL
	in.Settings.XiaomiModel = a.settings.XiaomiModel
	// 会话编号计数器是服务端维护字段，客户端设置表单不会提交，始终沿用后端值。
	in.Settings.NextSessionSeq = a.settings.NextSessionSeq
	if in.Settings.SandboxMode == "" {
		in.Settings.SandboxMode = a.settings.SandboxMode
	}
	if in.Settings.ToolMaxRounds == 0 {
		in.Settings.ToolMaxRounds = a.settings.ToolMaxRounds
	}
	if in.Settings.ShellTimeout == 0 {
		in.Settings.ShellTimeout = a.settings.ShellTimeout
	}
	if in.VoiceInputDevice != nil {
		in.Settings.VoiceInputDevice = *in.VoiceInputDevice // 显式传空=切回系统默认
	} else {
		in.Settings.VoiceInputDevice = a.settings.VoiceInputDevice
	}
	in.Settings.VoiceModelProviderID = a.settings.VoiceModelProviderID
	if in.VoiceModelProviderIDInput != nil {
		providerID := strings.TrimSpace(*in.VoiceModelProviderIDInput)
		in.Settings.VoiceModelProviderID = &providerID
	}
	in.Settings.TTSModelRef = a.settings.TTSModelRef
	in.Settings.TTSModelProviderID = a.settings.TTSModelProviderID
	in.Settings.TTSModelKeyID = a.settings.TTSModelKeyID
	in.Settings.TTSRoleStyle = a.settings.TTSRoleStyle
	in.Settings.AssistantCallModelRef = a.settings.AssistantCallModelRef
	in.Settings.AssistantCallVoice = a.settings.AssistantCallVoice
	if in.TTSModelRefInput != nil {
		in.Settings.TTSModelRef = strings.TrimSpace(*in.TTSModelRefInput)
	}
	if in.TTSModelProviderIDInput != nil {
		in.Settings.TTSModelProviderID = strings.TrimSpace(*in.TTSModelProviderIDInput)
	}
	if in.TTSModelKeyIDInput != nil {
		in.Settings.TTSModelKeyID = strings.TrimSpace(*in.TTSModelKeyIDInput)
	}
	if in.TTSRoleStyleInput != nil {
		in.Settings.TTSRoleStyle = strings.TrimSpace(*in.TTSRoleStyleInput)
		if len([]rune(in.Settings.TTSRoleStyle)) > 1000 {
			fail(w, 400, errors.New("音色角色描述不能超过 1000 个字符"))
			return
		}
	}
	if in.AssistantCallModelRefInput != nil {
		in.Settings.AssistantCallModelRef = strings.TrimSpace(*in.AssistantCallModelRefInput)
	}
	if in.AssistantCallVoiceInput != nil {
		in.Settings.AssistantCallVoice = strings.TrimSpace(*in.AssistantCallVoiceInput)
		if len(in.Settings.AssistantCallVoice) > 64 {
			fail(w, 400, errors.New("音色名称过长"))
			return
		}
	}
	// Provider-specific OpenAI fields never reuse Qwen/chat credentials.
	if err := preserveOpenAITTS(&in.Settings, a.settings, in.ClearOpenAITTSKey); err != nil {
		fail(w, 400, err)
		return
	}
	// TTS 引擎：未传（零值/空）保留已存值；TTSAPIKey 同 apiKey 模式，空且未 clear 时保留
	if in.TTSBrowserFallback != nil {
		in.Settings.TTSBrowserFallback = *in.TTSBrowserFallback
	} else {
		in.Settings.TTSBrowserFallback = a.settings.TTSBrowserFallback
	}
	if in.Settings.TTSModel == "" {
		in.Settings.TTSModel = a.settings.TTSModel
	}
	if in.Settings.TTSRegion == "" {
		in.Settings.TTSRegion = a.settings.TTSRegion
	}
	if in.Settings.TTSProvider == "" {
		in.Settings.TTSProvider = a.settings.TTSProvider
	}
	if in.Settings.TTSVoice == "" && (in.Settings.TTSProvider == a.settings.TTSProvider || ttsProviderName(in.Settings.TTSProvider) == "openai") {
		in.Settings.TTSVoice = a.settings.TTSVoice
	}
	if in.Settings.TTSEndpoint == "" {
		in.Settings.TTSEndpoint = a.settings.TTSEndpoint
	}
	if in.ClearTTSKey {
		in.Settings.TTSAPIKey = ""
	} else if in.Settings.TTSAPIKey == "" {
		in.Settings.TTSAPIKey = a.settings.TTSAPIKey
	}
	if in.Settings.TTSRate == 0 {
		in.Settings.TTSRate = a.settings.TTSRate
	}
	if in.TTSExpressivenessInput == nil {
		in.Settings.TTSExpressiveness = a.settings.TTSExpressiveness
	} else {
		in.Settings.TTSExpressiveness = *in.TTSExpressivenessInput
		if in.Settings.TTSExpressiveness < 0 || in.Settings.TTSExpressiveness > 1 {
			fail(w, 400, errors.New("表现力须在 0–1 之间"))
			return
		}
	}
	// Azure key 同 TTSAPIKey：空且未 clear 时保留已存值
	if in.Settings.TTSAzureKey == "" {
		in.Settings.TTSAzureKey = a.settings.TTSAzureKey
	}
	if in.Settings.TTSAzureRegion == "" {
		in.Settings.TTSAzureRegion = a.settings.TTSAzureRegion
	}
	// 克隆音色配置：空则保留已存值；APIKey 不回显，前端留空=不改动
	if in.Settings.CloneTTSBaseURL == "" {
		in.Settings.CloneTTSBaseURL = a.settings.CloneTTSBaseURL
	}
	if in.Settings.CloneTTSAPIKey == "" {
		in.Settings.CloneTTSAPIKey = a.settings.CloneTTSAPIKey
	}
	if in.Settings.CloneVoiceID == "" {
		in.Settings.CloneVoiceID = a.settings.CloneVoiceID
	}
	if in.Settings.CloneTTSBackend == "" {
		in.Settings.CloneTTSBackend = a.settings.CloneTTSBackend
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		fail(w, 400, errors.New("请输入有效的 HTTP(S) API Base URL"))
		return
	}
	// Sandbox preferences must also save before the first model is configured.
	sandboxWithoutModel := in.Settings.SandboxMode != "" && a.settings.Model == "" && len(a.settings.Models) == 0 && modelsOmitted && (in.ModelInput == nil || *in.ModelInput == "") && (in.ActiveModelInput == nil || *in.ActiveModelInput == "")
	if in.Model == "" && in.ActiveModel == "" && !sandboxWithoutModel {
		fail(w, 400, errors.New("请至少配置一个模型"))
		return
	}
	// 旧式单模型请求兼容：model 字段 → 模型列表 + 当前模型（FR-67 / D1）
	if len(in.Models) == 0 && in.Model != "" {
		// This model is served by the implicit single-provider configuration above.
		// The provider defaulting loop runs before this legacy model is synthesized.
		in.Models = []ModelRef{{ID: in.Model, Name: in.Model, ProviderID: "default", ContextWindow: defaultContextWindow}}
		if in.ActiveModel == "" {
			in.ActiveModel = in.Model
		}
	}
	models, err := normalizeModels(in.Models)
	if err != nil {
		fail(w, 400, err)
		return
	}
	in.Models = models
	providerIDs := make(map[string]bool, len(providers))
	for _, provider := range providers {
		providerIDs[provider.ID] = true
	}
	for _, model := range models {
		if model.ProviderID == "" || !providerIDs[model.ProviderID] {
			fail(w, 400, fmt.Errorf("模型 %s 所属的提供商不存在", model.ID))
			return
		}
	}
	if in.VoiceModelProviderIDInput != nil && *in.Settings.VoiceModelProviderID != "" && !providerIDs[*in.Settings.VoiceModelProviderID] {
		fail(w, 400, errors.New("所选语音模型提供商已不可用"))
		return
	}
	providerChanged := in.VoiceModelProviderIDInput != nil && (a.settings.VoiceModelProviderID == nil || *in.Settings.VoiceModelProviderID != *a.settings.VoiceModelProviderID)
	if providerChanged || in.TTSModelRefInput != nil {
		if in.Settings.TTSModelRef != "" {
			if _, err := voiceModel(in.Settings, in.Settings.TTSModelRef, false); err != nil {
				fail(w, 400, err)
				return
			}
		}
	}
	if providerChanged || in.AssistantCallModelRefInput != nil {
		if in.Settings.AssistantCallModelRef != "" {
			if _, err := voiceModel(in.Settings, in.Settings.AssistantCallModelRef, true); err != nil {
				fail(w, 400, err)
				return
			}
		}
	}
	if in.ActiveModel == "" && len(in.Models) > 0 {
		in.ActiveModel = in.Models[0].ID
	}
	activeFound := false
	for _, m := range in.Models {
		if m.ID == in.ActiveModel {
			activeFound = true
			break
		}
	}
	if !activeFound && !sandboxWithoutModel {
		fail(w, 400, errors.New("当前模型不在模型列表中"))
		return
	}
	for _, model := range models {
		if model.ID != in.ActiveModel {
			continue
		}
		for _, provider := range providers {
			if provider.ID == model.ProviderID {
				in.BaseURL = provider.BaseURL
			}
		}
	}
	in.Model = in.ActiveModel // Model 保留为当前生效模型 id（Provider 与旧逻辑零改动）
	in.BaseURL = strings.TrimRight(in.BaseURL, "/")
	// New provider keys travel only in this write-only request field and are encrypted directly into SecretVault.
	if len(in.ProviderKeyWrites) > 0 {
		if !a.vaultIsUnlocked() {
			fail(w, 400, errVaultLocked)
			return
		}
		for _, write := range in.ProviderKeyWrites {
			write.ProviderID = strings.TrimSpace(write.ProviderID)
			write.KeyID = strings.TrimSpace(write.KeyID)
			value := strings.TrimSpace(write.APIKey)
			if value == "" || len(value) > 8192 {
				fail(w, 400, errors.New("API 密钥不能为空且不能超过 8192 字符"))
				return
			}
			providerFound := false
			keyFound := false
			for _, provider := range providers {
				if provider.ID != write.ProviderID {
					continue
				}
				providerFound = true
				for _, key := range provider.Keys {
					if key.ID == write.KeyID {
						keyFound = true
						break
					}
				}
			}
			if !providerFound || !keyFound {
				fail(w, 400, errors.New("密钥写入目标不存在"))
				return
			}
			vaultID := modelProviderVaultID(write.ProviderID, write.KeyID)
			if err := a.vault.Put(vaultID, VaultTypeModelAPIKey, "模型 API Key · "+write.ProviderID+" · "+write.KeyID, []byte(value), ""); err != nil {
				fail(w, 500, err)
				return
			}
		}
		if err := a.vault.Save(); err != nil {
			fail(w, 500, err)
			return
		}
	}
	// 密码变更：账户密码即小秘历史加密密钥。旧密码已设置时必须验证；新密码同步重加密小秘历史。
	if in.NewPassword != "" {
		hasPw := a.settings.UserPasswordHash != ""
		if hasPw {
			valid, _, verifyErr := a.verifyMasterPassword(in.OldPassword, a.settings.UserPasswordHash)
			if writeMasterPasswordCooldown(w, verifyErr) {
				return
			}
			if !valid {
				fail(w, 400, errors.New("原密码错误"))
				return
			}
		}
		if va := a.voiceAgent; va != nil {
			if st := va.encStatus(); st["encrypted"] == true {
				if st["unlocked"] != true {
					_ = va.unlock(in.OldPassword) // 锁定态先用旧密码解开（同密钥，应成功）
				}
				_ = va.changePassword(in.OldPassword, in.NewPassword) // 用新密钥重加密历史
			} else {
				_ = va.enable(in.NewPassword) // 首次设置密码：自动启用小秘历史加密
			}
		}
		in.Settings.UserPasswordHash = mustHashPassword(in.NewPassword)
		// 凭证保险库：账户密码仅保护小秘历史/人格，不再作为第二把凭证密钥。
		// 若仍有旧版密码加密条目，在原密码已验证后迁移到本机 access-token 密钥。
		if a.vault != nil {
			a.unlockVault(in.OldPassword)
			if !a.vault.Unlocked() {
				fail(w, 500, errors.New("凭证保险库无法用本机访问令牌解锁"))
				return
			}
		}
		// 账户密码即人格自定义性格密钥：用新密钥重加密已解锁的人格自定义内容
		if len(a.personaCustom) > 0 {
			if in.Settings.PersonaCiphers == nil {
				in.Settings.PersonaCiphers = map[string]string{}
			}
			for id, plain := range a.personaCustom {
				if ct, err := encryptPersona(plain, in.NewPassword); err == nil {
					in.Settings.PersonaCiphers[id] = ct
				}
			}
			a.personaKey = in.NewPassword
		}
	}
	if kvCacheAdapterSignature(a.settings.ModelProviders) != kvCacheAdapterSignature(in.Settings.ModelProviders) {
		engines := append(a.kvCacheEngineConfigsLocked(), a.kvCacheEngineConfigsForSettingsLocked(in.Settings)...)
		if err := a.kvCache.Configure(r.Context(), a.settings.KVCache, engines); err != nil {
			fail(w, 409, fmt.Errorf("KV Cache 适配器变更未能安全生效: %w", err))
			return
		}
	}
	if err := atomicJSON(SettingsPath(a.dataPath), in.Settings); err != nil {
		fail(w, 500, err)
		return
	}
	retainedProviderKeys := make(map[string]bool)
	for _, provider := range in.Settings.ModelProviders {
		for _, key := range provider.Keys {
			retainedProviderKeys[modelProviderVaultID(provider.ID, key.ID)] = true
		}
	}
	removedProviderKey := false
	for _, provider := range oldProviders {
		for _, key := range provider.Keys {
			vaultID := modelProviderVaultID(provider.ID, key.ID)
			if !retainedProviderKeys[vaultID] && a.vault != nil && a.vault.Has(vaultID) {
				a.vault.Delete(vaultID)
				removedProviderKey = true
			}
		}
	}
	if removedProviderKey && a.vault != nil {
		if err := a.vault.Save(); err != nil {
			log.Printf("settings saved but removed model credential cleanup failed: %v", err)
		}
	}
	if in.Settings.AccessibilityHostPort > 0 {
		portFile := filepath.Join(filepath.Dir(SettingsPath(a.dataPath)), "host-port")
		if err := os.WriteFile(portFile, []byte(fmt.Sprintf("%d\n", in.Settings.AccessibilityHostPort)), 0600); err != nil {
			fail(w, 500, err)
			return
		}
	}
	if a.settings.UserPasswordHash != in.Settings.UserPasswordHash {
		a.lan.revoke()
	}
	assistantApprovalChanged := a.settings.AssistantAutoReview != in.Settings.AssistantAutoReview
	a.settings = in.Settings
	if sandboxMode(a.settings.SandboxMode) == "read-only" {
		a.revokeNativeEditorsLocked()
	}
	if assistantApprovalChanged {
		a.refreshAssistantReviewsLocked()
	}
	// #30：VoiceAssistantName 变更后，小秘系统会话标题跟随
	for _, sess := range a.sessions {
		if sess.Kind == assistantSessionKind {
			a.syncAssistantTitleLocked(sess)
			break
		}
	}
	jsonOut(w, 200, map[string]bool{"ok": true})
}
