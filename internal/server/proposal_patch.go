package server

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

const proposalPatchMaxBytes = 1 << 20
const proposalPatchEditBytes = 64 << 10

var writeFileTool = map[string]any{"type": "function", "function": map[string]any{
	"name":        "write_file",
	"description": "Create, revise or withdraw a file proposal, never apply it. Supply exactly one of content, contentFromRead, proposalPatch or proposalWithdraw. For a small edit to a fully read local disk file, use proposalPatch with its exact disk SHA256 and omit runId. To revise a pending candidate, inspect read_proposal and use its runId and candidate SHA256. ordered literal oldText values must each match exactly once. A historical or cancelled-run edit creates a current-run candidate retaining its original disk baseline; empty replacements can carry an unchanged inactive candidate without reprinting it. To retract a rejected unsaved local workspace candidate, use proposalWithdraw with its exact SHA256 and reason; original candidate/tool records are archived, no disk file is deleted or written. Normal approval, visibility, editor, binding and disk-version checks remain required. Existing disk files must first be fully read or attached. New documents use source=system-docs or a user-authorized visible writable source; patch/withdraw support workspace only. Do not read pending candidates as disk files. 使用 PjPlan 时，先查询分类并按插件设置生成文件名。",
	"parameters": map[string]any{"type": "object", "properties": map[string]any{
		approvalPurposeField: approvalPurposeSchema(),
		"source":             map[string]any{"type": "string", "description": "system-docs or a visible writable reference ID; omitted means workspace. proposalPatch is workspace-only."},
		"path":               map[string]any{"type": "string"},
		"contentFromRead":    map[string]any{"type": "string", "description": "Instead of content, use the exact bytes of a previously fully read or attached local workspace text file (up to 48 KiB). The source hash is rechecked. The destination still needs its own read baseline and normal proposal review. Use for staging a complete draft without reprinting it."},
		"content":            map[string]any{"type": "string", "description": "Complete content; mutually exclusive with proposalPatch. Empty string explicitly proposes an empty file."},
		"proposalWithdraw": map[string]any{"type": "object", "properties": map[string]any{
			"runId":  map[string]any{"type": "string", "description": "Optional same-chat/workspace unsaved source run; default current run."},
			"sha256": map[string]any{"type": "string", "description": "Exact SHA256 of the pending candidate from read_proposal."},
			"reason": map[string]any{"type": "string", "description": "Reason for retracting this candidate, up to1024UTF8bytes."},
		}, "required": []string{"sha256", "reason"}, "additionalProperties": false},
		"proposalPatch": map[string]any{"type": "object", "properties": map[string]any{
			"runId":  map[string]any{"type": "string", "description": "Optional pending source run in this chat and workspace. Omit for a fully read disk file; default current run for candidates."},
			"sha256": map[string]any{"type": "string", "description": "Exact candidate SHA256 from read_proposal, or exact disk SHA256 from a full read_file when runId is omitted."},
			"replacements": map[string]any{"type": "array", "minItems": 0, "maxItems": 16, "description": "Use an empty array only to carry an unchanged file from a paused, interrupted, cancelled, stopped or declined batch into a new proposal for independent review. Specify the historical runId and exact sha256.", "items": map[string]any{"type": "object", "properties": map[string]any{
				"oldText": map[string]any{"type": "string"}, "newText": map[string]any{"type": "string"},
			}, "required": []string{"oldText", "newText"}, "additionalProperties": false}},
		}, "required": []string{"sha256", "replacements"}, "additionalProperties": false},
	}, "required": []string{"path"}},
}}

func (a *App) proposalContentFromRead(task *Task, versions map[string]Change, args map[string]any, root *os.Root, mode string) (string, error) {
	source, ok := args["contentFromRead"].(string)
	if !ok || safePath(source) != nil || source != path.Clean(source) || source == "." || root == nil || mode == "ssh" {
		return "", errors.New("contentFromRead requires a local workspace text path")
	}
	for _, key := range []string{"content", "proposalPatch", "proposalWithdraw"} {
		if _, exists := args[key]; exists {
			return "", errors.New("contentFromRead must be the only content operation")
		}
	}
	if ref, _ := args["source"].(string); ref != "" {
		return "", errors.New("contentFromRead is workspace-only")
	}
	version, found, err := a.proposalBase(task, source, versions, root)
	if err != nil || !found || version.BaseHash == "" {
		return "", errors.New("fully read or attach the draft in this workspace before proposing it")
	}
	window, err := readTextWindowWithOpener(source, boundFileOpener(root), 0, 0, true, 0, maxReadToolWindow)
	if err != nil {
		return "", err
	}
	if window.Hash != version.BaseHash || window.Size != int64(len(window.Content)) || window.TooLarge {
		return "", errors.New("draft has changed or exceeds the 48 KiB contentFromRead limit")
	}
	if err := validateTextContent(window.Content); err != nil {
		return "", err
	}
	return string(window.Content), nil
}

