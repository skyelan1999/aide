package server

import (
	"errors"
	"testing"
	"time"
)

func TestCodexRoutingRetryDoesNotExhaustBeforeRecoveryWindow(t *testing.T) {
	routing := errors.New("Codex: workspace routing discovery failed")
	for _, attempt := range []int{9, 10, 14} {
		delay, _ := providerRequestRetryDelayWithRouting(routing, attempt, true)
		if delay != 5*time.Minute {
			t.Errorf("routing retry %d: delay=%v, want the capped five-minute backoff", attempt, delay)
		}
	}
}

func TestCodexRoutingRetryBackoffCoversRecoveryWindow(t *testing.T) {
	routing := errors.New("Codex: workspace routing discovery failed")
	var total time.Duration
	for attempt := 1; attempt <= maxCodexRoutingRetries; attempt++ {
		delay, _ := providerRequestRetryDelayWithRouting(routing, attempt, true)
		if delay <= 0 || delay > codexRoutingBackoffCap {
			t.Fatalf("attempt %d: invalid backoff %v", attempt, delay)
		}
		total += delay
	}
	if total < codexRoutingRecoveryWindow {
		t.Fatalf("backoff budget %v is shorter than recovery window %v", total, codexRoutingRecoveryWindow)
	}
}
