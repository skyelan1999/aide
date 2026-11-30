package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in full Aide page, exact persisted session history, loopback model only.
func TestSessionQuotesBrowser(t *testing.T) {
	if os.Getenv("AIDE_SESSION_QUOTES_BROWSER") != "1" {
		t.Skip("opt-in browser regression")
	}
	a := testApp(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad JSON", 400)
			return
		}
		const answer = "Quote fixture response."
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", answer)
			return
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: answer}}}})
	}))
	defer provider.Close()
	a.settings = Settings{BaseURL: provider.URL, Model: "quote-fixture", APIKey: "synthetic-quote-key", SandboxMode: "workspace-write"}
	a.mu.Lock()
	a.storeModelAPIKeyPlaintextLocked("synthetic-quote-key")
	a.mu.Unlock()
	created := time.Now().Add(-time.Hour)
	start := created.Format(time.RFC3339Nano)
	session := &Session{ID: "quote-session", Number: 811, Title: "Quote fixtures", Created: start, Updated: start, Messages: []Message{}, Runs: []*Task{
		{ID: "quote-source", Mode: "chat", Status: "completed", Prompt: "Original user source", Created: start, WorkspaceID: a.wsID(),
			Steers: []SteerMsg{{Content: "Submitted interjection", At: created.Add(time.Second).Format(time.RFC3339Nano)}},
			Steps:  []Step{{Name: "chat", Status: "completed", Content: "Final answer", OutputSegments: []OutputSegment{{ID: "quote-stage", At: created.Add(time.Second * 2).Format(time.RFC3339Nano), Content: "Stage result <img onerror=void(0)>\n第二行 🧪"}}}}},
	}}
	for i := 1; i < 12; i++ {
		session.Runs = append(session.Runs, &Task{ID: fmt.Sprintf("quote-padding-%d", i), Mode: "chat", Status: "completed", Prompt: fmt.Sprintf("Filler %d", i), Created: created.Add(time.Minute * time.Duration(i)).Format(time.RFC3339Nano), WorkspaceID: a.wsID()})
	}
	for _, s := range []*Session{session, {ID: "quote-other", Number: 812, Title: "Unrelated session", Created: start, Updated: start, Messages: []Message{}}} {
		a.sessions[s.ID] = s
		if err := a.save(s); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(a.Handler())
	defer server.Close()
	script, err := filepath.Abs("../../scripts/browser-session-quotes.cjs")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("node", script)
	command.Env = append(os.Environ(), "AIDE_TEST_URL="+server.URL, "AIDE_TEST_TOKEN="+a.token)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("session quotes browser: %v\n%s", err, output)
	}
	t.Log(string(output))
}
