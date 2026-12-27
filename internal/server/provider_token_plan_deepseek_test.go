package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const tokenPlanFlashTestURL = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"

func TestDeepSeekFlashEffortAndRecovery(t *testing.T) {
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "fixture"}}}
	for _, route := range []struct {
		model, base string
		native      bool
	}{
		{"deepseek-flash", "https://api.deepseek.com/v1", true},
		{"deepseek-v4.1-flash-1017", tokenPlanFlashTestURL, false},
		{"deepseek-v4.1-flash-1214", tokenPlanFlashTestURL + "/", false},
	} {
		for _, tc := range []struct {
			effort, wire string
			expand       bool
		}{
			{"auto", "", true}, {"off", "", false}, {"low", "low", false},
			{"high", "high", true}, {"max", "max", true}, {"medium", "high", true},
			{"xhigh", "high", true}, {"ultra", "max", true},
		} {
			t.Run(route.model+"/"+tc.effort, func(t *testing.T) {
				cfg := Settings{BaseURL: route.base, Model: route.model, ReasoningEffort: tc.effort}
				if !slices.Contains(modelReasoningEfforts(cfg), "max") {
					t.Fatal("max not selectable")
				}
				reason := &deepSeekReasoning{Model: cfg.Model, Text: strings.Repeat("synthetic ", 60)}
				input := []Message{{Role: "user", Content: "test"}, {Role: "assistant", Content: "prior answer", DeepSeekReasoning: reason}, {Role: "user", Content: outputLimitNudge}}
				base := estimateProviderPromptTokens(input, tools)
				window := base + 9000
				replay := route.native && tc.effort != "off"
				if replay {
					window += deepSeekReasoningTokens(reason)
				}
				if n := estimateProviderRequestPromptTokens(cfg, input, tools); n != window-9000 {
					t.Fatalf("wrong prompt cost: %d", n)
				}
				got := recoveryMaxTokens(cfg, "default", maxTokensDefault, window, input, tools)
				want := maxTokensDefault
				if tc.expand {
					want = 9000
				}
				if got != want {
					t.Fatalf("budget=%d want=%d", got, want)
				}
				if recoveryMaxTokens(cfg, "custom", maxTokensDefault, 80000, input, tools) != maxTokensDefault || recoveryMaxTokens(cfg, "default", 16384, 80000, input, tools) != 16384 {
					t.Fatal("custom budget changed")
				}
				for _, stream := range []bool{false, true} {
					body := buildChatBody(cfg, input, ProfileParams{MaxTokens: got}, tools, stream)
					wire, _ := body["reasoning_effort"].(string)
					if wire != tc.wire || body["max_tokens"] != want {
						t.Fatalf("wire=%q tokens=%v", wire, body["max_tokens"])
					}
					if !route.native {
						if body["thinking"] != nil || body["preserve_thinking"] != nil || body["thinking_budget"] != nil {
							t.Fatal("native/unsupported extensions on Token Plan")
						}
						on, ok := body["enable_thinking"].(bool)
						if ok != (tc.effort != "auto") || on != (wire != "") {
							t.Fatalf("enable_thinking=%v", body["enable_thinking"])
						}
					}
					data, err := json.Marshal(body)
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(string(data), reason.Text) != replay {
						t.Fatal("wire history did not match prompt accounting")
					}
				}
			})
		}
	}
}

func TestDeepSeekTokenPlanEndpointAndCapabilityBoundaries(t *testing.T) {
	const model = "deepseek-v4.1-flash-1214"
	for _, base := range []string{
		"https://proxy.example/v1", "https://api.deepseek.com", "https://token-plan.cn-beijing.maas.aliyuncs.com.example/compatible-mode/v1",
		strings.Replace(tokenPlanFlashTestURL, "https:", "http:", 1),
		strings.Replace(tokenPlanFlashTestURL, ".com/", ".com:8443/", 1),
		strings.Replace(tokenPlanFlashTestURL, "://", "://user@", 1),
		tokenPlanFlashTestURL + "?query=1", tokenPlanFlashTestURL + "#fragment", tokenPlanFlashTestURL + "/other",
	} {
		cfg := Settings{Model: model, BaseURL: base, ReasoningEffort: "max"}
		body := buildChatBody(cfg, nil, ProfileParams{}, nil, false)
		if tokenPlanDeepSeekFlash(cfg) || supportsExpandedOutputRecovery(cfg) || body["reasoning_effort"] != nil || body["enable_thinking"] != nil {
			t.Errorf("unexpected Token Plan adaptation for %s", base)
		}
	}
	cfg := Settings{Model: model, BaseURL: tokenPlanFlashTestURL, ReasoningEffort: "max", Models: []ModelRef{{ID: model, Capabilities: map[string]string{"reasoning": "unsupported"}}}}
	body := buildChatBody(cfg, nil, ProfileParams{}, nil, false)
	if body["enable_thinking"] != nil || body["reasoning_effort"] != nil || supportsExpandedOutputRecovery(cfg) {
		t.Fatal("unsupported reasoning must remain disabled")
	}
	cfg.Models = nil
	cfg.Protocol = providerProtocolGemini
	if tokenPlanDeepSeekFlash(cfg) {
		t.Fatal("wrong protocol")
	}
}

