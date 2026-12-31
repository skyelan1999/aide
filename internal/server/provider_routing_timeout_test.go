package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCodexRoutingDiscoveryTimeoutUsesRecoveryWindow(t *testing.T) {
	timeout := errors.New("Codex: workspace routing discovery timed out")
	for _, err := range []error{timeout, fmt.Errorf("stream interrupted: %w", timeout)} {
		delay, limit := providerRequestRetryDelay(err, 3)
		if delay != 15*time.Second || limit != maxCodexRoutingRetries {
			t.Fatalf("third retry after %q: delay=%v limit=%d, want 15s and %d", err, delay, limit, maxCodexRoutingRetries)
		}
	}
}

func TestCodexRoutingTimeoutKeepsOtherErrorsBounded(t *testing.T) {
	ordinary := errors.New("Codex: inference timed out")
	if delay, limit := providerRequestRetryDelay(ordinary, 3); delay != 0 || limit != maxProviderRequestRetries {
		t.Fatalf("ordinary timeout: delay=%v limit=%d", delay, limit)
	}
	permanent := newProviderHTTPError(http.StatusUnauthorized, errors.New("Codex: workspace routing discovery timed out"))
	if delay, _ := providerRequestRetryDelay(permanent, 1); delay != 0 {
		t.Fatalf("unauthorized request unexpectedly retried after %v", delay)
	}
}

func TestToolLoopRecoversAfterThreeCodexRoutingTimeouts(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if attempts.Add(1) <= 3 {
			fmt.Fprint(w, `data: {"error":{"message":"Codex: workspace routing discovery timed out"}}`+"\n\n")
			return
		}
		sseSeq(w, w.(http.Flusher), []string{
			`{"choices":[{"delta":{"content":"done"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		})
	}))
	defer provider.Close()

	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: "finish"}}, ProfileParams{}, nil, task, nil, 0)
	if err != nil || out != "done" || attempts.Load() != 4 || len(task.ToolUses) != 0 {
		t.Fatalf("output=%q attempts=%d tools=%d err=%v", out, attempts.Load(), len(task.ToolUses), err)
	}
}
