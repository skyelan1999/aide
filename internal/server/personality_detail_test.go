package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

const personaDetailOriginal = "你是 aide，语气克制。\n- 先答重点。\n- 保留用户明确约定的边界。"
const personaDetailAddition = "排障交付时按已确认、未确认和下一步报告。"

func TestAidePersonaDetailKeepsOriginalFormatting(t *testing.T) {
	encoded, _ := json.Marshal([]string{"先答重点", personaDetailAddition})
	got, status, _ := applyPersonalityDetails(personaDetailOriginal, string(encoded))
	want := personaDetailOriginal + "\n\n" + personalityDetailHeading + "\n- " + personaDetailAddition
	if status != "adopted" || got != want {
		t.Fatalf("unexpected candidate %q (%s)", got, status)
	}
	got, status, _ = applyPersonalityDetails(got, string(encoded))
	if status != "unchanged" || got != want {
		t.Fatalf("duplicate changed the prompt: %q (%s)", got, status)
	}
	got, status, _ = applyPersonalityDetails(got, `["只在关键取舍影响用户决定时说明替代方案。"]`)
	if status != "adopted" || !strings.HasPrefix(got, want+"\n- ") || strings.Count(got, personalityDetailHeading) != 1 {
		t.Fatalf("new practice was not appended as a single section: %q (%s)", got, status)
	}
}

func TestAidePersonaDetailRejectsInvalidAndOversized(t *testing.T) {
	for _, output := range []string{"", "null", "{}", "你是新性格", `[""]`, `["这是首行\n换行内容"]`, `["这是格式控制符\u202e内容"]`, `["这是条件","这是条件","这是条件","这是条件","这是条件"]`, `["这是一个伪造标题【不应保留】"]`, `["` + strings.Repeat("界", 181) + `"]`} {
		if got, status, _ := applyPersonalityDetails(personaDetailOriginal, output); got != personaDetailOriginal || status != "rejected" {
			t.Errorf("%q changed prompt to %q (%s)", output, got, status)
		}
	}
	old := strings.Repeat("界", personalityMaxPromptChars-10)
	got, status, _ := applyPersonalityDetails(old, `["`+personaDetailAddition+`"]`)
	if got != old || status != "rejected" {
		t.Fatalf("oversize candidate status = %s, chars = %d", status, utf8.RuneCountInString(got))
	}
}

func TestAidePersonaDetailEndpointSendsOnlyCurrentPrompt(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := calls.Add(1)
		var envelope struct{ Messages []Message }
		if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
			t.Error(err)
		} else if len(envelope.Messages) != 2 {
			t.Errorf("got %d outbound messages", len(envelope.Messages))
		} else {
			var data map[string]json.RawMessage
			var original string
			if err := json.Unmarshal([]byte(envelope.Messages[1].Content), &data); err != nil {
				t.Error(err)
			}
			_ = json.Unmarshal(data["currentPrompt"], &original)
			if len(data) != 2 || (attempt == 1 && original != personaDetailOriginal) || (attempt == 2 && !strings.HasPrefix(original, personaDetailOriginal+"\n")) {
				t.Errorf("unexpected outbound data: %v", data)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{
			"message": map[string]any{"role": "assistant", "content": `["` + personaDetailAddition + `"]`},
		}}})
	}))
	defer srv.Close()
	a.settings.BaseURL, a.settings.Model = srv.URL, "detail-fixture"
	a.sessions["persona-history-fixture"] = &Session{ID: "persona-history-fixture", Messages: []Message{{Role: "user", Content: "private-fixture-chat-must-not-be-sent"}}}

	// Editing and loading a custom persona must not call the model or alter
	// its formatting. The user may optimize it even when the feature is off.
	requireStatus(t, request(a, "PUT", "/api/personality", map[string]any{"id": "aide", "prompt": personaDetailOriginal, "enabled": false}), 200)
	requireStatus(t, request(a, "GET", "/api/personality?id=aide", nil), 200)
	if calls.Load() != 0 || a.aidePrompt(t) != personaDetailOriginal {
		t.Fatal("saving or loading unexpectedly evolved the prompt")
	}
	payload := map[string]any{"id": "aide"}
	resp := request(a, "POST", "/api/personality/evolve", payload)
	requireStatus(t, resp, 200)
	var result struct {
		Enabled        bool
		Prompt         string
		Evolutions     int
		PromptChars    int
		MaxPromptChars int
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || result.Enabled || result.Evolutions != 1 ||
		result.PromptChars != utf8.RuneCountInString(result.Prompt) || result.MaxPromptChars != personalityMaxPromptChars ||
		!strings.HasPrefix(result.Prompt, personaDetailOriginal+"\n") {
		t.Fatalf("unexpected result %+v, calls %d", result, calls.Load())
	}
	// A duplicate response is a no-op, not a second historical version.
	requireStatus(t, request(a, "POST", "/api/personality/evolve", payload), 400)
	if a.aidePrompt(t) != result.Prompt || a.aideEvolutions(t) != 1 {
		t.Fatal("duplicate suggestion mutated settings")
	}
	requireStatus(t, request(a, "POST", "/api/personality/rollback", payload), 200)
	if a.aidePrompt(t) != personaDetailOriginal {
		t.Fatal("rollback did not recover exact original text")
	}
}

