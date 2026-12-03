package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeepSeekChatThinkingParameters(t *testing.T) {
	temp, top, penalty := 0.2, 0.9, 0.5
	params := ProfileParams{Temperature: &temp, TopP: &top, FrequencyPenalty: &penalty, PresencePenalty: &penalty, MaxTokens: 32768}
	for _, tc := range []struct {
		model, effort, mode, wire string
		top                       any
	}{
		{"deepseek-flash", "auto", "enabled", "", 0.95},
		{"deepseek-flash", "minimal", "enabled", "low", 0.95},
		{"deepseek-v4-flash", "medium", "enabled", "high", 0.95},
		{"deepseek-v4-flash-vision-exp", "xhigh", "enabled", "high", 0.95},
		{"deepseek-flash", "ultra", "enabled", "max", 0.95},
		{"deepseek-flash", "off", "disabled", "", nil},
		{"deepseek-v4-pro", "max", "enabled", "max", nil},
		{"deepseek-v4-pro", "off", "disabled", "", 0.9},
	} {
		t.Run(tc.model+"/"+tc.effort, func(t *testing.T) {
			cfg := Settings{BaseURL: "https://api.deepseek.com/v1", Model: tc.model, ReasoningEffort: tc.effort}
			body := buildChatBody(cfg, nil, params, nil, true)
			wire, _ := body["reasoning_effort"].(string)
			if body["thinking"].(map[string]string)["type"] != tc.mode || wire != tc.wire || body["top_p"] != tc.top || body["max_tokens"] != 32768 {
				t.Fatalf("unexpected request: %#v", body)
			}
			for _, key := range []string{"temperature", "frequency_penalty", "presence_penalty"} {
				if (body[key] == nil) != (tc.mode == "enabled") {
					t.Fatalf("incorrect sampling parameter %q: %#v", key, body)
				}
			}
			if c := adaptedReasoningEffort(cfg, tc.effort); tc.wire != "" && c != tc.wire {
				t.Fatalf("selection mapped %q to %q, want %q", tc.effort, c, tc.wire)
			}
		})
	}
	for _, base := range []string{"http://api.deepseek.com", "https://api.deepseek.com:8787/v1", "https://api.deepseek.com.example/v1", "https://api.deepseek.com/anthropic", "https://api.deepseek.com/beta", "https://proxy.example/v1"} {
		if family := deepSeekChatFamily(Settings{BaseURL: base, Model: "deepseek-flash"}); family != "" {
			t.Errorf("non-target route %s recognized as %s", base, family)
		}
	}
}

func TestDeepSeekNativeStreamToolContinuation(t *testing.T) {
	cfg := Settings{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-flash", ReasoningEffort: "max"}
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "fixture"}}}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	requests := 0
	http.DefaultTransport = supportRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != "https://api.deepseek.com/v1/chat/completions" {
			t.Fatalf("unexpected route: %s", r.URL)
		}
		var body struct {
			Messages []map[string]json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		header := http.Header{"Content-Type": []string{"text/event-stream"}}
		var payload string
		switch requests {
		case 1:
			payload = "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"first \"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"第二段\",\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"fixture\",\"arguments\":\"{}\"}}]}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"
		case 2:
			if len(body.Messages) != 3 || string(body.Messages[1]["reasoning_content"]) != `"first 第二段"` ||
				string(body.Messages[2]["tool_call_id"]) != `"call_1"` || body.Messages[2]["reasoning_content"] != nil {
				t.Fatalf("tool continuation did not replay exact reasoning and match the result: %+v", body.Messages)
			}
			header.Set("Content-Type", "application/json")
			payload = `{"choices":[{"finish_reason":"stop","message":{"content":"answer","reasoning_content":"previous final reasoning"}}]}`
		case 3:
			if len(body.Messages) != 5 || string(body.Messages[3]["reasoning_content"]) != `"previous final reasoning"` {
				t.Fatalf("tool-free reply's reasoning missing from second turn: %+v", body.Messages)
			}
			header.Set("Content-Type", "application/json")
			payload = `{"choices":[{"finish_reason":"stop","message":{"content":"next answer","reasoning_content":"next reasoning"}}]}`
		default:
			t.Fatalf("extra request %d", requests)
		}
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	ctx := context.Background()
	input := []Message{{Role: "user", Content: "test"}}
	var reasoning strings.Builder
	record := func(s string) { reasoning.WriteString(s) }
	out, calls, usage, finish, err := completeStream(ctx, cfg, input, ProfileParams{}, tools, nil, nil, record)
	if err != nil || out != "" || len(calls) != 1 || finish != "tool_calls" || reasoning.String() != "first 第二段" {
		t.Fatalf("invalid streaming first response: %q %v %q %v", out, calls, finish, err)
	}
	input = append(input, providerAssistantMessage(cfg, out, calls, usage), Message{Role: "tool", ToolCallID: calls[0].ID, Content: "result"})
	// Emulate saving and loading the same tool checkpoint.
	checkpoint, _ := json.Marshal(input)
	input = nil
	if err := json.Unmarshal(checkpoint, &input); err != nil {
		t.Fatal(err)
	}
	reasoning.Reset()
	out, calls, usage, _, err = completeStream(ctx, cfg, input, ProfileParams{}, tools, nil, nil, record)
	if err != nil || out != "answer" || len(calls) != 0 || reasoning.String() != "previous final reasoning" {
		t.Fatalf("JSON fallback failed: %q %v %v", out, calls, err)
	}
	input = append(input, providerAssistantMessage(cfg, out, calls, usage), Message{Role: "user", Content: "next"})
	out, _, usage, err = complete(ctx, cfg, input, ProfileParams{}, tools, nil)
	if err != nil || out != "next answer" || usage.deepSeekReasoning == nil || usage.deepSeekReasoning.Text != "next reasoning" {
		t.Fatalf("non-stream continuation failed: %q %v", out, err)
	}
	for _, tc := range []struct {
		config Settings
		tools  []any
	}{
		{cfg, nil},
		{Settings{BaseURL: cfg.BaseURL, Model: cfg.Model, ReasoningEffort: "off"}, tools},
		{Settings{BaseURL: "https://proxy.example/v1", Model: cfg.Model}, tools},
		{Settings{BaseURL: cfg.BaseURL, Model: "deepseek-v4-pro"}, tools},
	} {
		body, _ := json.Marshal(buildChatBody(tc.config, input, ProfileParams{}, tc.tools, false))
		if strings.Contains(string(body), "previous final reasoning") || strings.Contains(string(body), "first 第二段") ||
			strings.Contains(string(body), "deepSeekReasoning") {
			t.Fatal("reasoning leaked outside its matching tool request")
		}
	}
}