func TestDeepSeekFlashMaxBudgetWithMultimodalHistory(t *testing.T) {
	cfg := Settings{BaseURL: "https://api.deepseek.com", Model: "deepseek-flash", ReasoningEffort: "max"}
	tools := []any{map[string]any{"type": "function"}}
	reason := &deepSeekReasoning{Model: cfg.Model, Text: "synthetic-reason"}
	input := []Message{{Role: "assistant", Images: []MessageImage{{MediaType: "image/png", DataURL: "data:image/png;base64,YQ=="}}, DeepSeekReasoning: reason}}
	for _, tc := range []struct {
		tools  []any
		replay bool
	}{{tools, true}, {nil, false}} {
		body := buildChatBody(cfg, input, ProfileParams{}, tc.tools, true)
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		replayed := strings.Contains(string(data), reason.Text)
		if replayed != tc.replay || strings.Contains(string(data), "deepSeekReasoning") {
			t.Fatal("reasoning replay mismatch")
		}
		want := estimateProviderPromptTokens(input, tc.tools)
		if tc.replay {
			want += deepSeekReasoningTokens(reason)
		}
		if got := estimateProviderRequestPromptTokens(cfg, input, tc.tools); got != want {
			t.Fatalf("estimated %d want %d", got, want)
		}
	}
}

func TestVolcengineFlashSnapshotEffortAndContinuation(t *testing.T) {
	const endpoint = "https://ark.cn-beijing.volces.com/api/v3"
	for _, model := range []string{volcengineDeepSeekFlashModel, "deepseek-v4-1-flash-261214", "deepseek-v4-1-flash-economy-261214"} {
		for _, effort := range []string{"auto", "high", "max", "low", "off"} {
			cfg := Settings{BaseURL: endpoint, Model: model, ReasoningEffort: effort}
			if adaptedReasoningEffort(cfg, effort) != effort {
				t.Fatalf("%s %s normalized incorrectly", model, effort)
			}
			tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "fixture"}}}
			msg := []Message{{Role: "assistant", Content: "ok", DeepSeekReasoning: &deepSeekReasoning{Model: model, Text: "only-this-model"}}, {Role: "assistant", Content: "old", DeepSeekReasoning: &deepSeekReasoning{Model: "different", Text: "foreign-sentinel"}}}
			body := buildChatBody(cfg, msg, ProfileParams{MaxTokens: 8192}, tools, true)
			raw, _ := json.Marshal(body)
			if strings.Contains(string(raw), "foreign-sentinel") || strings.Contains(string(raw), "only-this-model") != (effort != "off") {
				t.Fatalf("continuation scope %s %s", model, effort)
			}
			want := effort
			if want == "off" || want == "auto" {
				want = ""
			}
			if got, _ := body["reasoning_effort"].(string); got != want {
				t.Errorf("effort %v, want %q", got, want)
			}
			maxTokens := 8192
			if effort == "high" || effort == "max" || effort == "auto" {
				maxTokens = 32768
			}
			if recoveryMaxTokens(cfg, "default", 8192, 65536, msg, tools) != maxTokens {
				t.Fatalf("expansion %s %s", model, effort)
			}
			cfg.BaseURL = "https://proxy.invalid/api/v3"
			if arkDeepSeekFlash(cfg) || deepSeekThinking(cfg) || supportsExpandedOutputRecovery(cfg) {
				t.Fatal("unrelated endpoint gained Ark behavior")
			}
		}
	}
}
