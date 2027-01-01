package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestArkFlashEmptyLengthScope(t *testing.T) {
	const endpoint = "https://ark.cn-beijing.volces.com/api/v3"
	const flash = "deepseek-v4-1-flash-261214"
	for _, cfg := range []Settings{
		{BaseURL: endpoint, Model: flash, ReasoningEffort: "off"},
		{BaseURL: endpoint, Model: "another-model", ReasoningEffort: "max"},
		{BaseURL: "https://api.deepseek.com/v1", Model: flash, ReasoningEffort: "max"},
		{BaseURL: endpoint + "/other", Model: flash, ReasoningEffort: "high"},
	} {
		if retry, changed := outputLimitRecoveryRequest(cfg, 1); changed || retry.ReasoningEffort != cfg.ReasoningEffort {
			t.Fatalf("unexpected recovery override for %s on %s", cfg.Model, cfg.BaseURL)
		}
	}
}

func TestArkFlashEmptyLengthProseAndPhaseBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, mode, first string
		rounds            []string
	}{
		{"question", "chat", "chat", []string{"stall", "answer"}},
		{"workflow", "workflow", "plan", []string{"stall", "answer", "normal", "proposal stall", "proposal", "normal"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Thinking struct{ Type string } `json:"thinking"`
					Tools    []any                 `json:"tools"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				n := int(requests.Add(1))
				if n > len(tc.rounds) {
					t.Errorf("unexpected request %d", n)
					w.WriteHeader(400)
					return
				}
				step := tc.rounds[n-1]
				want := "enabled"
				if step == "answer" || step == "proposal" {
					want = "disabled"
				}
				if body.Thinking.Type != want || (len(body.Tools) == 0) != strings.HasPrefix(step, "proposal") {
					t.Errorf("round %d (%s): thinking=%s want=%s tools=%d", n, step, body.Thinking.Type, want, len(body.Tools))
				}
				switch step {
				case "stall", "proposal stall":
					sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{},"finish_reason":"length"}]}`)
				case "proposal":
					sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{"content":"{}"},"finish_reason":"stop"}]}`)
				default:
					sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{"content":"4"},"finish_reason":"stop"}]}`)
				}
			}))
			defer srv.Close()
			target, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			base := http.DefaultTransport
			http.DefaultTransport = responsesTestTransport{target, base}
			t.Cleanup(func() { http.DefaultTransport = base })
			a := testApp(t)
			cfg := Settings{Model: "deepseek-v4-1-flash-261214", BaseURL: "https://ark.cn-beijing.volces.com/api/v3", ReasoningEffort: "max"}
			cfg.Models = []ModelRef{{ID: cfg.Model, ContextWindow: 65536}}
			a.settings = cfg
			task := &Task{ID: newID(), Mode: tc.mode, Model: cfg.Model, Status: "running", Prompt: "What is 2+2?", Strategy: "manual", Profile: "default", Steer: make(chan string, 4), Steps: []Step{{Name: tc.first}}}
			session := &Session{ID: newID(), Runs: []*Task{task}}
			a.sessions[session.ID] = session
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			a.execute(ctx, session, task, cfg, nil, []Message{{Role: "user", Content: task.Prompt}}, map[string]Change{}, ProfileParams{MaxTokens: 8192})
			if task.Status != "completed" || int(requests.Load()) != len(tc.rounds) || task.Steps[len(task.Steps)-1].Content != "4" {
				t.Fatalf("status=%s requests=%d err=%s", task.Status, requests.Load(), task.Error)
			}
		})
	}
}

