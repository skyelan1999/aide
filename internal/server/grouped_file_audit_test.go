package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGroupedFileAuditDecisionsBlockEveryApplyUntilExplicitReview(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "run", Status: "awaiting_approval", WorkspaceID: a.wsID(), ApprovalState: "recommended", ApprovalDeadline: "later",
		Files: []Change{{Path: "app.go", Content: "new code"}, {Path: "app_test.go", Content: "new test"}}}
	session := &Session{ID: "group-review", ApprovalMode: sessionApprovalFullAuto, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	base := "/api/sessions/" + session.ID + "/runs/" + task.ID
	post := func(route string, payload map[string]any, status int) {
		t.Helper()
		requireStatus(t, request(a, "POST", base+route, payload), status)
	}
	post("/file-audit", map[string]any{"action": "start"}, 200)
	view := task.FileAudit
	if task.ApprovalState != "manual" || task.ApprovalDeadline != "" || len(view.Groups) != 2 ||
		view.Groups[0].ID != "code" || view.Groups[1].ID != "test" {
		t.Fatalf("audit not initialized as manual: %+v %+v", view, task.ApprovalState)
	}
	approve := func(group, decision, note string, status int) {
		t.Helper()
		post("/file-audit", map[string]any{"action": "decide", "group": group, "decision": decision,
			"note": note, "snapshot": task.FileAudit.Snapshot, "revision": task.FileAudit.Revision}, status)
	}
	token := func() map[string]any {
		return map[string]any{"auditSnapshot": task.FileAudit.Snapshot, "auditRevision": task.FileAudit.Revision}
	}
	approve("code", "approve", "检查了接口", 200)
	approve("test", "rework", "", 400)
	approve("test", "rework", "补充边界条件", 200)
	post("/apply", token(), 409)
	post("/file-audit", map[string]any{"action": "decide", "group": "test", "decision": "approve",
		"snapshot": view.Snapshot, "revision": 1}, 409)
	for _, name := range []string{"app.go", "app_test.go"} {
		if _, err := os.Stat(filepath.Join(a.workPath, name)); !os.IsNotExist(err) {
			t.Fatalf("unapproved file %s persisted: %v", name, err)
		}
	}
	reopened, err := New(a.workPath, a.reference.Name(), a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	reopened.mu.Lock()
	saved := reopened.sessionLocked(session.ID).Runs[0].FileAudit
	reopened.mu.Unlock()
	reopened.Close()
	if saved.Groups[0].Note != "检查了接口" || saved.Groups[1].Decision != "rework" || saved.Groups[1].Note != "补充边界条件" {
		t.Fatalf("audit was not persisted across restart: %+v", saved)
	}
	approve("test", "approve", "边界已复核", 200)
	post("/apply", nil, 409)
	// Automatic and old clients must not use self-supplied approval as a bypass.
	a.autoApplySessionFiles(task)
	if task.Applied {
		t.Fatal("full auto bypassed active grouped audit")
	}
	stored := token()
	stored["remember"] = true
	post("/apply", stored, 409)
	post("/apply", token(), 200)
	if !task.Applied || task.Status != "completed" {
		t.Fatal("existing apply did not finish")
	}
	checks := map[string]string{"app.go": "new code", "app_test.go": "new test"}
	for name, expected := range checks {
		found, err := a.workspace.ReadFile(name)
		if err != nil || string(found) != expected {
			t.Fatalf("unexpected file %s: %q: %v", name, found, err)
		}
	}
}

func TestGroupedFileAuditStalePreviewAndOriginalGuard(t *testing.T) {
	a := testApp(t)
	original := strings.Repeat("long original\n", 1800)
	if err := a.workspace.WriteFile("app.go", []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	task := &Task{ID: "r", Status: "awaiting_approval", WorkspaceID: a.wsID(), Files: []Change{
		{Path: "app.go", BaseHash: hash([]byte(original)), Before: original[:500], Content: "verified new"},
	}}
	s := &Session{ID: "stale-review", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	post := func(route string, payload map[string]any, status int) {
		t.Helper()
		requireStatus(t, request(a, http.MethodPost, "/api/sessions/"+s.ID+"/runs/"+task.ID+route, payload), status)
	}
	approve := func(audit *groupedFileAudit, status int) {
		t.Helper()
		post("/file-audit", map[string]any{"action": "decide", "group": "code", "decision": "approve",
			"snapshot": audit.Snapshot, "revision": audit.Revision}, status)
	}
	post("/file-audit", map[string]any{"action": "start"}, 200)
	old := task.FileAudit
	if len(old.Groups[0].Incomplete) != 0 || task.Files[0].Before != original {
		t.Fatal("exact local original was not hydrated")
	}
	approve(old, 200)
	latest := task.FileAudit
	task.Files[0].Content = "later modified"
	post("/apply", map[string]any{"auditSnapshot": latest.Snapshot, "auditRevision": latest.Revision}, 409)
	approve(latest, 409)
	task.Files[0].Before = "stale preview"
	if err := a.workspace.WriteFile("app.go", []byte("different disk bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	post("/file-audit", map[string]any{"action": "start"}, 200)
	if len(task.FileAudit.Groups[0].Incomplete) != 1 || task.FileAudit.Revision <= latest.Revision {
		t.Fatalf("incomplete audit not marked: %+v", task.FileAudit)
	}
	approve(task.FileAudit, 409)
}
