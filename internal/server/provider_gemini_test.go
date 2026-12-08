package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildGeminiBodyNativeMessagesToolsAndState(t *testing.T) {
	temperature, topP := 0.4, 0.9
	call := ToolCall{ID: "gemini-response-0", Type: "function", ProviderCallID: "native-call"}
	call.Function.Name = "lookup"
	call.Function.Arguments = `{"query":"aide"}`
	messages := []Message{
		{Role: "system", Content: "Be precise"},
		{Role: "user", Content: "Inspect this", Images: []MessageImage{{MediaType: "image/png", DataURL: "data:image/png;base64,AAEC"}}},
		{Role: "assistant", ResponseModel: "gemini-3.8-flash", ToolCalls: []ToolCall{call}, ResponseItems: []json.RawMessage{
			json.RawMessage(`{"text":"I will inspect.","thoughtSignature":"text-signature"}`),
			json.RawMessage(`{"functionCall":{"id":"native-call","name":"lookup","args":{"query":"aide"}},"thoughtSignature":"call-signature"}`),
		}},
		{Role: "tool", ToolCallID: call.ID, Content: `{"ok":true}`},
	}
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "description": "Look up a fact", "parameters": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}, "required": []string{"query"}}}}}
	body := buildGeminiBody(Settings{Protocol: "gemini", Model: "gemini-3.8-flash", ReasoningEffort: "high"}, messages, ProfileParams{MaxTokens: 2048, Temperature: &temperature, TopP: &topP, ResponseFormat: "json_object", Stop: []string{"END"}}, tools)
	for _, key := range []string{"model", "messages", "stream"} {
		if _, ok := body[key]; ok {
			t.Fatalf("Gemini request must not contain OpenAI field %q: %#v", key, body)
		}
	}
	if body["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"] != "Be precise" {
		t.Fatal("system instruction was not preserved")
	}
	contents := body["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("contents length=%d, want user/model/tool", len(contents))
	}
	userParts := contents[0].(map[string]any)["parts"].([]any)
	if userParts[1].(map[string]any)["inlineData"].(map[string]any)["data"] != "AAEC" {
		t.Fatal("inline image was not converted")
	}
	modelParts := contents[1].(map[string]any)["parts"].([]any)
	encoded, _ := json.Marshal(modelParts)
	if !strings.Contains(string(encoded), "text-signature") || !strings.Contains(string(encoded), "call-signature") || !strings.Contains(string(encoded), "native-call") {
		t.Fatalf("native state was not replayed exactly: %s", encoded)
	}
	response := contents[2].(map[string]any)["parts"].([]any)[0].(map[string]any)["functionResponse"].(map[string]any)
	if response["id"] != "native-call" || response["name"] != "lookup" {
		t.Fatalf("function response identity mismatch: %#v", response)
	}
	generation := body["generationConfig"].(map[string]any)
	if generation["maxOutputTokens"] != 2048 || generation["responseMimeType"] != "application/json" || generation["temperature"] != temperature {
		t.Fatalf("generation config mismatch: %#v", generation)
	}
	thinking := generation["thinkingConfig"].(map[string]any)
	if thinking["thinkingLevel"] != "HIGH" || thinking["includeThoughts"] != true {
		t.Fatalf("Gemini 3 thinking config mismatch: %#v", thinking)
	}
	declarations := body["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)
	if declarations[0].(map[string]any)["parametersJsonSchema"] == nil {
		t.Fatal("JSON schema was not forwarded")
	}
}

func TestNetworkSaverGeminiOmitsThoughtSummaryWithoutLoweringReasoning(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "Preserve high reasoning"},
		{Role: "assistant", Content: "Prior answer", ResponseModel: "gemini-3.8-flash", ResponseItems: []json.RawMessage{json.RawMessage(`{"text":"Prior answer","thoughtSignature":"keep-signature"}`)}},
	}
	body := buildGeminiBody(Settings{Protocol: "gemini", Model: "gemini-3.8-flash", ReasoningEffort: "high", NetworkSaver: NetworkSaverSettings{DisableReasoning: true, CoalesceDeltas: true}}, messages, ProfileParams{}, nil)
	thinking := body["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
	if thinking["thinkingLevel"] != "HIGH" || thinking["includeThoughts"] != false {
		t.Fatalf("network saver changed reasoning level or left summaries on: %#v", thinking)
	}
	encoded, _ := json.Marshal(body["contents"])
	if !strings.Contains(string(encoded), "keep-signature") || !strings.Contains(string(encoded), "Preserve high reasoning") {
		t.Fatalf("model input or continuation signature was removed: %s", encoded)
	}
}

