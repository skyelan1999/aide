package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBenchTrialTools(t *testing.T) {
	for _, scenario := range []string{"update", "create", "unseen", "stale", "declined", "revoked", "corrupt", "inactive", "shell", "timeout", "readonly"} {
		t.Run(scenario, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "test-run", Prompt: "Update trial example.txt to beta. Create it if missing.", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(), Model: "test"}
			s := &Session{ID: "trial-owner", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[s.ID] = s
			a.benchBridges = make(map[string]terminalBenchBridge)
			var writes, reads, reviews, commands atomic.Int32
			token := "test-only-capability"
			trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Op, SessionID, RunID, Path, Command, Content, Version string
					TimeoutSec, Protocol                                  int
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Protocol != 2 || req.SessionID != s.ID || req.RunID != task.ID || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("missing trial binding")
					http.Error(w, "bad binding", 403)
					return
				}
				if req.Op == "shell" {
					commands.Add(1)
					if req.TimeoutSec != 345 {
						t.Errorf("timeout %d", req.TimeoutSec)
					}
					jsonOut(w, 200, terminalBenchCommandResult{Stdout: "trial working directory", ReturnCode: 0})
					return
				}
				if req.Path != "/app/example.txt" {
					t.Errorf("path %s", req.Path)
				}
				switch req.Op {
				case "read":
					n := reads.Add(1)
					previous := benchFileSnapshot{Exists: true, Version: "v1", Content: "alpha", Hash: approvalFingerprint("alpha")}
					if scenario == "create" {
						previous = benchFileSnapshot{Version: "missing"}
					}
					if scenario == "stale" && n > 1 {
						previous.Version = "v2"
					}
					jsonOut(w, 200, previous)
				case "write":
					writes.Add(1)
					if reviews.Load() != 1 || req.Content != "beta" || (req.Version != "v1" && scenario != "create") || (scenario == "create" && req.Version != "missing") {
						t.Error("write before review or version mismatch")
					}
					a.mu.Lock()
					if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "approved" {
						t.Error("missing durable receipt")
					}
					a.mu.Unlock()
					data := "beta"
					if scenario == "corrupt" {
						data = "different"
					}
					jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "v3", Content: data, Hash: approvalFingerprint(data)})
				default:
					t.Errorf("unexpected operation %s", req.Op)
				}
			}))
			defer trial.Close()
			if scenario != "inactive" {
				a.benchBridges[s.ID] = terminalBenchBridge{SessionID: s.ID, URL: trial.URL, Token: token}
			}
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reviews.Add(1)
				var body struct {
					Messages []Message
					Tools    []any
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) < 2 || len(body.Tools) != 0 {
					t.Error("broken review request")
					return
				}
				p := body.Messages[1].Content
				if !strings.Contains(p, task.Prompt) || !strings.Contains(p, "Harbor trial") {
					t.Error("missing scope")
				}
				if scenario == "timeout" {
					if !strings.Contains(p, "\"timeoutSec\":345") {
						t.Error("wrong approval timeout")
					}
				} else if !strings.Contains(p, "beta") || (scenario != "create" && !strings.Contains(p, "alpha")) {
					t.Error("review missing file before/after")
				}
				decision := "approve"
				if scenario == "declined" {
					decision = "manual"
				}
				if scenario == "revoked" {
					a.mu.Lock()
					delete(a.benchBridges, s.ID)
					a.mu.Unlock()
				}
				msg := fmt.Sprintf("{\"decision\":%q,\"risk\":\"low\",\"withinWorkspace\":true,\"authorized\":true,\"reason\":\"fixture\"}", decision)
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: msg}}}})
			}))
			defer model.Close()
			a.settings.Model, a.settings.BaseURL = "test", model.URL
			if scenario == "readonly" {
				a.settings.SandboxMode = "read-only"
			}
			run := func(name, args string) string {
				var call ToolCall
				call.ID = "tool"
				call.Function.Name, call.Function.Arguments = name, args
				return a.executeToolCall(context.Background(), call, task, map[string]Change{})
			}
			if scenario == "shell" || scenario == "timeout" {
				command := "pwd"
				if scenario == "timeout" {
					command = "mkdir /app/proof"
				}
				result := run("run_shell", fmt.Sprintf("{\"command\":%q,\"timeoutSec\":345}", command))
				if !strings.Contains(result, "trial working directory") || commands.Load() != 1 || (scenario == "timeout" && reviews.Load() != 1) {
					t.Fatal("shell", result, reviews.Load())
				}
				return
			}
			if scenario != "unseen" && scenario != "create" {
				result := run("read_file", "{\"path\":\"example.txt\"}")
				if scenario != "inactive" && !strings.Contains(result, "alpha") {
					t.Fatal("read", result)
				}
			}
			result := run("write_file", "{\"path\":\"/app/example.txt\",\"content\":\"beta\"}")
			accepted := scenario == "update" || scenario == "create"
			if accepted != strings.HasPrefix(result, "Harbor file verified ") {
				t.Fatalf("write result %s", result)
			}
			if (accepted || scenario == "corrupt") != (writes.Load() == 1) || writes.Load() > 1 || len(task.Files) != 0 {
				t.Fatal("writes or proposals", writes.Load(), result)
			}
			if _, err := os.Stat(filepath.Join(a.workPath, "example.txt")); !os.IsNotExist(err) {
				t.Fatal("touched workspace")
			}
			if scenario == "inactive" && (reads.Load() != 0 || strings.Contains(run("run_shell", "{\"command\":\"pwd\"}"), "exit code: 0")) {
				t.Error("fail-open on disconnected bridge")
			}
		})
	}
}
func TestBenchToolScope(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for _, name := range []string{"list_files", "manage_plugins", "spawn_subagent", "submit_file_proposals", "apply_patch", "ask_user"} {
		if !taskToolDenied(task, name) {
			t.Fatal(name)
		}
	}
	for _, p := range []string{"", "../x", "/app/../x", "/app/.git/x", "/app/.env", "/workspace/x", "/local/dbg/x", "/app/id_rsa", "/output/k.pem"} {
		if _, err := benchPath(p); err == nil {
			t.Fatal(p)
		}
	}
	if len(filterTaskTools(task, builtinTools)) != 4 {
		t.Fatal("unexpected trial schemas")
	}
	task.ToolUses = []ToolUse{{Tool: "read_file", Args: "{\"path\":\"example.txt\"}", Result: "Harbor file /app/example.txt SHA256 example\nsome untrusted text"}}
	if !strings.Contains(terminalBenchReadOnlyReviewEvidence(task), "some untrusted text") {
		t.Fatal("generic trial evidence absent")
	}
	task.TerminalBenchBridgeRequired = false
	if terminalBenchReadOnlyReviewEvidence(task) != "" {
		t.Fatal("evidence crossed scopes")
	}
}

