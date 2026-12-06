package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func historyFixture() *Session {
	s := &Session{ID: "history-source", Title: "History", Messages: []Message{}, Runs: []*Task{}}
	for _, id := range []string{"turn-1", "turn-2", "turn-3"} {
		run := &Task{ID: id, Prompt: "prompt-" + id, Status: "completed", Created: id}
		if id == "turn-2" {
			run.CheckpointMessages = []Message{{Role: "system", Content: "CHECKPOINT_SYSTEM"}, {Role: "user", Content: "CHECKPOINT_USER", SourceRunID: id}}
		}
		s.Runs = append(s.Runs, run)
		s.Messages = append(s.Messages, Message{Role: "user", Content: "question-" + id, SourceRunID: id}, Message{Role: "assistant", Content: "answer-" + id, SourceRunID: id})
	}
	return s
}

func TestCoreHistoryPaginationAndExactTurnFork(t *testing.T) {
	a := testApp(t)
	source := historyFixture()
	a.sessions[source.ID] = source
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/sessions/history-source/history?limit=2", nil)
	request.SetPathValue("id", source.ID)
	a.coreHistory(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("history: %d %s", response.Code, response.Body.String())
	}
	var page CoreHistoryPage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].RunID != "turn-2" || page.Items[1].RunID != "turn-3" || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v", page)
	}
	response = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/sessions/history-source/history?limit=2&cursor="+page.NextCursor, nil)
	request.SetPathValue("id", source.ID)
	a.coreHistory(response, request)
	page = CoreHistoryPage{}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].RunID != "turn-1" || page.HasMore {
		t.Fatalf("unexpected older page: %+v", page)
	}

	response = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/sessions/history-source/fork", bytes.NewBufferString(`{"turnId":"turn-2"}`))
	request.SetPathValue("id", source.ID)
	a.forkSessionAt(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("turn fork: %d %s", response.Code, response.Body.String())
	}
	var fork Session
	if err := json.Unmarshal(response.Body.Bytes(), &fork); err != nil {
		t.Fatal(err)
	}
	if fork.ID == source.ID || fork.ForkedFromSessionID != source.ID || len(fork.Runs) != 2 || len(fork.Messages) != 4 || fork.Runs[1].ID != "turn-2" {
		t.Fatalf("inexact turn fork: %+v", fork)
	}
	if len(source.Runs) != 3 || len(source.Messages) != 6 {
		t.Fatal("turn fork mutated source")
	}
}

func TestCoreHistoryCheckpointFork(t *testing.T) {
	a := testApp(t)
	source := historyFixture()
	a.sessions[source.ID] = source
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/history-source/fork", bytes.NewBufferString(`{"checkpointId":"turn-2:checkpoint"}`))
	request.SetPathValue("id", source.ID)
	a.forkSessionAt(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("checkpoint fork: %d %s", response.Code, response.Body.String())
	}
	var fork Session
	if err := json.Unmarshal(response.Body.Bytes(), &fork); err != nil {
		t.Fatal(err)
	}
	if len(fork.Messages) != 2 || fork.Messages[0].Content != "CHECKPOINT_SYSTEM" || len(fork.Runs) != 2 || fork.Runs[1].Status != "paused" || !fork.Runs[1].CanResume {
		t.Fatalf("inexact checkpoint fork: %+v", fork)
	}
	if source.Runs[1].Status != "completed" || len(source.Messages) != 6 {
		t.Fatal("checkpoint fork mutated source")
	}
}

func TestRunEventsReconnectReplaysOnlyMissingSequences(t *testing.T) {
	a := testApp(t)
	s := &Session{ID: "sse-history", Runs: []*Task{{ID: "sse-run", Status: "completed"}}}
	a.sessions[s.ID] = s
	a.publishStream("sse-run", streamEvent{Event: "delta", Text: "first"})
	a.publishStream("sse-run", streamEvent{Event: "delta", Text: "second"})
	a.finishStream("sse-run", "completed", "")
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/sessions/sse-history/runs/sse-run/events", nil)
	request.Header.Set("Last-Event-ID", "1")
	request.SetPathValue("id", s.ID)
	request.SetPathValue("run", "sse-run")
	a.serveRunEvents(response, request, false)
	body := response.Body.String()
	if strings.Contains(body, "id: 1\n") || !strings.Contains(body, "id: 2\n") || !strings.Contains(body, "id: 4\n") {
		t.Fatalf("wrong SSE replay sequences: %s", body)
	}
	if strings.Contains(body, `"text":"first"`) || !strings.Contains(body, `"text":"second"`) || !strings.Contains(body, "event: done") {
		t.Fatalf("wrong SSE replay payload: %s", body)
	}
}

type gatedFlushRecorder struct {
	*httptest.ResponseRecorder
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *gatedFlushRecorder) Flush() {
	r.once.Do(func() {
		close(r.entered)
		<-r.release
	})
	r.ResponseRecorder.Flush()
}