func TestBuildGeminiBodyTextProfileDoesNotForceJSON(t *testing.T) {
	for _, format := range []string{"", "text"} {
		body := buildGeminiBody(Settings{Protocol: "gemini", Model: "gemini-3.8-flash"}, []Message{{Role: "user", Content: "Reply in plain text"}}, ProfileParams{ResponseFormat: format}, nil)
		generation, ok := body["generationConfig"].(map[string]any)
		if ok {
			if mime, exists := generation["responseMimeType"]; exists {
				t.Fatalf("text profile %q must not force JSON output: %v", format, mime)
			}
		}
	}
}

func TestBuildGeminiBodyGroupsParallelToolResults(t *testing.T) {
	first := ToolCall{ID: "internal-1", ProviderCallID: "native-1", Type: "function"}
	first.Function.Name = "first"
	first.Function.Arguments = `{}`
	second := ToolCall{ID: "internal-2", ProviderCallID: "native-2", Type: "function"}
	second.Function.Name = "second"
	second.Function.Arguments = `{}`
	messages := []Message{
		{Role: "assistant", ToolCalls: []ToolCall{first, second}},
		{Role: "tool", ToolCallID: first.ID, Content: "first result"},
		{Role: "tool", ToolCallID: second.ID, Content: "second result"},
	}
	body := buildGeminiBody(Settings{Protocol: "gemini", Model: "gemini-3.8-flash"}, messages, ProfileParams{}, nil)
	contents := body["contents"].([]any)
	if len(contents) != 2 {
		t.Fatalf("parallel tool results must share one user content: %#v", contents)
	}
	parts := contents[1].(map[string]any)["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("functionResponse parts=%#v", parts)
	}
	for i, expected := range []struct{ id, name, result string }{{"native-1", "first", "first result"}, {"native-2", "second", "second result"}} {
		response := parts[i].(map[string]any)["functionResponse"].(map[string]any)
		if response["id"] != expected.id || response["name"] != expected.name || response["response"].(map[string]any)["result"] != expected.result {
			t.Fatalf("response %d mismatch: %#v", i, response)
		}
	}
}

