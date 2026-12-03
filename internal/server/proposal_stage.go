package server

import (
	"context"
	"errors"
)

const proposalStageReceipt = "本阶段的文件候选已备妥，将进入原有文件审批。应用结果和后续验证仍待回执。"

type proposalStageKey struct{}

var proposalStageTool = map[string]any{"type": "function", "function": map[string]any{
	"name":        "submit_file_proposals",
	"description": "Finish the current main chat's proposal stage and hand all its pending files to normal file review. Call alone when the candidates are ready and further verification needs them on disk. This does not approve, apply, execute, or verify any file.",
	"parameters": map[string]any{"type": "object", "properties": map[string]any{
		"count": map[string]any{"type": "integer", "minimum": 1, "description": "Exact number of pending file candidates in the current run."},
	}, "required": []string{"count"}, "additionalProperties": false},
}}

func (a *App) proposalStage(ctx context.Context, task *Task, args map[string]any) (string, error) {
	if ctx.Value(proposalStageKey{}) != true {
		return "", errors.New("submit_file_proposals must be the sole call in the main chat step")
	}
	if pool, _ := ctx.Value(executionPoolKey{}).(*executionPool); pool != nil && len(pool.uncollected()) > 0 {
		return "", errors.New("collect outstanding environment assignments before submitting file proposals")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if task == nil || task.Mode != "chat" || task.Status != "running" || task.Applied || task.ParentSessionID != "" || a.executionEnvironment != nil || task.WorkspaceID != a.wsID() || task.WorkspaceRev != a.wsRevision {
		return "", errors.New("file handoff requires the current main chat and workspace")
	}
	if s := a.approvalSessionLocked(task); s == nil || s.Deleted {
		return "", errors.New("file handoff requires a registered chat")
	}
	n, ok := args["count"].(float64)
	if !ok || len(args) != 1 || len(task.Files) == 0 || n != float64(len(task.Files)) {
		return "", errors.New("count must match all file candidates in the current run; inspect read_proposal for this run")
	}
	for _, f := range task.Files {
		if f.Applied || f.HistoryPending {
			return "", errors.New("this file batch was already partially applied; inspect the application receipt")
		}
	}
	return proposalStageReceipt, nil
}
