package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fileContractFixture(t *testing.T) (*App, *Session, *Task, map[string]Change) {
	t.Helper()
	a := testApp(t)
	for p, content := range map[string]string{"basis.txt": "basis-v1", "out.txt": "old"} {
		if err := os.WriteFile(filepath.Join(a.workPath, p), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	task := &Task{ID: "contract-task", Status: "awaiting_approval", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision,
		WorkspaceMode: "local", AgentRoot: a.snapshotAgentRootLocked(),
		ExecutionEvidence: &TaskEvidence{Enabled: true, Initialized: true, Active: &CandidateEvidence{
			RequestDigest: hash([]byte("unit-test frozen request")), Observations: []FileEvidence{{
				WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Path: "basis.txt", Hash: hash([]byte("basis-v1")), Exists: true}}}}}
	task.ExecutionEvidence.Observations = map[string]FileEvidence{}
	for _, observation := range task.ExecutionEvidence.Active.Observations {
		task.ExecutionEvidence.Observations[observation.WorkspaceID+"\x00"+observation.Path] = observation
	}
	s := &Session{ID: "contract-session", Runs: []*Task{task}}
	a.sessions[s.ID] = s
	versions := map[string]Change{"out.txt": {Path: "out.txt", BaseHash: hash([]byte("old")), Before: "old"}}
	return a, s, task, versions
}

func proposeContractFile(t *testing.T, a *App, task *Task, versions map[string]Change, p, content string) {
	t.Helper()
	if _, err := a.recordToolProposal(task, versions, map[string]any{"type": "file", "path": p, "content": content}); err != nil {
		t.Fatal(err)
	}
}

func applyContractFile(a *App, s *Session, task *Task) *httptest.ResponseRecorder {
	return request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil)
}

func requireContractBytes(t *testing.T, a *App, p, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(a.workPath, p))
	if err != nil || string(b) != want {
		t.Fatalf("%s got %q error %v; want %q", p, b, err, want)
	}
}

func TestExecutionFileContractHostBindingAndTamper(t *testing.T) {
	for _, field := range []string{"content", "base", "path", "evidence", "purpose", "missing"} {
		t.Run(field, func(t *testing.T) {
			a, s, task, versions := fileContractFixture(t)
			proposeContractFile(t, a, task, versions, "out.txt", "new")
			before := approvalFilesFingerprint(task.Files)
			switch field {
			case "content":
				task.Files[0].Content = "changed"
			case "base":
				task.Files[0].BaseHash = "forged"
			case "path":
				task.Files[0].Path = "different.txt"
			case "evidence":
				task.Files[0].FileContract.Evidence.RequestDigest = "forged"
			case "purpose":
				task.Files[0].FileContract.PurposeDigest = "forged"
			case "missing":
				task.Files[0].FileContract = nil
			}
			if before == approvalFilesFingerprint(task.Files) {
				t.Fatal("authorization fingerprint ignored mutation")
			}
			requireStatus(t, applyContractFile(a, s, task), 409)
			requireContractBytes(t, a, "out.txt", "old")
		})
	}
}

func TestExecutionFileContractModelCannotSupplyContract(t *testing.T) {
	a, s, task, versions := fileContractFixture(t)
	raw := `{"files":[{"path":"out.txt","content":"new","fileContract":{"version":1,"actionId":"model-owned","state":"verified"},"applied":true,"historyPending":true}]}`
	if err := a.acceptProposal(s, task, raw, versions); err != nil {
		t.Fatal(err)
	}
	f := task.Files[0]
	if f.Applied || f.HistoryPending || f.FileContract == nil || f.FileContract.ActionID == "model-owned" || f.FileContract.State != "prepared" {
		t.Fatalf("forged host state retained: %+v", f)
	}
	requireStatus(t, applyContractFile(a, s, task), 200)
	requireContractBytes(t, a, "out.txt", "new")
}

func TestExecutionFileContractUnknownPersistsAndBlocksReplacement(t *testing.T) {
	for _, state := range []string{"dispatched", "unknown"} {
		t.Run(state, func(t *testing.T) {
			a, s, task, versions := fileContractFixture(t)
			proposeContractFile(t, a, task, versions, "out.txt", "new")
			fingerprint := approvalFilesFingerprint(task.Files)
			task.Files[0].FileContract.State = state
			if fingerprint != approvalFilesFingerprint(task.Files) {
				t.Fatal("execution state changed authorization")
			}
			// Matching bytes do not establish whether this unresolved action wrote them.
			if err := os.WriteFile(filepath.Join(a.workPath, "out.txt"), []byte("new"), 0644); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			var restored Session
			if err = json.Unmarshal(raw, &restored); err != nil {
				t.Fatal(err)
			}
			a.sessions[s.ID] = &restored
			task = restored.Runs[0]
			requireStatus(t, applyContractFile(a, &restored, task), 409)
			if task.Files[0].Applied {
				t.Fatal("matching bytes promoted unknown action")
			}
			if _, err = a.recordToolProposal(task, versions, map[string]any{"type": "file", "path": "out.txt", "content": "retry"}); err == nil {
				t.Fatal("unknown action overwritten")
			}
			if err = a.acceptProposal(&restored, task, `{"files":[]}`, nil); err == nil {
				t.Fatal("unknown action dropped by whole proposal")
			}
			task.Status = "running"
			args := map[string]any{"path": "out.txt", "proposalWithdraw": map[string]any{"sha256": hash([]byte("new")), "reason": "retry"}}
			if _, err = a.withdrawPendingProposal(task, args); err == nil {
				t.Fatal("unknown action withdrawn")
			}
			requireContractBytes(t, a, "out.txt", "new")
		})
	}
}

