package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestProposalStageReturnsToReviewerWithoutApplying(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: newID(), Prompt: "Propose an update to fixture.txt", Mode: "chat", Status: "running", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Steps: []Step{{Name: "chat"}}, Files: []Change{{Path: "fixture.txt", Content: "synthetic"}}}
	registerHarnessFixtureTask(t, a, task)
	var turns atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg Message
		msg.Role = "assistant"
		switch turns.Add(1) {
		case 1:
			msg.ToolCalls = []ToolCall{readCall("submit_file_proposals", `{"count":2}`)}
		case 2:
			msg.ToolCalls = []ToolCall{readCall("submit_file_proposals", `{"count":1}`)}
		default:
			msg.Content = "Unexpected extra round"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer provider.Close()
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, []any{proposalStageTool}, task, nil, 0)
	if err != nil || out != proposalStageReceipt || turns.Load() != 2 || task.Applied || task.Files[0].Applied || len(task.ToolUses) != 2 {
		t.Fatalf("out=%q err=%v requests=%d applied=%v", out, err, turns.Load(), task.Applied)
	}
	if _, err := os.Stat(filepath.Join(a.workPath, "fixture.txt")); !os.IsNotExist(err) {
		t.Fatal("handoff wrote an unapproved candidate", err)
	}
	if _, err := a.proposalStage(context.Background(), task, map[string]any{"count": float64(1)}); err == nil {
		t.Fatal("accepted a handoff outside the main step")
	}
}
