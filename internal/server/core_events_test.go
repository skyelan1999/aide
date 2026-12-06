package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCoreEventJournalSequencesItemsAndReplaysAfterRestart(t *testing.T) {
	a := testApp(t)
	a.publishStream("run-core", streamEvent{Event: "intent", Tool: "read_file", CallID: "call-1", Args: "note.txt"})
	a.publishStream("run-core", streamEvent{Event: "tool", Tool: "read_file", CallID: "call-1", Preview: "ok", OK: true})
	a.finishStream("run-core", "completed", "")

	reloaded, err := newCoreEventJournal(a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	events, nextSeq, truncated, err := reloaded.replay("run-core", 0, coreEventReplayLimit)
	if err != nil || truncated {
		t.Fatalf("replay failed: truncated=%t err=%v", truncated, err)
	}
	if len(events) != 4 || nextSeq != 4 {
		t.Fatalf("unexpected journal: events=%d nextSeq=%d", len(events), nextSeq)
	}
	for index, event := range events {
		if event.SchemaVersion != CoreEventSchemaVersion || event.RunID != "run-core" || event.Seq != uint64(index+1) || event.Item == nil || event.ItemEvent == "" {
			t.Fatalf("invalid core envelope at %d: %+v", index, event)
		}
	}
	if events[0].ItemEvent != "item.started" || events[1].ItemEvent != "item.completed" || events[0].Item.ID != events[1].Item.ID {
		t.Fatalf("tool lifecycle mismatch: %+v %+v", events[0], events[1])
	}
	replay, _, _, err := reloaded.replay("run-core", 2, 10)
	if err != nil || len(replay) != 2 || replay[0].Event != "status" || replay[1].Event != "done" {
		t.Fatalf("cursor replay mismatch: %+v err=%v", replay, err)
	}
}

func TestCoreEventReplayReportsTruncatedCursor(t *testing.T) {
	journal, err := newCoreEventJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < coreEventReplayLimit+3; index++ {
		journal.append("bounded", streamEvent{Event: "note", Text: "event"})
	}
	events, _, truncated, err := journal.replay("bounded", 1, coreEventReplayLimit)
	if err != nil || !truncated || len(events) != coreEventReplayLimit {
		t.Fatalf("missing truncation signal: events=%d truncated=%t err=%v", len(events), truncated, err)
	}
	if events[0].Seq != 4 {
		t.Fatalf("unexpected retained first sequence: %d", events[0].Seq)
	}
}

func TestCoreEventSchemaAndTypeScriptCLI(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal([]byte(CoreEventSchemaJSON), &schema); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(CoreEventSchemaJSON, `"schemaVersion"`) || !strings.Contains(CoreEventTypeScript, "export interface CoreEvent") {
		t.Fatal("schema outputs are incomplete")
	}
	var stdout, stderr bytes.Buffer
	if code := RunCoreSchemaCLI([]string{"--format", "json"}, &stdout, &stderr); code != 0 || !json.Valid(stdout.Bytes()) {
		t.Fatalf("JSON CLI: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	if code := RunCoreSchemaCLI([]string{"--format", "typescript"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "CORE_EVENT_SCHEMA_VERSION") {
		t.Fatalf("TypeScript CLI: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCoreEventsAPIUsesCursor(t *testing.T) {
	a := testApp(t)
	a.publishStream("api-run", streamEvent{Event: "delta", Text: "one"})
	a.publishStream("api-run", streamEvent{Event: "delta", Text: "two"})
	response := httptest.NewRecorder()
	a.coreEventsAPI(response, httptest.NewRequest(http.MethodGet, "/api/core/events?runId=api-run&afterSeq=1&limit=1", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("events API: %d %s", response.Code, response.Body.String())
	}
	var body struct {
		Events  []streamEvent `json:"events"`
		NextSeq uint64        `json:"nextSeq"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Events) != 1 || body.Events[0].Text != "two" || body.NextSeq != 2 {
		t.Fatalf("unexpected cursor page: %+v", body)
	}
}
