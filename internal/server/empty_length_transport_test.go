package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A fresh, verified bridge read ends one stall. A later failure must retain
// the read receipt and obey the normal transport retry and cancellation policy.
func TestEmptyLengthTransportAfterBenchProgress(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		status                   int
		emptyLength, cancelRetry bool
	}{
		{"read_then_503", 503, false, false},
		{"length_then_read_then_503", 503, true, false},
		{"length_then_read_then_429", 429, true, false},
		{"cancel_during_backoff", 503, true, true},
		{"do_not_retry_422", 422, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: newID(), Mode: "chat", Status: "running", Profile: "default", Prompt: "Inspect /app/fixture.txt and report its contents.",
				Model: "fixture", BenchMetrics: &terminalBenchMetrics{},
				TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat", Status: "running"}}, Steer: make(chan string, 1),
				AgentToolsSet: true, AgentTools: []string{"run_shell", "read_file", "write_file", "view_image"}}
			s := &Session{ID: newID(), Runs: []*Task{task}, TerminalBenchBridgeRequired: true, ApprovalMode: sessionApprovalAssistedAuto}
			a.sessions[s.ID] = s
			const proof = "fixture-482"
			var reads, requests, failures, replies atomic.Int32
			bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Op, Path string }
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/fixture.txt" {
					t.Error("invalid bridge request")
					http.Error(w, "invalid", 400)
					return
				}
				reads.Add(1)
				jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "v1", Hash: approvalFingerprint(proof), Content: proof})
			}))
			defer bridge.Close()
			a.benchBridges = map[string]terminalBenchBridge{s.ID: {SessionID: s.ID, URL: bridge.URL, Token: "fixture"}}

			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []Message
					Tools    []any
					Model    string
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || !declaredToolNames(body.Tools)["read_file"] || body.Model != "fixture" {
					t.Error("invalid model request")
					http.Error(w, "invalid", 400)
					return
				}
				n := requests.Add(1)
				if tc.emptyLength {
					if n == 1 {
						sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{},"finish_reason":"length"}]}`})
						return
					}
					n--
				}
				if n == 1 {
					call := readCall("read_file", `{"path":"/app/fixture.txt"}`)
					call.ID = "proof-read"
					outputLimitSSECalls(w, []ToolCall{call})
					return
				}
				// The failure is injected only after we observe a successful, fresh tool result.
				seen := false
				for _, m := range body.Messages {
					if m.Role == "tool" && m.ToolCallID == "proof-read" && strings.Contains(m.Content, proof) {
						seen = true
					}
				}
				if !seen {
					t.Error("fresh tool receipt missing from next model request")
					http.Error(w, "invalid", 400)
					return
				}
				if n == 2 {
					failures.Add(1)
					http.Error(w, "fixture unavailable", tc.status)
					return
				}
				replies.Add(1)
				sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"fixture-482"},"finish_reason":"stop"}]}`})
			}))
			defer provider.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if tc.cancelRetry {
				events, unsubscribe := a.subscribeStream(task.ID)
				defer unsubscribe()
				go func() {
					for {
						select {
						case <-ctx.Done():
							return
						case event, ok := <-events:
							if !ok {
								return
							}
							if event.Event == "note" && strings.Contains(event.Text, "正在自动重试") {
								cancel()
								return
							}
						}
					}
				}()
			}
			out, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "fixture"},
				[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 8192},
				filterTaskTools(task, builtinTools), task, nil, 0)
			if reads.Load() != 1 || len(task.ToolUses) != 1 || !strings.Contains(task.ToolUses[0].Result, proof) {
				t.Fatal("expected exactly one successful read")
			}
			if failures.Load() != 1 {
				t.Fatal("expected to inject one provider failure")
			}
			if m := task.BenchMetrics.Usage["model"]; m.Count != int(requests.Load()) || m.Total != task.Usage.Total || task.BenchMetrics.ModelMismatch {
				t.Fatalf("usage disagrees with requests=%d or task total=%d: %+v", requests.Load(), task.Usage.Total, m)
			}
			if tc.cancelRetry || tc.status == http.StatusUnprocessableEntity {
				if err == nil || requests.Load() != 3 || replies.Load() != 0 || errors.Is(err, context.Canceled) != tc.cancelRetry || errors.Is(err, errDeliveryIncomplete) {
					t.Fatalf("expected direct stop: requests=%d err=%v", requests.Load(), err)
				}
				return
			}
			if err != nil || out != proof || replies.Load() != 2 || task.AgentReviewCount != 1 {
				t.Fatalf("did not recover after new tool progress: requests=%d out=%q err=%v", requests.Load(), out, err)
			}
		})
	}
}
