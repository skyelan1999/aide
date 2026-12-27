package modelcaps

import (
	"reflect"
	"testing"
)

func TestOpenAIReasoningModel(t *testing.T) {
	yes := []string{"o1", "o3-mini", "o4-preview", "gpt-5", "gpt-5.1-codex", "GPT-6", "gpt-6.1-sol"}
	no := []string{"", "gpt-4o", "gpt-6x", "o1x", "qwen3.8-max", "gpt"}
	for _, m := range yes {
		if !OpenAIReasoningModel(m) {
			t.Errorf("OpenAIReasoningModel(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if OpenAIReasoningModel(m) {
			t.Errorf("OpenAIReasoningModel(%q) = true, want false", m)
		}
	}
}

func TestOpenAIRequiresReasoning(t *testing.T) {
	yes := []string{"gpt-6.1-sol", "gpt-6-astra", "gpt-6-astra-2026-01"}
	no := []string{"", "gpt-6", "gpt-6-sol", "gpt-6-astra2"}
	for _, m := range yes {
		if !OpenAIRequiresReasoning(m) {
			t.Errorf("OpenAIRequiresReasoning(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if OpenAIRequiresReasoning(m) {
			t.Errorf("OpenAIRequiresReasoning(%q) = true, want false", m)
		}
	}
}

func TestOpenAIExtendedEfforts(t *testing.T) {
	want := []string{"auto", "off", "low", "medium", "high", "xhigh", "max"}
	for _, m := range []string{"gpt-6-sol", "gpt-6-luna", "GPT-6-LUNA-1"} {
		if got := OpenAIExtendedEfforts(m); !reflect.DeepEqual(got, want) {
			t.Errorf("OpenAIExtendedEfforts(%q) = %v, want %v", m, got, want)
		}
	}
	for _, m := range []string{"", "gpt-6", "gpt-6.1-sol", "qwen3.8-max"} {
		if got := OpenAIExtendedEfforts(m); got != nil {
			t.Errorf("OpenAIExtendedEfforts(%q) = %v, want nil", m, got)
		}
	}
}

func TestQwenModernVision(t *testing.T) {
	yes := []string{"qwen3.8-max", "qwen3.5-flash-2026", "qwen3-omni-plus", "QWEN3.8-OMNI"}
	no := []string{"", "qwen3.8-maxx", "qwen3.5", "qwen-image-3.0"}
	for _, m := range yes {
		if !QwenModernVision(m) {
			t.Errorf("QwenModernVision(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if QwenModernVision(m) {
			t.Errorf("QwenModernVision(%q) = true, want false", m)
		}
	}
}

func TestQwenRealtime(t *testing.T) {
	yes := []string{"qwen3.8-omni-realtime-plus", "qwen3.5-omni-flash-realtime", "qwen3-omni-realtime"}
	no := []string{"", "qwen3.8-omni-plus", "qwen-audio-3.1-realtime-plus"}
	for _, m := range yes {
		if !QwenRealtime(m) {
			t.Errorf("QwenRealtime(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if QwenRealtime(m) {
			t.Errorf("QwenRealtime(%q) = true, want false", m)
		}
	}
}

func TestQwenImage(t *testing.T) {
	yes := []string{"qwen-image-3.0", "qwen-image-3.0-plus", "qwen-image-2.1-turbo"}
	no := []string{"", "qwen-image-3", "qwen-image-3.05", "qwen3.8-max"}
	for _, m := range yes {
		if !QwenImage(m) {
			t.Errorf("QwenImage(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if QwenImage(m) {
			t.Errorf("QwenImage(%q) = true, want false", m)
		}
	}
}

func TestQwenOmni(t *testing.T) {
	yes := []string{"qwen3.8-omni-plus", "qwen3.5-omni-flash", "qwen3-omni-turbo", "QWEN3.5-OMNI-FLASH"}
	no := []string{"", "qwen3.8-max", "qwen-omni-plus", "qwen3.8-omni"}
	for _, m := range yes {
		if !QwenOmni(m) {
			t.Errorf("QwenOmni(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if QwenOmni(m) {
			t.Errorf("QwenOmni(%q) = true, want false", m)
		}
	}
}

func TestDeepSeekChatFamily(t *testing.T) {
	cases := map[string]string{
		"deepseek-flash":               "flash",
		"deepseek-v4-flash":            "flash",
		"deepseek-v4-flash-vision-exp": "flash",
		"deepseek-v4-pro":              "pro",
		"DeepSeek-V4-Pro":              "pro",
		"deepseek-chat":                "",
		"deepseek-v4":                  "",
		"":                             "",
	}
	for m, want := range cases {
		if got := DeepSeekChatFamily(m); got != want {
			t.Errorf("DeepSeekChatFamily(%q) = %q, want %q", m, got, want)
		}
	}
}

func TestTokenPlanDeepSeekFlashExactIDs(t *testing.T) {
	for _, id := range []string{"deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-1214"} {
		if !TokenPlanDeepSeekFlash(id) || DeepSeekChatFamily(id) != "" {
			t.Errorf("expected Token Plan only for %s", id)
		}
	}
	for _, id := range []string{"deepseek-flash", "deepseek-v4.1-flash-1214-preview", "other/deepseek-v4.1-flash-1017"} {
		if TokenPlanDeepSeekFlash(id) {
			t.Errorf("unrecognized alias %s", id)
		}
	}
}
