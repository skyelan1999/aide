package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBenchCompletedRangeReadRequestsRecovery(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	call := readCall("read_file", `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`)
	hash := strings.Repeat("a", 64)
	header := "Harbor file /app/source.py rangeSHA256=" + hash + " snapshotID=" + hash + " range=bytes size=10 nextByteOffset=10 continued=true requestedByteOffset=0 servedByteOffset=8 more=false"
	result := terminalBenchSuppressedReadPrefix + header + terminalBenchSuppressedReadSeparator + "guidance"
	if !terminalBenchShouldRecoverRead(task, call, result, 3) {
		t.Fatal("completed verified byte continuation should request bounded recovery")
	}
	for _, tc := range []struct {
		name   string
		call   ToolCall
		result string
		count  int
	}{
		{"early", call, result, 2},
		{"already attempted", call, result, 4},
		{"incomplete", call, strings.Replace(result, "more=false", "more=true", 1), 3},
		{"invalid offset", call, strings.Replace(result, "requestedByteOffset=0", "requestedByteOffset=1", 1), 3},
		{"wrong path", readCall("read_file", `{"path":"/app/other.py","byteOffset":0,"byteLimit":4}`), result, 3},
		{"no continuation", call, strings.Replace(result, "continued=true", "continued=false", 1), 3},
		{"no snapshot", call, strings.Replace(result, "snapshotID="+hash, "snapshotID=invalid", 1), 3},
		{"unrelated tool", readCall("write_file", "{}"), result, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if terminalBenchShouldRecoverRead(task, tc.call, tc.result, tc.count) {
				t.Fatal("unexpected range recovery")
			}
		})
	}
}

func TestBenchCompletedRangeRecoveryRequiresLiveOriginal(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "trial", Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "session", TerminalBenchBridgeRequired: true, ApprovalMode: sessionApprovalAssistedAuto, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	var changed atomic.Bool
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path              string
			ByteOffset, ByteLimit int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/source.py" || req.ByteOffset != 0 || req.ByteLimit != 4 {
			t.Error("unexpected verification request")
			http.Error(w, "invalid", 400)
			return
		}
		content, version := "abcd", "range:v1"
		if changed.Load() {
			content, version = "ABCD", "range:v2"
		}
		jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: version, Hash: approvalFingerprint(content), Content: content, FileSize: 10, RangeKind: "bytes", NextByteOffset: 4, More: true})
	}))
	defer bridge.Close()
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: bridge.URL, Token: "fixture"}}
	args := `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`
	call := readCall("read_file", args)
	snapshot := approvalFingerprint("range:v1")
	original := "Harbor file /app/source.py rangeSHA256=" + approvalFingerprint("abcd") + " snapshotID=" + snapshot + " range=bytes size=10 nextByteOffset=4 more=true\nabcd"
	final := "Harbor file /app/source.py rangeSHA256=" + approvalFingerprint("ij") + " snapshotID=" + snapshot + " range=bytes size=10 nextByteOffset=10 continued=true requestedByteOffset=0 servedByteOffset=8 more=false"
	suppressed := terminalBenchSuppressedReadPrefix + final + terminalBenchSuppressedReadSeparator + "guidance"
	task.ToolUses = []ToolUse{{Tool: "read_file", Args: args, Result: original, Who: "main"}}
	got, ok := a.terminalBenchRecoverRange(context.Background(), task, call, suppressed)
	if !ok || got != original {
		t.Fatal("live original not recovered")
	}
	changed.Store(true)
	if _, ok = a.terminalBenchRecoverRange(context.Background(), task, call, suppressed); ok {
		t.Fatal("changed snapshot recovered")
	}
	changed.Store(false)
	task.ToolUses[0].Result = strings.Replace(original, "\nabcd", "\nxxxx", 1)
	if _, ok = a.terminalBenchRecoverRange(context.Background(), task, call, suppressed); ok {
		t.Fatal("tampered content recovered")
	}
	task.ToolUses = nil
	if _, ok = a.terminalBenchRecoverRange(context.Background(), task, call, suppressed); ok {
		t.Fatal("missing original recovered")
	}
}

func TestBenchCompletedRangeRecoveryToolLoop(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "Inspect the fixture file and finish.",
		TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat", Status: "running"}}, Steer: make(chan string, 1)}
	session := &Session{ID: newID(), Runs: []*Task{task}, TerminalBenchBridgeRequired: true, ApprovalMode: sessionApprovalAssistedAuto}
	a.sessions[session.ID] = session
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path              string
			ByteOffset, ByteLimit int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/source.py" || req.ByteLimit != 4 || req.ByteOffset < 0 || req.ByteOffset >= 10 {
			t.Error("invalid bridge request")
			http.Error(w, "invalid", 400)
			return
		}
		end := req.ByteOffset + req.ByteLimit
		if end > 10 {
			end = 10
		}
		content := "abcdefghij"[req.ByteOffset:end]
		jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "range:v1", Hash: approvalFingerprint(content), Content: content, FileSize: 10, RangeKind: "bytes", NextByteOffset: int64(end), More: end < 10})
	}))
	defer bridge.Close()
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: bridge.URL, Token: "fixture"}}
	var count atomic.Int32
	var recovered atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools    []any     `json:"tools"`
			Messages []Message `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid model request")
			http.Error(w, "invalid", 400)
			return
		}
		n := int(count.Add(1))
		msg := Message{Role: "assistant"}
		finish := "tool_calls"
		if !declaredToolNames(body.Tools)["read_file"] {
			for _, m := range body.Messages {
				if m.Role == "tool" && strings.Contains(m.Content, "[AIDE 已核验的原始片段") && strings.Contains(m.Content, "\nabcd") {
					recovered.Store(true)
				}
			}
			msg.Content, finish = "Fixture inspected.", "stop"
		} else if recovered.Load() {
			msg.Content, finish = "Fixture inspected.", "stop"
		} else {
			if n > 16 {
				t.Error("recovery did not occur")
				http.Error(w, "loop", 400)
				return
			}
			call := readCall("read_file", `{"path":"/app/source.py","byteOffset":0,"byteLimit":4}`)
			call.ID = fmt.Sprintf("read-%d", n)
			msg.ToolCalls = []ToolCall{call}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": msg}}})
	}))
	defer provider.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512}, builtinTools, task, nil, 0)
	if err != nil || !recovered.Load() {
		t.Fatalf("requests=%d recovered=%v err=%v", count.Load(), recovered.Load(), err)
	}
}
