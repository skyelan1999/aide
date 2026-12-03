package server

// Research-only host sidecars. None of these fields is a model-supplied grant.
// Coverage is deliberately conservative: all retained observations are inherited
// through summaries, and an uncovered source makes strong commit unsupported.
import (
	"encoding/json"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

const executionEvidenceMaxFiles = 128
const executionEvidenceMaxRequests = 128

type FileEvidence struct {
	WorkspaceID  string `json:"workspaceId"`
	WorkspaceRev uint64 `json:"workspaceRev"`
	Path         string `json:"path"`
	Hash         string `json:"hash"`
	Exists       bool   `json:"exists"`
}

type CandidateEvidence struct {
	RequestDigest string         `json:"requestDigest"`
	Observations  []FileEvidence `json:"observations"`
	OpaqueReason  string         `json:"opaqueReason,omitempty"`
}

type ContextEvidenceReceipt struct {
	BodyDigest         string         `json:"bodyDigest"`
	MessagesDigest     string         `json:"messagesDigest"`
	ToolsDigest        string         `json:"toolsDigest"`
	ObservationsDigest string         `json:"observationsDigest"`
	Roles              map[string]int `json:"roles"`
	Model              string         `json:"model"`
	At                 string         `json:"at"`
	OpaqueReason       string         `json:"opaqueReason,omitempty"`
}

type TaskEvidence struct {
	Enabled         bool                     `json:"enabled"`
	Initialized     bool                     `json:"initialized"`
	Observations    map[string]FileEvidence  `json:"observations"`
	Requests        []ContextEvidenceReceipt `json:"requests,omitempty"`
	DroppedRequests int                      `json:"droppedRequests,omitempty"`
	OpaqueReason    string                   `json:"opaqueReason,omitempty"`
	Active          *CandidateEvidence       `json:"active,omitempty"`
}

func executionEvidenceEnabled(task *Task) bool {
	return task != nil && task.ExecutionEvidence != nil && task.ExecutionEvidence.Enabled
}

func cloneCandidateEvidence(in *CandidateEvidence) *CandidateEvidence {
	if in == nil {
		return nil
	}
	copy := *in
	copy.Observations = append([]FileEvidence(nil), in.Observations...)
	return &copy
}

func evidenceFiles(e *TaskEvidence) []FileEvidence {
	files := make([]FileEvidence, 0, len(e.Observations))
	for _, observation := range e.Observations {
		files = append(files, observation)
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].WorkspaceID != files[j].WorkspaceID {
			return files[i].WorkspaceID < files[j].WorkspaceID
		}
		return files[i].Path < files[j].Path
	})
	return files
}

func taskEvidenceOpaque(task *Task, reason string) {
	if executionEvidenceEnabled(task) && task.ExecutionEvidence.OpaqueReason == "" {
		task.ExecutionEvidence.OpaqueReason = reason
	}
}

func addTaskFileEvidence(task *Task, observation FileEvidence) {
	if !executionEvidenceEnabled(task) {
		return
	}
	e := task.ExecutionEvidence
	if e.Observations == nil {
		e.Observations = map[string]FileEvidence{}
	}
	key := observation.WorkspaceID + "\x00" + observation.Path
	if prior, ok := e.Observations[key]; ok && prior != observation {
		taskEvidenceOpaque(task, "conflicting_observation_versions")
		return // Keep the first version; a later reread cannot erase prior derivations.
	}
	if _, ok := e.Observations[key]; !ok && len(e.Observations) >= executionEvidenceMaxFiles {
		taskEvidenceOpaque(task, "observation_budget_exceeded")
		return
	}
	e.Observations[key] = observation
}

