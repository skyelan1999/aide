package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestOutcomeReleaseAcceptsItsReadSnapshot(t *testing.T) {
	a := testApp(t)
	s := createSession(t, a)
	a.mu.Lock()
	s = a.sessions[s.ID]
	task := &Task{ID: "run", Mode: "chat", Prompt: "fixture", Status: "completed", Commands: []string{}}
	s.Runs = []*Task{task}
	a.mu.Unlock()
	base := "/api/sessions/" + s.ID + "/runs/run/outcome"
	read := func() map[string]any {
		t.Helper()
		w := request(a, "GET", base, nil)
		requireStatus(t, w, 200)
		var v map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := read()
	receipt := map[string]any{
		"schema": 1, "tag": "v0.1.17.0-RC2", "commit": strings.Repeat("1", 40),
		"url": "https://example.invalid/fixture", "observedAt": "2026-10-15T00:00:00Z", "deployment": "unknown",
		"artifacts": []map[string]any{{"name": "fixture.txt", "sha256": strings.Repeat("2", 64), "bytes": 1}},
	}
	requireStatus(t, request(a, "POST", base+"/releases", map[string]any{"snapshot": before["snapshot"], "receipt": receipt}), 200)
	after := read()
	if before["snapshot"] == after["snapshot"] || after["release"].(map[string]any)["state"] != "operator_recorded" {
		t.Fatal("operator import was not projected with a new snapshot")
	}
	requireStatus(t, request(a, "POST", base+"/releases", map[string]any{"snapshot": before["snapshot"], "receipt": receipt}), 409)
	requireStatus(t, request(a, "POST", base+"/releases", map[string]any{"snapshot": after["snapshot"], "receipt": receipt}), 200)
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(task.ReleaseReceipts) != 1 || task.ReleaseReceipts[0].Source != "operator_import" || task.ReleaseReceipts[0].RecordedAt == "" {
		t.Fatal("duplicate import or missing server provenance")
	}
}

func TestOutcomeReleaseAcceptsLargerValidJSONEnvelope(t *testing.T) {
	a := testApp(t)
	s := createSession(t, a)
	a.mu.Lock()
	task := &Task{ID: "run", Mode: "chat", Prompt: "fixture", Status: "completed"}
	a.sessions[s.ID].Runs = []*Task{task}
	a.mu.Unlock()
	base := "/api/sessions/" + s.ID + "/runs/run/outcome"
	w := request(a, http.MethodGet, base, nil)
	requireStatus(t, w, http.StatusOK)
	var outcome struct {
		Snapshot string
		Release  struct{ ImportJSONBudget int }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome.Release.ImportJSONBudget != releaseReceiptJSONBudget {
		t.Fatalf("response advertised %d bytes, backend uses %d", outcome.Release.ImportJSONBudget, releaseReceiptJSONBudget)
	}
	const baseTag = "v0.1.19.0-RC"
	const baseURL = "https://example.invalid/"
	receipt := taskReleaseReceipt{
		Schema: 1, Tag: baseTag + strings.Repeat("1", taskReleaseMaxTag-len(baseTag)), Commit: strings.Repeat("1", 40),
		URL: baseURL + strings.Repeat("&", taskReleaseMaxURL-len(baseURL)), ObservedAt: "2026-12-02T00:00:00.123456789+00:00", Deployment: "reported_deployed",
	}
	for i := 0; i < taskReleaseMaxArtifacts; i++ {
		// HTML-safe Go JSON encodes each ampersand as a six-byte escape.
		receipt.Artifacts = append(receipt.Artifacts, taskReleaseArtifact{
			Name: strings.Repeat("&", taskReleaseMaxArtifactName-len("00.zip")) + fmt.Sprintf("%02d.zip", i), SHA256: strings.Repeat("2", 64), Bytes: 1,
		})
	}
	envelope := map[string]any{"snapshot": outcome.Snapshot, "receipt": receipt}
	body, err := json.Marshal(envelope)
	if err != nil || len(body) <= 64<<10 || len(body) >= releaseReceiptJSONBudget {
		t.Fatalf("fixture does not cross the old guard: length=%d, err=%v", len(body), err)
	}
	requireStatus(t, request(a, http.MethodPost, base+"/releases", envelope), http.StatusOK)
	envelope["snapshot"] = strings.Repeat("a", releaseReceiptJSONBudget)
	requireStatus(t, request(a, http.MethodPost, base+"/releases", envelope), http.StatusRequestEntityTooLarge)
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(task.ReleaseReceipts) != 1 || len(task.ReleaseReceipts[0].Artifacts) != len(receipt.Artifacts) {
		t.Fatal("expected one complete receipt and no write for the rejected request")
	}
	if task.ReleaseReceipts[0].Artifacts[taskReleaseMaxArtifacts-1] != receipt.Artifacts[taskReleaseMaxArtifacts-1] {
		t.Fatal("last artifact did not round-trip")
	}
}