func TestDeepSeekWorkflowPersistsAndReplaysFinalReasoning(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	hops := 0
	http.DefaultTransport = supportRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Stream   bool
			Messages []struct {
				Role, Content string
				Reason        string `json:"reasoning_content"`
				CallID        string `json:"tool_call_id"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		reply := `{"choices":[{"message":{"content":"fixture title"}}]}`
		if body.Stream {
			hops++
			switch hops {
			case 1:
				reply = `{"choices":[{"finish_reason":"tool_calls","message":{"content":"","reasoning_content":"tool reasoning","tool_calls":[{"id":"ds-read","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"sample.txt\"}"}}]}}]}`
			case 2:
				var previous, result bool
				for _, m := range body.Messages {
					previous = previous || m.Role == "assistant" && m.Reason == "tool reasoning"
					result = result || m.Role == "tool" && m.CallID == "ds-read" && strings.Contains(m.Content, "ACTUAL_FILE_CONTENT")
				}
				if !previous || !result {
					t.Fatalf("workflow did not send original reasoning and real read result: %+v", body.Messages)
				}
				reply = `{"choices":[{"finish_reason":"stop","message":{"content":"读取完成。","reasoning_content":"durable final reasoning"}}]}`
			case 3:
				// Aide's normal completion review itself is another tools-enabled
				// request, despite the previous request ending without a tool call.
				var replayed bool
				for _, m := range body.Messages {
					replayed = replayed || m.Role == "assistant" && m.Reason == "durable final reasoning"
				}
				if !replayed {
					t.Fatalf("completion review lost previous plain reply reasoning: %+v", body.Messages)
				}
				reply = `{"choices":[{"finish_reason":"stop","message":{"content":"核对完成。","reasoning_content":"review final reasoning"}}]}`
			case 4:
				for _, m := range body.Messages {
					if m.Role == "assistant" && strings.HasSuffix(m.Content, "核对完成。") && m.Reason == "review final reasoning" {
						reply = `{"choices":[{"finish_reason":"stop","message":{"content":"第二轮完成。"}}]}`
						break
					}
				}
				if !strings.Contains(reply, "第二轮完成") {
					t.Fatalf("new session turn did not receive previous final assistant reasoning: %+v", body.Messages)
				}
			default:
				t.Fatalf("unexpected stream %d", hops)
			}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})

	a := testApp(t)
	a.settings.BaseURL, a.settings.Model = "https://api.deepseek.com/v1", "deepseek-flash"
	a.settings.Models, a.settings.ModelProviders = nil, nil
	a.settings.ReasoningEffort = "max"
	a.approvalPolicy.Enabled = false
	if err := os.WriteFile(filepath.Join(a.workPath, "sample.txt"), []byte("ACTUAL_FILE_CONTENT"), 0600); err != nil {
		t.Fatal(err)
	}
	sess := &Session{ID: "ds-fixture"}
	a.sessions[sess.ID] = sess
	run := func(id, prompt string) {
		task := &Task{ID: id, Mode: "chat", Prompt: prompt, Status: "running", Model: "deepseek-flash", Strategy: "manual", Profile: "default", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: "local", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 4)}
		sess.Runs = append(sess.Runs, task)
		input := append([]Message(nil), sess.Messages...)
		input = append(input, Message{Role: "user", Content: prompt, SourceRunID: id})
		sess.Messages = append([]Message(nil), input...)
		cfg, err := settingsForSelectedModel(a.settings, task.Model)
		if err != nil {
			t.Fatal(err)
		}
		a.execute(context.Background(), sess, task, cfg, input, input, map[string]Change{}, ProfileParams{})
		if task.Status != "completed" {
			t.Fatalf("task %s: %s %s", id, task.Status, task.Error)
		}
	}
	run("ds-first", "请读取 sample.txt")
	raw, err := os.ReadFile(SessionPath(a.dataPath, sess.ID, "active"))
	var persisted Session
	if err != nil || json.Unmarshal(raw, &persisted) != nil {
		t.Fatalf("session not saved: %v", err)
	}
	last := persisted.Messages[len(persisted.Messages)-1]
	if !strings.HasSuffix(last.Content, "核对完成。") || last.DeepSeekReasoning == nil || last.DeepSeekReasoning.Text != "review final reasoning" {
		t.Fatalf("final answer and separate reasoning were not saved: %+v", last)
	}
	sess.Messages = persisted.Messages
	run("ds-second", "继续")
	if hops != 4 {
		t.Fatalf("unexpected stream count: %d", hops)
	}
}
