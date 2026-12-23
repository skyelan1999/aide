package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHeadlessAllowedToolsEmpty(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allowed []string
		count   int
	}{
		{"omitted", nil, -1},
		{"null", nil, -1},
		{"empty", []string{}, 0},
		{"one", []string{"read_file"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			counts := make(chan int, 1)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Tools []json.RawMessage `json:"tools"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					counts <- -1
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				select {
				case counts <- len(request.Tools):
				default:
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\ndata: [DONE]\n\n")
			}))
			defer provider.Close()
			a.mu.Lock()
			a.settings.BaseURL, a.settings.Model = provider.URL, "fixture"
			a.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			sid, err := a.runDriver().newSession(ctx, "Headless allowlist regression")
			if err != nil {
				t.Fatal(err)
			}
			a.mu.Lock()
			a.sessions[sid].TitleSource = "manual"
			a.mu.Unlock()
			var runID string
			if tc.name == "omitted" {
				req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sid+"/runs", strings.NewReader(`{"prompt":"Reply OK.","mode":"chat","maxTurns":2,"timeoutSec":10}`)).WithContext(ctx)
				req.SetPathValue("id", sid)
				rec := httptest.NewRecorder()
				a.startTask(rec, req)
				var task Task
				if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &task) != nil {
					t.Fatalf("start failed: %d", rec.Code)
				}
				runID = task.ID
			} else {
				started, err := a.runDriver().Start(ctx, HeadlessStartOptions{SessionID: sid, Prompt: "Reply OK.", AllowedTools: tc.allowed, MaxTurns: 2, TimeoutSec: 10})
				if err != nil {
					t.Fatal(err)
				}
				runID = started.RunID
			}
			result, err := a.runDriver().Wait(ctx, sid, runID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "completed" {
				t.Fatalf("run did not complete: %s", result.Status)
			}
			select {
			case count := <-counts:
				if (tc.count < 0 && count <= 0) || (tc.count >= 0 && count != tc.count) {
					t.Fatalf("allowedTools=%s exposed %d tools; want %d", tc.name, count, tc.count)
				}
			case <-ctx.Done():
				t.Fatal("provider was not called")
			}
		})
	}
}
