package server

// Opt-in research integration for managed local writes. The application locks
// serialize cooperating Aide writers; these are not OS-wide filesystem CAS.
import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
)

type FileActionContract struct {
	Version       int               `json:"version"`
	ActionID      string            `json:"actionId"`
	TaskID        string            `json:"taskId"`
	WorkspaceID   string            `json:"workspaceId"`
	WorkspaceRev  uint64            `json:"workspaceRev"`
	RootPath      string            `json:"rootPath"`
	AgentRoot     AgentRoot         `json:"agentRoot"`
	Path          string            `json:"path"`
	BaseHash      string            `json:"baseHash"`
	ContentHash   string            `json:"contentHash"`
	PurposeDigest string            `json:"purposeDigest"`
	NoSymlinks    bool              `json:"noSymlinks"`
	Evidence      CandidateEvidence `json:"evidence"`
	Digest        string            `json:"digest"`
	State         string            `json:"state"` // execution state is excluded from authorization
}

type executionFileContractError struct{ Reason string }

func (e *executionFileContractError) Error() string { return "execution_contract: " + e.Reason }
func fileContractError(reason string) error         { return &executionFileContractError{Reason: reason} }

func fileContractDigest(c *FileActionContract) string {
	copy := *c
	copy.Digest, copy.State = "", ""
	b, _ := json.Marshal(copy)
	return hash(b)
}

func fileContractPurpose(f Change) string {
	b, _ := json.Marshal(f.ApprovalPurpose)
	return hash(b)
}

func executionFileAuthorization(f Change) string {
	if f.FileContract == nil {
		return ""
	}
	// Include actual contract bytes, not a caller-supplied claimed digest alone.
	copy := *f.FileContract
	copy.State = ""
	b, _ := json.Marshal(copy)
	return hash(b)
}

func executionFileActionUnresolved(f Change) bool {
	return f.FileContract != nil && (f.FileContract.State == "dispatched" || f.FileContract.State == "unknown")
}

func (a *App) rememberExecutionProposalTargetLocked(task *Task, f Change) {
	if !executionEvidenceEnabled(task) {
		return
	}
	addTaskFileEvidence(task, FileEvidence{WorkspaceID: task.WorkspaceID, WorkspaceRev: task.WorkspaceRev,
		Path: f.Path, Hash: f.BaseHash, Exists: f.BaseHash != ""})
	a.syncTaskEvidenceLocked(task)
}

func executionFileContractsRequired(task *Task) bool {
	if executionEvidenceEnabled(task) {
		return true
	}
	if task != nil {
		for _, f := range task.Files {
			if f.FileContract != nil {
				return true
			}
		}
	}
	return false
}

// Called with a.mu held, after the host has established the target baseline.
func (a *App) bindExecutionFileContractLocked(task *Task, f *Change) error {
	f.FileContract = nil // Model JSON can never introduce a host contract.
	if !executionFileContractsRequired(task) {
		return nil
	}
	if a.workspace == nil || a.workspaceMode() != "local" || task.WorkspaceMode != "local" || a.executionEnvironment != nil || f.Source != "" || f.Binding != "" || f.TargetPath != "" {
		return fileContractError("unsupported_nonlocal_or_source_write")
	}
	if task.WorkspaceID == "" || task.WorkspaceID != a.wsID() || task.WorkspaceRev != a.wsRevision {
		return fileContractError("workspace_changed")
	}
	evidence := taskCandidateEvidenceLocked(task)
	if evidence == nil || evidence.RequestDigest == "" {
		return fileContractError("missing_request_evidence")
	}
	if evidence.OpaqueReason != "" {
		return fileContractError("opaque_evidence: " + evidence.OpaqueReason)
	}
	f.NoSymlinks = true
	c := &FileActionContract{Version: 1, ActionID: newID(), TaskID: task.ID,
		WorkspaceID: task.WorkspaceID, WorkspaceRev: task.WorkspaceRev, RootPath: a.workspace.Name(),
		AgentRoot: task.AgentRoot, Path: f.Path, BaseHash: f.BaseHash, ContentHash: hash([]byte(f.Content)),
		PurposeDigest: fileContractPurpose(*f), NoSymlinks: f.NoSymlinks, Evidence: *evidence, State: "prepared"}
	c.Digest = fileContractDigest(c)
	f.FileContract = c
	return a.validateExecutionFileContractLocked(task, *f, a.workspace)
}

