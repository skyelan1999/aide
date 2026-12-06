package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type SubagentRef struct {
	SessionID   string `json:"sessionId"`
	Title       string `json:"title,omitempty"`
	Background  bool   `json:"background,omitempty"`
	Collected   bool   `json:"collected,omitempty"`
	CollectedAt string `json:"collectedAt,omitempty"`
}

type SubagentCollection struct {
	SessionID   string   `json:"sessionId"`
	Title       string   `json:"title,omitempty"`
	Status      string   `json:"status"`
	Terminal    bool     `json:"terminal"`
	Output      string   `json:"output,omitempty"`
	Error       string   `json:"error,omitempty"`
	Background  bool     `json:"background,omitempty"`
	Collected   bool     `json:"collected"`
	HookContext []string `json:"hookContext,omitempty"`
}

func sessionForTaskLocked(a *App, task *Task) *Session {
	for _, session := range a.sessions {
		if session.Deleted {
			continue
		}
		for _, run := range session.Runs {
			if run == task || run.ID == task.ID {
				return session
			}
		}
	}
	return nil
}

func registerSubagentLocked(parentTask *Task, parentSession *Session, child *Session, background bool) {
	for i := range parentTask.Subagents {
		if parentTask.Subagents[i].SessionID == child.ID {
			parentTask.Subagents[i].Background = background
			return
		}
	}
	parentTask.Subagents = append(parentTask.Subagents, SubagentRef{SessionID: child.ID, Title: child.Title, Background: background})
	if parentTask.AgentToolsSet {
		hasSpawn, hasCollect := false, false
		for _, name := range parentTask.AgentTools {
			hasSpawn = hasSpawn || name == "spawn_subagent"
			hasCollect = hasCollect || name == "collect_subagent"
		}
		if hasSpawn && !hasCollect {
			parentTask.AgentTools = append(parentTask.AgentTools, "collect_subagent")
		}
	}
}

func subagentTerminalStatus(status string) bool {
	switch status {
	case "completed", "error", "failed", "cancelled", "interrupted", "max_rounds":
		return true
	default:
		return false
	}
}

func latestSubagentRun(session *Session) *Task {
	if session == nil || len(session.Runs) == 0 {
		return nil
	}
	return session.Runs[len(session.Runs)-1]
}

func subagentRunOutput(session *Session, run *Task) string {
	if session != nil {
		for i := len(session.Messages) - 1; i >= 0; i-- {
			if session.Messages[i].Role == "assistant" && strings.TrimSpace(session.Messages[i].Content) != "" {
				return session.Messages[i].Content
			}
		}
	}
	if run == nil {
		return ""
	}
	for i := len(run.Steps) - 1; i >= 0; i-- {
		if strings.TrimSpace(run.Steps[i].Content) != "" {
			return run.Steps[i].Content
		}
	}
	return ""
}

func (a *App) pendingSubagents(task *Task) []SubagentRef {
	a.mu.Lock()
	defer a.mu.Unlock()
	var pending []SubagentRef
	for _, ref := range task.Subagents {
		if !ref.Background && !ref.Collected {
			pending = append(pending, ref)
		}
	}
	return pending
}

func (a *App) collectSubagent(ctx context.Context, parentTask *Task, sessionID string, wait bool, timeoutSec int) (SubagentCollection, error) {
	var report SubagentCollection
	if strings.TrimSpace(sessionID) == "" {
		return report, errors.New("缺少 sessionId")
	}
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	if timeoutSec > 300 {
		timeoutSec = 300
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		a.mu.Lock()
		parentSession := sessionForTaskLocked(a, parentTask)
		if parentSession == nil {
			a.mu.Unlock()
			return report, errors.New("父会话不存在")
		}
		refIndex := -1
		for i := range parentTask.Subagents {
			if parentTask.Subagents[i].SessionID == sessionID {
				refIndex = i
				break
			}
		}
		if refIndex < 0 {
			a.mu.Unlock()
			return report, errors.New("子 Agent 不属于当前任务")
		}
		ref := parentTask.Subagents[refIndex]
		child := a.sessions[sessionID]
		if child == nil || child.ParentID != parentSession.ID {
			a.mu.Unlock()
			return report, errors.New("子 Agent 会话不存在或父子关系不匹配")
		}
		run := latestSubagentRun(child)
		report = SubagentCollection{SessionID: child.ID, Title: child.Title, Background: ref.Background, Collected: ref.Collected}
		if run != nil {
			report.Status = run.Status
			report.Output = clip(subagentRunOutput(child, run), 32000)
			report.Error = run.Error
		} else {
			report.Status = "pending"
		}
		report.Terminal = subagentTerminalStatus(report.Status)
		if ref.Collected {
			a.mu.Unlock()
			return report, nil
		}
		if !report.Terminal {
			a.mu.Unlock()
			if !wait {
				return report, nil
			}
			select {
			case <-waitCtx.Done():
				if ctx.Err() != nil {
					return report, ctx.Err()
				}
				return report, fmt.Errorf("等待子 Agent 超过 %d 秒；当前状态为 %s，可稍后继续回收", timeoutSec, report.Status)
			case <-ticker.C:
				continue
			}
		}
		a.mu.Unlock()

		directives, err := a.runHarnessHooksWithInput(ctx, parentTask, "chat", nil, HookSubagentStop, HarnessHookInput{
			CallID: "subagent-" + child.ID, Tool: "spawn_subagent", SubagentID: child.ID,
			SubagentStatus: report.Status, Result: report.Output,
		})
		if err != nil {
			return report, fmt.Errorf("子 Agent 回收 Hook 失败: %w", err)
		}
		report.HookContext = directives.Context
		a.mu.Lock()
		if refIndex >= len(parentTask.Subagents) || parentTask.Subagents[refIndex].SessionID != sessionID {
			a.mu.Unlock()
			return report, errors.New("子 Agent 回收期间登记发生变化")
		}
		parentTask.Subagents[refIndex].Collected = true
		parentTask.Subagents[refIndex].CollectedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err := a.save(parentSession); err != nil {
			parentTask.Subagents[refIndex].Collected = false
			parentTask.Subagents[refIndex].CollectedAt = ""
			a.mu.Unlock()
			return report, fmt.Errorf("保存子 Agent 回收回执失败: %w", err)
		}
		a.mu.Unlock()
		report.Collected = true
		return report, nil
	}
}