func TestArkFlashEmptyLengthToolRecovery(t *testing.T) {
	const model = "deepseek-v4-1-flash-261214"
	for _, tc := range []struct {
		name   string
		resume bool
		steps  []string
		pause  bool
	}{
		{"automatic", false, []string{"stall", "recover", "answer", "answer"}, false},
		{"manual checkpoint", true, []string{"recover", "answer", "answer"}, false},
		{"bounded", false, []string{"stall", "still empty"}, true},
		{"bounded manual", true, []string{"still empty"}, true},
		{"plan alone is not progress", false, []string{"stall", "plan", "stall"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			var firstBudget atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model     string                `json:"model"`
					Thinking  struct{ Type string } `json:"thinking"`
					Effort    string                `json:"reasoning_effort"`
					MaxTokens int                   `json:"max_tokens"`
					Tools     []any                 `json:"tools"`
					Messages  []struct {
						Reason  *string `json:"reasoning_content"`
						Content string  `json:"content"`
						ID      string  `json:"tool_call_id"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				n := int(requests.Add(1))
				if n > len(tc.steps) {
					t.Errorf("unbounded recovery request %d", n)
					w.WriteHeader(400)
					return
				}
				step := tc.steps[n-1]
				off := step == "recover" || step == "still empty" || step == "plan"
				wantThinking, wantEffort := "enabled", "max"
				if off {
					wantThinking, wantEffort = "disabled", ""
				}
				if body.Model != model || body.Thinking.Type != wantThinking || body.Effort != wantEffort || len(body.Tools) == 0 || body.MaxTokens > 32768 || body.MaxTokens <= 0 {
					t.Errorf("request %d (%s): model=%s thinking=%s effort=%s tools=%d budget=%d", n, step, body.Model, body.Thinking.Type, body.Effort, len(body.Tools), body.MaxTokens)
				}
				prior, replay, nudges := false, false, 0
				for _, m := range body.Messages {
					prior = prior || m.ID == "previous"
					replay = replay || m.Reason != nil
					if m.Content == outputLimitNudge {
						nudges++
					}
				}
				if !prior || replay == off || off && nudges != 1 {
					t.Errorf("request %d: receipt=%v replay=%v nudges=%d", n, prior, replay, nudges)
				}
				if n == 1 {
					firstBudget.Store(int32(body.MaxTokens))
				} else if off && body.MaxTokens <= int(firstBudget.Load()) {
					t.Errorf("recovery budget still includes omitted reasoning: %d -> %d", firstBudget.Load(), body.MaxTokens)
				}
				switch step {
				case "stall", "still empty":
					sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"reasoning_content":"fixture"}}]}`, `{"choices":[{"delta":{},"finish_reason":"length"}]}`})
				case "recover":
					outputLimitSSECalls(w, []ToolCall{readCall("list_files", `{"path":"."}`)})
				case "plan":
					outputLimitSSECalls(w, []ToolCall{readCall("update_plan", `{"plan":[{"step":"Review","status":"in_progress"}]}`)})
				case "answer":
					sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`)
				}
			}))
			defer srv.Close()
			target, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			base := http.DefaultTransport
			http.DefaultTransport = responsesTestTransport{target, base}
			t.Cleanup(func() { http.DefaultTransport = base })
			a := testApp(t)
			cfg := Settings{Model: model, BaseURL: "https://ark.cn-beijing.volces.com/api/v3", ReasoningEffort: "max"}
			prev := readCall("read_file", `{"path":"sample.md"}`)
			prev.ID = "previous"
			input := []Message{
				{Role: "user", Content: "Inspect the workspace"},
				{Role: "assistant", ToolCalls: []ToolCall{prev}, DeepSeekReasoning: &deepSeekReasoning{Model: model, Text: strings.Repeat("fixture ", 3900)}},
				{Role: "tool", ToolCallID: prev.ID, Content: "previous receipt"},
			}
			window := estimateProviderRequestPromptTokens(cfg, input, builtinTools) + 14000
			a.settings.Models = []ModelRef{{ID: model, ContextWindow: window}}
			task := &Task{ID: newID(), Mode: "chat", Model: model, Status: "running", Prompt: input[0].Content, Profile: "custom-32k", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
			if tc.resume {
				input = outputLimitInstruction(input)
				task.OutputLimitRecovery, task.OutputLimitProvider = outputLimitResuming, outputLimitProviderFingerprint(cfg)
			}
			registerHarnessFixtureTask(t, a, task)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			out, _, err := a.toolLoop(ctx, cfg, input, ProfileParams{MaxTokens: 32768}, builtinTools, task, nil, 0)
			if int(requests.Load()) != len(tc.steps) {
				t.Fatalf("requests=%d, err=%v", requests.Load(), err)
			}
			if tc.pause {
				if !errors.Is(err, errDeliveryIncomplete) || task.OutputLimitRecovery != outputLimitPaused || len(task.CheckpointMessages) == 0 {
					t.Fatalf("expected resumable pause, got %q %v", out, err)
				}
			} else if task.OutputLimitRecovery != "" || !task.outputLimitBound() {
				t.Fatal("fresh tool progress must consume the retry without unpinning the provider")
			} else if err != nil || out != "done" || len(task.ToolUses) != 1 || task.ToolUses[0].Tool != "list_files" {
				t.Fatalf("out=%q uses=%d err=%v", out, len(task.ToolUses), err)
			}
		})
	}
}
