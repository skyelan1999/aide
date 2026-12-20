package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProviderStreamIdleTimeoutClassification(t *testing.T) {
	for _, stage := range []string{"headers", "keepalive", "partial"} {
		t.Run(stage, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if stage != "headers" {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					fl := w.(http.Flusher)
					if stage == "partial" {
						fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
					} else {
						fmt.Fprint(w, ": keepalive\n\n")
					}
					fl.Flush()
				}
				<-r.Context().Done()
			}))
			defer srv.Close()
			out, _, _, _, err := completeStreamWithIdleTimeout(context.Background(), Settings{BaseURL: srv.URL, Model: "test-model"},
				[]Message{{Role: "user", Content: "hi"}}, ProfileParams{}, nil, nil, nil, nil, 50*time.Millisecond)
			if err == nil {
				t.Fatal("expected an idle timeout")
			}
			if stage == "partial" && out != "partial" {
				t.Fatalf("partial output = %q", out)
			}
			code, _, retryable := incidentClass(err, 0)
			if code != "TIMEOUT" || !retryable || !retryableProviderFailure(err) {
				t.Fatalf("idle error = %v, class = %s, retryable = %t", err, code, retryable)
			}
			if delay, limit := providerRequestRetryDelay(err, 1); delay <= 0 || limit != maxProviderRequestRetries {
				t.Fatalf("idle retry = %s/%d", delay, limit)
			}
			if delay, _ := providerRequestRetryDelay(err, maxProviderRequestRetries+1); delay != 0 {
				t.Fatalf("idle retry exceeded its budget: %s", delay)
			}
		})
	}
	code, _, retryable := incidentClass(context.Canceled, 0)
	if code != "CANCELED" || retryable || retryableProviderFailure(context.Canceled) {
		t.Fatal("explicit cancellation must remain non-retryable")
	}
}

func TestProviderMaxReasoningIdleOverride(t *testing.T) {
	const name = "AIDE_MAX_REASONING_STREAM_IDLE_SECONDS"
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"", 16 * time.Minute},
		{"2760", 46 * time.Minute},
		{"59", 16 * time.Minute},
		{"7201", 16 * time.Minute},
		{"invalid", 16 * time.Minute},
		{"-10", 16 * time.Minute},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(name, tc.value)
			for _, effort := range []string{"max", " xhigh "} {
				if got := providerStreamIdleTimeoutFor(Settings{ReasoningEffort: effort}); got != tc.want {
					t.Fatalf("%q: idle = %s, want %s", effort, got, tc.want)
				}
			}
			if got := providerStreamIdleTimeoutFor(Settings{ReasoningEffort: "high"}); got != 3*time.Minute {
				t.Fatalf("ordinary idle = %s, want 3m", got)
			}
		})
	}
}
