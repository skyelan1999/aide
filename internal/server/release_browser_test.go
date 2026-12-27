package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Mandatory in Delivery, opt-in in the ordinary race suite. No user workspaces,
// live model credentials, OS grants or production ports are used.
func TestReleaseBrowserMatrix(t *testing.T) {
	if os.Getenv("AIDE_RELEASE_BROWSER") != "1" {
		t.Skip("Delivery runs this separately with all three installed engines")
	}
	gate := exec.Command("python3", "../../scripts/native_aide_gate.py", "--record-use")
	if output, err := gate.CombinedOutput(); err != nil {
		t.Fatalf("isolated Aide browser validation requires prior user authorization: %v\n%s", err, output)
	}
	out := os.Getenv("AIDE_EVIDENCE_DIR")
	if out == "" {
		t.Fatal("AIDE_EVIDENCE_DIR required")
	}
	a := testApp(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "bad JSON", 400)
			return
		}
		const text = "RELEASE_BROWSER_REPLY: **persisted** synthetic response"
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", text)
		} else {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: text}}}})
		}
	}))
	defer provider.Close()
	a.settings = Settings{BaseURL: provider.URL, Model: "release-fixture", APIKey: "synthetic-release-key", SandboxMode: "workspace-write"}
	a.mu.Lock()
	a.storeModelAPIKeyPlaintextLocked("synthetic-release-key")
	a.mu.Unlock()
	tasks := make([]*Task, 0, 48)
	answers := make([]chan string, 0, 48)
	for i := 0; i < 48; i++ {
		question, _ := json.Marshal(map[string]any{"type": "confirm", "approvalKind": "shell", "command": "printf release-confirmation", "questionId": "release-question", "approvalRound": "1"})
		task := &Task{ID: fmt.Sprintf("approval-%d", i), Mode: "chat", Prompt: "Release manual approval", Status: "awaiting_clarification", WorkspaceID: a.wsID(), AnswerCh: make(chan string, 1), answerRound: 1, PendingQuestion: question, PluginPlans: []*PluginExecutionPlan{{
			ID: "release-plan", State: "completed", Limit: 1, Requested: 1,
			Nodes: []PluginPlanNode{{pluginPlanNodeSpec: pluginPlanNodeSpec{ID: "release-node", Title: "Release graph fixture", Tool: "read_file"}, State: "succeeded"}},
		}}}
		session := &Session{ID: fmt.Sprintf("release-%d", i), Number: 900 + i, Title: fmt.Sprintf("Release fixture %d", i), Created: time.Now().Format(time.RFC3339Nano), Updated: time.Now().Format(time.RFC3339Nano), Messages: []Message{}, Runs: []*Task{task}}
		a.sessions[session.ID] = session
		if err := a.save(session); err != nil {
			t.Fatal(err)
		}
		assistedTask := &Task{ID: fmt.Sprintf("assisted-approval-%d", i), Mode: "chat", Prompt: "Release assisted approval", Status: "awaiting_clarification", WorkspaceID: a.wsID(), AnswerCh: make(chan string, 1), answerRound: 1, PendingQuestion: question, AutoReview: true, ApprovalState: "reviewing", ApprovalReviews: []ApprovalReview{{
			Command: "printf release-confirmation", Status: "reviewing", Source: "model", Kind: "shell",
		}}}
		assistedSession := &Session{ID: fmt.Sprintf("assisted-release-%d", i), Number: 1000 + i, Title: fmt.Sprintf("Release assisted fixture %d", i), Created: time.Now().Format(time.RFC3339Nano), Updated: time.Now().Format(time.RFC3339Nano), Messages: []Message{}, Runs: []*Task{assistedTask}}
		a.sessions[assistedSession.ID] = assistedSession
		if err := a.save(assistedSession); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
		received := make(chan string, 1)
		answers = append(answers, received)
		go func(task *Task, session *Session, received chan<- string) {
			answer := <-task.AnswerCh
			a.mu.Lock()
			task.Status = "failed"
			task.Error = "Release fixture command rejected"
			task.PendingQuestion = nil
			task.PendingSince = 0
			task.ApprovalState = ""
			task.AnswerCh = nil
			if err := a.save(session); err != nil {
				t.Errorf("save resolved release approval: %v", err)
			}
			a.mu.Unlock()
			a.publishStream(task.ID, streamEvent{Event: "clarification-resolved"})
			a.broadcastSessionsChanged(session.ID)
			received <- answer
		}(task, session, received)
	}
	if os.Getenv("AIDE_BROWSER_DEBUG_ENGINE") != "" {
		tasks = tasks[:16]
	}
	server := httptest.NewServer(a.Handler())
	defer server.Close()
	script, err := filepath.Abs("../../scripts/browser-release-matrix.cjs")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("node", script)
	command.Env = append(os.Environ(), "AIDE_TEST_URL="+server.URL, "AIDE_TEST_TOKEN="+a.token)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("release browser matrix: %v\n%s", err, output)
	}
	for i, task := range tasks {
		select {
		case answer := <-answers[i]:
			if answer != "拒绝" {
				t.Errorf("manual approval did not reach exact owned round: %s", task.ID)
			}
		case <-time.After(time.Second):
			t.Errorf("manual approval response was not consumed: %s", task.ID)
		}
	}
	t.Log(string(output))
	runProjectRecordsBrowser(t)
}
