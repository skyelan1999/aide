package server

import (
	"context"
	"strings"
)

func isRetryableToolFailure(message string) bool {
	lower := strings.ToLower(message)
	for _, marker := range []string{"timeout", "timed out", "connection reset", "temporarily unavailable", "rate limit", "try again"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func readOnlyTool(name string) bool {
	switch name {
	case "list_files", "read_file", "docx_structure", "semantic_search", "document_search", "list_sources", "search_sessions", "get_session",
		"goal-status", "todo-list", "plan-review", "feedback-summary", "subagent-report", "workflow-status":
		return true
	default:
		return false
	}
}

// ToolResult is the internal contract between tool implementations and the
// agent loop. Content remains compatible with the existing provider and UI
// payloads, while success is represented explicitly instead of inferred from
// human-readable text.
type ToolResult struct {
	CallID          string    `json:"callId"`
	OK              bool      `json:"ok"`
	Status          string    `json:"status"`
	Content         string    `json:"content"`
	Display         string    `json:"display,omitempty"`
	ErrorCode       string    `json:"errorCode,omitempty"`
	SideEffect      string    `json:"sideEffect"`
	ReceiptID       string    `json:"receiptId,omitempty"`
	Retryable       bool      `json:"retryable,omitempty"`
	ContextMessages []Message `json:"-"`
}

const (
	ToolResultSuccess = "success"
	ToolResultError   = "error"
	ToolResultUnknown = "unknown"
)

type toolResultStateKey struct{}

type toolResultState struct {
	failure *ToolResult
}

func withToolResultState(ctx context.Context, state *toolResultState) context.Context {
	return context.WithValue(ctx, toolResultStateKey{}, state)
}

func recordToolResultFailure(ctx context.Context, call ToolCall, message string) {
	recordToolResultFailureCode(ctx, call, message, "TOOL_EXECUTION_FAILED", toolResultSideEffect(call.Function.Name))
}

func recordToolResultFailureCode(ctx context.Context, call ToolCall, message, code, sideEffect string) {
	state, _ := ctx.Value(toolResultStateKey{}).(*toolResultState)
	if state == nil || state.failure != nil {
		return
	}
	state.failure = &ToolResult{CallID: call.ID, OK: false, Status: ToolResultError, ErrorCode: code, SideEffect: sideEffect, Retryable: isRetryableToolFailure(message)}
}

func toolResultSideEffect(name string) string {
	if readOnlyTool(name) {
		return "read"
	}
	switch name {
	case "write_file", "native_edit", "submit_file_proposals", "apply_file_proposals", "run_shell", "spawn_subagent",
		"goal-create", "todo-update", "plan-make", "feedback-capture", "subagent-spawn", "workflow-start":
		return "write"
	default:
		return "unknown"
	}
}

// executeToolResult adapts the legacy string-returning tool dispatcher. Tool
// implementations report failures through the per-call state; arbitrary file
// or command output containing words such as "permission denied" stays data.
func (a *App) executeToolResult(ctx context.Context, call ToolCall, task *Task, versions map[string]Change) ToolResult {
	state := &toolResultState{}
	content := a.executeToolCall(withToolResultState(ctx, state), call, task, versions)
	if state.failure != nil {
		result := *state.failure
		result.Content = content
		result.Display = clip(strings.TrimSpace(content), 1600)
		return result
	}
	result := ToolResult{
		CallID:     call.ID,
		OK:         true,
		Status:     ToolResultSuccess,
		Content:    content,
		Display:    clip(strings.TrimSpace(content), 1600),
		SideEffect: toolResultSideEffect(call.Function.Name),
	}
	result.ContextMessages = a.projectInstructionMessagesForRead(task, call, result)
	return result
}

func failedToolResult(call ToolCall, message string) ToolResult {
	return ToolResult{
		CallID:     call.ID,
		OK:         false,
		Status:     ToolResultError,
		Content:    message,
		Display:    clip(strings.TrimSpace(message), 1600),
		ErrorCode:  "TOOL_EXECUTION_FAILED",
		SideEffect: toolResultSideEffect(call.Function.Name),
		Retryable:  isRetryableToolFailure(message),
	}
}

func hookBlockedToolResult(call ToolCall, blocked *HarnessHookBlockError) ToolResult {
	message := "PreToolUse Hook blocked " + call.Function.Name + ": " + blocked.Error()
	result := failedToolResult(call, message)
	result.ErrorCode = "HOOK_BLOCKED"
	result.SideEffect = "none"
	result.Retryable = false
	return result
}