// Requires a.mu. Once enabled, the flag persists over restart and is not disabled
// by a later environment change. Legacy tasks remain unchanged when opt-in is off.
func (a *App) initializeTaskEvidenceLocked(task *Task, session *Session, versions map[string]Change) {
	if task == nil {
		return
	}
	if task.ExecutionEvidence == nil {
		if os.Getenv("AIDE_EXECUTION_CONTRACTS") != "1" {
			return
		}
		task.ExecutionEvidence = &TaskEvidence{Enabled: true, Observations: map[string]FileEvidence{}}
		if len(task.CheckpointMessages) > 0 {
			taskEvidenceOpaque(task, "legacy_checkpoint_without_provenance")
		}
	}
	if !executionEvidenceEnabled(task) || task.ExecutionEvidence.Initialized {
		return
	}
	task.ExecutionEvidence.Initialized = true
	if task.WorkspaceMode == "ssh" || a.workspaceMode() == "ssh" {
		taskEvidenceOpaque(task, "remote_workspace_unsupported")
	}
	if task.Parallelism > 1 || task.ParentTaskID != "" || a.executionEnvironment != nil {
		taskEvidenceOpaque(task, "parallel_lineage_unsupported")
	}
	if session != nil {
		if session.ExecutionEvidence != nil {
			for _, observation := range session.ExecutionEvidence.Observations {
				addTaskFileEvidence(task, observation)
			}
			if session.ExecutionEvidence.OpaqueReason != "" {
				taskEvidenceOpaque(task, session.ExecutionEvidence.OpaqueReason)
			}
		} else if session.Compact != "" {
			taskEvidenceOpaque(task, "legacy_summary_without_provenance")
		}
		for _, prior := range session.Runs {
			if prior == task {
				continue
			}
			if !executionEvidenceEnabled(prior) {
				taskEvidenceOpaque(task, "legacy_run_without_provenance")
				continue
			}
			for _, observation := range evidenceFiles(prior.ExecutionEvidence) {
				addTaskFileEvidence(task, observation)
			}
			taskEvidenceOpaque(task, prior.ExecutionEvidence.OpaqueReason)
		}
	}
	for _, attachment := range task.Attachments {
		if attachment.Directory || attachment.Source != "" || attachment.Root != "" && attachment.Root != "workspace" {
			taskEvidenceOpaque(task, "attachment_source_unsupported")
			continue
		}
		version, ok := versions[path.Clean(attachment.Path)]
		if !ok || version.BaseHash == "" {
			taskEvidenceOpaque(task, "attachment_bytes_not_bound")
			continue
		}
		// This digest is captured while attachmentContext assembles the actual input,
		// never by rereading current bytes after assembly.
		addTaskFileEvidence(task, FileEvidence{task.WorkspaceID, task.WorkspaceRev, path.Clean(attachment.Path), version.BaseHash, true})
	}
	a.syncTaskEvidenceLocked(task)
}

// Session inheritance intentionally over-approximates the context dependency
// set. Compaction copies this sidecar unchanged; model summaries cannot edit it.
func (a *App) syncTaskEvidenceLocked(task *Task) {
	if !executionEvidenceEnabled(task) {
		return
	}
	if session := a.approvalSessionLocked(task); session != nil {
		union := &Task{ExecutionEvidence: &TaskEvidence{Enabled: true, Observations: map[string]FileEvidence{}}}
		if session.ExecutionEvidence != nil {
			for _, observation := range session.ExecutionEvidence.Observations {
				addTaskFileEvidence(union, observation)
			}
			taskEvidenceOpaque(union, session.ExecutionEvidence.OpaqueReason)
		}
		for _, observation := range evidenceFiles(task.ExecutionEvidence) {
			addTaskFileEvidence(union, observation)
		}
		taskEvidenceOpaque(union, task.ExecutionEvidence.OpaqueReason)
		session.ExecutionEvidence = &CandidateEvidence{Observations: evidenceFiles(union.ExecutionEvidence), OpaqueReason: union.ExecutionEvidence.OpaqueReason}
	}
}

func (a *App) rememberExecutionRead(task *Task, p, contentHash string, exists bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !executionEvidenceEnabled(task) {
		return
	}
	if safePath(p) != nil || contentHash == "" && exists {
		taskEvidenceOpaque(task, "invalid_read_evidence")
	} else {
		addTaskFileEvidence(task, FileEvidence{task.WorkspaceID, task.WorkspaceRev, path.Clean(p), contentHash, exists})
	}
	a.syncTaskEvidenceLocked(task)
}

func (a *App) executionOpaqueTool(task *Task, tool string, args map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !executionEvidenceEnabled(task) {
		return
	}
	switch tool {
	case "read_file":
		if stringValue(args["source"]) != "" || task.WorkspaceMode == "ssh" {
			taskEvidenceOpaque(task, "reference_read_unsupported")
		}
	case "read_proposal":
		taskEvidenceOpaque(task, "proposal_source_unsupported")
	case "write_file", "ask_user", "update_plan":
		// These have no opaque external observation in this narrow experiment.
	default:
		taskEvidenceOpaque(task, "tool_source_unsupported:"+tool)
	}
	a.syncTaskEvidenceLocked(task)
}