// patchPendingProposal edits candidate bytes only. Historical candidates retain
// their original disk baseline; this never manufactures a new disk read receipt.
// All normal write_file policy, binding and editor checks run before dispatch.
func (a *App) patchPendingProposal(task *Task, args map[string]any, purpose *approvalPurpose, bound bool) (string, error) {
	defer a.markExecutionEvidenceOpaque(task, "proposal_patch_feedback_unsupported")
	if err := a.nativeEditorWriteError(); err != nil {
		return "", err
	}
	if _, exists := args["content"]; exists {
		return "", errors.New("use either content or proposalPatch, not both")
	}
	if source, _ := args["source"].(string); source != "" {
		return "", errors.New("proposalPatch currently supports workspace candidates only")
	}
	p, ok := args["path"].(string)
	if !ok || !utf8.ValidString(p) || len(p) > 4096 || safePath(p) != nil || path.Clean(p) == "." {
		return "", errors.New("invalid candidate path")
	}
	p = path.Clean(p)
	patch, ok := args["proposalPatch"].(map[string]any)
	if !ok {
		return "", errors.New("proposalPatch must be an object")
	}
	for key := range patch {
		if key != "runId" && key != "sha256" && key != "replacements" {
			return "", errors.New("unknown proposalPatch field")
		}
	}
	runID, _ := patch["runId"].(string)
	expected, ok := patch["sha256"].(string)
	decoded, hashErr := hex.DecodeString(expected)
	if !ok || hashErr != nil || len(decoded) != 32 {
		return "", errors.New("proposalPatch requires a complete candidate SHA256")
	}
	expected = strings.ToLower(expected)
	edits, ok := patch["replacements"].([]any)
	if !ok || len(edits) > 16 {
		return "", errors.New("proposalPatch requires an array of at most 16 exact replacements")
	}
	type replacement struct{ old, new string }
	replacements := make([]replacement, 0, len(edits))
	total := 0
	for _, raw := range edits {
		row, ok := raw.(map[string]any)
		if !ok || len(row) != 2 {
			return "", errors.New("replacement requires only oldText and newText")
		}
		old, oldOK := row["oldText"].(string)
		newText, newOK := row["newText"].(string)
		if !oldOK || !newOK || old == "" || old == newText || !utf8.ValidString(old) || !utf8.ValidString(newText) {
			return "", errors.New("replacement must contain nonempty distinct UTF-8 oldText and UTF-8 newText")
		}
		total += len(old) + len(newText)
		if total > proposalPatchEditBytes {
			return "", errors.New("replacement text exceeds 64 KiB budget")
		}
		replacements = append(replacements, replacement{old, newText})
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if executionFileContractsRequired(task) {
		return "", fileContractError("proposal_patch_unsupported")
	}
	if task == nil || task.Status != "running" || task.Applied || task.WorkspaceID == "" || task.WorkspaceID != a.wsID() || task.WorkspaceRev != a.wsRevision {
		return "", errors.New("candidate edit requires the active task in its original workspace")
	}
	if task.WorkspaceMode == "ssh" || a.workspaceMode() == "ssh" || a.executionEnvironment != nil {
		return "", errors.New("proposalPatch currently supports local workspace proposals without a staging environment")
	}
	var session *Session
	for _, candidate := range a.sessions {
		for _, run := range candidate.Runs {
			if run == task {
				session = candidate
				break
			}
		}
		if session != nil {
			break
		}
	}
	if session == nil {
		return "", errors.New("task is not registered in this chat")
	}
	allowDiskSource := runID == ""
	if runID == "" {
		runID = task.ID
	}
	var origin *Task
	for _, run := range session.Runs {
		if run.ID == runID && sameProposalWorkspace(task, run, "") {
			origin = run
			break
		}
	}
	if origin == nil || origin.Applied {
		return "", errors.New("pending source run not found in this chat and workspace")
	}
	if executionFileContractsRequired(origin) {
		return "", fileContractError("contracted_source_patch_unsupported")
	}
	if len(edits) == 0 {
		inactive := origin.Status == "paused" || origin.Status == "interrupted" || origin.Status == "cancelled" || origin.Status == "stopped" ||
			(origin.Status == "failed" && origin.ApprovalState == "declined")
		if origin == task || !inactive {
			return "", errors.New("empty replacements require a previous paused, interrupted, cancelled, stopped or declined batch")
		}
	}
	var source *Change
	for i := range origin.Files {
		if origin.Files[i].Path == p && origin.Files[i].Source == "" {
			source = &origin.Files[i]
			break
		}
	}
	sourceKind := "candidate"
	if source == nil && allowDiskSource && origin == task {
		snapshot, ok := task.readSnapshots[p]
		if !ok || snapshot.BaseHash == "" {
			return "", errors.New("disk patch requires a fully read file in this run; omit runId and use its exact disk SHA256")
		}
		if snapshot.BaseHash != expected {
			return "", errors.New("disk SHA256 differs from the full read; reread the current file before patching")
		}
		window, err := readTextWindowWithOpener(p, boundFileOpener(a.workspace), 0, 0, true, 0, maxReadToolWindow)
		if err != nil {
			return "", err
		}
		if window.Hash != expected || window.Size != int64(len(window.Content)) || window.TooLarge || len(window.Content) > proposalPatchMaxBytes {
			return "", errors.New("disk changed after the full read or exceeds the patch read limit; no candidate changed")
		}
		if err := validateTextContent(window.Content); err != nil {
			return "", err
		}
		source = &Change{Path: p, Content: string(window.Content), BaseHash: window.Hash, Before: snapshot.Before, NoSymlinks: true}
		sourceKind = "disk"
	}
	if source == nil || source.Applied || source.HistoryPending || !utf8.ValidString(source.Content) || len(source.Content) > proposalPatchMaxBytes {
		return "", errors.New("source candidate is missing, saved, invalid UTF-8, or over 1 MiB; for a disk patch fully read the file and omit runId")
	}
	if hash([]byte(source.Content)) != expected {
		return "", errors.New("candidate SHA256 changed; inspect the current proposal before editing")
	}
	rebound := origin.WorkspaceRev != task.WorkspaceRev
	if rebound {
		if err := checkBoundVersion(a.workspace, p, source.BaseHash); err != nil {
			return "", fmt.Errorf("historical draft disk baseline changed: %w", err)
		}
	}
	index := -1
	for i := range task.Files {
		if task.Files[i].Path == p && task.Files[i].Source == "" {
			index = i
			if origin != task || task.Files[i].Applied || task.Files[i].HistoryPending {
				return "", errors.New("current candidate already exists or was saved; edit its current hash instead")
			}
			break
		}
	}
	content := source.Content
	for i, edit := range replacements {
		if strings.Count(content, edit.old) != 1 {
			return "", fmt.Errorf("replacement %d oldText must match exactly once; no candidate changed", i+1)
		}
		content = strings.Replace(content, edit.old, edit.new, 1)
		if len(content) > proposalPatchMaxBytes {
			return "", errors.New("patched candidate exceeds 1 MiB; no candidate changed")
		}
	}
	change := Change{Path: p, Content: content, BaseHash: source.BaseHash, Before: source.Before,
		NoSymlinks: source.NoSymlinks || bound || rebound, ApprovalPurpose: purpose}
	if index < 0 {
		task.Files = append(task.Files, change)
	} else {
		task.Files[index] = change
	}
	data, _ := json.Marshal(map[string]any{"path": p, "sourceRunId": runID, "sourceKind": sourceKind, "previousSHA256": expected,
		"sha256": hash([]byte(content)), "bytes": len(content), "replacements": len(replacements), "applied": false,
		"boundary": "candidate bytes only; original disk baseline retained; normal file approval, permission and version checks still required"})
	return string(data), nil
}
