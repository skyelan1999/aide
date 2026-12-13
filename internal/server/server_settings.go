package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// normalizeModels 校验并补全模型列表（LIM-25）；返回错误时列表不被采纳。
func normalizeModels(models []ModelRef) ([]ModelRef, error) {
	if len(models) > maxModels {
		return nil, fmt.Errorf("模型最多 %d 个", maxModels)
	}
	seen := map[string]bool{}
	out := make([]ModelRef, 0, len(models))
	for _, m := range models {
		m.ID = strings.TrimSpace(m.ID)
		switch m.VoiceAPI {
		case "", "openai-realtime", "openai-speech", "qwen-tts", "qwen-realtime", "mimo-tts":
		default:
			return nil, errors.New("不支持的语音接口类型")
		}

		if m.ID == "" || len(m.ID) > 64 {
			return nil, errors.New("模型 id 不能为空且最长 64 字符")
		}
		if seen[m.ID] {
			return nil, fmt.Errorf("模型 id %s 重复", m.ID)
		}
		seen[m.ID] = true
		m.ProviderID = strings.TrimSpace(m.ProviderID)
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			m.Name = m.ID
		}
		if len([]rune(m.Name)) > 32 {
			return nil, fmt.Errorf("模型名称 %q 最长 32 个字符", m.Name)
		}
		if m.ContextWindow == 0 {
			m.ContextWindow = defaultContextWindow
		}
		if m.ContextWindow < 1024 || m.ContextWindow > 2097152 {
			return nil, fmt.Errorf("模型 %s 的上下文窗口须在 1024–2097152 之间", m.ID)
		}
		if len(m.Capabilities) > 16 {
			return nil, fmt.Errorf("模型 %s 的能力项过多", m.ID)
		}
		if len(m.Capabilities) > 0 {
			clean := make(map[string]string, len(m.Capabilities))
			for capability, status := range m.Capabilities {
				capability = strings.TrimSpace(capability)
				if capability == "" || len(capability) > 40 {
					return nil, fmt.Errorf("模型 %s 的能力名称无效", m.ID)
				}
				if _, duplicate := clean[capability]; duplicate {
					return nil, fmt.Errorf("模型 %s 的能力名称重复: %s", m.ID, capability)
				}
				switch status {
				case "supported", "unsupported", "unknown":
				default:
					return nil, fmt.Errorf("模型 %s 的能力 %s 状态无效", m.ID, capability)
				}
				clean[capability] = status
			}
			m.Capabilities = clean
		}
		m.CapabilitiesSource = strings.TrimSpace(m.CapabilitiesSource)
		if len(m.CapabilitiesSource) > 120 {
			return nil, fmt.Errorf("模型 %s 的能力来源过长", m.ID)
		}
		m.CapabilitiesChecked = strings.TrimSpace(m.CapabilitiesChecked)
		if len(m.CapabilitiesChecked) > 40 {
			return nil, fmt.Errorf("模型 %s 的能力核验时间无效", m.ID)
		}
		out = append(out, m)
	}
	return out, nil
}

