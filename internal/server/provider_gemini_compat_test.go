package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
)

func TestGeminiCompatibleModelDiscoveryAndTextStream(t *testing.T) {
	const model = "gemini-flash-latest"
	const fakeKey = "fixture-gemini-key"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeKey || r.Header.Get("x-goog-api-key") != "" || r.URL.RawQuery != "" {
			t.Error("incorrect Gemini-compatible authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1beta/openai/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"`+model+`"}]}`)
		case "POST /v1beta/openai/chat/completions":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != model || body["stream"] != true {
				t.Error("incorrect selected model or streaming request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Gemini fixture\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			t.Error("incorrect Gemini-compatible endpoint")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer provider.Close()
	base := provider.URL + "/v1beta/openai/"
	a := testApp(t)
	models := request(a, "POST", "/api/models", map[string]any{"providerId": "gemini", "baseURL": base, "apiKey": fakeKey})
	requireStatus(t, models, 200)
	var listing struct{ Models []string }
	if err := json.Unmarshal(models.Body.Bytes(), &listing); err != nil || len(listing.Models) != 1 || listing.Models[0] != model {
		t.Fatalf("incorrect Gemini model list: %v, %v", listing, err)
	}
	cfg := Settings{BaseURL: base, Model: model, APIKey: fakeKey}
	text, _, _, _, err := completeStream(context.Background(), cfg, []Message{{Role: "user", Content: "fixture"}}, ProfileParams{}, nil, nil, nil, nil)
	if err != nil || text != "Gemini fixture" {
		t.Fatalf("unexpected stream: %q, %v", text, err)
	}
}

func TestGeminiPresetBrowser(t *testing.T) {
	if os.Getenv("AIDE_GEMINI_BROWSER") != "1" {
		t.Skip("opt-in with installed Playwright Chromium")
	}
	a := testApp(t)
	requireStatus(t, request(a, "PUT", "/api/settings", map[string]any{
		"baseURL": "http://127.0.0.1:1/v1", "models": []any{map[string]any{"id": "existing-fixture"}}, "activeModel": "existing-fixture",
	}), 200)
	server := httptest.NewServer(a.Handler())
	defer server.Close()
	command := exec.Command("node", "../../scripts/browser-gemini-model-picker.cjs")
	command.Env = append(os.Environ(), "AIDE_TEST_URL="+server.URL, "AIDE_TEST_TOKEN="+a.token)
	result, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("Gemini model picker: %v\n%s", err, result)
	}
	t.Log(string(result))
}
