package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sseRaw 写出一段 OpenAI 兼容 SSE（含 [DONE]）。
func sseRaw(w http.ResponseWriter, fl http.Flusher, chunk string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	_, _ = w.Write([]byte("data: " + chunk + "\n\n"))
	fl.Flush()
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	fl.Flush()
}

// emptyChunk 上游正常结束但既无正文也无工具调用（d 类空响应）。
const emptyChunk = `{"choices":[{"delta":{},"finish_reason":"stop"}]}`

// TestCompleteStreamEmptyIsSentinel 验证空响应被识别为可兜底的哨兵错误，而非笼统字符串。
func TestCompleteStreamEmptyIsSentinel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		sseRaw(w, fl, emptyChunk)
	}))
	defer srv.Close()

	cfg := Settings{BaseURL: srv.URL, Model: "test"}
	_, _, _, _, err := completeStream(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, func(string) {}, nil)
	if !isEmptyCompletionErr(err) {
		t.Fatalf("err = %v, want emptyCompletionErr", err)
	}
	if !strings.Contains(err.Error(), "没有返回文本内容") {
		t.Fatalf("err message = %v", err)
	}
}

// TestCompleteStreamEmptyCarriesFinishReason 验证 length 截断类空响应把 finish_reason 带进错误。
func TestCompleteStreamEmptyCarriesFinishReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		sseRaw(w, fl, `{"choices":[{"delta":{},"finish_reason":"length"}]}`)
	}))
	defer srv.Close()

	cfg := Settings{BaseURL: srv.URL, Model: "test"}
	_, _, _, _, err := completeStream(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, func(string) {}, nil)
	if !isEmptyCompletionErr(err) {
		t.Fatalf("err = %v, want emptyCompletionErr", err)
	}
	if !strings.Contains(err.Error(), "length") {
		t.Fatalf("err = %v, should carry finish_reason=length", err)
	}
}

// TestToolLoopEmptyFallbackRecovers 第一轮空响应后，注入提示再问，第二轮模型给出结论：
// 不再“未返回回答”，而是拿到最终正文，且提示进入对话链。
func TestToolLoopEmptyFallbackRecovers(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if streaming, _ := body["stream"].(bool); !streaming {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "主题"}}}})
			return
		}
		fl, _ := w.(http.Flusher)
		switch n.Add(1) {
		case 1:
			sseRaw(w, fl, emptyChunk) // 空响应
		default:
			sseRaw(w, fl, `{"choices":[{"delta":{"content":"最终结论"}}]}`)
		}
	}))
	defer srv.Close()

	a := testApp(t)
	cfg := Settings{BaseURL: srv.URL, Model: "test"}
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	input := []Message{{Role: "user", Content: "画个户型"}}
	registerHarnessFixtureTask(t, a, task)
	out, chain, err := a.toolLoop(ctx, cfg, input, ProfileParams{}, nil, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatalf("toolLoop err = %v", err)
	}
	if out != "最终结论" {
		t.Fatalf("out = %q, want 最终结论（兜底续接应成功）", out)
	}
	nudge := false
	for _, m := range chain {
		if m.Role == "user" && strings.Contains(m.Content, "系统提示") {
			nudge = true
		}
	}
	if !nudge {
		t.Fatalf("chain 缺少续接提示: %+v", chain)
	}
}

// TestToolLoopEmptyFallbackExhausted 连续空响应耗尽兜底次数后：
// 保留对话链并暂停，避免把空响应提示作为成功交付。
func TestToolLoopEmptyFallbackExhausted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if streaming, _ := body["stream"].(bool); !streaming {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "主题"}}}})
			return
		}
		fl, _ := w.(http.Flusher)
		sseRaw(w, fl, emptyChunk)
	}))
	defer srv.Close()

	a := testApp(t)
	cfg := Settings{BaseURL: srv.URL, Model: "test"}
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	input := []Message{{Role: "user", Content: "画个户型"}}
	registerHarnessFixtureTask(t, a, task)
	out, chain, err := a.toolLoop(ctx, cfg, input, ProfileParams{}, nil, task, map[string]Change{}, 0)
	if !errors.Is(err, errDeliveryIncomplete) || !strings.Contains(err.Error(), "3 次") || out != "" {
		t.Fatalf("out=%q err=%v, want resumable failure after three empty responses", out, err)
	}
	if len(chain) < 1 {
		t.Fatal("对话链必须保留，不能像旧版那样丢弃")
	}
	nudges := 0
	for _, m := range chain {
		if m.Role == "user" && strings.Contains(m.Content, "系统提示") {
			nudges++
		}
	}
	if nudges != 2 {
		t.Fatalf("nudges = %d, want 2（最多自动续接 2 次）", nudges)
	}

	// A real proposal still proceeds to the ordinary approval stage.
	task.Files = []Change{{Path: "draft.txt"}}
	out, _, err = a.toolLoop(ctx, cfg, input, ProfileParams{}, nil, task, map[string]Change{}, 0)
	if err != nil || !strings.Contains(out, "1 项文件提案") {
		t.Fatalf("proposal unavailable for review: out=%q err=%v", out, err)
	}
}

// TestToolLoopUpstreamErrorPreservesChain 上游 500：返回真实错误（含状态码），
// 但对话链不再被丢弃（旧版 return "", nil, err 会丢掉全部工具历史）。
func TestToolLoopUpstreamErrorPreservesChain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	defer srv.Close()

	a := testApp(t)
	cfg := Settings{BaseURL: srv.URL, Model: "test"}
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	input := []Message{{Role: "user", Content: "hi"}}
	registerHarnessFixtureTask(t, a, task)
	_, chain, err := a.toolLoop(ctx, cfg, input, ProfileParams{}, nil, task, map[string]Change{}, 0)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want 含 500 的真实上游错误", err)
	}
	if chain == nil || len(chain) == 0 {
		t.Fatal("上游错误也必须保留对话链")
	}
}

