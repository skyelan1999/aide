package server

// An origin supplied only by the internal delegation path, never by run JSON.
type assistantDispatchKey struct{}

const assistantTaskMessageType = "assistant-task"

func assistantMessageType(managed bool) string {
	if managed {
		return assistantTaskMessageType
	}
	return ""
}

func (a *App) taskAutoReviewLocked(task *Task) bool {
	if task.FileAppliedFrom != "" {
		return false
	}
	return a.sessionAutoReviewLocked(a.approvalSessionLocked(task), task.AssistantManaged)
}

// Caller holds a.mu. Revoke old generations before scheduling new reviews.
func (a *App) refreshAssistantReviewsLocked() {
	for _, session := range a.pendingSessionBodiesLocked() {
		if session.Deleted {
			continue
		}
		for _, task := range session.Runs {
			if !task.AssistantManaged {
				continue
			}
			switch task.Status {
			case "running", "awaiting_approval", "awaiting_clarification", "queued", "paused":
			default:
				continue
			}
			task.AutoReview = a.taskAutoReviewLocked(task)
			invalidateApprovalLocked(task)
			background := preparePendingApproval(task, session)
			if err := a.save(session); err != nil {
				task.AutoReview = false
				if background {
					task.ApprovalState = "manual"
				}
				continue
			}
			if background {
				go a.dispatchPendingApproval(task)
			}
		}
	}
	go a.broadcastSessionsChanged("")
}