func normalizeModelProviders(providers []ModelProvider) ([]ModelProvider, error) {
	if len(providers) == 0 || len(providers) > maxModelProviders {
		return nil, fmt.Errorf("提供商数量须在 1–%d 个之间", maxModelProviders)
	}
	seenProviders := map[string]bool{}
	out := make([]ModelProvider, 0, len(providers))
	for _, p := range providers {
		p.ID = strings.TrimSpace(p.ID)
		if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`).MatchString(p.ID) || seenProviders[p.ID] {
			return nil, errors.New("提供商标识无效或重复")
		}
		seenProviders[p.ID] = true
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" || len([]rune(p.Name)) > 48 {
			return nil, errors.New("提供商名称不能为空且最长 48 个字符")
		}
		p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
		u, err := url.Parse(p.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("提供商 %s 的 API 地址无效", p.Name)
		}
		p.Protocol = strings.ToLower(strings.TrimSpace(p.Protocol))
		if p.Protocol == "" {
			p.Protocol = "openai-compatible"
		}
		if p.Protocol != "openai-compatible" && p.Protocol != providerProtocolGemini {
			return nil, fmt.Errorf("提供商 %s 使用了不支持的 API 协议", p.Name)
		}
		if p.ReasoningEffortFormat != "" && p.ReasoningEffortFormat != "openai" && p.ReasoningEffortFormat != "codex-bridge" {
			return nil, fmt.Errorf("提供商 %s 使用了不支持的推理强度格式", p.Name)
		}
		switch p.KVCacheEngine {
		case "", "off", "openai", "llamacpp", "vllm":
		default:
			return nil, fmt.Errorf("提供商 %s 使用了不支持的 KV Cache 适配器", p.Name)
		}
		if len(p.Keys) > maxProviderKeys {
			return nil, fmt.Errorf("提供商 %s 最多保存 %d 个密钥", p.Name, maxProviderKeys)
		}
		seenKeys := map[string]bool{}
		for i := range p.Keys {
			p.Keys[i].ID = strings.TrimSpace(p.Keys[i].ID)
			p.Keys[i].Label = strings.TrimSpace(p.Keys[i].Label)
			if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`).MatchString(p.Keys[i].ID) || seenKeys[p.Keys[i].ID] {
				return nil, fmt.Errorf("提供商 %s 的密钥标识无效或重复", p.Name)
			}
			if p.Keys[i].Label == "" || len([]rune(p.Keys[i].Label)) > 48 {
				return nil, fmt.Errorf("提供商 %s 的密钥名称不能为空且最长 48 个字符", p.Name)
			}
			seenKeys[p.Keys[i].ID] = true
		}
		if p.ActiveKeyID != "" && !seenKeys[p.ActiveKeyID] {
			return nil, fmt.Errorf("提供商 %s 的当前密钥不存在", p.Name)
		}
		if p.ActiveKeyID == "" && len(p.Keys) > 0 {
			p.ActiveKeyID = p.Keys[0].ID
		}
		out = append(out, p)
	}
	return out, nil
}

// defaultSettings 返回当前版本的完整默认 Settings。
// New() 启动加载与 importConfigBackup 跨版本导入共用同一份默认底，
// 保证"旧备份缺失字段自动补当前默认"与"首次安装默认"完全一致。
// 注意：敏感字段（APIKey/TTSAPIKey/UserPasswordHash/PersonaCiphers/DebugTokenHash）
// 一律留空，由环境变量、持久化文件或用户显式导入决定，绝不在此处预置。
func defaultSettings() Settings {
	return Settings{
		BaseURL:            "https://api.deepseek.com",
		SandboxMode:        "workspace-write",
		ToolMaxRounds:      60, // 工具循环最大轮次
		ShellTimeout:       60, // run_shell 超时秒数（上限 300）
		LockTimeoutSec:     0,  // 0 = 不锁屏
		ReasoningEffort:    "auto",
		VoiceAssistantName: "小秘",
		VoiceReplyGender:   "female",
		ActivePersona:      personaAide,
		TTSProvider:        "auto",
		TTSRate:            1.0,
		DebugAccessEnabled: false,
		KVCache:            defaultKVCacheSettings(),
	}
}

// validateSettings 对从外部（备份）读入的关键数值/枚举做合法性校验，非法值回落当前版本默认。
// 缺失字段补默认已由"默认底 + Unmarshal 覆盖"完成；这里只兜底"显式给出但越界/非法"的值。
func validateSettings(s *Settings) {
	if s.ToolMaxRounds <= 0 || s.ToolMaxRounds > toolMaxRoundsLimit {
		s.ToolMaxRounds = 60
	}
	if s.ShellTimeout <= 0 || s.ShellTimeout > 300 {
		s.ShellTimeout = 60
	}
	if s.RemoteAccessEnabled && s.UserPasswordHash == "" {
		s.RemoteAccessEnabled = false
	}
	if s.RemoteAccessEnabled && s.LockTimeoutSec <= 0 {
		s.LockTimeoutSec = 300
	}
	if apps, err := normalizeComputerControlApps(s.ComputerControlAllowedApps); err == nil {
		s.ComputerControlAllowedApps = apps
	} else {
		s.ComputerControlEnabled = false
		s.ComputerControlAllowedApps = nil
	}
	if s.LockTimeoutSec < 0 {
		s.LockTimeoutSec = 0
	}
	switch s.SandboxMode {
	case "read-only", "workspace-write", "danger-full-access":
	default:
		s.SandboxMode = "workspace-write"
	}
	// #41：小秘发送调度枚举合法性回退（非法值一律保守排队）
	switch s.VoiceDefaultSendMode {
	case "insert":
	default:
		s.VoiceDefaultSendMode = "queue"
	}
	switch s.VoiceInsertSensitivity {
	case "normal", "aggressive":
	default:
		s.VoiceInsertSensitivity = "conservative"
	}
	normalizeKVCacheDefaults(&s.KVCache)
}

