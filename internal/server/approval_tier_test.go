package server

import "testing"

func TestFullAutoConfirmableKinds(t *testing.T) {
	for _, kind := range []string{"shell", "environment", environmentShellKind, "browser-site", "browser-action", "computer-app", "computer-action", "tool"} {
		if !fullAutoConfirmableKind(kind) {
			t.Fatalf("full-auto must answer approval kind %q", kind)
		}
	}
	for _, kind := range []string{"", "files", "unknown-kind"} {
		if fullAutoConfirmableKind(kind) {
			t.Fatalf("full-auto must not answer approval kind %q", kind)
		}
	}
}