// Requires a.mu. Called by the provider recorder for the exact final wire body,
// including compatibility retries. It is independent of the 12 body snapshots.
func (a *App) captureRequestEvidenceLocked(task *Task, input []Message, body []byte, model string) {
	if !executionEvidenceEnabled(task) {
		return
	}
	e := task.ExecutionEvidence
	var wire map[string]json.RawMessage
	if json.Unmarshal(body, &wire) != nil {
		taskEvidenceOpaque(task, "provider_body_unparsed")
	}
	messages := wire["messages"]
	if len(messages) == 0 {
		messages = wire["input"]
	}
	if len(messages) == 0 {
		taskEvidenceOpaque(task, "provider_protocol_unsupported")
	}
	roles := map[string]int{}
	var wireMessages []struct {
		Role string `json:"role"`
		Type string `json:"type"`
	}
	if json.Unmarshal(messages, &wireMessages) != nil {
		taskEvidenceOpaque(task, "provider_messages_unparsed")
	}
	for _, message := range wireMessages {
		role := message.Role
		if role == "" {
			role = message.Type
		}
		roles[role]++
	}
	for _, message := range input {
		if message.ContextOpaqueReason != "" {
			taskEvidenceOpaque(task, message.ContextOpaqueReason)
		}
		if len(message.Images) > 0 {
			taskEvidenceOpaque(task, "multimodal_source_unsupported")
		}
	}
	observations := evidenceFiles(e)
	serialized, _ := json.Marshal(observations)
	messageBody, _ := json.Marshal([]json.RawMessage{messages, wire["instructions"]})
	receipt := ContextEvidenceReceipt{BodyDigest: hash(body), MessagesDigest: hash(messageBody), ToolsDigest: hash(wire["tools"]), ObservationsDigest: hash(serialized), Roles: roles, Model: model, At: time.Now().UTC().Format(time.RFC3339Nano), OpaqueReason: e.OpaqueReason}
	if len(e.Requests) >= executionEvidenceMaxRequests {
		e.Requests = append([]ContextEvidenceReceipt(nil), e.Requests[1:]...)
		e.DroppedRequests++
	}
	e.Requests = append(e.Requests, receipt)
	e.Active = &CandidateEvidence{RequestDigest: receipt.BodyDigest, Observations: observations, OpaqueReason: e.OpaqueReason}
	a.syncTaskEvidenceLocked(task)
	if session := a.approvalSessionLocked(task); session != nil {
		if err := a.save(session); err != nil {
			taskEvidenceOpaque(task, "request_receipt_persistence_failed")
			e.Active.OpaqueReason = e.OpaqueReason
			a.syncTaskEvidenceLocked(task)
		}
	} else {
		taskEvidenceOpaque(task, "request_receipt_owner_missing")
		e.Active.OpaqueReason = e.OpaqueReason
	}
}

// Requires a.mu. The caller must not refresh this with current disk contents:
// the candidate was generated from the request snapshot, not from later reads.
func taskCandidateEvidenceLocked(task *Task) *CandidateEvidence {
	if !executionEvidenceEnabled(task) {
		return nil
	}
	result := cloneCandidateEvidence(task.ExecutionEvidence.Active)
	if result == nil {
		result = &CandidateEvidence{OpaqueReason: "provider_request_missing"}
	}
	if result.OpaqueReason == "" {
		current := evidenceFiles(task.ExecutionEvidence)
		if len(current) != len(result.Observations) {
			result.OpaqueReason = "post_request_observation_requires_model_round"
		} else {
			for i := range current {
				if current[i] != result.Observations[i] {
					result.OpaqueReason = "post_request_observation_requires_model_round"
					break
				}
			}
		}
	}
	if task.ExecutionEvidence.OpaqueReason != "" {
		result.OpaqueReason = task.ExecutionEvidence.OpaqueReason
	}
	if strings.TrimSpace(result.RequestDigest) == "" && result.OpaqueReason == "" {
		result.OpaqueReason = "provider_request_missing"
	}
	return result
}

// This field is local metadata, stripped at the provider boundary. It may only
// reduce coverage; neither message text nor model output can create provenance.
func markContextEvidenceOpaque(message *Message, task *Task, reason string) {
	if (executionEvidenceEnabled(task) || os.Getenv("AIDE_EXECUTION_CONTRACTS") == "1") && message.ContextOpaqueReason == "" {
		message.ContextOpaqueReason = reason
	}
}

func (a *App) markExecutionEvidenceOpaque(task *Task, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	taskEvidenceOpaque(task, reason)
	a.syncTaskEvidenceLocked(task)
}
