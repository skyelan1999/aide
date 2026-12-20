package server

import (
	"context"
	"strings"
	"testing"
)

func TestBenchSuppressedReadIsNoOpNotFailure(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial-run", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "trial-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: "http://127.0.0.1:1", Token: "fixture"}}
	task.ToolUses = []ToolUse{{Tool: "read_file", Args: `{"path":"/app/config.json"}`, Result: "Harbor file /app/config.json SHA256 " + approvalFingerprint("alpha") + "\nalpha"}}
	result := a.executeToolResult(context.Background(), testToolCall("read_file", `{"path":"/app/config.json"}`), task, nil)
	if !result.OK || result.Status != ToolResultSuccess || result.ErrorCode != "" || result.SideEffect != "read" || result.Retryable || !strings.HasPrefix(result.Content, terminalBenchSuppressedReadPrefix) || len(result.ContextMessages) != 0 {
		t.Fatalf("suppressed read should return a no-op receipt without failure or local context: %+v", result)
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: `{"path":"/app/config.json"}`, Result: result.Content})
	repeated := a.executeToolResult(context.Background(), testToolCall("read_file", `{"path":"/app/config.json"}`), task, nil)
	if !repeated.OK || repeated.Content != result.Content || len(repeated.ContextMessages) != 0 {
		t.Fatalf("repeated suppression must not accumulate guidance: %+v", repeated)
	}
	denied := a.executeToolResult(context.Background(), testToolCall("read_file", `{"path":"/etc/outside"}`), task, nil)
	if denied.OK || denied.Status != ToolResultError {
		t.Fatalf("out-of-scope read must remain an error: %+v", denied)
	}
}
