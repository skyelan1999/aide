package server

import (
	"context"
	"encoding/json"
	"time"
)

// A task can be blocked on an internal reviewer without waiting for the user.
// Keep the executor's status intact. All attention surfaces use this predicate.
// Missing/unknown states (including old saved proposals) remain actionable.
func backgroundApproval(t *Task) bool {
	if t == nil || (t.Status != "awaiting_clarification" && t.Status != "awaiting_approval") {
		return false
	}
	if t.Status == "awaiting_clarification" {
		if t.approvalAnswered {
			return true
		}
		if len(t.PendingQuestion) != 0 {
			var q struct {
				Kind string `json:"approvalKind"`
			}
			if json.Unmarshal(t.PendingQuestion, &q) != nil || q.Kind == "" {
				return false
			}
		}
	}
	switch t.ApprovalState {
	case "reviewing", "recommended", "applying", "approved", "declined":
		return true
	}
	return false
}

// Set the visible state before saving or publishing a pending operation, including
// when switching modes. A model clarification is never an approval.
func preparePendingApproval(t *Task, s *Session) bool {
	kind := pendingExplicitApprovalKind(t)
	files := t.Status == "awaiting_approval" && len(t.Files) != 0
	if kind == "" && !files {
		if t.Status != "awaiting_clarification" || !t.approvalAnswered {
			t.ApprovalState, t.ApprovalDeadline = "", ""
		}
		return false
	}
	t.ApprovalState, t.ApprovalDeadline = "manual", ""
	if s == nil || s.Deleted {
		return false
	}
	auto := sessionApprovalAutoReview(t, s)
	switch {
	case sessionApprovalDenies(s.ApprovalMode):
		// Assisted rejection records a recommendation when available.
	case files && t.FileAudit != nil:
		return false
	case s.ApprovalMode == sessionApprovalFullAuto:
		if !files && !fullAutoConfirmableKind(kind) {
			return false
		}
	case !auto:
		return false
	case !files && (!reviewableApprovalKind(kind) || t.approvalCtx == nil):
		return false
	case kind == environmentShellKind && t.environmentShellReview(kind).env == nil:
		return false
	}
	t.ApprovalState = "reviewing"
	return true
}

// Schedule just the owner of this question. Each reviewer revalidates its
// binding and generation under the application lock before making a decision.
func (a *App) dispatchPendingApproval(t *Task) {
	a.mu.Lock()
	s := a.approvalSessionLocked(t)
	if s == nil || s.Deleted || t.ApprovalState != "reviewing" {
		a.mu.Unlock()
		return
	}
	mode, kind, files := s.ApprovalMode, pendingExplicitApprovalKind(t), t.Status == "awaiting_approval"
	reviewable := reviewableApprovalKind(kind) && t.approvalCtx != nil &&
		(kind != environmentShellKind || t.environmentShellReview(kind).env != nil)
	a.mu.Unlock()
	switch {
	case files:
		a.reviewPendingFiles(context.Background(), t)
	case kind == "":
		return
	case mode == sessionApprovalRejectAll || mode == sessionApprovalAssistedReject && !reviewable:
		a.autoDeclineSessionQuestion(t)
	case mode == sessionApprovalFullAuto:
		a.autoAnswerFullApproval(t)
	case surfaceApprovalKind(kind):
		a.reviewPendingSurfaceAction(t)
	default:
		a.reviewPendingCommand(t)
	}
}

// Call under a.mu so that a concurrent cancellation cannot publish a stale
// question after its resolution. The completed review is still in the audit.
func (a *App) publishManualQuestionLocked(t *Task) {
	if t.Status != "awaiting_clarification" || t.AnswerCh == nil || t.StopRequested || backgroundApproval(t) {
		return
	}
	t.PendingSince = time.Now().UnixMilli()
	a.publishStream(t.ID, streamEvent{Event: "clarification", Question: string(t.PendingQuestion)})
}

func (a *App) approvalIntentCurrentLocked(t *Task, reviewed string) bool {
	text, ok := a.approvalAuthorizationLocked(t)
	return ok && text == reviewed
}

// Local vetoes cannot be overturned by a reviewer. Evaluate these before
// collecting trial metadata or transmitting a command to the model.
func commandManualReason(kind, command string) string {
	if len(command) > approvalIntentLimit {
		return "命令超过审核长度上限，需要手动确认"
	}
	if kind == "shell" || kind == environmentShellKind {
		if tier, _ := shellApprovalTier(command); tier == ApprovalTierProtected {
			return "该命令属于保护操作，模型复核不能替代你的确认"
		}
	}
	if reason, bad := approvalCommandNeedsManual(command); bad {
		return reason
	}
	if reason, bad := shellTouchesAssistantZone(command); bad {
		return reason
	}
	if reason, bad := shellBlocked(command); bad {
		return reason
	}
	return ""
}

// Only invalidate a live review after its replacement has been saved.
func invalidateApprovalLocked(t *Task) {
	t.approvalGeneration++
	if t.approvalCancel != nil {
		t.approvalCancel()
		t.approvalCancel = nil
	}
}