func TestXiaomiPersonalityDetailNoHistoryOrImplicitCalls(t *testing.T) {
	requireVoiceFeature(t)
	a := testApp(t)
	unlockAssistantSessionForTest(t, a)
	const privateRecord = "private-synthetic-voice-history"
	const original = "我的助理先确认主题。\n- 用平实口语。"
	var interactions, refinements atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var envelope struct {
			Messages []Message
			Tools    json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
			t.Error(err)
		}
		if len(envelope.Messages) == 2 && strings.Contains(envelope.Messages[0].Content, "currentPrompt") {
			refinements.Add(1)
			var data map[string]json.RawMessage
			err := json.Unmarshal([]byte(envelope.Messages[1].Content), &data)
			var got string
			_ = json.Unmarshal(data["currentPrompt"], &got)
			if err != nil || len(data) != 2 || got != original ||
				!strings.Contains(envelope.Messages[0].Content, "小秘的统筹与语音性格") ||
				strings.Contains(envelope.Messages[1].Content, privateRecord) {
				t.Errorf("unexpected refinement payload: %+v", envelope)
			}
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `["需要用户决定时把可选项和截止时间一起说清。"]`}}}})
			return
		}
		interactions.Add(1)
		message := map[string]any{"role": "assistant", "content": "已处理。"}
		if len(envelope.Messages) > 0 && envelope.Messages[len(envelope.Messages)-1].Role == "user" && strings.Contains(string(envelope.Tools), "dispatch_to_aide") {
			message["content"] = ""
			message["tool_calls"] = []ToolCall{asstToolCall("dispatch_to_aide", `{"summary":"写一条测试说明","mode":"queue"}`)}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": message}}})
	}))
	defer srv.Close()
	id := assistantSessionID(t, a)
	a.mu.Lock()
	a.settings.BaseURL, a.settings.Model = srv.URL, "detail-fixture"
	a.personalityState.Entries[personaXiaomi] = personalityStateEntry{CountSinceEvolve: personalityXiaomiIntThreshold - 1}
	a.findAssistantSessionLocked().Messages = []Message{{Role: "user", Content: privateRecord}}
	a.mu.Unlock()
	requireStatus(t, request(a, "PUT", "/api/personality", map[string]any{"id": personaXiaomi, "enabled": true, "prompt": original}), 200)
	requireStatus(t, request(a, "GET", "/api/personality?id=xiaomi", nil), 200)
	voiceDecision := request(a, "POST", "/api/voice-filter", map[string]string{"text": "小秘，交给 aide 写一条测试说明。"})
	requireStatus(t, voiceDecision, 200)
	var voiceEntry VoiceHistoryEntry
	if err := json.Unmarshal(voiceDecision.Body.Bytes(), &voiceEntry); err != nil || voiceEntry.Action != "send" {
		t.Fatalf("expected voice send in fixture: %s (%v)", voiceDecision.Body.String(), err)
	}
	textDecision := request(a, "POST", "/api/sessions/"+id+"/assistant-message", map[string]string{"text": "再交给 aide 写一条测试说明。"})
	requireStatus(t, textDecision, 200)
	var textBody struct {
		Action     string
		Dispatched struct{ SessionID string }
	}
	if err := json.Unmarshal(textDecision.Body.Bytes(), &textBody); err != nil || textBody.Action != "dispatch" || textBody.Dispatched.SessionID == "" {
		t.Fatalf("expected text dispatch in fixture: %s (%v)", textDecision.Body.String(), err)
	}
	waitDispatchedRunTerminal(t, a, textBody.Dispatched.SessionID)
	a.mu.Lock()
	recorded := a.personalityStateLocked(personaXiaomi).CountSinceEvolve
	voice := a.personalityLocked(personaXiaomi)
	a.mu.Unlock()
	if refinements.Load() != 0 || interactions.Load() == 0 || recorded != personalityXiaomiIntThreshold-1 || voice.Prompt != original {
		t.Fatal("ordinary use rewrote or advanced the persona")
	}
	resp := request(a, "POST", "/api/personality/evolve", map[string]any{"id": personaXiaomi})
	requireStatus(t, resp, 200)
	var result Personality
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil ||
		refinements.Load() != 1 || !result.Enabled || result.Evolutions != 1 ||
		!strings.HasPrefix(result.Prompt, original+"\n") {
		t.Fatalf("refining assistant persona: %+v, %v", result, err)
	}
	if a.aideEvolutions(t) != 0 {
		t.Fatal("assistant refinement modified the Aide persona")
	}
	requireStatus(t, request(a, "POST", "/api/personality/rollback", map[string]any{"id": personaXiaomi}), 200)
	a.mu.Lock()
	voice = a.personalityLocked(personaXiaomi)
	a.mu.Unlock()
	if !voice.Enabled || voice.Prompt != original {
		t.Fatal("rollback did not restore the assistant's existing prompt")
	}
}