func TestGeminiCompleteNormalizesNativeResponseAndUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models/gemini-3.8-flash:generateContent" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if r.Header.Get("X-goog-api-key") != "secret" || r.Header.Get("Authorization") != "" || r.URL.Query().Get("key") != "" {
			t.Errorf("credential boundary mismatch: headers=%v query=%s", r.Header, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"responseId":"response-1","candidates":[{"content":{"role":"model","parts":[{"text":"private reasoning","thought":true,"thoughtSignature":"thought-signature"},{"text":"Working"},{"functionCall":{"id":"native-call","name":"lookup","args":{"query":"aide"}},"thoughtSignature":"call-signature"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":120,"cachedContentTokenCount":20,"candidatesTokenCount":30,"thoughtsTokenCount":15,"totalTokenCount":165}}`)
	}))
	defer server.Close()
	cfg := Settings{Protocol: "gemini", BaseURL: server.URL, APIKey: "secret", Model: "gemini-3.8-flash"}
	text, calls, usage, err := complete(context.Background(), cfg, []Message{{Role: "user", Content: "Research aide"}}, ProfileParams{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Working" || len(calls) != 1 {
		t.Fatalf("text=%q calls=%#v", text, calls)
	}
	if calls[0].ID != "native-call" || calls[0].ProviderCallID != "native-call" || calls[0].Function.Arguments != `{"query":"aide"}` {
		t.Fatalf("tool call mismatch: %#v", calls[0])
	}
	if usage.Prompt != 120 || usage.Completion != 45 || usage.Total != 165 || usage.CacheHit != 20 || usage.CacheMiss != 100 || !usage.Reasoning {
		t.Fatalf("usage mismatch: %#v", usage)
	}
	message := providerAssistantMessage(cfg, text, calls, usage)
	if len(message.ResponseItems) != 3 || message.ResponseModel != cfg.Model {
		t.Fatalf("native state missing: %#v", message)
	}
	state, _ := json.Marshal(message.ResponseItems)
	if !strings.Contains(string(state), "thought-signature") || !strings.Contains(string(state), "call-signature") {
		t.Fatalf("signatures missing from persisted state: %s", state)
	}
}

func TestGeminiStreamNormalizesTextReasoningParallelCallsAndState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models/gemini-3.8-flash:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" {
			t.Errorf("stream endpoint=%s?%s", r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"responseId\":\"r\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"reason\",\"thought\":true,\"thoughtSignature\":\"thought-signature\"},{\"text\":\"Hello\"}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"lookup\",\"args\":{\"query\":\"aide\"}},\"thoughtSignature\":\"call-signature\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"cachedContentTokenCount\":2,\"candidatesTokenCount\":4,\"thoughtsTokenCount\":2,\"totalTokenCount\":16}}\n\n")
		fmt.Fprint(w, "data: {\"responseId\":\"r\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"id\":\"native-2\",\"name\":\"second\",\"args\":{\"value\":2}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"cachedContentTokenCount\":2,\"candidatesTokenCount\":4,\"thoughtsTokenCount\":2,\"totalTokenCount\":16}}\n\n")
	}))
	defer server.Close()
	cfg := Settings{Protocol: "gemini", BaseURL: server.URL, APIKey: "secret", Model: "gemini-3.8-flash"}
	var deltas, reasoning strings.Builder
	text, calls, usage, finish, err := completeStream(context.Background(), cfg, []Message{{Role: "user", Content: "Use tools"}}, ProfileParams{}, nil, nil, func(delta string) { deltas.WriteString(delta) }, func(delta string) { reasoning.WriteString(delta) })
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hello" || deltas.String() != "Hello" || reasoning.String() != "reason" || finish != "tool_calls" {
		t.Fatalf("text=%q deltas=%q reasoning=%q finish=%q", text, deltas.String(), reasoning.String(), finish)
	}
	if len(calls) != 2 || calls[0].ID != "gemini-r-0" || calls[0].ProviderCallID != "" || calls[1].ID != "native-2" || calls[1].ProviderCallID != "native-2" {
		t.Fatalf("parallel calls mismatch: %#v", calls)
	}
	if calls[0].Function.Arguments != `{"query":"aide"}` || calls[1].Function.Arguments != `{"value":2}` {
		t.Fatalf("arguments mismatch: %#v", calls)
	}
	if usage.Prompt != 10 || usage.Completion != 6 || usage.Total != 16 || usage.CacheHit != 2 || usage.CacheMiss != 8 {
		t.Fatalf("stream usage mismatch: %#v", usage)
	}
	message := providerAssistantMessage(cfg, text, calls, usage)
	state, _ := json.Marshal(message.ResponseItems)
	if len(message.ResponseItems) != 4 || !strings.Contains(string(state), "thought-signature") || !strings.Contains(string(state), "call-signature") {
		t.Fatalf("stream native state mismatch: %s", state)
	}
}

func TestGeminiListModelsUsesNativeCatalogWithRetryAndPagination(t *testing.T) {
	attempts := 0
	pageTokens := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		pageTokens = append(pageTokens, r.URL.Query().Get("pageToken"))
		if r.URL.Path != "/models" || r.Header.Get("X-goog-api-key") != "secret" || r.Header.Get("Authorization") != "" || r.URL.Query().Get("key") != "" || r.URL.Query().Get("pageSize") != "100" {
			t.Errorf("model catalog boundary mismatch: %s?%s %v", r.URL.Path, r.URL.RawQuery, r.Header)
		}
		if attempts == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack transient connection: %v", err)
				return
			}
			conn.Close()
			return
		}
		if r.URL.Query().Get("pageToken") == "next-page" {
			fmt.Fprint(w, `{"models":[{"name":"models/gemini-3.1-pro-preview","supportedGenerationMethods":["generateContent","streamGenerateContent"]},{"name":"models/gemini-3.8-flash","supportedGenerationMethods":["generateContent"]}]}`)
			return
		}
		fmt.Fprint(w, `{"models":[{"name":"models/gemini-3.8-flash","supportedGenerationMethods":["generateContent"]},{"name":"models/gemini-embedding-001","supportedGenerationMethods":["embedContent"]}],"nextPageToken":"next-page"}`)
	}))
	defer server.Close()
	app := &App{settings: Settings{BaseURL: server.URL, Protocol: "openai-compatible", ModelProviders: []ModelProvider{{ID: "google", BaseURL: server.URL, Protocol: "openai-compatible"}}}}
	req := httptest.NewRequest(http.MethodPost, "/models", strings.NewReader(`{"providerId":"google","baseURL":"`+server.URL+`","protocol":"gemini","apiKey":"secret"}`))
	recorder := httptest.NewRecorder()
	app.listModels(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var result struct {
		Models []string `json:"models"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Models) != 2 || result.Models[0] != "gemini-3.8-flash" || result.Models[1] != "gemini-3.1-pro-preview" {
		t.Fatalf("models=%#v", result.Models)
	}
	if attempts != 3 || len(pageTokens) != 3 || pageTokens[0] != "" || pageTokens[1] != "" || pageTokens[2] != "next-page" {
		t.Fatalf("retry/pagination attempts=%d tokens=%#v", attempts, pageTokens)
	}
}

func TestGeminiListModelsDoesNotRetryAuthenticationFailure(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid credential"}}`)
	}))
	defer server.Close()
	app := &App{settings: Settings{BaseURL: server.URL}}
	req := httptest.NewRequest(http.MethodPost, "/models", strings.NewReader(`{"baseURL":"`+server.URL+`","protocol":"gemini","apiKey":"secret"}`))
	recorder := httptest.NewRecorder()
	app.listModels(recorder, req)
	if recorder.Code != http.StatusBadRequest || attempts != 1 {
		t.Fatalf("status=%d attempts=%d body=%s", recorder.Code, attempts, recorder.Body.String())
	}
}