func TestExecutionFileContractMultipleFilesAndPartial(t *testing.T) {
	for _, dependent := range []bool{false, true} {
		t.Run(map[bool]string{false: "independent", true: "dependent_partial"}[dependent], func(t *testing.T) {
			a, s, task, versions := fileContractFixture(t)
			if dependent {
				task.ExecutionEvidence.Active.Observations = append(task.ExecutionEvidence.Active.Observations, FileEvidence{
					WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Path: "out.txt", Hash: hash([]byte("old")), Exists: true})
			}
			for _, observation := range task.ExecutionEvidence.Active.Observations {
				task.ExecutionEvidence.Observations[observation.WorkspaceID+"\x00"+observation.Path] = observation
			}
			if err := a.acceptProposal(s, task, `{"files":[{"path":"out.txt","content":"new"},{"path":"second.txt","content":"second"}]}`, versions); err != nil {
				t.Fatal(err)
			}
			result := applyContractFile(a, s, task)
			if dependent {
				requireStatus(t, result, 409)
				if !task.Files[0].Applied || task.Files[1].Applied || task.Applied {
					t.Fatalf("partial incorrectly recorded: %+v", task.Files)
				}
				if _, err := os.Stat(filepath.Join(a.workPath, "second.txt")); !os.IsNotExist(err) {
					t.Fatal("stale second action wrote")
				}
				requireStatus(t, applyContractFile(a, s, task), 409)
			} else {
				requireStatus(t, result, 200)
				requireContractBytes(t, a, "second.txt", "second")
			}
			requireContractBytes(t, a, "out.txt", "new")
		})
	}
}

func TestExecutionFileContractRejectsCurrentPermissionsAndWorkspace(t *testing.T) {
	for _, mutation := range []string{"disabled_tool", "read_only", "workspace_revision", "root_path", "opaque", "missing"} {
		t.Run(mutation, func(t *testing.T) {
			a, s, task, versions := fileContractFixture(t)
			proposeContractFile(t, a, task, versions, "out.txt", "new")
			switch mutation {
			case "disabled_tool":
				a.settings.DisabledTools = []string{"write_file"}
			case "read_only":
				a.settings.SandboxMode = "read-only"
			case "workspace_revision":
				a.wsRevision++
			case "root_path":
				task.Files[0].FileContract.RootPath += "-other"
			case "opaque":
				task.ExecutionEvidence.OpaqueReason = "untracked_external_source"
			case "missing":
				task.Files[0].FileContract = nil
			}
			result := applyContractFile(a, s, task)
			if result.Code != 409 && result.Code != 403 {
				t.Fatalf("not rejected: %d %s", result.Code, result.Body.String())
			}
			requireContractBytes(t, a, "out.txt", "old")
		})
	}
}

func TestExecutionFileContractRechecksAfterHistoryWait(t *testing.T) {
	for _, mutation := range []string{"basis", "approval_generation", "disabled_tool"} {
		t.Run(mutation, func(t *testing.T) {
			a, s, task, versions := fileContractFixture(t)
			enableMarkdownHistory(t, a)
			proposeContractFile(t, a, task, versions, "out.txt", "new")
			a.historyMu.Lock()
			locked := true
			defer func() {
				if locked {
					a.historyMu.Unlock()
				}
			}()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- applyContractFile(a, s, task) }()
			deadline := time.Now().Add(3 * time.Second)
			paused := false
			for time.Now().Before(deadline) {
				if a.filesMu.TryLock() {
					a.filesMu.Unlock()
				} else if a.mu.TryLock() {
					if len(task.ApprovalReviews) == 0 {
						a.mu.Unlock()
						time.Sleep(time.Millisecond)
						continue
					}
					// The writer owns filesMu but has released a.mu for history I/O.
					if mutation == "basis" {
						if err := os.WriteFile(filepath.Join(a.workPath, "basis.txt"), []byte("basis-v2"), 0644); err != nil {
							a.mu.Unlock()
							t.Fatal(err)
						}
					}
					if mutation == "approval_generation" {
						task.approvalGeneration++
					}
					if mutation == "disabled_tool" {
						a.settings.DisabledTools = []string{"write_file"}
					}
					a.mu.Unlock()
					paused = true
					break
				}
				time.Sleep(time.Millisecond)
			}
			a.historyMu.Unlock()
			locked = false
			if !paused {
				t.Fatal("writer did not reach history gate")
			}
			select {
			case result := <-done:
				requireStatus(t, result, 409)
			case <-time.After(3 * time.Second):
				t.Fatal("writer stuck")
			}
			requireContractBytes(t, a, "out.txt", "old")
			if task.Files[0].FileContract.State != "prepared" {
				t.Fatal("precommit rejection recorded as effect")
			}
		})
	}
}

func TestExecutionFileContractUnsupportedSourceAndForgedMap(t *testing.T) {
	a, _, task, versions := fileContractFixture(t)
	if _, err := a.recordToolProposal(task, versions, map[string]any{"type": "file", "path": "out.txt", "source": "system-docs", "content": "new"}); err == nil || !strings.Contains(err.Error(), "unsupported_source") {
		t.Fatalf("source accepted: %v", err)
	}
	if task.ExecutionEvidence.OpaqueReason == "" {
		t.Fatal("failed proposal feedback lacked opaque marker")
	}
	a, _, task, versions = fileContractFixture(t)
	if _, err := a.recordToolProposal(task, versions, map[string]any{"type": "file", "path": "out.txt", "content": "new", "fileContract": map[string]any{"state": "verified"}}); err != nil {
		t.Fatal(err)
	}
	if task.Files[0].FileContract.State != "prepared" {
		t.Fatal("model map granted contract state")
	}
}
