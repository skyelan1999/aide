package server

import (
	"context"
	"testing"
)

func TestBenchSharedInputReadOnly(t *testing.T) {
	const input = "/shared/project/README.md"
	got, err := benchPath(input)
	if err != nil || got != input || benchPathRoot(got) != "/shared" || !terminalBenchReadOnlyPath(got) {
		t.Fatalf("container shared input is unavailable: path=%q error=%v", got, err)
	}
	for _, p := range []string{"/shared/../app/file", "/shared/.env", "/shared/key.pem", "/shared/id_ed25519", "/shared2/file"} {
		if _, err := benchPath(p); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
	if validBenchSkillsRoot("/shared/project/.agents/skills") {
		t.Error("shared input cannot declare a skill root")
	}
	var app *App
	if _, err := app.benchSnapshotForReview(context.Background(), nil, terminalBenchBridge{}, input, "version", "changed", nil, false); err == nil {
		t.Error("shared write accepted")
	}
	if _, err := app.previewBenchEdit(context.Background(), nil, terminalBenchBridge{}, input, "", benchExactEdit{}); err == nil {
		t.Error("shared edit preview accepted")
	}
	if _, err := app.applyBenchEdit(context.Background(), nil, terminalBenchBridge{}, input, benchFileSnapshot{}, benchExactEdit{}); err == nil {
		t.Error("shared edit accepted")
	}
}
