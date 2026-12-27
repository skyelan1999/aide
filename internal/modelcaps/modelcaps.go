// Package modelcaps holds the single table of known model capabilities used by
// the provider adapters. A new model should be a table edit here, not another
// prefix check in a transport file.
package modelcaps

import "strings"

// OpenAI reasoning-capable families (exact id, "-suffix" or ".suffix").
var openAIReasoningFamilies = []string{"o1", "o3", "o4", "gpt-5", "gpt-6"}

// OpenAI families that always reason; "off" is not a valid effort for them.
var openAIRequiredReasoningFamilies = []string{"gpt-6.1-sol", "gpt-6-astra"}

// OpenAI families that expose the wider effort list including "off".
var openAIExtendedEffortFamilies = []string{"gpt-6-sol", "gpt-6-luna"}

// Qwen chat models that accept image input through the modern vision path.
var qwenModernVisionFamilies = []string{
	"qwen3.8-max", "qwen3.8-flash", "qwen3.7-plus", "qwen3.7-flash",
	"qwen3.6-plus", "qwen3.6-flash", "qwen3.5-plus", "qwen3.5-flash",
	"qwen3.8-omni", "qwen3.5-omni", "qwen3-omni",
}

// Qwen omni families served by the realtime transport when the id also carries
// a "realtime" marker.
var qwenRealtimeFamilies = []string{"qwen3.8-omni-", "qwen3.5-omni-", "qwen3-omni-"}

// Qwen omni families (non-realtime) that stream audio input through Chat
// Completions. Same set as qwenRealtimeFamilies, minus the realtime marker.
var qwenOmniFamilies = []string{"qwen3.8-omni-", "qwen3.5-omni-", "qwen3-omni-"}

// DeepSeek Chat API families keyed by model id (endpoint checks stay in the
// provider adapter).
var deepSeekChatFamilies = map[string]string{
	"deepseek-flash":               "flash",
	"deepseek-v4-flash":            "flash",
	"deepseek-v4-flash-vision-exp": "flash",
	"deepseek-v4-pro":              "pro",
}

// normalize lowercases and trims a model id once for every table lookup.
func normalize(model string) string { return strings.ToLower(strings.TrimSpace(model)) }

// hasFamily reports whether model is exactly one of families or carries the
// family as a dash/dot suffix boundary.
func hasFamily(model string, families []string, dot bool) bool {
	for _, family := range families {
		if model == family || strings.HasPrefix(model, family+"-") {
			return true
		}
		if dot && strings.HasPrefix(model, family+".") {
			return true
		}
	}
	return false
}

// OpenAIReasoningModel reports whether the model id belongs to an OpenAI
// reasoning family (o-series, gpt-5, gpt-6).
func OpenAIReasoningModel(model string) bool {
	return hasFamily(normalize(model), openAIReasoningFamilies, true)
}

// OpenAIRequiresReasoning reports whether "off" must not be sent: these models
// always reason, so callers fall back to their lowest supported effort.
func OpenAIRequiresReasoning(model string) bool {
	return hasFamily(normalize(model), openAIRequiredReasoningFamilies, false)
}

// OpenAIExtendedEfforts returns the effort list for families that allow "off",
// or nil when the model is not one of them.
func OpenAIExtendedEfforts(model string) []string {
	if hasFamily(normalize(model), openAIExtendedEffortFamilies, false) {
		return []string{"auto", "off", "low", "medium", "high", "xhigh", "max"}
	}
	return nil
}

// QwenModernVision reports whether the model accepts image input through the
// modern Qwen vision path.
func QwenModernVision(model string) bool {
	return hasFamily(normalize(model), qwenModernVisionFamilies, false)
}

// QwenRealtime reports whether an omni model is served by the realtime
// transport (the id carries both an omni family and a "realtime" marker).
func QwenRealtime(model string) bool {
	m := normalize(model)
	for _, family := range qwenRealtimeFamilies {
		if strings.HasPrefix(m, family) && strings.Contains(m, "realtime") {
			return true
		}
	}
	return false
}

// QwenOmni reports whether a non-realtime Qwen omni model accepts audio/video
// chat input through the streaming path.
func QwenOmni(model string) bool {
	m := normalize(model)
	for _, family := range qwenOmniFamilies {
		if strings.HasPrefix(m, family) {
			return true
		}
	}
	return false
}

// DeepSeekChatFamily returns "flash"/"pro" for DeepSeek Chat API model ids and
// "" for anything else.
func DeepSeekChatFamily(model string) string {
	return deepSeekChatFamilies[normalize(model)]
}

// TokenPlanDeepSeekFlash identifies the snapshots served by Bailian Token Plan.
// These are not model IDs for DeepSeek's own Chat Completions endpoint.
func TokenPlanDeepSeekFlash(model string) bool {
	switch normalize(model) {
	case "deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-1214":
		return true
	}
	return false
}

// QwenImage reports whether the model is served by the synchronous Qwen Images
// API rather than Chat Completions.
func QwenImage(model string) bool {
	m := normalize(model)
	return m == "qwen-image-3.0" || strings.HasPrefix(m, "qwen-image-3.0-") || strings.HasPrefix(m, "qwen-image-2.1-")
}