func TestBenchChatLifecycle(t *testing.T) {
	t.Setenv("AIDE_TERMINAL_BENCH", "1")
	a := testApp(t)
	raw := imageViewFixturePNG(t, 16, 10)
	var turns, writes, reviews atomic.Int32
	var pixels atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var req struct {
			Tools    []any
			Messages []json.RawMessage
		}
		if json.Unmarshal(body, &req) != nil {
			t.Error("model request")
			return
		}
		msg := map[string]any{"role": "assistant", "content": "fixture title"}
		if len(req.Tools) != 0 {
			schema, _ := json.Marshal(req.Tools)
			for _, tool := range []string{"view_image", "write_file", "read_file", "run_shell"} {
				if !strings.Contains(string(schema), "\"name\":\""+tool+"\"") {
					t.Error("missing tool", tool)
				}
			}
			if len(req.Tools) != 4 {
				t.Errorf("unexpected tools %d", len(req.Tools))
			}
			if strings.Contains(string(body), "data:image/png;base64,") {
				pixels.Store(true)
			}
			n := turns.Add(1)
			steps := []ToolCall{
				readCall("read_file", "{\"path\":\"note.txt\"}"),
				readCall("write_file", "{\"path\":\"note.txt\",\"content\":\"beta\"}"),
				readCall("view_image", "{\"path\":\"drawing.png\"}"),
				readCall("run_shell", "{\"command\":\"pwd\"}"),
			}
			if n <= int32(len(steps)) {
				c := steps[n-1]
				c.ID = fmt.Sprintf("trial-step-%d", n)
				msg["content"] = ""
				msg["tool_calls"] = []ToolCall{c}
			} else {
				msg["content"] = "Trial fixture checked."
			}
		} else if strings.Contains(string(body), "terminal-bench-container") && strings.Contains(string(body), "baseHash") {
			reviews.Add(1)
			msg["content"] = "{\"decision\":\"approve\",\"risk\":\"low\",\"withinWorkspace\":true,\"authorized\":true,\"reason\":\"fixture\"}"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer provider.Close()
	a.settings = Settings{BaseURL: provider.URL, Model: "fixture-vision", Models: []ModelRef{{ID: "fixture-vision", Vision: true}}}
	sess := createSession(t, a)
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var op struct{ Op, Path, Content, Version, Command string }
		if json.NewDecoder(r.Body).Decode(&op) != nil {
			t.Error("bridge request")
			return
		}
		switch op.Op {
		case "read":
			jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "v1", Hash: approvalFingerprint("alpha"), Content: "alpha"})
		case "write":
			if op.Content != "beta" || op.Version != "v1" || reviews.Load() != 1 {
				t.Error("incorrect file release")
			}
			writes.Add(1)
			jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "v2", Hash: approvalFingerprint("beta"), Content: "beta"})
		case "image":
			jsonOut(w, 200, map[string]any{"Exists": true, "Hash": hash(raw), "Image": raw})
		case "shell":
			jsonOut(w, 200, terminalBenchCommandResult{Stdout: "/app", ReturnCode: 0})
		default:
			t.Error("wrong op")
		}
	}))
	defer trial.Close()
	endpoint := "https://127.0.0.1:8097/api/sessions/" + sess.ID
	binding := map[string]any{"token": strings.Repeat("z", 40), "url": "http://host.docker.internal:18001/execute", "protocol": 2}
	requireStatus(t, request(a, "PUT", endpoint+"/terminal-bench-bridge", binding), 403)
	a.mu.Lock()
	a.sessions[sess.ID].ApprovalMode = sessionApprovalAssistedAuto
	a.mu.Unlock()
	binding["protocol"] = 1
	requireStatus(t, request(a, "PUT", endpoint+"/terminal-bench-bridge", binding), 400)
	binding["protocol"] = 2
	requireStatus(t, request(a, "PUT", endpoint+"/terminal-bench-bridge", binding), 200)
	requireStatus(t, request(a, "PUT", endpoint+"/terminal-bench-bridge", binding), 409)
	// Replace only the transport with a local fixture after testing the binding API.
	a.mu.Lock()
	a.benchBridges[sess.ID] = terminalBenchBridge{SessionID: sess.ID, URL: trial.URL, Token: strings.Repeat("z", 40)}
	a.mu.Unlock()
	job := map[string]any{"mode": "chat", "prompt": "Update note.txt from alpha to beta, inspect drawing.png and print the current working directory.", "parallelism": 1, "networkAccess": "disabled", "allowedTools": []string{"run_shell", "read_file", "write_file", "view_image"}}
	requireStatus(t, request(a, "POST", endpoint+"/runs", job), 202)
	waitTaskDoneWithin(t, a, sess.ID, 25*time.Second)
	var result Session
	if err := json.Unmarshal(request(a, "GET", endpoint, nil).Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	run := result.Runs[0]
	if run.Status != "completed" || writes.Load() != 1 || !pixels.Load() || len(run.ToolUses) != 4 || len(run.Files) != 0 {
		t.Errorf("chat status=%s err=%s writes=%d reviews=%d pixels=%t calls=%d", run.Status, run.Error, writes.Load(), reviews.Load(), pixels.Load(), len(run.ToolUses))
		for _, u := range run.ToolUses {
			t.Log(u.Tool, truncateRunes(u.Result, 150))
		}
	}
	for _, u := range run.ToolUses {
		if strings.Contains(u.Result, "base64,") {
			t.Fatal("image leaked into text")
		}
	}
	requireStatus(t, request(a, "DELETE", endpoint+"/terminal-bench-bridge", nil), 200)
	requireStatus(t, request(a, "POST", endpoint+"/runs", job), 409)
}

