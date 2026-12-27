package server

import (
	"net/url"
	"strings"

	"aide/internal/modelcaps"
)

// The pricing/credential plugin does not own the transport. Keep protocol
// normalization scoped to exact official Chat Completions models and URL.
func deepSeekChatFamily(cfg Settings) string {
	if usesGemini(cfg) {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "api.deepseek.com") ||
		u.User != nil || (u.Port() != "" && u.Port() != "443") || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	if p := strings.TrimRight(u.EscapedPath(), "/"); p != "" && p != "/v1" {
		return ""
	}
	return modelcaps.DeepSeekChatFamily(cfg.Model)
}

type deepSeekReasoning struct {
	Model string `json:"model"`
	Text  string `json:"text"`
}

func tokenPlanDeepSeekFlash(cfg Settings) bool {
	if usesGemini(cfg) || !modelcaps.TokenPlanDeepSeekFlash(cfg.Model) {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	return err == nil && u.Scheme == "https" && u.User == nil &&
		strings.EqualFold(u.Hostname(), "token-plan.cn-beijing.maas.aliyuncs.com") &&
		(u.Port() == "" || u.Port() == "443") && u.RawQuery == "" && u.Fragment == "" &&
		strings.TrimRight(u.EscapedPath(), "/") == "/compatible-mode/v1"
}

// Ark uses dated IDs distinct from DeepSeek and Token Plan. Never send
// model continuation data to a generic proxy that reuses an Ark model name.
func arkDeepSeekFlash(cfg Settings) bool {
	switch strings.ToLower(strings.TrimSpace(cfg.Model)) {
	case volcengineDeepSeekFlashModel, "deepseek-v4-1-flash-261214", "deepseek-v4-1-flash-economy-261214":
		return !usesGemini(cfg) && isVolcengineArkEndpoint(cfg.BaseURL)
	}
	return false
}

func deepSeekThinking(cfg Settings) bool {
	return (deepSeekChatFamily(cfg) != "" || arkDeepSeekFlash(cfg)) && cfg.ReasoningEffort != "off" &&
		modelCapabilityStatus(cfg, "reasoning") != "unsupported"
}

func adaptDeepSeekChatBody(cfg Settings, messages []Message, body map[string]any) {
	if tokenPlanDeepSeekFlash(cfg) {
		// Bailian Chat Completions uses enable_thinking, not the native
		// DeepSeek thinking object. Do not forward native reasoning history.
		delete(body, "thinking")
		delete(body, "reasoning_effort")
		if modelCapabilityStatus(cfg, "reasoning") == "unsupported" {
			return
		}
		switch effort := adaptedReasoningEffort(cfg, cfg.ReasoningEffort); effort {
		case "off":
			body["enable_thinking"] = false
		case "low", "high", "max":
			body["enable_thinking"], body["reasoning_effort"] = true, effort
		}
		return
	}
	if arkDeepSeekFlash(cfg) {
		delete(body, "reasoning_effort")
		delete(body, "thinking")
		if modelCapabilityStatus(cfg, "reasoning") == "unsupported" {
			return
		}
		if cfg.ReasoningEffort == "off" {
			body["thinking"] = map[string]string{"type": "disabled"}
			return
		}
		body["thinking"] = map[string]string{"type": "enabled"}
		if effort := adaptedReasoningEffort(cfg, cfg.ReasoningEffort); effort != "auto" {
			body["reasoning_effort"] = effort
		}
		attachDeepSeekReasoning(cfg, messages, body)
		return
	}
	family := deepSeekChatFamily(cfg)
	if family == "" {
		return
	}
	delete(body, "reasoning_effort")
	if !deepSeekThinking(cfg) {
		body["thinking"] = map[string]string{"type": "disabled"}
		if family == "flash" {
			delete(body, "top_p")
		} else if top, ok := body["top_p"].(float64); ok && top <= 0 {
			delete(body, "top_p")
		}
		return
	}
	// Auto deliberately leaves the upstream default effort intact.
	body["thinking"] = map[string]string{"type": "enabled"}
	if effort := adaptedReasoningEffort(cfg, cfg.ReasoningEffort); effort != "auto" {
		body["reasoning_effort"] = effort
	}
	delete(body, "temperature")
	delete(body, "frequency_penalty")
	delete(body, "presence_penalty")
	if family == "pro" {
		delete(body, "top_p")
	} else if top, ok := body["top_p"].(float64); ok && top < 0.95 {
		body["top_p"] = 0.95
	}
	attachDeepSeekReasoning(cfg, messages, body)
}

func attachDeepSeekReasoning(cfg Settings, messages []Message, body map[string]any) {
	if body["tools"] == nil {
		return
	}
	out := body["messages"].([]any)
	for i, m := range messages {
		if m.Role != "assistant" {
			continue
		}
		var reason string
		if deepSeekReasoningMatches(cfg, m) {
			reason = m.DeepSeekReasoning.Text
		}
		// Missing legacy or synthetic reasoning is represented as empty,
		// never copied from a different model or reconstructed from UI text.
		if plain, ok := out[i].(Message); ok {
			out[i] = struct {
				Message
				ReasoningContent string `json:"reasoning_content"`
			}{plain, reason}
		} else if multimodal, ok := out[i].(map[string]any); ok {
			multimodal["reasoning_content"] = reason
		}
	}
}

func captureDeepSeekReasoning(cfg Settings, usage *TokenUsage, reason string) {
	if deepSeekThinking(cfg) && reason != "" {
		usage.deepSeekReasoning = &deepSeekReasoning{Model: cfg.Model, Text: reason}
		usage.ReasoningKnown, usage.Reasoning = true, true
	}
}

func finalDeepSeekReasoning(chain []Message, answer string) *deepSeekReasoning {
	if len(chain) == 0 {
		return nil
	}
	last := chain[len(chain)-1]
	if last.Role == "assistant" && last.Content == answer && len(last.ToolCalls) == 0 {
		return last.DeepSeekReasoning
	}
	return nil
}

func deepSeekReasoningMatches(cfg Settings, m Message) bool {
	return m.Role == "assistant" && m.DeepSeekReasoning != nil && m.DeepSeekReasoning.Model == cfg.Model
}

func deepSeekReasoningTokens(reason *deepSeekReasoning) int {
	if reason == nil || reason.Text == "" {
		return 0
	}
	return estimateContextTextTokens(utf16CodeUnits(reason.Text)) + contextContentBlockOverhead
}

func deepSeekReplaysReasoning(cfg Settings, tools []any) bool {
	return deepSeekThinking(cfg) && len(tools) > 0 && modelCapabilityStatus(cfg, "tool_calls") != "unsupported"
}

func estimateProviderRequestPromptTokens(cfg Settings, messages []Message, tools []any) int {
	tokens := estimateProviderPromptTokens(messages, tools)
	if !deepSeekReplaysReasoning(cfg, tools) {
		return tokens
	}
	for _, m := range messages {
		if deepSeekReasoningMatches(cfg, m) {
			tokens += deepSeekReasoningTokens(m.DeepSeekReasoning)
		}
	}
	return tokens
}
