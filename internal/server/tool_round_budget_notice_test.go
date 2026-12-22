package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestToolRoundBudgetNoticeMatchesFirstRequestPreview(t *testing.T) {
	a := testApp(t)
	var sent []Message
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid", 400)
			return
		}
		sent = body.Messages
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "检查完成。"}, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	policy := defaultExecutionPolicy(24)
	task := &Task{ID: newID(), Mode: "workflow", Prompt: "检查目录", Status: "running", ExecutionPolicy: &policy,
		Steps: []Step{{Name: "plan"}}, Steer: make(chan string, 1)}
	registerHarnessFixtureTask(t, a, task)
	cfg := Settings{BaseURL: provider.URL, Model: "fixture"}
	preview := a.buildContextPreviewWithTask(nil, task.Prompt, task.Mode, "", nil, cfg, ProfileParams{}, true, policy, HarnessConfig{}, task)
	if !hasToolRoundBudgetNotice(preview.Messages, toolRoundBudgetNotice(0, 24)) {
		t.Fatal("preview lacks the first budget notice")
	}
	_, _, err := a.toolLoop(context.Background(), cfg, preview.Messages, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, preview.Messages) {
		t.Fatal("first provider request differs from the context preview")
	}
}

func TestToolLoopNotifiesBeforeRoundLimit(t *testing.T) {
	a := testApp(t)
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
			Tools    []any     `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid", 400)
			return
		}
		if len(body.Tools) == 0 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "检查完成。"}, "finish_reason": "stop"}}})
			return
		}
		n := int(requests.Add(1))
		messages := fmt.Sprint(body.Messages)
		for _, message := range body.Messages {
			if strings.HasPrefix(message.Content, "【AIDE 轮次预算】") && message.Role != "system" {
				t.Errorf("round %d: budget notice must not replace the user request", n)
			}
		}
		for _, remaining := range []int{4, 1} {
			want := (remaining == 4 && n == 1) || (remaining == 1 && n == 4)
			got := strings.Contains(messages, fmt.Sprintf("【AIDE 轮次预算】本次请求包含在剩余 %d 轮内", remaining))
			if got != want {
				t.Errorf("round %d: notice for %d remaining = %v, want %v", n, remaining, got, want)
			}
		}
		msg := Message{Role: "assistant", Content: "检查完成。"}
		finish := "stop"
		if n < 4 {
			call := readCall("list_files", `{"path":"."}`)
			call.ID = fmt.Sprintf("list-%d", n)
			msg.Content = ""
			msg.ToolCalls = []ToolCall{call}
			finish = "tool_calls"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
	}))
	defer provider.Close()
	policy := defaultExecutionPolicy(4)
	task := &Task{ID: newID(), Mode: "chat", Prompt: "检查目录", Status: "running", ExecutionPolicy: &policy,
		Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1)}
	registerHarnessFixtureTask(t, a, task)
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"},
		[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || out != "检查完成。" || requests.Load() != 4 {
		t.Fatalf("output=%q err=%v requests=%d", out, err, requests.Load())
	}
}

func TestWithoutToolRoundBudgetNoticesPreservesUserMessages(t *testing.T) {
	input := []Message{
		{Role: "user", Content: toolRoundBudgetNoticePrefix + " user text"},
		{Role: "system", Content: toolRoundBudgetNotice(0, 480)},
		{Role: "tool", ToolCallID: "read", Content: "receipt"},
		{Role: "system", Content: toolRoundBudgetNotice(464, 480)},
	}
	got := withoutToolRoundBudgetNotices(input)
	if len(got) != 2 || got[0].Role != "user" || got[0].Content != input[0].Content || got[1].ToolCallID != "read" || len(input) != 4 {
		t.Fatalf("removing notices changed user or tool messages: %+v", got)
	}
}

func TestToolRoundBudgetNoticeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		round, max int
		want       string
	}{
		{0, 480, "480"}, {463, 480, ""}, {464, 480, "16"},
		{475, 480, ""}, {476, 480, "4"}, {478, 480, ""}, {479, 480, "1"},
		{0, 1, "1"}, {0, 4, "4"}, {1, 4, ""}, {3, 4, "1"},
		{-1, 4, ""}, {4, 4, ""}, {0, 0, ""},
	} {
		t.Run(fmt.Sprintf("%d_of_%d", tc.round, tc.max), func(t *testing.T) {
			got := toolRoundBudgetNotice(tc.round, tc.max)
			if tc.want == "" {
				if got != "" {
					t.Fatalf("unexpected notice: %q", got)
				}
			} else if !strings.Contains(got, "剩余 "+tc.want+" 轮内") {
				t.Fatalf("notice = %q, want %s remaining", got, tc.want)
			}
		})
	}
}
