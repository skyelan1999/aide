package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIgnoreFileProposalTerminalReceiptAndReload(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "run", Status: "awaiting_approval", AutoReview: true, ApprovalState: "manual", WorkspaceID: a.wsID(),
		Files: []Change{{Path: "ignore.txt", Content: "new"}}, Delivery: &TaskDelivery{State: "pending_approval"}, PendingSince: 42}
	s := &Session{ID: "ignore", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	a.recordReviewedFileResult(task)
	prefix := "/api/sessions/ignore"
	base := prefix + "/runs/run"
	w := request(a, "GET", prefix+"?snapshotMode=metadata", nil)
	requireStatus(t, w, 200)
	var view struct {
		RunRevisions []sessionRunRev `json:"runRevisions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || len(view.RunRevisions) != 1 || view.RunRevisions[0].IgnoreSnapshot == "" {
		t.Fatalf("no manual snapshot: %v %+v", err, view)
	}
	payload := map[string]string{"snapshot": view.RunRevisions[0].IgnoreSnapshot}
	requireStatus(t, request(a, "POST", base+"/ignore", payload), 200)
	requireStatus(t, request(a, "POST", base+"/ignore", payload), 409)
	requireStatus(t, request(a, "POST", base+"/apply", map[string]any{"remember": true}), 409)
	requireStatus(t, request(a, "POST", base+"/file-audit", map[string]any{"action": "start"}), 409)
	a.recordReviewedFileResult(task) // Delayed reviewer callback must not reinstate a pending receipt.
	check := func(s *Session) {
		t.Helper()
		task := s.Runs[0]
		review := declinedFileReview(task)
		if task.Status != "cancelled" || task.ApprovalState != "declined" || task.Applied || task.CanResume || task.PendingSince != 0 ||
			review == nil || review.Source != "human" || len(task.ApprovalReviews) != 1 || task.Delivery == nil || task.Delivery.State == "pending_approval" {
			t.Fatalf("not terminal: %s %s %+v %+v", task.Status, task.ApprovalState, task.ApprovalReviews, task.Delivery)
		}
		if len(task.Steps) != 1 || len(s.Messages) != 1 || task.Steps[0].Content != s.Messages[0].Content ||
			!strings.Contains(s.Messages[0].Content, "已忽略此提案，文件未写入") || ignoreFileSnapshot(s, task) != "" {
			t.Fatalf("wrong persisted receipt: %+v %+v", task.Steps, s.Messages)
		}
	}
	check(s)
	if count, _, err := a.approvalAudit.verify(); err != nil || count != 1 {
		t.Fatalf("expected one audit entry, got %d: %v", count, err)
	}
	reopened, err := New(a.workPath, a.reference.Name(), a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.mu.Lock()
	defer reopened.mu.Unlock()
	check(reopened.sessionLocked(s.ID))
	if _, err := os.Stat(filepath.Join(a.workPath, "ignore.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected file: %v", err)
	}
}

func TestIgnoreFileProposalStaleAndWrongSession(t *testing.T) {
	a := testApp(t)
	newSession := func(id string) *Session {
		task := &Task{ID: "run", Status: "awaiting_approval", ApprovalState: "manual", WorkspaceID: a.wsID(),
			Files: []Change{{Path: "ignore.txt", Content: "one"}}}
		a.sessions[id] = &Session{ID: id, Runs: []*Task{task}}
		return a.sessions[id]
	}
	s, other := newSession("one"), newSession("two")
	task := s.Runs[0]
	base := "/api/sessions/one/runs/run"
	input := map[string]string{"snapshot": ignoreFileSnapshot(s, task)}
	requireStatus(t, request(a, "POST", "/api/sessions/two/runs/run/ignore", input), 409)
	requireStatus(t, request(a, "POST", base+"/ignore", map[string]string{}), 400)
	task.Files[0].Content = "two"
	requireStatus(t, request(a, "POST", base+"/ignore", input), 409)
	task.Files[0].Content = "one"
	task.ApprovalState = "recommended"
	requireStatus(t, request(a, "POST", base+"/ignore", input), 409)
	requireStatus(t, request(a, "POST", base+"/decline", map[string]string{}), 200)
	if task.Status != "awaiting_approval" || task.ApprovalState != "manual" || other.Runs[0].Status != "awaiting_approval" {
		t.Fatal("decline should only return the recommendation to manual review")
	}
	requireStatus(t, request(a, "POST", base+"/ignore", input), 409)
	input["snapshot"] = ignoreFileSnapshot(s, task)
	requireStatus(t, request(a, "POST", base+"/file-audit", map[string]string{"action": "start"}), 200)
	requireStatus(t, request(a, "POST", base+"/ignore", input), 409)
	if task.Status != "awaiting_approval" || task.FileAudit == nil || len(task.ApprovalReviews) != 0 {
		t.Fatal("stale dismissal changed a pending decision")
	}
}

func TestIgnoreFileProposalFailedSavePreservesDecision(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "run", Status: "awaiting_approval", ApprovalState: "manual", WorkspaceID: a.wsID(), PendingSince: 42,
		Files: []Change{{Path: "done.txt", Applied: true}, {Path: "ignore.txt", Content: "new"}}, Delivery: &TaskDelivery{State: "pending_approval"}}
	s := &Session{ID: "ignore", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	path := SessionPath(a.dataPath, s.ID, sessionBucketFor(s))
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	input := map[string]string{"snapshot": ignoreFileSnapshot(s, task)}
	base := "/api/sessions/ignore/runs/run/ignore"
	requireStatus(t, request(a, "POST", base, input), 500)
	if task.Status != "awaiting_approval" || task.ApprovalState != "manual" || task.PendingSince != 42 ||
		task.Delivery.State != "pending_approval" || len(task.ApprovalReviews)+len(s.Messages)+len(task.Steps) != 0 {
		t.Fatal("failed save hid the proposal")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", base, input), 200)
	if !strings.Contains(s.Messages[0].Content, "剩余文件未写入") || !task.Files[0].Applied {
		t.Fatal("partial writes must remain visible")
	}
}
