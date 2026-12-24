package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolLoopRecoversRejectedCodexNativeToolStream(t *testing.T) {
	for _, partial := range []bool{false, true} {
		name := "no visible output"
		if partial {
			name = "partial output"
		}
		t.Run(name, func(t *testing.T) {
			var attempts atomic.Int32
			var correction atomic.Bool
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []Message `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				flusher, _ := w.(http.Flusher)
				if attempts.Add(1) == 1 {
					events := []string{}
					if partial {
						events = append(events, `{"choices":[{"delta":{"content":"partial progress","tool_calls":[{"index":0,"id":"unfinished","type":"function","function":{"name":"run_shell","arguments":"{"}}]}}]}`)
					}
					events = append(events, `{"error":{"message":"Native Codex tools are disabled for Aide requests","type":"bridge_error"}}`)
					sseSeq(w, flusher, events)
					return
				}
				for _, m := range body.Messages {
					if m.Role == "user" && strings.Contains(m.Content, "仅使用 AIDE 提供的工具") {
						correction.Store(true)
					}
				}
				sseSeq(w, flusher, []string{
					`{"choices":[{"delta":{"content":"done"}}]}`,
					`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
				})
			}))
			defer provider.Close()
			a := testApp(t)
			task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
			registerHarnessFixtureTask(t, a, task)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "run_shell", "parameters": map[string]any{"type": "object"}}}}
			out, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, tools, task, nil, 0)
			if err != nil || !strings.Contains(out, "done") {
				t.Fatalf("toolLoop output=%q err=%v", out, err)
			}
			if attempts.Load() != 2 || !correction.Load() {
				t.Fatalf("attempts=%d correction=%v, want one corrected retry", attempts.Load(), correction.Load())
			}
			if len(task.ToolUses) != 0 {
				t.Fatalf("incomplete tool call executed: %+v", task.ToolUses)
			}
		})
	}
}

func TestToolLoopBoundsRejectedCodexNativeToolRetry(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		flusher, _ := w.(http.Flusher)
		sseSeq(w, flusher, []string{`{"error":{"message":"Native Codex tools are disabled for Aide requests","type":"bridge_error"}}`})
	}))
	defer provider.Close()
	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, nil, task, nil, 0)
	if err == nil || attempts.Load() != 2 {
		t.Fatalf("err=%v attempts=%d, want a failure after one retry", err, attempts.Load())
	}
}