func TestNormalizeModelProvidersAcceptsGeminiAndDefaultsLegacyProtocol(t *testing.T) {
	providers, err := normalizeModelProviders([]ModelProvider{
		{ID: "google", Name: "Google Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta", Protocol: " GEMINI "},
		{ID: "legacy", Name: "Legacy", BaseURL: "https://example.com/v1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if providers[0].Protocol != "gemini" || providers[1].Protocol != "openai-compatible" {
		t.Fatalf("normalized protocols=%#v", providers)
	}
	if _, err := normalizeModelProviders([]ModelProvider{{ID: "bad", Name: "Bad", BaseURL: "https://example.com", Protocol: "unknown"}}); err == nil {
		t.Fatal("unknown protocol must be rejected")
	}
}

func TestGeminiProtocolFollowsSelectedModelProvider(t *testing.T) {
	cfg := Settings{
		Protocol: "gemini",
		Models:   []ModelRef{{ID: "gemini-3.8-flash", ProviderID: "google"}, {ID: "other-model", ProviderID: "other"}},
		ModelProviders: []ModelProvider{
			{ID: "google", BaseURL: "https://generativelanguage.googleapis.com/v1beta", Protocol: "gemini"},
			{ID: "other", BaseURL: "https://example.com/v1", Protocol: "openai-compatible"},
		},
	}
	gemini, err := settingsForSelectedModel(cfg, "gemini-3.8-flash")
	if err != nil || !usesGemini(gemini) {
		t.Fatalf("Gemini selection=%#v err=%v", gemini, err)
	}
	other, err := settingsForSelectedModel(gemini, "other-model")
	if err != nil || usesGemini(other) || other.Protocol != "openai-compatible" {
		t.Fatalf("protocol leaked across model selection: %#v err=%v", other, err)
	}
}

func TestGeminiProtocolIsExplicitAndPromptBlockIsExplained(t *testing.T) {
	if usesGemini(Settings{Model: "gemini-3.8-flash", BaseURL: "https://generativelanguage.googleapis.com/v1beta"}) {
		t.Fatal("model name or endpoint must not silently switch an existing provider protocol")
	}
	response := &http.Response{Body: ioNopCloser(`{"promptFeedback":{"blockReason":"SAFETY"}}`), Header: make(http.Header)}
	if err := normalizeGeminiResponse(response, false); err == nil || !strings.Contains(err.Error(), "SAFETY") {
		t.Fatalf("prompt block error=%v", err)
	}
}

func ioNopCloser(value string) io.ReadCloser {
	return io.NopCloser(strings.NewReader(value))
}

func TestGeminiStreamPromptBlockIsExplained(t *testing.T) {
	input := strings.NewReader("data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"}}\n\n")
	var out strings.Builder
	err := translateGeminiStream(input, func(b []byte) error { _, err := out.Write(b); return err })
	if err == nil || !strings.Contains(err.Error(), "SAFETY") || strings.Contains(out.String(), "[DONE]") {
		t.Fatalf("stream silently swallowed prompt block: err=%v output=%q", err, out.String())
	}
}
