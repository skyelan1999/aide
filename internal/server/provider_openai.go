package server

import (
	"aide/internal/modelcaps"
	"net/url"
	"strings"
)

// Match the endpoint, not an editable display name or an OpenAI-compatible protocol.
func isOpenAIEndpoint(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	return err == nil && strings.EqualFold(u.Hostname(), "api.openai.com")
}

// providerUsesOpenAIReasoningEffort is an explicit opt-in for compatible
// endpoints such as Codex Bridge. Unknown providers keep their legacy wire
// format unless the provider owner declares support in model settings.
func providerUsesOpenAIReasoningEffort(cfg Settings) bool {
	return providerReasoningEffortFormat(cfg) != ""
}

func providerReasoningEffortFormat(cfg Settings) string {
	providerID := "default"
	for _, model := range cfg.Models {
		if model.ID == cfg.Model {
			if model.ProviderID != "" {
				providerID = model.ProviderID
			}
			break
		}
	}
	for i := range cfg.ModelProviders {
		if cfg.ModelProviders[i].ID == providerID {
			return cfg.ModelProviders[i].ReasoningEffortFormat
		}
	}
	return ""
}

// These are application choices. Endpoint-specific wire format maps off to the
// value that endpoint understands; only documented families expose xhigh/max
// unless a provider explicitly opts into the OpenAI reasoning format.
func modelReasoningEfforts(cfg Settings) []string {
	if modelCapabilityStatus(cfg, "reasoning") == "unsupported" {
		return []string{"auto"}
	}
	if deepSeekChatFamily(cfg) != "" || tokenPlanDeepSeekFlash(cfg) || arkDeepSeekFlash(cfg) {
		return []string{"auto", "off", "low", "high", "max"}
	}
	if providerUsesOpenAIReasoningEffort(cfg) {
		return []string{"auto", "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	}
	if isOpenAIEndpoint(cfg.BaseURL) {
		if modelcaps.OpenAIRequiresReasoning(cfg.Model) {
			return []string{"auto", "low", "medium", "high", "xhigh", "max"}
		}
		if efforts := modelcaps.OpenAIExtendedEfforts(cfg.Model); efforts != nil {
			return efforts
		}
		if !modelcaps.OpenAIReasoningModel(cfg.Model) && modelCapabilityStatus(cfg, "reasoning") != "supported" {
			return []string{"auto"}
		}
	}
	return []string{"auto", "off", "low", "medium", "high"}
}

func adaptedReasoningEffort(cfg Settings, effort string) string {
	if deepSeekChatFamily(cfg) != "" || tokenPlanDeepSeekFlash(cfg) || arkDeepSeekFlash(cfg) {
		switch effort {
		case "minimal":
			effort = "low"
		case "medium", "xhigh":
			effort = "high"
		case "ultra":
			effort = "max"
		}
	}
	for _, option := range modelReasoningEfforts(cfg) {
		if option == effort {
			return effort
		}
	}
	return "auto"
}