// normalizeLoadedSettings 把从磁盘或备份读入的 Settings 收敛到运行态一致：
// 旧格式迁移 → 文案/人格默认 → 合法性回退 → 模型列表归一化 → ActiveModel/Model 同步。
// New()（启动加载）与 importConfigBackup（导入）共用，
// 确保"导入后无需重启即生效"且与"重启后状态"完全一致。
func normalizeLoadedSettings(s *Settings) error {
	// 旧格式迁移：单 model 字段 → 模型列表 + 当前模型（FR-67 / D1）
	if len(s.Models) == 0 && s.Model != "" {
		s.Models = []ModelRef{{ID: s.Model, Name: s.Model, ContextWindow: defaultContextWindow}}
		s.ActiveModel = s.Model
	}
	if s.ActiveModel == "" {
		s.ActiveModel = s.Model
	}
	// Old single-endpoint installations become the built-in default provider.
	if len(s.ModelProviders) == 0 {
		s.ModelProviders = []ModelProvider{{ID: "default", Name: "DeepSeek / 自定义", BaseURL: s.BaseURL, Protocol: "openai-compatible", Keys: []ModelProviderKey{{ID: "legacy", Label: "API Key"}}, ActiveKeyID: "legacy"}}
	}
	for i := range s.Models {
		if s.Models[i].ProviderID == "" {
			s.Models[i].ProviderID = "default"
		}
	}
	if s.VoiceAssistantName == "" {
		s.VoiceAssistantName = "小秘"
	}
	// 兼容旧版单人格：把旧 PersonaCipher 迁移为 aide 人格的自定义性格密文
	if s.PersonaCipher != "" && s.PersonaCiphers == nil {
		s.PersonaCiphers = map[string]string{personaAide: s.PersonaCipher}
	}
	if s.VoiceReplyGender == "" {
		s.VoiceReplyGender = "female"
	}
	// 关键数值/枚举合法性回退（非法值回落当前版本默认）
	validateSettings(s)
	// 模型列表归一化（含每模型上下文窗口 1024–2097152 校验、0→默认 65536）
	if s.Models != nil {
		normalized, err := normalizeModels(s.Models)
		if err != nil {
			return err
		}
		s.Models = normalized
	}
	if len(s.ModelProviders) > 0 {
		providers, err := normalizeModelProviders(s.ModelProviders)
		if err != nil {
			return err
		}
		s.ModelProviders = providers
	}
	if s.ActiveModel == "" && len(s.Models) > 0 {
		s.ActiveModel = s.Models[0].ID
		s.Model = s.ActiveModel
	}
	for _, model := range s.Models {
		if model.ID != s.ActiveModel {
			continue
		}
		for _, provider := range s.ModelProviders {
			if provider.ID == model.ProviderID {
				s.BaseURL = provider.BaseURL
			}
		}
	}
	return nil
}