// TestAnalyzeShellFailureDwgHint distinguishes a missing executable from a
// blanket claim that the runtime cannot read/convert DWG files.
func TestAnalyzeShellFailureDwgHint(t *testing.T) {
	out := analyzeShellFailure("dwgwrite -o /workspace/x.dwg /workspace/x.dxf", "bash: dwgwrite: command not found", 127, nil)
	if !strings.Contains(out, "命令不存在") || strings.Contains(out, "无法直接生成或转换") {
		t.Fatalf("missing DWG executable misdiagnosed: %s", out)
	}
	out2 := analyzeShellFailure("apt-get install libredwg-dev", "permission denied", 1, nil)
	if !strings.Contains(out2, "apt") && !strings.Contains(out2, "root") {
		t.Fatalf("apt 失败未提示无 root: %s", out2)
	}
}

func TestStreamErrorAfterToolFragment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sseSeq(w, w.(http.Flusher), []string{
			`{"choices":[{"delta":{"content":"partial","tool_calls":[{"index":0,"id":"fragment","function":{"name":"write_file","arguments":"{"}}]}}]}`,
			`{"error":{"message":"Codex request timed out fixture-secret","type":"bridge_error"},"usage":{"total_tokens":23}}`,
		})
	}))
	defer srv.Close()
	cfg := Settings{BaseURL: srv.URL, APIKey: "fixture-secret", Model: "test"}
	out, calls, usage, _, err := completeStream(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "Codex request timed out") || strings.Contains(err.Error(), cfg.APIKey) || out != "partial" || len(calls) != 0 || usage.Total != 23 {
		t.Fatalf("out=%q calls=%d tokens=%d err=%v", out, len(calls), usage.Total, err)
	}
}

func TestStreamFailureCheckpointResume(t *testing.T) {
	for _, tc := range []struct {
		name, chunk, code, reason string
		attempts                  int32
	}{
		{"BridgeTimeout", `{"error":{"message":"Codex request timed out","type":"bridge_error"}}`, "TIMEOUT", "Codex request timed out", 3},
		{"EarlyEOF", `{"choices":[]}`, "CONNECTION_FAILED", "EOF", 3},
		{"Empty", emptyChunk, "EMPTY_RESPONSE", "3 次", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Stream   bool
					Messages []Message
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if !body.Stream {
					jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "fixture title"}}}})
					return
				}
				n := attempts.Add(1)
				switch {
				case n == 1:
					outputLimitSSECalls(w, []ToolCall{readCall("read_file", `{"path":"evidence.txt"}`)})
				case n <= 1+tc.attempts:
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\n", tc.chunk)
					if tc.chunk == emptyChunk {
						fmt.Fprint(w, "data: [DONE]\n\n")
					}
				default:
					found := false
					for _, m := range body.Messages {
						if m.Role == "tool" && strings.Contains(m.Content, "receipt-967") {
							found = true
						}
					}
					if !found {
						t.Error("resumed request missing original tool result")
					}
					sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{"content":"receipt-967"},"finish_reason":"stop"}]}`)
				}
			}))
			defer srv.Close()
			a := testApp(t)
			a.settings.BaseURL, a.settings.Model = srv.URL, "test"
			a.settings.Models = nil
			a.settings.ModelProviders = nil
			if err := os.WriteFile(filepath.Join(a.workPath, "evidence.txt"), []byte("receipt-967"), 0600); err != nil {
				t.Fatal(err)
			}
			session := &Session{ID: newID()}
			task := &Task{ID: newID(), Mode: "chat", Prompt: "读取 evidence.txt 并回答内容", Status: "running", Model: "test", Strategy: "manual", Profile: "default", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: "local", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 4)}
			session.Runs = []*Task{task}
			a.mu.Lock()
			a.sessions[session.ID] = session
			a.mu.Unlock()
			cfg, _ := settingsForSelectedModel(a.settings, task.Model)
			a.execute(context.Background(), session, task, cfg, []Message{{Role: "user", Content: task.Prompt}}, nil, map[string]Change{}, ProfileParams{})
			if task.Status != "paused" || !task.CanResume || task.CheckpointStep != "chat" || !strings.Contains(task.Error, tc.reason) || attempts.Load() != 1+tc.attempts || len(task.Files) != 0 || len(task.ToolUses) != 1 {
				t.Fatalf("status=%s resume=%v requests=%d tools=%d files=%d err=%s", task.Status, task.CanResume, attempts.Load(), len(task.ToolUses), len(task.Files), task.Error)
			}
			if n := len(task.RequestSnapshots); n == 0 || task.RequestSnapshots[n-1].FailureCode != tc.code {
				t.Fatalf("missing %s snapshot", tc.code)
			}
			requireStatus(t, request(a, "POST", "/api/sessions/"+session.ID+"/runs/"+task.ID+"/resume", map[string]any{}), 202)
			resumed := waitFileApplyFollowupWithin(t, a, session, "completed", 30*time.Second)
			if resumed.ResumedFrom != task.ID || len(resumed.ToolUses) != 1 || len(resumed.Steps) == 0 || !strings.Contains(resumed.Steps[0].Content, "receipt-967") {
				t.Fatalf("resumedFrom=%q tools=%d requests=%d", resumed.ResumedFrom, len(resumed.ToolUses), attempts.Load())
			}
		})
	}
}
