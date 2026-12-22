package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTerminalBenchReadRecoveryScope(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	call := readCall("read_file", `{"path":"/app/input.txt"}`)
	full := terminalBenchSuppressedReadPrefix + "Harbor file /app/input.txt SHA256 " + strings.Repeat("a", 64) + "）。"
	for _, tc := range []struct {
		name   string
		task   *Task
		call   ToolCall
		result string
		count  int
		want   bool
	}{
		{"full", task, call, full, 3, true},
		{"first repeat", task, call, full, 1, false},
		{"already attempted", task, call, full, 4, false},
		{"ordinary task", &Task{}, call, full, 3, false},
		{"other tool", task, readCall("write_file", "{}"), full, 3, false},
		{"partial", task, call, terminalBenchSuppressedReadPrefix + "Harbor file /app/input.txt rangeSHA256=abc more=true", 3, false},
		{"missing", task, call, terminalBenchSuppressedReadPrefix + "Harbor file missing: /app/input.txt", 3, false},
		{"different path", task, readCall("read_file", `{"path":"/app/other.txt"}`), full, 3, false},
		{"requested range", task, readCall("read_file", `{"path":"/app/input.txt","byteOffset":0,"byteLimit":10}`), full, 3, false},
		{"invalid digest", task, call, terminalBenchSuppressedReadPrefix + "Harbor file /app/input.txt SHA256 abc）。", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := terminalBenchShouldRecoverRead(tc.task, tc.call, tc.result, tc.count); got != tc.want {
				t.Fatalf("recovery=%v want %v", got, tc.want)
			}
		})
	}
	read := map[string]any{"type": "function", "function": map[string]any{"name": "read_file"}}
	tools := []any{read, writeFileTool}
	filtered, ok := withoutTerminalBenchReadTool(tools)
	if !ok || declaredToolNames(filtered)["read_file"] || !declaredToolNames(filtered)["write_file"] ||
		!declaredToolNames(tools)["read_file"] {
		t.Fatal("request-local filtering changed the original tools or removed another tool")
	}
	if _, ok := withoutTerminalBenchReadTool([]any{read}); ok {
		t.Fatal("cannot remove the only available tool")
	}
}

func TestTerminalBenchReadRecoveryRestoresTool(t *testing.T) {
	for _, scenario := range []string{"request_other_file", "undeclared_read"} {
		t.Run(scenario, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "Inspect two fixture files.",
				TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat", Status: "running"}}, Steer: make(chan string, 1)}
			session := &Session{ID: newID(), Runs: []*Task{task}, TerminalBenchBridgeRequired: true, ApprovalMode: sessionApprovalAssistedAuto}
			a.sessions[session.ID] = session
			bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Op, Path string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Op != "read" {
					t.Error("unexpected bridge operation")
					http.Error(w, "invalid", 400)
					return
				}
				content := "fixture " + req.Path
				jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "v1", Hash: approvalFingerprint(content), Content: content})
			}))
			defer bridge.Close()
			a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: bridge.URL, Token: "fixture"}}
			var count atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Tools    []any     `json:"tools"`
					Messages []Message `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					http.Error(w, "invalid", 400)
					return
				}
				n := int(count.Add(1))
				names := declaredToolNames(body.Tools)
				if names["read_file"] != (n != 5) {
					t.Errorf("round %d read_file=%v", n, names["read_file"])
				}
				msg := Message{Role: "assistant"}
				switch {
				case n <= 4:
					call := readCall("read_file", `{"path":"/app/input.txt"}`)
					call.ID = fmt.Sprintf("read-%d", n)
					msg.ToolCalls = []ToolCall{call}
				case n == 5 && scenario == "request_other_file":
					if !strings.Contains(body.Messages[len(body.Messages)-1].Content, terminalBenchReadNeededPrefix) {
						t.Error("missing recovery instruction")
					}
					msg.Content = terminalBenchReadNeededPrefix + " /app/other.txt"
				case n == 5:
					call := readCall("read_file", `{"path":"/app/other.txt"}`)
					call.ID = "unadvertised"
					msg.ToolCalls = []ToolCall{call}
				case n == 6:
					if scenario == "undeclared_read" {
						closed := false
						for _, m := range body.Messages {
							if m.Role == "tool" && m.ToolCallID == "unadvertised" && strings.Contains(m.Content, "未执行") {
								closed = true
							}
						}
						if !closed {
							t.Error("rejected call was not closed before the next request")
						}
					}
					call := readCall("read_file", `{"path":"/app/other.txt"}`)
					call.ID = "other"
					msg.ToolCalls = []ToolCall{call}
				default:
					msg.Content = "Both fixture files were inspected."
				}
				finish := "stop"
				if len(msg.ToolCalls) > 0 {
					finish = "tool_calls"
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": msg}}})
			}))
			defer provider.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "fixture"},
				[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512},
				builtinTools, task, nil, 0)
			if err != nil || count.Load() < 7 || count.Load() > 9 {
				t.Fatalf("requests=%d err=%v tool_uses=%d", count.Load(), err, len(task.ToolUses))
			}
			if len(task.ToolUses) != 5 || task.ToolUses[4].CallID != "other" {
				t.Fatalf("unexpected executed tools: %+v", task.ToolUses)
			}
		})
	}
}
