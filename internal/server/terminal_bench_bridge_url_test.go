package server

import (
	"runtime"
	"testing"
)

func TestBenchBridgeURLHosts(t *testing.T) {
	tests := []struct {
		raw        string
		withoutOpt bool
		withOpt    bool
	}{
		{"http://host.docker.internal:12345/execute", true, true},
		{"http://127.0.0.1:12345/execute", false, true},
		{"http://localhost:12345/execute", false, false},
		{"http://127.1:12345/execute", false, false},
		{"http://[::1]:12345/execute", false, false},
		{"http://127.0.0.2:12345/execute", false, false},
		{"http://127.0.0.1:80/execute", false, false},
		{"http://127.0.0.1:012345/execute", false, false},
		{"http://127.0.0.1:65536/execute", false, false},
		{"http://127.0.0.1:12345/execute?", false, false},
		{"http://127.0.0.1:12345/execute#fragment", false, false},
		{"http://user@127.0.0.1:12345/execute", false, false},
		{"http://127.0.0.1:12345/%65xecute", false, false},
		{"https://127.0.0.1:12345/execute", false, false},
		{" http://127.0.0.1:12345/execute", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			for _, opt := range []bool{false, true} {
				want := tc.withoutOpt
				if opt {
					want = tc.withOpt
				}
				if got := validTerminalBenchBridgeURLForHost(tc.raw, opt); got != want {
					t.Errorf("opt-in %v: got %v, want %v", opt, got, want)
				}
			}
		})
	}
}

func TestBenchBridgeLoopbackRequiresDarwinOptIn(t *testing.T) {
	const raw = "http://127.0.0.1:12345/execute"
	t.Setenv("AIDE_TERMINAL_BENCH_LOCALHOST", "0")
	if validTerminalBenchBridgeURL(raw) {
		t.Fatal("loopback accepted without opt-in")
	}
	t.Setenv("AIDE_TERMINAL_BENCH_LOCALHOST", "1")
	if got, want := validTerminalBenchBridgeURL(raw), runtime.GOOS == "darwin"; got != want {
		t.Fatalf("loopback accepted %v, want %v", got, want)
	}
}
