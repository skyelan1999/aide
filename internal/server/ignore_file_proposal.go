package server

import (
	"errors"
	"net/http"
)

// Bind a manual dismissal to the session, review round and exact displayed
// proposal. A recommendation's "先不应用" still uses declineTask instead.
func ignoreFileSnapshot(s *Session, task *Task) string {
	if task.Status != "awaiting_approval" || len(task.Files) == 0 || task.Applied || task.FileAudit != nil ||
		backgroundApproval(task) || sessionApprovalDenies(s.ApprovalMode) {
		return ""
	}
	return syncDigest([]any{s.ID, s.ApprovalMode, task.approvalGeneration, task.ApprovalState, fileAuditSnapshot(task)})
}

func (a *App) ignoreFileProposal(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Snapshot string `json:"snapshot"`
	}
	if err := decode(w, r, &input); err != nil {
		fail(w, 400, err)
		return
	}
	if input.Snapshot == "" {
		fail(w, 400, errors.New("缺少提案快照，请刷新会话"))
		return
	}

	// Serialize with grouped audit and apply, including their unlocked file I/O.
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessionLocked(r.PathValue("id"))
	var task *Task
	if s != nil && !s.Deleted && (s.Kind != assistantSessionKind || a.isAssistantUnlocked(s.ID)) {
		for _, run := range s.Runs {
			if run != nil && run.ID == r.PathValue("run") {
				task = run
				break
			}
		}
	}
	if task == nil {
		fail(w, 404, errors.New("任务不存在"))
		return
	}
	if input.Snapshot != ignoreFileSnapshot(s, task) {
		fail(w, 409, errors.New("提案已变化或已不再等待手动确认，请刷新会话"))
		return
	}
	if err := a.ignoreFileProposalLocked(s, task); err != nil {
		fail(w, 500, err)
		return
	}
	a.broadcastSessionsChanged(s.ID)
	jsonOut(w, 200, map[string]bool{"ignored": true})
}

func (a *App) ignoreFileProposalLocked(s *Session, task *Task) error {
	reason := "已忽略此提案，文件未写入。"
	for _, file := range task.Files {
		if file.Applied {
			reason = "已忽略此提案，剩余文件未写入。已写入的文件保持原状。"
			break
		}
	}
	record := immediateSessionFileDenialReceipt(task, reason)
	record.Source, record.Status = "human", "declined"
	if err := a.approvalAudit.append(approvalAuditEntry{Action: "human_files_ignore_requested", SessionID: s.ID,
		RunID: task.ID, Mode: s.ApprovalMode, Kind: record.Kind, Fingerprint: record.Fingerprint}); err != nil {
		return err
	}

	// Save the terminal state and receipt together. A failed save must leave
	// the original manual decision and all staged proposal data available.
	status, resume, pending := task.Status, task.CanResume, task.PendingSince
	state, deadline, delivery := task.ApprovalState, task.ApprovalDeadline, task.Delivery
	steps, messages, plan := task.Steps, s.Messages, s.Plan
	restoreFlow := flowInvalidationRollback(s)
	task.Status, task.CanResume, task.PendingSince = "cancelled", false, 0
	task.ApprovalState, task.ApprovalDeadline = "declined", ""
	if delivery != nil && delivery.State == "pending_approval" {
		task.Delivery = &TaskDelivery{State: "missing", Kind: delivery.Kind, Reason: reason, CheckedAt: record.At}
	}
	task.Steps = append([]Step(nil), steps...)
	s.Messages = append([]Message(nil), messages...)
	s.Plan = append([]PlanItem(nil), plan...)
	setFileApplicationReceiptLocked(s, task, fileApplicationReceiptIndex(task), "completed", "### 系统应用回执（模型回复后的实际状态）\n\n"+reason)
	a.syncPlanOutcomeLocked(s, task)
	if err := a.persistApprovalReceiptLocked(task, record); err != nil {
		task.Status, task.CanResume, task.PendingSince = status, resume, pending
		task.ApprovalState, task.ApprovalDeadline, task.Delivery = state, deadline, delivery
		task.Steps, s.Messages, s.Plan = steps, messages, plan
		restoreFlow()
		return err
	}
	invalidateApprovalLocked(task)
	a.discardProjectProposals(task)
	return nil
}
