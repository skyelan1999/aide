package server

import (
	"encoding/json"
	"strings"
	"time"
)

const sessionApprovalDeniedMessage = "当前会话已启用自动拒绝，操作未执行"

func pendingExplicitApprovalKind(task *Task) string {
	if task.Status != "awaiting_clarification" || task.AnswerCh == nil || task.approvalAnswered {
		return ""
	}
	var question struct {
		Kind string `json:"approvalKind"`
	}
	if json.Unmarshal(task.PendingQuestion, &question) != nil {
		return ""
	}
	// Ordinary model clarification and confirmation have no approvalKind.
	return question.Kind
}

// Caller holds a.mu. A failed audit/save still cannot turn a denial into a
// confirmation, leave the operation waiting for a human, or create a grant.
func (a *App) recordSessionDenialLocked(s *Session, task *Task, mode string, receipt ApprovalReview, reviewIndex int) {
	receipt.Status = "declined"
	receipt.Source = "session_" + mode
	if reviewIndex >= 0 && reviewIndex < len(task.ApprovalReviews) &&
		task.ApprovalReviews[reviewIndex].Fingerprint == receipt.Fingerprint &&
		task.ApprovalReviews[reviewIndex].At == receipt.At {
		task.ApprovalReviews[reviewIndex] = receipt
	} else {
		if len(task.ApprovalReviews) >= 50 {
			task.ApprovalReviews = task.ApprovalReviews[len(task.ApprovalReviews)-49:]
		}
		task.ApprovalReviews = append(task.ApprovalReviews, receipt)
	}
	task.ApprovalState, task.ApprovalDeadline = "declined", ""
	if err := a.approvalAudit.append(approvalAuditEntry{Action: "session_" + mode + "_declined", SessionID: s.ID, RunID: task.ID, Mode: mode, Kind: receipt.Kind, Fingerprint: receipt.Fingerprint}); err != nil {
		task.Error = strings.TrimSpace(task.Error + "；拒绝审计写入失败: " + err.Error())
	}
	if err := a.save(s); err != nil {
		task.Error = strings.TrimSpace(task.Error + "；拒绝回执保存失败: " + err.Error())
	}
}

func (a *App) denySessionQuestionLocked(s *Session, task *Task, receipt ApprovalReview, reviewIndex int) {
	if task.approvalCancel != nil {
		task.approvalCancel()
	}
	a.recordSessionDenialLocked(s, task, s.ApprovalMode, receipt, reviewIndex)
	select {
	case task.AnswerCh <- "拒绝":
		task.approvalAnswered = true
	default:
	}
}

func (a *App) autoDeclineSessionQuestion(task *Task) {
	a.mu.Lock()
	s := a.approvalSessionLocked(task)
	kind := pendingExplicitApprovalKind(task)
	if s == nil || s.Deleted || kind == "" || !sessionApprovalDenies(s.ApprovalMode) ||
		s.ApprovalMode == sessionApprovalAssistedReject && task.AutoReview && task.approvalCtx != nil && reviewableApprovalKind(kind) && (kind != environmentShellKind || task.environmentShellReview(kind).env != nil) {
		a.mu.Unlock()
		return
	}
	reason := "按当前会话的拒绝所有策略立即拒绝，未调用辅助审核"
	if s.ApprovalMode == sessionApprovalAssistedReject {
		reason = "此审批没有可用的独立审核路径，按当前会话策略拒绝"
	}
	receipt := approvalReceiptForTask(task, task.PendingQuestion, "", "declined", reason)
	if receipt.Fingerprint == approvalFingerprint("") {
		receipt.Fingerprint = approvalFingerprint(string(task.PendingQuestion))
	}
	a.denySessionQuestionLocked(s, task, receipt, -1)
	a.mu.Unlock()
	a.broadcastSessionsChanged(s.ID)
}

// Caller holds a.mu; only conclude the exact approval generation we observed.
// Keep the reviewer's recommendation for traceability, never as a grant.
func (a *App) finishAssistedRejectQuestionLocked(s *Session, task *Task, round int64, gen uint64, receipt ApprovalReview, index int, recommended bool, reason string) bool {
	if s == nil || s.Deleted || a.sessionLocked(s.ID) != s || task.answerRound != round || task.approvalGeneration != gen ||
		s.ApprovalMode != sessionApprovalAssistedReject || pendingExplicitApprovalKind(task) != receipt.Kind {
		return false
	}
	receipt.Recommendation = "reject"
	if recommended {
		receipt.Recommendation = "approve"
	}
	receipt.Reason = strings.TrimSpace(reason + "；当前会话开启审批自动拒绝，审核意见仅留痕，未授权执行")
	a.denySessionQuestionLocked(s, task, receipt, index)
	return true
}

func (a *App) denySessionFilesLocked(s *Session, task *Task, receipt ApprovalReview, index int) {
	if task.approvalCancel != nil {
		task.approvalCancel()
	}
	task.Status, task.CanResume = "failed", false
	task.Error = "当前会话已自动拒绝，文件未应用"
	a.discardProjectProposals(task)
	a.recordSessionDenialLocked(s, task, s.ApprovalMode, receipt, index)
}

func immediateSessionFileDenialReceipt(task *Task, reason string) ApprovalReview {
	return ApprovalReview{Command: "write_file: declined proposal", Kind: "files", Reason: reason, At: time.Now().UTC().Format(time.RFC3339Nano),
		Workspace: task.WorkspaceID, Root: task.AgentRoot, Fingerprint: approvalFingerprint(approvalFilesFingerprint(task.Files)), FilePurposes: proposedFilePurposes(task.Files)}
}
