package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionRunRevisionCoversVisibleSameLengthMutations(t *testing.T) {
	run := &Task{
		ID: "run-1", Status: "running", Prompt: "prompt",
		Steps:    []Step{{Name: "answer", Status: "running", Content: "alpha", Reasoning: "think", OutputSegments: []OutputSegment{{ID: "segment", Content: "first"}}}},
		Files:    []Change{{Path: "a.txt", Content: "before", Before: "old"}},
		ToolUses: []ToolUse{{Tool: "read_file", Args: "args-a", Result: "result", Preview: "preview"}},
		Commands: []string{"command-a"}, Queue: []string{"queue-a"},
		PendingQuestion: json.RawMessage(`{"questionId":"q1"}`),
	}
	mutations := []struct {
		name   string
		mutate func()
	}{
		{"step content", func() { run.Steps[0].Content = "omega" }},
		{"reasoning", func() { run.Steps[0].Reasoning = "brain" }},
		{"output segment", func() { run.Steps[0].OutputSegments[0].Content = "other" }},
		{"tool result", func() { run.ToolUses[0].Result = "output" }},
		{"tool arguments", func() { run.ToolUses[0].Args = "args-b" }},
		{"file content", func() { run.Files[0].Content = "AFTER!" }},
		{"file approval", func() { run.Files[0].Applied = true }},
		{"approval state", func() { run.ApprovalState = "approved" }},
		{"pending approval", func() { run.PendingQuestion = json.RawMessage(`{"questionId":"q2"}`) }},
		{"run status", func() { run.Status = "completed" }},
	}
	previous := sessionRunRevision(run)
	for _, mutation := range mutations {
		mutation.mutate()
		next := sessionRunRevision(run)
		if next == previous {
			t.Fatalf("%s did not change run revision", mutation.name)
		}
		previous = next
	}
	if stable := sessionRunRevision(run); stable != previous {
		t.Fatal("unchanged run did not retain its revision")
	}
}

func TestSessionSyncManifestAndRunDelta(t *testing.T) {
	session := &Session{
		ID: "session", Number: 1, Messages: []Message{{Role: "assistant", Content: "private"}},
		Runs: []*Task{{ID: "one", Status: "completed"}, {ID: "two", Status: "running"}},
	}
	view := makeSessionHistoryView(session, 2)
	decorateSessionSync(&view, session)
	if view.SyncRevision == "" || len(view.RunRevisions) != 2 || len(view.MessageRevisions) != 1 {
		t.Fatalf("missing sync metadata: %#v", view)
	}
	manifest := view
	makeSessionSyncManifest(&manifest)
	if !manifest.SyncView || manifest.Runs != nil || manifest.Messages != nil || len(manifest.RunRevisions) != 2 {
		t.Fatalf("manifest retained full history: %#v", manifest)
	}
	delta := view
	filterSessionHistoryRuns(&delta, "two")
	if !delta.PartialRuns || len(delta.Runs) != 1 || delta.Runs[0].ID != "two" || len(delta.RunRevisions) != 2 {
		t.Fatalf("incorrect run delta: %#v", delta)
	}
	if len(view.Runs) != 2 {
		t.Fatal("delta filtering mutated the original view")
	}
}

type blockingSessionResponseWriter struct {
	header  http.Header
	started chan struct{}
	release chan struct{}
}

func (w *blockingSessionResponseWriter) Header() http.Header { return w.header }
func (w *blockingSessionResponseWriter) WriteHeader(int)     {}
func (w *blockingSessionResponseWriter) Write(payload []byte) (int, error) {
	close(w.started)
	<-w.release
	return len(payload), nil
}

func sessionRequest(app *App, id, target string, writer http.ResponseWriter) *http.Request {
	request := httptest.NewRequest(http.MethodGet, target, nil)
	request.SetPathValue("id", id)
	go app.getSession(writer, request)
	return request
}

func TestGetSessionSyncDeltaAndNetworkWriteOutsideLock(t *testing.T) {
	app := testApp(t)
	session := &Session{
		ID: "2d5bc358fc86156e57ba7dce90b787dd", Number: 374,
		ModelSelection: &SessionModelSelection{Model: "test"},
		Messages:       []Message{{Role: "assistant", Content: "answer"}},
		Runs:           []*Task{{ID: "one", Status: "completed"}, {ID: "two", Status: "running"}},
	}
	app.sessions[session.ID] = session

	blocked := &blockingSessionResponseWriter{header: http.Header{}, started: make(chan struct{}), release: make(chan struct{})}
	sessionRequest(app, session.ID, "/api/sessions/"+session.ID+"?limit=2&snapshotMode=metadata&view=sync", blocked)
	select {
	case <-blocked.started:
	case <-time.After(2 * time.Second):
		t.Fatal("sync response did not reach network write")
	}

	secondDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/sessions/"+session.ID+"?limit=2&snapshotMode=metadata&runIds=two", nil)
		request.SetPathValue("id", session.ID)
		app.getSession(recorder, request)
		secondDone <- recorder
	}()
	var recorder *httptest.ResponseRecorder
	select {
	case recorder = <-secondDone:
	case <-time.After(2 * time.Second):
		close(blocked.release)
		t.Fatal("slow network writer retained the global session lock")
	}
	close(blocked.release)
	if recorder.Code != http.StatusOK {
		t.Fatalf("delta status = %d: %s", recorder.Code, recorder.Body.String())
	}
	var delta sessionHistoryView
	if err := json.Unmarshal(recorder.Body.Bytes(), &delta); err != nil {
		t.Fatal(err)
	}
	if !delta.PartialRuns || len(delta.Runs) != 1 || delta.Runs[0].ID != "two" || len(delta.RunRevisions) != 2 || delta.SyncRevision == "" {
		t.Fatalf("unexpected delta response: %s", recorder.Body.String())
	}

	manifestRecorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/sessions/"+session.ID+"?limit=2&snapshotMode=metadata&view=sync", nil)
	request.SetPathValue("id", session.ID)
	app.getSession(manifestRecorder, request)
	var manifest sessionHistoryView
	if err := json.Unmarshal(manifestRecorder.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if !manifest.SyncView || manifest.Runs != nil || manifest.Messages != nil || len(manifest.RunRevisions) != 2 {
		t.Fatalf("unexpected sync manifest: %s", manifestRecorder.Body.String())
	}
}