type ToolCall struct {
	ID             string `json:"id,omitempty"`
	Type           string `json:"type,omitempty"`
	ProviderCallID string `json:"providerCallId,omitempty"`
	Function       struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type Message struct {
	DeepSeekReasoning   *deepSeekReasoning `json:"deepSeekReasoning,omitempty"`   // Local continuation state; only the matching official model receives it.
	ContextOpaqueReason string             `json:"contextOpaqueReason,omitempty"` // Host-only provenance limitation; stripped at provider boundary.
	ResponseItems       []json.RawMessage  `json:"responseItems,omitempty"`       // Stateless OpenAI reasoning/tool continuation; never sent to Chat Completions.
	ResponseModel       string             `json:"responseModel,omitempty"`
	CreatedAt           string             `json:"createdAt,omitempty"`   // Local message time; stripped at provider boundary.
	SourceRunID         string             `json:"sourceRunId,omitempty"` // Local conversation provenance; stripped at provider boundary.
	Role                string             `json:"role"`
	Content             string             `json:"content"`
	Type                string             `json:"type,omitempty"` // #62：消息类型区分；空=普通聊天。voice-in=语音听到；voice-note=小蜜决策/转交说明；voice-ask=小蜜追问
	ReminderID          string             `json:"reminderId,omitempty"`
	Images              []MessageImage     `json:"-"` // #63 扩展：多模态图片，仅 outgoing 首轮用户消息附带，不持久化/不进 UI
	ToolCalls           []ToolCall         `json:"tool_calls,omitempty"`
	ToolCallID          string             `json:"tool_call_id,omitempty"`
}
type Session struct {
	ExecutionEvidence      *CandidateEvidence     `json:"executionEvidence,omitempty"` // Host-owned conservative provenance; never sent as model content.
	historyDeferred        bool                   // catalogue only: never persist this partial object
	Impacts                []ChangeImpact         `json:"impacts,omitempty"`
	AssistantResultNotices map[string]string      `json:"assistantResultNotices,omitempty"` // Persisted executor-event receipts, local only.
	ModelSelectionRevision uint64                 `json:"modelSelectionRevision,omitempty"`
	ModelSelection         *SessionModelSelection `json:"modelSelection,omitempty"`
	GitBaseline            *SessionGitBaseline    `json:"gitBaseline,omitempty"`
	ID                     string                 `json:"id"`
	Title                  string                 `json:"title"`
	TitleSource            string                 `json:"titleSource,omitempty"`
	Preview                string                 `json:"preview,omitempty"` // List-only recent user prompt; populated on catalogue/list views.
	Created                string                 `json:"created"`
	Messages               []Message              `json:"messages"`
	Runs                   []*Task                `json:"runs"`
	MCPDraftWorkspace      string                 `json:"mcpDraftWorkspace,omitempty"`
	PendingPrompt          string                 `json:"pendingPrompt,omitempty"`     // 会话任务未能自动启动时保留的待发送草稿
	Compact                string                 `json:"compact,omitempty"`           // 压缩摘要（compaction）
	CompactedMessages      int                    `json:"compactedMessages,omitempty"` // 已折叠消息数
	CompactedAt            string                 `json:"compactedAt,omitempty"`
	LastCompaction         *CompactionReceipt     `json:"lastCompaction,omitempty"`
	Pinned                 bool                   `json:"pinned,omitempty"`   // 置顶：列表排序优先（活动排序不会把置顶顶下去）
	Archived               bool                   `json:"archived,omitempty"` // 归档：默认列表隐藏
	Deleted                bool                   `json:"deleted,omitempty"`  // 删除墓碑：save/加载跳过，防写盘复活
	Updated                string                 `json:"updated,omitempty"`  // 最近活动时间：完成/跟进按时间置顶
	Checked                bool                   `json:"checked,omitempty"`  // 已完成高亮（蓝点+加粗）是否已被用户查看；新完成时复位
	ParentID               string                 `json:"parentId,omitempty"` // 子会话：指向主会话 ID
	ForkedFromSessionID    string                 `json:"forkedFromSessionId,omitempty"`
	ForkPoint              string                 `json:"forkPoint,omitempty"`
	AutoArchived           bool                   `json:"autoArchived,omitempty"`        // 子会话完成后自动归档
	Number                 int                    `json:"number,omitempty"`              // 会话编号 #N：单调递增、删除不复用
	Kind                   string                 `json:"kind,omitempty"`                // 空=普通会话；"assistant"=小秘系统会话（永久置顶、密码进入）
	FollowedByAssistant    bool                   `json:"followedByAssistant,omitempty"` // 小秘已标记跟进：该会话有更新时提醒
	FollowNote             string                 `json:"followNote,omitempty"`          // 小秘跟进备注
	Plan                   []PlanItem             `json:"plan,omitempty"`                // 会话级任务与规划：用户自然语言任务 + aide 拆解步骤
	Feedback               []FeedbackItem         `json:"feedback,omitempty"`            // 原生结构化反馈；仅本地保存，可汇总
	PlanClosed             []string               `json:"planClosed,omitempty"`          // 已关闭的 aide 步骤键（runId:step），不删除记录
	ApprovalMode           string                 `json:"approvalMode,omitempty"`        // 仅当前会话：assisted_auto / full_auto / assisted_reject / reject_all

	// Keep the trial boundary after unbinding and server restarts.
	TerminalBenchBridgeRequired bool `json:"terminalBenchBridgeRequired,omitempty"`
}

// sessionHistoryView adds pagination metadata to the regular Session JSON shape.
// The underlying persistent session remains untouched.
type sessionHistoryView struct {
	*Session
	RunsTotal        int             `json:"runsTotal"`
	RunningRuns      int             `json:"runningRuns"`
	MessagesTotal    int             `json:"messagesTotal"`
	HasOlder         bool            `json:"hasOlder"`
	SessionUsage     TokenUsage      `json:"sessionUsage"`
	SyncRevision     string          `json:"syncRevision,omitempty"`
	RunRevisions     []sessionRunRev `json:"runRevisions,omitempty"`
	MessageRevisions []string        `json:"messageRevisions,omitempty"`
	SyncView         bool            `json:"syncView,omitempty"`
	PartialRuns      bool            `json:"partialRuns,omitempty"`
}
