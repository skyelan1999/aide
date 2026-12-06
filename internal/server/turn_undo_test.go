package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func undoFixture(t *testing.T) (*App, *Session, *Task) {
	t.Helper()
	a := testApp(t)
	if err := os.WriteFile(filepath.Join(a.workPath, "existing.txt"), []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	changes := []Change{
		{Path: "existing.txt", Before: "before", BaseHash: hash([]byte("before")), Content: "after", Applied: true},
		{Path: "created.txt", Content: "new", Applied: true},
	}
	task := &Task{ID: "undo-run", Status: "completed", Applied: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Files: changes}
	for _, change := range changes {
		recordTurnFileSnapshotLocked(task, change, false)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "existing.txt"), []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "created.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Session{ID: "undo-session", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	return a, s, task
}

func callUndo(a *App, sessionID, runID string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sessionID+"/runs/"+runID+"/undo", nil)
	request.SetPathValue("id", sessionID)
	request.SetPathValue("run", runID)
	a.undoRun(response, request)
	return response
}

func TestTurnUndoUsesSnapshotsRecordedByRealApplyRoute(t *testing.T) {
	a := testApp(t)
	s, task := newFileApplyFollowupFixture(a, "")
	requireStatus(t, request(a, http.MethodPost, "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), http.StatusOK)
	if len(task.TurnFileSnapshots) != 1 || task.TurnFileSnapshots[0].Path != "saved.txt" || task.TurnFileSnapshots[0].Existed {
		t.Fatalf("real apply route did not persist an independent snapshot: %+v", task.TurnFileSnapshots)
	}
	requireStatus(t, request(a, http.MethodPost, "/api/sessions/"+s.ID+"/runs/"+task.ID+"/undo", nil), http.StatusOK)
	if _, err := os.Stat(filepath.Join(a.workPath, "saved.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("real apply/undo route left created file: %v", err)
	}
}

func TestTurnUndoRestoresExistingAndCreatedFiles(t *testing.T) {
	a, _, task := undoFixture(t)
	if len(task.TurnFileSnapshots) != 2 || task.TurnFileSnapshots[0].BeforeHash == "" || task.TurnFileSnapshots[1].Existed {
		t.Fatalf("invalid independent snapshots: %+v", task.TurnFileSnapshots)
	}
	response := callUndo(a, "undo-session", "undo-run")
	if response.Code != http.StatusOK {
		t.Fatalf("undo: %d %s", response.Code, response.Body.String())
	}
	before, err := os.ReadFile(filepath.Join(a.workPath, "existing.txt"))
	if err != nil || string(before) != "before" {
		t.Fatalf("existing file not restored: %q %v", before, err)
	}
	if _, err := os.Stat(filepath.Join(a.workPath, "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created file was not removed: %v", err)
	}
	if task.Applied || task.UndoneAt == "" || task.Files[0].Applied || task.Files[1].Applied {
		t.Fatalf("undo state was not persisted in task: %+v", task)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body["coverage"] != "local_file_proposals_only" {
		t.Fatalf("undo coverage missing: %+v %v", body, err)
	}
	response = callUndo(a, "undo-session", "undo-run")
	if response.Code != http.StatusConflict {
		t.Fatalf("fully undone turn must not be represented as applied: %d %s", response.Code, response.Body.String())
	}
}

func TestTurnUndoConflictDoesNotWriteAnyFile(t *testing.T) {
	a, _, _ := undoFixture(t)
	if err := os.WriteFile(filepath.Join(a.workPath, "created.txt"), []byte("user edit"), 0600); err != nil {
		t.Fatal(err)
	}
	response := callUndo(a, "undo-session", "undo-run")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "未写入任何撤销内容") {
		t.Fatalf("stale undo was not rejected atomically: %d %s", response.Code, response.Body.String())
	}
	before, _ := os.ReadFile(filepath.Join(a.workPath, "existing.txt"))
	created, _ := os.ReadFile(filepath.Join(a.workPath, "created.txt"))
	if string(before) != "after" || string(created) != "user edit" {
		t.Fatalf("conflict precheck wrote files: existing=%q created=%q", before, created)
	}
}

func TestTurnUndoRejectsDifferentWorkspace(t *testing.T) {
	a, _, task := undoFixture(t)
	task.WorkspaceID = "another-workspace"
	response := callUndo(a, "undo-session", "undo-run")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "其他工作区") {
		t.Fatalf("cross-workspace undo accepted: %d %s", response.Code, response.Body.String())
	}
	before, _ := os.ReadFile(filepath.Join(a.workPath, "existing.txt"))
	if string(before) != "after" {
		t.Fatal("cross-workspace attempt changed disk")
	}
}

func TestCompositeCommandSegmentsAndConservativeBoundaries(t *testing.T) {
	readOnly := []string{`cat a; pwd`, `cat a || pwd`, `cat a | grep x`, `cd dir && cat a`, `echo "a;b"`}
	for _, command := range readOnly {
		if !readOnlyAllowed(command) {
			t.Errorf("literal read-only composite rejected: %s", command)
		}
	}
	requiresApproval := []string{`cat a; touch x`, `cd dir; cat a`, `cat a & touch x`, `echo "$(touch x)"`, `cat a > out`, `cat a || touch x`}
	for _, command := range requiresApproval {
		if readOnlyAllowed(command) {
			t.Errorf("unsafe composite auto-allowed: %s", command)
		}
	}
	analysis := analyzeShellCommand(`cat a; pwd || touch x`)
	if analysis.ParseStatus != "literal" || !analysis.RequiresApproval || len(analysis.Segments) != 3 || analysis.Segments[1].JoinBefore != ";" || analysis.Segments[2].JoinBefore != "||" {
		t.Fatalf("unexpected segment analysis: %+v", analysis)
	}
	intent := shellApprovalExecutionIntentForCommand(`cat a; touch x`, "/tmp", "workspace-write", "local")
	if intent.CommandAnalysis == nil || len(intent.CommandAnalysis.Segments) != 2 {
		t.Fatalf("approval intent omitted segment evidence: %+v", intent)
	}
}

func TestExtendedLifecycleHooksAndPermissionBlock(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	for _, event := range []string{HookSessionEnd, HookNotification, HookPermissionRequest} {
		if normalized, ok := normalizeHarnessHookEvent(event); !ok || normalized != event {
			t.Fatalf("event alias missing: %s", event)
		}
	}
	task.HarnessConfig = &HarnessConfig{Hooks: []HarnessHook{{
		Name: "lifecycle", Enabled: true, Event: "SessionEnd", TimeoutSec: 5,
		Command: `grep -q '"event":"session_end".*"status":"completed"' && echo '{"decision":"continue","context":"observed"}'`,
	}}}
	directives, err := a.runHarnessHooksWithInput(context.Background(), task, "final", nil, HookSessionEnd, HarnessHookInput{Status: "completed"})
	if err != nil || len(directives.Context) != 1 || directives.Context[0] != "observed" {
		t.Fatalf("SessionEnd structured input failed: %+v %v", directives, err)
	}

	marker := filepath.Join(a.workPath, "permission-hook-must-not-run")
	task.HarnessConfig.Hooks = []HarnessHook{{
		Name: "permission", Enabled: true, Event: "PermissionRequest", Tool: "run_shell", TimeoutSec: 5,
		Command: `grep -q '"event":"permission_request"' && echo '{"decision":"block","reason":"permission policy stop"}'`,
	}}
	a.settings.SandboxMode = "danger-full-access"
	output, ok := a.approvedShell(context.Background(), task, "touch "+marker, time.Second)
	if ok || !strings.Contains(output, "permission policy stop") {
		t.Fatalf("PermissionRequest did not block approval: ok=%t output=%s", ok, output)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("blocked permission hook executed command: %v", err)
	}

	nestedMarker := filepath.Join(a.workPath, "nested-permission-hook-must-not-run")
	task.HarnessConfig.Hooks[0].Command = "touch " + nestedMarker
	_, err = a.runHarnessHooksWithInput(context.Background(), task, "approval", nil, HookPermissionRequest, HarnessHookInput{Tool: "run_shell"})
	if err == nil || !strings.Contains(err.Error(), "不能发起新的权限请求") {
		t.Fatalf("nested PermissionRequest was not rejected fail-closed: %v", err)
	}
	if _, err := os.Stat(nestedMarker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nested permission hook executed command: %v", err)
	}
}
