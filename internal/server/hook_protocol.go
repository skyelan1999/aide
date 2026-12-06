package server

import (
	"context"
	"encoding/json"
	"fmt"
)

const (
	HookBeforeTool        = "before_tool"
	HookAfterTool         = "after_tool"
	HookUserPromptSubmit  = "user_prompt_submit"
	HookSessionStart      = "session_start"
	HookStop              = "stop"
	HookSubagentStop      = "subagent_stop"
	HookPreCompact        = "pre_compact"
	HookSessionEnd        = "session_end"
	HookNotification      = "notification"
	HookPermissionRequest = "permission_request"
)

var harnessHookEventAliases = map[string]string{
	"before_tool": HookBeforeTool, "PreToolUse": HookBeforeTool,
	"after_tool": HookAfterTool, "PostToolUse": HookAfterTool,
	"user_prompt_submit": HookUserPromptSubmit, "UserPromptSubmit": HookUserPromptSubmit,
	"session_start": HookSessionStart, "SessionStart": HookSessionStart,
	"stop": HookStop, "Stop": HookStop,
	"subagent_stop": HookSubagentStop, "SubagentStop": HookSubagentStop,
	"pre_compact": HookPreCompact, "PreCompact": HookPreCompact,
	"session_end": HookSessionEnd, "SessionEnd": HookSessionEnd,
	"notification": HookNotification, "Notification": HookNotification,
	"permission_request": HookPermissionRequest, "PermissionRequest": HookPermissionRequest,
}

func normalizeHarnessHookEvent(event string) (string, bool) {
	normalized, ok := harnessHookEventAliases[event]
	return normalized, ok
}

// HarnessHookInput is written as one JSON document on the hook process stdin.
// ToolArgs is the original model payload; hooks do not need to reconstruct it
// from a display string or scrape logs.
type HarnessHookInput struct {
	Version        int             `json:"version"`
	Event          string          `json:"event"`
	SessionID      string          `json:"sessionId,omitempty"`
	Status         string          `json:"status,omitempty"`
	TaskID         string          `json:"taskId"`
	Step           string          `json:"step,omitempty"`
	WorkspaceID    string          `json:"workspaceId,omitempty"`
	AgentDepth     int             `json:"agentDepth"`
	CallID         string          `json:"callId,omitempty"`
	Tool           string          `json:"tool,omitempty"`
	ToolArgs       json.RawMessage `json:"toolArgs,omitempty"`
	Result         string          `json:"result,omitempty"`
	OK             *bool           `json:"ok,omitempty"`
	Prompt         string          `json:"prompt,omitempty"`
	SubagentID     string          `json:"subagentId,omitempty"`
	SubagentStatus string          `json:"subagentStatus,omitempty"`
}

// HarnessHookOutput is deliberately small and deterministic. Empty output and
// non-JSON legacy output mean continue. JSON output can add model context or
// block the current lifecycle transition. Unknown decisions fail closed.
type HarnessHookOutput struct {
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Context  string `json:"context,omitempty"`
}

type HarnessHookDirectives struct {
	Context []string
}

func appendHarnessHookContext(chain []Message, directives HarnessHookDirectives) []Message {
	for _, text := range directives.Context {
		if text != "" {
			chain = append(chain, Message{Role: "system", Content: "Configured Hook additional context:\n" + text})
		}
	}
	return chain
}

type HarnessHookBlockError struct {
	Hook   string
	Reason string
}

func (e *HarnessHookBlockError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return fmt.Sprintf("Hook %s 阻止继续执行", e.Hook)
}

func (a *App) runPreCompactHooks(ctx context.Context, session *Session, taskID string) (HarnessHookDirectives, error) {
	var directives HarnessHookDirectives
	a.mu.Lock()
	var task *Task
	if session != nil {
		for i := len(session.Runs) - 1; i >= 0; i-- {
			if taskID == "" || session.Runs[i].ID == taskID {
				task = session.Runs[i]
				break
			}
		}
	}
	a.mu.Unlock()
	if task == nil {
		return directives, nil
	}
	return a.runHarnessHooksWithInput(ctx, task, "compact", nil, HookPreCompact, HarnessHookInput{SessionID: session.ID})
}

type shellCommandInputKey struct{}
type permissionRequestHookExecutionKey struct{}

func shellInputFromContext(ctx context.Context) (string, bool) {
	value, ok := ctx.Value(shellCommandInputKey{}).(string)
	return value, ok && value != ""
}
