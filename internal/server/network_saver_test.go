package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestNetworkSaverSettingsPatchPersistsWithoutModelChanges(t *testing.T) {
	a := testApp(t)
	a.settings.ReasoningEffort = "high"
	requireStatus(t, request(a, http.MethodPut, "/api/settings", map[string]any{
		"networkSaver": map[string]any{"disableReasoning": true, "coalesceDeltas": true},
	}), http.StatusOK)
	if !a.settings.NetworkSaver.DisableReasoning || !a.settings.NetworkSaver.CoalesceDeltas {
		t.Fatalf("network saver was not saved: %+v", a.settings.NetworkSaver)
	}
	persisted, err := os.ReadFile(SettingsPath(a.dataPath))
	if err != nil {
		t.Fatal(err)
	}
	var saved Settings
	if err := json.Unmarshal(persisted, &saved); err != nil || !saved.NetworkSaver.DisableReasoning || !saved.NetworkSaver.CoalesceDeltas {
		t.Fatalf("network saver missing from settings file: %+v, err=%v", saved.NetworkSaver, err)
	}
	configResponse := request(a, http.MethodGet, "/api/config", nil)
	requireStatus(t, configResponse, http.StatusOK)
	var publicConfig struct {
		NetworkSaver NetworkSaverSettings `json:"networkSaver"`
	}
	if err := json.NewDecoder(configResponse.Body).Decode(&publicConfig); err != nil || !publicConfig.NetworkSaver.DisableReasoning || !publicConfig.NetworkSaver.CoalesceDeltas {
		t.Fatalf("network saver missing from config response: %+v, err=%v", publicConfig.NetworkSaver, err)
	}
	if a.settings.ReasoningEffort != "high" {
		t.Fatalf("reasoning effort changed: %q", a.settings.ReasoningEffort)
	}
	// Unrelated settings patches must preserve both false/true values rather than
	// resetting them through a non-pointer embedded bool.
	requireStatus(t, request(a, http.MethodPut, "/api/settings", map[string]any{"voiceAssistantName": "小秘"}), http.StatusOK)
	if !a.settings.NetworkSaver.DisableReasoning || !a.settings.NetworkSaver.CoalesceDeltas {
		t.Fatalf("unrelated patch reset network saver: %+v", a.settings.NetworkSaver)
	}
	requireStatus(t, request(a, http.MethodPut, "/api/settings", map[string]any{
		"networkSaver": map[string]any{"disableReasoning": false, "coalesceDeltas": false},
	}), http.StatusOK)
	if a.settings.NetworkSaver.DisableReasoning || a.settings.NetworkSaver.CoalesceDeltas || a.settings.ReasoningEffort != "high" {
		t.Fatalf("disable round trip changed settings: %+v effort=%q", a.settings.NetworkSaver, a.settings.ReasoningEffort)
	}
}

func TestNetworkSaverSessionResponseOmitsReasoningButPreservesStoredContinuation(t *testing.T) {
	a := testApp(t)
	a.settings.NetworkSaver.DisableReasoning = true
	s := &Session{
		ID: "network-saver-session",
		Messages: []Message{{
			Role: "assistant", Content: "VISIBLE_ANSWER", ContextOpaqueReason: "OPAQUE_REASON",
			DeepSeekReasoning: &deepSeekReasoning{Model: "deepseek-flash", Text: "PRIVATE_REASONING"},
			ResponseItems:     []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"ENCRYPTED_STATE"}`)},
		}},
		Runs: []*Task{{ID: "network-saver-run", Status: "completed", Steps: []Step{{Name: "chat", Content: "VISIBLE_ANSWER", Reasoning: "PRIVATE_REASONING"}}}},
	}
	a.sessions[s.ID] = s
	response := request(a, http.MethodGet, "/api/sessions/"+s.ID, nil)
	requireStatus(t, response, http.StatusOK)
	body := response.Body.String()
	for _, forbidden := range []string{"PRIVATE_REASONING", "ENCRYPTED_STATE", "OPAQUE_REASON"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("session response leaked %s: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, "VISIBLE_ANSWER") {
		t.Fatalf("answer content was removed: %s", body)
	}
	// Filtering is response-only. Provider follow-ups still read the original
	// reasoning and encrypted tool continuation from the stored session.
	if s.Messages[0].DeepSeekReasoning == nil || s.Messages[0].DeepSeekReasoning.Text != "PRIVATE_REASONING" || len(s.Messages[0].ResponseItems) != 1 || s.Messages[0].ContextOpaqueReason != "OPAQUE_REASON" || s.Runs[0].Steps[0].Reasoning != "PRIVATE_REASONING" {
		t.Fatalf("stored model state was mutated: %+v", s.Messages[0])
	}
}

func TestNetworkSaverRunEventsSuppressOnlyReasoning(t *testing.T) {
	a := testApp(t)
	s := &Session{ID: "network-saver-events", Runs: []*Task{{ID: "network-saver-events-run", Status: "completed"}}}
	a.sessions[s.ID] = s
	a.publishStream("network-saver-events-run", streamEvent{Event: "reasoning", Reasoning: "PRIVATE_REASONING"})
	a.publishStream("network-saver-events-run", streamEvent{Event: "delta", Text: "VISIBLE_ANSWER"})
	a.finishStream("network-saver-events-run", "completed", "")

	read := func() string {
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/network-saver-events/runs/network-saver-events-run/events", nil)
		req.SetPathValue("id", s.ID)
		req.SetPathValue("run", "network-saver-events-run")
		a.serveRunEvents(response, req, false)
		return response.Body.String()
	}
	a.settings.NetworkSaver.DisableReasoning = true
	body := read()
	if strings.Contains(body, "PRIVATE_REASONING") || strings.Contains(body, "event: reasoning") || !strings.Contains(body, "VISIBLE_ANSWER") || !strings.Contains(body, "event: done") {
		t.Fatalf("filtered SSE mismatch: %s", body)
	}
	// The event journal remains intact, so restoring the default reveals the
	// original record without regenerating or changing the model response.
	a.settings.NetworkSaver.DisableReasoning = false
	body = read()
	if !strings.Contains(body, "PRIVATE_REASONING") || !strings.Contains(body, "VISIBLE_ANSWER") {
		t.Fatalf("restored SSE lost recorded events: %s", body)
	}
}

func TestNetworkSaverDoesNotChangeOpenAIRequest(t *testing.T) {
	messages := []Message{{Role: "user", Content: "Keep my reasoning capability"}}
	base := Settings{Protocol: "openai-compatible", Model: "reasoning-model", ReasoningEffort: "high"}
	withSaver := base
	withSaver.NetworkSaver = NetworkSaverSettings{DisableReasoning: true, CoalesceDeltas: true}
	if !reflect.DeepEqual(buildChatBody(base, messages, ProfileParams{}, nil, false), buildChatBody(withSaver, messages, ProfileParams{}, nil, false)) {
		t.Fatal("network saver changed the OpenAI-compatible model request")
	}
}