func TestRunEventsSlowSubscriberCloseReplaysDroppedTail(t *testing.T) {
	a := testApp(t)
	s := &Session{ID: "sse-live", Runs: []*Task{{ID: "sse-live-run", Status: "running"}}}
	a.sessions[s.ID] = s
	response := &gatedFlushRecorder{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), release: make(chan struct{})}
	request := httptest.NewRequest(http.MethodGet, "/api/sessions/sse-live/runs/sse-live-run/events", nil)
	request.SetPathValue("id", s.ID)
	request.SetPathValue("run", "sse-live-run")
	returned := make(chan struct{})
	go func() {
		a.serveRunEvents(response, request, false)
		close(returned)
	}()
	select {
	case <-response.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE did not reach initial live flush")
	}
	for i := 0; i < 100; i++ {
		a.publishStream("sse-live-run", streamEvent{Event: "delta", Text: "live"})
	}
	a.finishStream("sse-live-run", "completed", "")
	close(response.release)
	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE close replay did not terminate")
	}
	body := response.Body.String()
	if !strings.Contains(body, "id: 65\n") || !strings.Contains(body, "id: 100\n") || !strings.Contains(body, "event: done") {
		t.Fatalf("slow subscriber lost journaled tail: %s", body)
	}
}

func TestRunEventsTruncatedReconnectReturnsExplicitError(t *testing.T) {
	a := testApp(t)
	s := &Session{ID: "sse-truncated", Runs: []*Task{{ID: "sse-truncated-run", Status: "completed"}}}
	a.sessions[s.ID] = s
	for i := 0; i < coreEventReplayLimit+8; i++ {
		a.publishStream("sse-truncated-run", streamEvent{Event: "delta", Text: "bounded"})
	}
	a.finishStream("sse-truncated-run", "completed", "")
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/sessions/sse-truncated/runs/sse-truncated-run/events", nil)
	request.Header.Set("Last-Event-ID", "1")
	request.SetPathValue("id", s.ID)
	request.SetPathValue("run", "sse-truncated-run")
	a.serveRunEvents(response, request, false)
	if body := response.Body.String(); !strings.Contains(body, "event: error") || !strings.Contains(body, "事件日志已截断") {
		t.Fatalf("truncated cursor did not fail explicitly: %s", body)
	}
}

func TestRunEventsReconnectAfterRestartLoadsJournal(t *testing.T) {
	root := t.TempDir()
	work, reference, data := filepath.Join(root, "work"), filepath.Join(root, "ref"), filepath.Join(root, "data")
	first, err := New(work, reference, data)
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{ID: "sse-restart", Runs: []*Task{{ID: "sse-restart-run", Status: "completed"}}}
	first.sessions[s.ID] = s
	first.publishStream("sse-restart-run", streamEvent{Event: "delta", Text: "first"})
	first.publishStream("sse-restart-run", streamEvent{Event: "delta", Text: "second"})
	first.finishStream("sse-restart-run", "completed", "")
	first.mu.Lock()
	if err := first.save(s); err != nil {
		first.mu.Unlock()
		t.Fatal(err)
	}
	first.mu.Unlock()
	first.Close()
	second, err := New(work, reference, data)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/sessions/sse-restart/runs/sse-restart-run/events", nil)
	request.Header.Set("Last-Event-ID", "1")
	request.SetPathValue("id", s.ID)
	request.SetPathValue("run", "sse-restart-run")
	second.serveRunEvents(response, request, false)
	body := response.Body.String()
	if strings.Contains(body, `"text":"first"`) || !strings.Contains(body, `"text":"second"`) || !strings.Contains(body, "event: done") {
		t.Fatalf("restart reconnect did not replay persisted journal: %s", body)
	}
}

func BenchmarkCoreHistoryPage(b *testing.B) {
	root := b.TempDir()
	a, err := New(filepath.Join(root, "work"), filepath.Join(root, "ref"), filepath.Join(root, "data"))
	if err != nil {
		b.Fatal(err)
	}
	defer a.Close()
	s := &Session{ID: "history-benchmark", Runs: []*Task{}, Messages: []Message{}}
	for runIndex := 0; runIndex < 200; runIndex++ {
		runID := "benchmark-turn-" + strconv.Itoa(runIndex)
		s.Runs = append(s.Runs, &Task{ID: runID, Status: "completed"})
		for messageIndex := 0; messageIndex < 20; messageIndex++ {
			s.Messages = append(s.Messages, Message{Role: "assistant", Content: "benchmark", SourceRunID: runID})
		}
	}
	a.sessions[s.ID] = s
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/sessions/history-benchmark/history?limit=20", nil)
		request.SetPathValue("id", s.ID)
		a.coreHistory(response, request)
		if response.Code != http.StatusOK {
			b.Fatalf("history benchmark: %d", response.Code)
		}
	}
}
