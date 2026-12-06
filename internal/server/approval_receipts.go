package server

import (
	"errors"
	"time"
)

func rememberedApprovalReceipt(rule ApprovalRule, command string) ApprovalReview {
	return ApprovalReview{Command: command, Status: "approved", Reason: "命中同一工作区、根目录与完整载荷摘要的有效授权；审批通过不代表执行成功", At: time.Now().UTC().Format(time.RFC3339Nano), Source: "remembered", Kind: rule.Kind, Workspace: rule.Workspace, Root: rule.Root, Fingerprint: rule.Fingerprint, RuleID: approvalRuleID(rule), ExpiresAt: rule.ExpiresAt}
}

// approvalReviewDuplicate reports whether an equivalent receipt is already
// recorded. Resumed runs inherit their parent's reviews, so the same decision
// must not be counted (or displayed) twice.
func approvalReviewDuplicate(reviews []ApprovalReview, record ApprovalReview) bool {
	if record.Fingerprint == "" {
		return false
	}
	for _, r := range reviews {
		if r.Kind == record.Kind && r.Fingerprint == record.Fingerprint && r.Status == record.Status && r.Source == record.Source {
			return true
		}
	}
	return false
}

// dedupeApprovalReviews returns receipts without repeats of the same decision.
// Durability is never short-circuited: callers persist first and dedupe for
// display only.
func dedupeApprovalReviews(reviews []ApprovalReview) []ApprovalReview {
	if len(reviews) < 2 {
		return reviews
	}
	seen := make(map[string]bool, len(reviews))
	out := make([]ApprovalReview, 0, len(reviews))
	for _, r := range reviews {
		key := r.Kind + "\x00" + r.Fingerprint + "\x00" + r.Status + "\x00" + r.Source
		if r.Fingerprint != "" && seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	return out
}

// Caller holds a.mu. Receipt must be durable before an operation is released.
func (a *App) persistApprovalReceiptLocked(task *Task, record ApprovalReview) error {
	s := a.approvalSessionLocked(task)
	if s == nil || s.Deleted {
		return errors.New("审批任务会话不可用，未放行")
	}
	previous := task.ApprovalReviews
	next := append([]ApprovalReview(nil), previous...)
	if len(next) >= 50 {
		next = next[len(next)-49:]
	}
	task.ApprovalReviews = append(next, record)
	if err := a.save(s); err != nil {
		task.ApprovalReviews = previous
		return err
	}
	return nil
}
func (a *App) approveRememberedShell(task *Task, command string, purpose *approvalPurpose) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if approvalCommandProtected(command) {
		return false, nil
	}
	rule, matched := a.matchApprovalRuleLocked(task, "shell", command)
	if !matched {
		return false, nil
	}
	receipt := rememberedApprovalReceipt(rule, command)
	receipt.Purpose = purpose
	if err := a.persistApprovalReceiptLocked(task, receipt); err != nil {
		return false, err
	}
	return true, nil
}