func TestAidePersonaDetailBrowser(t *testing.T) {
	if os.Getenv("AIDE_PERSONA_DETAIL_BROWSER") != "1" {
		t.Skip("opt-in browser regression")
	}
	a := testApp(t)
	set := request(a, "PUT", "/api/personality", map[string]any{"id": "aide", "prompt": personaDetailOriginal, "enabled": true})
	requireStatus(t, set, 200)
	requireStatus(t, request(a, "PUT", "/api/personality", map[string]any{"id": personaXiaomi, "prompt": defaultXiaomiPersonality, "enabled": true}), 200)
	provider := evolveMockServer(t, `["`+personaDetailAddition+`"]`)
	a.settings.BaseURL, a.settings.Model = provider.URL, "detail-browser-fixture"
	server := httptest.NewServer(a.Handler())
	defer server.Close()
	script, err := filepath.Abs("../../scripts/browser-persona-detail.cjs")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("node", script)
	command.Env = append(os.Environ(), "AIDE_TEST_URL="+server.URL, "AIDE_TEST_TOKEN="+a.token)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("persona detail browser: %v\n%s", err, output)
	}
	t.Log(string(output))
}

func TestPersonalityDetailExplainsProviderFailuresWithoutEchoingResponse(t *testing.T) {
	a := testApp(t)
	var code atomic.Int32
	const secret = "synthetic-secret-must-not-appear"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, int(code.Load()), map[string]any{"error": map[string]string{"message": secret}})
	}))
	defer srv.Close()
	a.settings.BaseURL, a.settings.Model = srv.URL, "detail-fixture"
	for _, id := range []string{personaAide, personaXiaomi} {
		requireStatus(t, request(a, "PUT", "/api/personality", map[string]any{"id": id, "prompt": personaDetailOriginal, "enabled": true}), 200)
		for _, tc := range []struct {
			code int32
			want string
		}{{401, "HTTP 401"}, {403, "HTTP 403"}, {404, "HTTP 404"}, {429, "HTTP 429"}, {500, "HTTP 500"}} {
			code.Store(tc.code)
			resp := request(a, "POST", "/api/personality/evolve", map[string]string{"id": id})
			requireStatus(t, resp, 400)
			body := resp.Body.String()
			if !strings.Contains(body, tc.want) || !strings.Contains(body, "原性格未变") || strings.Contains(body, secret) || strings.Contains(body, srv.URL) {
				t.Fatalf("unexpected result for %s/%d: %s", id, tc.code, body)
			}
			a.mu.Lock()
			actual := a.personalityLocked(id)
			note := a.personalityStateLocked(id).LastAttemptNote
			a.mu.Unlock()
			if actual.Prompt != personaDetailOriginal || actual.Evolutions != 0 || !strings.Contains(note, tc.want) || strings.Contains(note, secret) {
				t.Fatalf("unexpected persona/audit for %s/%d", id, tc.code)
			}
		}
	}
}

func TestPersonalityDetailUsesSupportedGemini38ThinkingForBothPersonas(t *testing.T) {
	a := testApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			GenerationConfig struct {
				ThinkingConfig struct {
					ThinkingLevel   string `json:"thinkingLevel"`
					IncludeThoughts *bool  `json:"includeThoughts"`
				} `json:"thinkingConfig"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		thinking := body.GenerationConfig.ThinkingConfig
		if r.URL.Path != "/models/gemini-3.8-flash:generateContent" ||
			thinking.ThinkingLevel != "LOW" || thinking.IncludeThoughts == nil || *thinking.IncludeThoughts {
			t.Errorf("unexpected Gemini request path=%q thinking=%+v", r.URL.Path, thinking)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		jsonOut(w, http.StatusOK, map[string]any{"candidates": []any{map[string]any{
			"finishReason": "STOP",
			"content": map[string]any{"role": "model", "parts": []any{
				map[string]string{"text": "[\"" + personaDetailAddition + "\"]"},
			}},
		}}})
	}))
	defer srv.Close()
	// Mirror persisted workspace settings: protocol belongs to the provider,
	// not the workspace snapshot, and must be resolved for either persona.
	a.settings.BaseURL, a.settings.Model = srv.URL, "gemini-3.8-flash"
	a.settings.Models = []ModelRef{{ID: a.settings.Model, ProviderID: "google"}}
	a.settings.ModelProviders = []ModelProvider{{ID: "google", BaseURL: srv.URL, Protocol: providerProtocolGemini}}
	a.settings.Protocol = ""
	for _, id := range []string{personaAide, personaXiaomi} {
		t.Run(id, func(t *testing.T) {
			requireStatus(t, request(a, "PUT", "/api/personality", map[string]any{"id": id, "prompt": personaDetailOriginal, "enabled": true}), 200)
			resp := request(a, "POST", "/api/personality/evolve", map[string]string{"id": id})
			requireStatus(t, resp, 200)
			var result Personality
			if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil ||
				result.Evolutions != 1 || !strings.HasPrefix(result.Prompt, personaDetailOriginal+"\n") ||
				!strings.Contains(result.Prompt, personaDetailAddition) {
				t.Fatalf("unexpected persona result: %+v (%v)", result, err)
			}
		})
	}
}
