package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExplicitModelCapabilitiesControlProviderFeatures(t *testing.T) {
	cfg := Settings{
		BaseURL: "http://127.0.0.1", Model: "gpt-4o-mini",
		Models: []ModelRef{{ID: "gpt-4o-mini", Capabilities: map[string]string{
			"tool_calls": "unsupported", "vision": "unsupported", "structured_output": "unsupported", "reasoning": "unsupported",
		}}},
		ReasoningEffort: "high",
	}
	if modelSupportsVision(cfg.Model, cfg.Models) {
		t.Fatal("explicit vision=unsupported must override model-name heuristic")
	}
	body := buildChatBody(cfg, []Message{{Role: "user", Content: "hi"}}, ProfileParams{ResponseFormat: "json_object"}, []any{map[string]any{"type": "function"}}, false)
	for _, key := range []string{"tools", "response_format", "thinking", "reasoning_effort"} {
		if _, ok := body[key]; ok {
			t.Errorf("unsupported capability %s was sent: %#v", key, body[key])
		}
	}
	// An explicitly unsupported feature is rejected before any network request.
	cfg.BaseURL = "not a valid URL"
	_, _, _, err := complete(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, ProfileParams{ResponseFormat: "json_object"}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "不支持结构化输出") {
		t.Fatal("structured output should be rejected locally")
	}
}

func TestCompleteStreamTextDeltas(t *testing.T) {
	// 模拟 OpenAI 兼容 SSE：逐 chunk 推 content，最后 [DONE]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"delta":{"content":"你好"}}]}`,
			`{"choices":[{"delta":{"content":"，"}}]}`,
			`{"choices":[{"delta":{"content":"世界"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		}
		for _, c := range chunks {
			_, _ = w.Write([]byte("data: " + c + "\n\n"))
			fl.Flush()
			time.Sleep(time.Millisecond)
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		fl.Flush()
	}))
	defer srv.Close()

	var deltas []string
	cfg := Settings{BaseURL: srv.URL, Model: "test-model"}
	text, calls, usage, _, err := completeStream(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, func(d string) { deltas = append(deltas, d) }, nil)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if text != "你好，世界" {
		t.Fatalf("text = %q", text)
	}
	if len(calls) != 0 {
		t.Fatalf("calls = %v", calls)
	}
	if usage.Total != 15 || usage.Estimated {
		t.Fatalf("usage = %+v", usage)
	}
	if strings.Join(deltas, "") != "你好，世界" {
		t.Fatalf("deltas = %v", deltas)
	}
}

func TestCompleteStreamToolCallAssembly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		// 第一个 chunk：给 id/name/空 arguments；后续按 index 分片 arguments
		seq := []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"pa"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"x.go\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		}
		for _, c := range seq {
			_, _ = w.Write([]byte("data: " + c + "\n\n"))
			fl.Flush()
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		fl.Flush()
	}))
	defer srv.Close()

	cfg := Settings{BaseURL: srv.URL, Model: "test-model"}
	text, calls, _, _, err := completeStream(context.Background(), cfg, []Message{}, ProfileParams{}, builtinTools[:1], nil, func(string) {}, nil)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	c := calls[0]
	if c.ID != "call_1" || c.Function.Name != "read_file" {
		t.Fatalf("call = %+v", c)
	}
	if c.Function.Arguments != `{"path":"x.go"}` {
		t.Fatalf("arguments = %q", c.Function.Arguments)
	}
	if text != "" {
		t.Fatalf("text should be empty when only tool calls: %q", text)
	}
}

func TestCompleteStreamNonSSEFallback(t *testing.T) {
	// 上游返回完整 JSON（非 event-stream）→ 走回退路径
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"fallback","tool_calls":[]}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	cfg := Settings{BaseURL: srv.URL, Model: "test-model"}
	text, _, _, _, err := completeStream(context.Background(), cfg, []Message{}, ProfileParams{}, nil, nil, func(string) {}, nil)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if text != "fallback" {
		t.Fatalf("text = %q", text)
	}
}

func TestCompleteStreamHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"bad key"}`))
	}))
	defer srv.Close()

	cfg := Settings{BaseURL: srv.URL, Model: "test-model"}
	_, _, _, _, err := completeStream(context.Background(), cfg, []Message{}, ProfileParams{}, nil, nil, func(string) {}, nil)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
}

func TestCompleteStreamStopsAfterIdleTimeout(t *testing.T) {
	closed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				close(closed)
				return
			case <-ticker.C:
				_, _ = w.Write([]byte(": keepalive\n\n"))
				fl.Flush()
			}
		}
	}))
	defer srv.Close()

	started := time.Now()
	_, _, _, _, err := completeStreamWithIdleTimeout(context.Background(), Settings{BaseURL: srv.URL, Model: "test-model"}, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, func(string) {}, nil, 40*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "没有数据") {
		t.Fatalf("expected idle timeout error, got %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("idle stream took too long to stop: %s", elapsed)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("provider request was not cancelled after idle timeout")
	}
}

func TestCompleteStreamStopsWhileWaitingForHeaders(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(map[bool]string{false: "initial", true: "compatibility retry"}[retry], func(t *testing.T) {
			closed := make(chan struct{})
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				count := requests.Add(1)
				if retry && count == 1 {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":"unsupported stream options"}`)
					return
				}
				<-r.Context().Done()
				close(closed)
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, _, _, _, err := completeStreamWithIdleTimeout(ctx, Settings{BaseURL: srv.URL, Model: "test-model"}, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, nil, nil, 80*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), "没有数据") {
				t.Fatalf("expected idle timeout while awaiting headers, got %v", err)
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("header wait was not cancelled")
			}
		})
	}
}

func TestCompleteStreamHeadersRefreshIdleTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Each wait is shorter than the idle limit, but their sum exceeds it.
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ready\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	text, _, _, _, err := completeStreamWithIdleTimeout(ctx, Settings{BaseURL: srv.URL, Model: "test-model"}, []Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, nil, nil, 350*time.Millisecond)
	if err != nil || text != "ready" {
		t.Fatalf("expected stream after refreshed idle timer, text=%q err=%v", text, err)
	}
}

func TestChatStreamWireAndOutputLimits(t *testing.T) {
	for _, tc := range []struct {
		name           string
		budget, chunks int
		largeText      bool
		wantError      string
	}{
		{"standard-wire-limit", 8192, 130, false, "wire limit"},
		{"long-output-budget", 32768, 130, false, ""},
		{"decoded-output-limit", 32768, 130, true, "decoded output limit"},
		{"bounded-wire-allowance", 131072, 514, false, "wire limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			padding := strings.Repeat("x", 64<<10)
			line := `data: {"metadata":"` + padding + `","choices":[{"delta":{"reasoning_content":"x"}}]}` + "\n\n"
			if tc.largeText {
				line = `data: {"choices":[{"delta":{"reasoning_content":"` + padding + `"}}]}` + "\n\n"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for i := 0; i < tc.chunks; i++ {
					if _, err := io.WriteString(w, line); err != nil {
						return
					}
				}
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer srv.Close()
			out, _, _, _, err := completeStream(context.Background(), Settings{BaseURL: srv.URL, Model: "test"}, []Message{{Role: "user", Content: "test"}}, ProfileParams{MaxTokens: tc.budget}, nil, nil, nil, nil)
			if tc.wantError == "" {
				if err != nil || out != "done" {
					t.Fatalf("unexpected response: %q %v", out, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("want %s, got %v", tc.wantError, err)
			}
		})
	}
}
