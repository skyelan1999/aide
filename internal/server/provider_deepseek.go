package server

import (
	"net/url"
	"strings"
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
	switch cfg.Model {
	case "deepseek-flash", "deepseek-v4-flash", "deepseek-v4-flash-vision-exp":
		return "flash"
	case "deepseek-v4-pro":
		return "pro"
	}
	return ""
}

type deepSeekReasoning struct {
	Model string `json:"model"`
	Text  string `json:"text"`
}

func deepSeekThinking(cfg Settings) bool {
	return deepSeekChatFamily(cfg) != "" && cfg.ReasoningEffort != "off" &&
		modelCapabilityStatus(cfg, "reasoning") != "unsupported"
}

func adaptDeepSeekChatBody(cfg Settings, messages []Message, body map[string]any) {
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
	switch cfg.ReasoningEffort {
	case "minimal", "low":
		body["reasoning_effort"] = "low"
	case "medium", "high", "xhigh":
		body["reasoning_effort"] = "high"
	case "max", "ultra":
		body["reasoning_effort"] = "max"
	}
	delete(body, "temperature")
	delete(body, "frequency_penalty")
	delete(body, "presence_penalty")
	if family == "pro" {
		delete(body, "top_p")
	} else if top, ok := body["top_p"].(float64); ok && top < 0.95 {
		body["top_p"] = 0.95
	}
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