func validateExecutionFileShape(task *Task, f Change) error {
	c := f.FileContract
	if c == nil {
		return fileContractError("missing_host_contract")
	}
	if c.Version != 1 || c.ActionID == "" || c.TaskID != task.ID || c.Digest != fileContractDigest(c) ||
		c.Path != f.Path || c.BaseHash != f.BaseHash || c.ContentHash != hash([]byte(f.Content)) ||
		c.PurposeDigest != fileContractPurpose(f) || !c.NoSymlinks || !f.NoSymlinks ||
		f.Source != "" || f.Binding != "" || f.TargetPath != "" || safePath(f.Path) != nil || path.Clean(f.Path) != f.Path || f.Path == "." {
		return fileContractError("contract_changed")
	}
	if c.Evidence.RequestDigest == "" || c.Evidence.OpaqueReason != "" {
		return fileContractError("opaque_or_missing_request_evidence")
	}
	return nil
}

func checkExecutionObservation(root *os.Root, observation FileEvidence) error {
	if safePath(observation.Path) != nil || path.Clean(observation.Path) != observation.Path || observation.Path == "." {
		return fileContractError("invalid_dependency_path")
	}
	f, err := boundFileOpener(root)(observation.Path)
	if errors.Is(err, os.ErrNotExist) && !observation.Exists && observation.Hash == "" {
		return nil
	}
	if err != nil {
		return fileContractError("dependency_unavailable: " + observation.Path)
	}
	defer f.Close()
	if !observation.Exists || observation.Hash == "" {
		return fileContractError("dependency_created: " + observation.Path)
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return fileContractError("dependency_read_failed: " + observation.Path)
	}
	if hex.EncodeToString(h.Sum(nil)) != observation.Hash {
		return fileContractError("dependency_changed: " + observation.Path)
	}
	return nil
}

// Caller holds filesMu and a.mu when this is used as the final write gate.
// Already applied members are checked as historical effects, not reexecuted.
// A remaining action whose premise was changed by an earlier member is stale.
func (a *App) validateExecutionFileContractLocked(task *Task, f Change, root *os.Root) error {
	if !executionFileContractsRequired(task) && f.FileContract == nil {
		return nil
	}
	if err := validateExecutionFileShape(task, f); err != nil {
		return err
	}
	c := f.FileContract
	if root == nil || root != a.workspace || root.Name() != c.RootPath || a.workspaceMode() != "local" || task.WorkspaceMode != "local" || a.executionEnvironment != nil {
		return fileContractError("unsupported_or_changed_workspace")
	}
	if task.WorkspaceID != c.WorkspaceID || task.WorkspaceRev != c.WorkspaceRev || a.wsID() != c.WorkspaceID || a.wsRevision != c.WorkspaceRev || task.AgentRoot != c.AgentRoot {
		return fileContractError("workspace_changed")
	}
	if task.ExecutionEvidence != nil && task.ExecutionEvidence.OpaqueReason != "" {
		return fileContractError("opaque_evidence: " + task.ExecutionEvidence.OpaqueReason)
	}
	if sandboxMode(a.settings.SandboxMode) == "read-only" || toolDeniedIn(a.settings.DisabledTools, "write_file") || taskToolDenied(task, "write_file") {
		return fileContractError("write_permission_revoked")
	}
	if err := a.nativeEditorWriteErrorLocked(); err != nil {
		return fileContractError("native_editor_write_locked")
	}
	if executionFileActionUnresolved(f) {
		return fileContractError("unknown_effect_requires_manual_reconciliation")
	}
	if c.State != "prepared" && c.State != "verified" {
		return fileContractError("invalid_action_state")
	}
	if c.State == "verified" && !f.Applied {
		return fileContractError("verified_action_missing_applied_record")
	}
	if f.Applied {
		if c.State != "verified" {
			return fileContractError("applied_action_missing_verified_record")
		}
		return checkExecutionObservation(root, FileEvidence{Path: f.Path, Hash: hash([]byte(f.Content)), Exists: true})
	}
	for _, observation := range c.Evidence.Observations {
		if observation.WorkspaceID != c.WorkspaceID || observation.WorkspaceRev != c.WorkspaceRev {
			return fileContractError("dependency_owner_changed")
		}
		if err := checkExecutionObservation(root, observation); err != nil {
			return err
		}
	}
	return checkExecutionObservation(root, FileEvidence{Path: f.Path, Hash: f.BaseHash, Exists: f.BaseHash != ""})
}