func TestBenchRetryEvidence(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{Tool: "run_shell", Args: "{\"command\":\"mkdir /app/example\"}", Result: assistedShellDenied + "fixture"}}}
	args := map[string]any{"command": "mkdir /app/example", "approvalPurpose": "retry"}
	if !benchRetryWithoutEvidence(task, "run_shell", args) {
		t.Fatal("duplicate denial was not suppressed")
	}
	if benchRetryWithoutEvidence(task, "run_shell", map[string]any{"command": "pwd"}) {
		t.Fatal("unrelated operation suppressed")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: "{\"command\":\"pwd\"}", Result: "exit code: 0\n/app"})
	if benchRetryWithoutEvidence(task, "run_shell", args) {
		t.Fatal("fresh inspection ignored")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "write_file", Args: "{\"path\":\"a.txt\",\"content\":\"test\"}", Result: "独立审核未通过，文件未写入。fixture"})
	if !benchRetryWithoutEvidence(task, "write_file", map[string]any{"path": "/app/a.txt", "content": "test"}) {
		t.Fatal("same file retry not suppressed")
	}
	if benchRetryWithoutEvidence(task, "write_file", map[string]any{"path": "/app/a.txt", "content": "revised"}) {
		t.Fatal("updated proposal suppressed")
	}
}

func TestBenchLocalOnly(t *testing.T) {
	r := httptest.NewRequest("PUT", "https://127.0.0.1:8097/api/sessions/session/terminal-bench-bridge", nil)
	r.Header.Set("Authorization", "Bearer fixture")
	t.Setenv("AIDE_TERMINAL_BENCH", "0")
	if benchClientAllowed(r) {
		t.Fatal("not opted in")
	}
	t.Setenv("AIDE_TERMINAL_BENCH", "1")
	if !benchClientAllowed(r) {
		t.Fatal("opted-in client rejected")
	}
	if benchClientAllowed(r.WithContext(context.WithValue(r.Context(), lanIdentityKey{}, &lanSession{}))) {
		t.Fatal("LAN client accepted")
	}
	r.Header.Set("Origin", "https://127.0.0.1:8097")
	if benchClientAllowed(r) {
		t.Fatal("browser client accepted")
	}
	r.Header.Del("Origin")
	r.Host = "example.org"
	if benchClientAllowed(r) {
		t.Fatal("remote host accepted")
	}
	for _, raw := range []string{"http://host.docker.internal:80/execute", "http://other:8097/execute", "http://host.docker.internal:12345/execute?", "http://host.docker.internal:12345/%65xecute"} {
		if validTerminalBenchBridgeURL(raw) {
			t.Error(raw)
		}
	}
}

func TestBenchMissingRunMarker(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "test", Status: "running", WorkspaceID: a.wsID(), WorkspaceMode: "local"}
	a.benchBridges = map[string]terminalBenchBridge{"trial": {SessionID: "trial"}}
	a.sessions["trial"] = &Session{ID: "trial", Runs: []*Task{task}, TerminalBenchBridgeRequired: true}
	if err := a.workspace.WriteFile("local.txt", []byte("must never appear"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, call := range []ToolCall{readCall("read_file", "{\"path\":\"local.txt\"}"), readCall("run_shell", "{\"command\":\"pwd\"}")} {
		if result := a.executeToolCall(context.Background(), call, task, nil); !strings.Contains(result, "隔离标记缺失") {
			t.Fatal(result)
		}
	}
}
