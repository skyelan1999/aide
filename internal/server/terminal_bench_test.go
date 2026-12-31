package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

func TestTerminalBenchReadOnlySkillsPaths(t *testing.T) {
	root := "/app/site/.agents/skills"
	if !validBenchSkillsRoot(root) || !validBenchSkillsRoot("") {
		t.Fatal("valid skills roots rejected")
	}
	for _, invalid := range []string{"/runtime/skills", "/app/.agents/site/.agents/skills", "/app/site/.git/skills", "/app/../site/.agents/skills", "/etc/.agents/skills"} {
		if validBenchSkillsRoot(invalid) {
			t.Errorf("accepted invalid root %q", invalid)
		}
	}
	if !benchSkillPath(root+"/example/SKILL.md", root) {
		t.Fatal("declared skill rejected")
	}
	for _, invalid := range []string{root + "/.hidden/SKILL.md", root + "/example/other.md", root + "/example/nested/SKILL.md", root + "/../example/SKILL.md", "/app/other/.agents/skills/example/SKILL.md"} {
		if benchSkillPath(invalid, root) {
			t.Errorf("accepted invalid skill %q", invalid)
		}
	}
	if _, err := benchPath(root + "/example/SKILL.md"); err == nil {
		t.Fatal("skill path must remain unavailable to ordinary file operations")
	}
}

func TestBenchTrialTools(t *testing.T) {
	for _, scenario := range []string{"update", "create", "unseen", "stale", "declined", "revoked", "corrupt", "inactive", "shell", "timeout", "readonly", "openat2", "partial", "large-read", "plan"} {
		t.Run(scenario, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "test-run", Prompt: "Update trial example.txt to beta. Create it if missing.", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(), Model: "test"}
			if scenario == "plan" {
				task.AgentToolsSet = true
				task.AgentTools = []string{"run_shell", "read_file", "write_file", "view_image", "update_plan"}
			}
			s := &Session{ID: "trial-owner", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[s.ID] = s
			a.benchBridges = make(map[string]terminalBenchBridge)
			var writes, reads, reviews, commands atomic.Int32
			token := "test-only-capability"
			trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Op, SessionID, RunID, Path, Command, Content, Version string
					Paths                                                 []string
					TimeoutSec, Protocol                                  int
					Offset, Limit, ByteOffset, ByteLimit                  *int64
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Protocol != 2 || req.SessionID != s.ID || req.RunID != task.ID || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("missing trial binding")
					http.Error(w, "bad binding", 403)
					return
				}
				if req.Op == "executable_metadata" {
					jsonOut(w, 200, map[string]any{"Error": "fixture metadata unavailable"})
					return
				}
				if req.Op == "path_metadata" {
					if scenario != "timeout" || len(req.Paths) != 1 || req.Paths[0] != "/app/proof" {
						t.Errorf("unexpected metadata request: %v", req.Paths)
					}
					jsonOut(w, 200, map[string]any{"Paths": []any{map[string]any{"Path": "/app/proof", "Type": "missing"}}})
					return
				}
				if req.Op == "shell" {
					commands.Add(1)
					if req.TimeoutSec != maxTerminalBenchCommandTimeoutSec {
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
					if req.TimeoutSec != terminalBenchFileReadTimeout {
						t.Errorf("read timeout %d", req.TimeoutSec)
					}
					if scenario == "openat2" {
						jsonOut(w, 200, benchFileSnapshot{Error: "unsafe or missing parent directory: function not implemented"})
						return
					}
					n := reads.Add(1)
					if scenario == "large-read" {
						if n == 1 {
							if req.ByteOffset != nil || req.Offset != nil {
								t.Error("initial read should preserve the model's full-read request")
							}
							jsonOut(w, 200, benchFileSnapshot{Error: "requires a single-link regular text file up to 32768 bytes"})
							return
						}
						if req.ByteOffset == nil || req.ByteLimit == nil || *req.ByteOffset != 0 || *req.ByteLimit != maxBenchRangeBytes || req.Offset != nil || req.Limit != nil {
							t.Error("large-file fallback was not a bounded first byte range")
						}
						jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "range:v1", Content: "alpha", Hash: approvalFingerprint("alpha"), FileSize: 100, RangeKind: "bytes", NextByteOffset: 5, More: true})
						return
					}
					if scenario == "partial" && req.Offset != nil {
						if req.Offset == nil || req.Limit == nil || *req.Offset != 0 || *req.Limit != 1 || req.ByteOffset != nil || req.ByteLimit != nil {
							t.Error("line range was not forwarded as a bounded read")
						}
						jsonOut(w, 200, benchFileSnapshot{Exists: true, Version: "range:v1", Content: "alpha\n", Hash: approvalFingerprint("alpha\n"), FileSize: 100, RangeKind: "lines", NextOffset: 1, More: true})
						return
					}
					previous := benchFileSnapshot{Exists: true, Version: "v1", Content: "alpha", Hash: approvalFingerprint("alpha")}
					if scenario == "create" {
						previous = benchFileSnapshot{Version: "missing"}
					}
					if scenario == "stale" && n > 1 {
						previous.Version = "v2"
					}
					jsonOut(w, 200, previous)
				case "write":
					if req.TimeoutSec != 45 {
						t.Errorf("write timeout %d", req.TimeoutSec)
					}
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
					if !strings.Contains(p, fmt.Sprintf("\"timeoutSec\":%d", maxTerminalBenchCommandTimeoutSec)) {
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
			if scenario == "plan" {
				result := run("update_plan", `{"explanation":"Inspect the trial, make the requested change, and verify it.","plan":[{"step":"Inspect the target file","status":"in_progress"},{"step":"Update and verify the file","status":"pending"}]}`)
				if !strings.HasPrefix(result, "计划已更新") || task.AgentPlan == nil || len(task.AgentPlan.Items) != 2 || task.AgentPlan.Items[0].Status != "in_progress" {
					t.Fatalf("update_plan was not routed to the plan handler: result=%q plan=%#v", result, task.AgentPlan)
				}
				if reads.Load() != 0 || writes.Load() != 0 || reviews.Load() != 0 {
					t.Fatalf("plan update reached the file bridge or approval flow: reads=%d writes=%d reviews=%d", reads.Load(), writes.Load(), reviews.Load())
				}
				return
			}
			if scenario == "shell" || scenario == "timeout" {
				command := "pwd"
				if scenario == "timeout" {
					command = "mkdir /app/proof"
				}
				result := run("run_shell", fmt.Sprintf("{\"command\":%q,\"timeoutSec\":%d}", command, maxTerminalBenchCommandTimeoutSec))
				if !strings.Contains(result, "trial working directory") || commands.Load() != 1 || (scenario == "timeout" && reviews.Load() != 1) {
					t.Fatal("shell", result, reviews.Load())
				}
				return
			}
			if scenario != "unseen" && scenario != "create" {
				readArgs := "{\"path\":\"example.txt\"}"
				if scenario == "partial" {
					readArgs = "{\"path\":\"example.txt\",\"offset\":0,\"limit\":1}"
				}
				result := run("read_file", readArgs)
				if scenario == "openat2" {
					if !strings.Contains(result, "openat2") || !strings.Contains(result, "不要重复读取该路径") || strings.Contains(result, "目标已修改") {
						t.Fatal("openat2 failure guidance", result)
					}
					return
				}
				if scenario == "partial" && (!strings.Contains(result, "nextOffset=1") || !strings.Contains(result, "more=true")) {
					t.Fatal("partial read metadata", result)
				}
				if scenario == "partial" {
					if !strings.Contains(result, "rangeSHA256="+approvalFingerprint("alpha\n")) || !strings.Contains(result, "snapshotID="+approvalFingerprint("range:v1")) || strings.Contains(result, "SHA256 "+approvalFingerprint("alpha\n")) {
						t.Fatal("partial read digest must be clearly scoped to its range and carry a stable snapshot ID", result)
					}
				}
				if scenario == "large-read" {
					if !strings.Contains(result, "range=bytes size=100 nextByteOffset=5 more=true") || reads.Load() != 2 || writes.Load() != 0 || reviews.Load() != 0 {
						t.Fatal("large-file bounded fallback", result, reads.Load(), writes.Load(), reviews.Load())
					}
					return
				}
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
			if scenario == "partial" && (!strings.Contains(result, "先 read_file 完整读取") || reviews.Load() != 0) {
				t.Fatal("partial read authorized an existing-file write", result, reviews.Load())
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

func TestTerminalBenchShellTimeoutIsCapped(t *testing.T) {
	for _, timeout := range []int{1, 120, maxTerminalBenchCommandTimeoutSec} {
		ctx, err := shellTimeoutContext(context.Background(), float64(timeout))
		if err != nil || terminalBenchShellTimeoutError(ctx) != nil {
			t.Fatalf("valid Harbor timeout %d rejected: %v", timeout, err)
		}
	}
	ctx, err := shellTimeoutContext(context.Background(), float64(maxTerminalBenchCommandTimeoutSec+1))
	if err != nil {
		t.Fatal(err)
	}
	if err := terminalBenchShellTimeoutError(ctx); err == nil || !strings.Contains(err.Error(), "最多运行 300 秒") {
		t.Fatalf("over-limit Harbor timeout not rejected: %v", err)
	}

	task := &Task{TerminalBenchBridgeRequired: true, AgentToolsSet: true, AgentTools: []string{"run_shell"}}
	for _, raw := range filterTaskTools(task, builtinTools) {
		tool, _ := raw.(map[string]any)
		fn, _ := tool["function"].(map[string]any)
		if fn["name"] != "run_shell" {
			continue
		}
		parameters, _ := fn["parameters"].(map[string]any)
		properties, _ := parameters["properties"].(map[string]any)
		timeout, _ := properties["timeoutSec"].(map[string]any)
		if timeout["maximum"] != maxTerminalBenchCommandTimeoutSec {
			t.Fatalf("Harbor timeout schema maximum = %v, want %d", timeout["maximum"], maxTerminalBenchCommandTimeoutSec)
		}
		return
	}
	t.Fatal("Harbor run_shell tool missing")
}

func TestTerminalBenchTimeoutFailureGuidanceDoesNotSuggestExtending(t *testing.T) {
	got := analyzeTerminalBenchShellFailure("python3 compute.py", "", -1, errors.New("command timed out after 300 seconds"))
	for _, want := range []string{"Harbor 单条命令上限为 300 秒", "检查部分结果", "线性", "不要提高时限或原样重跑"} {
		if !strings.Contains(got, want) {
			t.Fatalf("timeout guidance missing %q: %s", want, got)
		}
	}
	if strings.Contains(got, "最高 7200 秒") {
		t.Fatalf("Harbor timeout guidance suggested an invalid extension: %s", got)
	}
}

func TestTerminalBenchReadRangeArguments(t *testing.T) {
	valid, err := terminalBenchReadRanges("read_file", map[string]any{"path": "source.py", "offset": float64(0), "limit": float64(5)})
	if err != nil || valid["offset"] != int64(0) || valid["limit"] != int64(5) {
		t.Fatalf("valid line range: %#v, %v", valid, err)
	}
	valid, err = terminalBenchReadRanges("read_file", map[string]any{"path": "source.py", "byteOffset": float64(12), "byteLimit": float64(maxBenchRangeBytes)})
	if err != nil || valid["byteOffset"] != int64(12) || valid["byteLimit"] != int64(maxBenchRangeBytes) {
		t.Fatalf("valid byte range: %#v, %v", valid, err)
	}
	for _, args := range []map[string]any{
		{"path": "source.py", "offset": float64(0)},
		{"path": "source.py", "limit": float64(5)},
		{"path": "source.py", "offset": float64(-1), "limit": float64(5)},
		{"path": "source.py", "offset": float64(0.5), "limit": float64(5)},
		{"path": "source.py", "offset": float64(0), "limit": float64(513)},
		{"path": "source.py", "byteOffset": float64(0), "byteLimit": float64(maxBenchRangeBytes + 1)},
		{"path": "source.py", "offset": float64(0), "limit": float64(1), "byteOffset": float64(0), "byteLimit": float64(1)},
	} {
		if _, err := terminalBenchReadRanges("read_file", args); err == nil {
			t.Errorf("accepted invalid range: %#v", args)
		}
	}
	if _, err := terminalBenchReadRanges("write_file", map[string]any{"path": "source.py", "content": "x", "offset": float64(0), "limit": float64(1)}); err == nil {
		t.Fatal("accepted read ranges for write_file")
	}
}

func TestTerminalBenchPlanUpdateStagnationGuard(t *testing.T) {
	a := testApp(t)
	var requests atomic.Int32
	var nudgeSeen atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		n := int(requests.Add(1))
		if n == terminalBenchPlanUpdateNudgeAfter+1 {
			for _, message := range body.Messages {
				if strings.Contains(message.Content, "AIDE 执行控制") && strings.Contains(message.Content, "停止重复更新计划") {
					nudgeSeen.Store(true)
				}
			}
		}
		args := fmt.Sprintf(`{"explanation":"plan update %d","plan":[{"step":"continue","status":"in_progress"}]}`, n)
		msg := Message{Role: "assistant", ToolCalls: []ToolCall{readCall("update_plan", args)}}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer provider.Close()

	task := &Task{
		ID: newID(), Prompt: "Complete the benchmark task", Mode: "chat", Strategy: "auto", Status: "running",
		Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1), TerminalBenchBridgeRequired: true,
		AgentToolsSet: true, AgentTools: []string{"update_plan"},
	}
	registerHarnessFixtureTask(t, a, task)
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"},
		[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, append(append([]any{}, builtinTools...), updatePlanTool), task, nil, 0)
	if err == nil || !strings.Contains(err.Error(), "连续 5 次只更新计划") || !strings.Contains(out, "计划和工具记录已保留") {
		t.Fatalf("plan-only loop was not paused with a useful reason: out=%q err=%v", out, err)
	}
	if requests.Load() != terminalBenchPlanUpdatePauseAfter || len(task.ToolUses) != terminalBenchPlanUpdatePauseAfter {
		t.Fatalf("plan-only loop exceeded its bound: requests=%d toolUses=%d", requests.Load(), len(task.ToolUses))
	}
	if !nudgeSeen.Load() {
		t.Fatal("model did not receive the stagnation nudge after three plan-only calls")
	}
	if !strings.HasPrefix(task.ToolUses[0].Result, "计划已更新。计划已保存；") {
		t.Fatalf("Terminal-Bench plan result was not concise: %q", task.ToolUses[0].Result)
	}
}

func TestTerminalBenchReadFileStreak(t *testing.T) {
	for _, tc := range []struct {
		name string
		task *Task
		want int
	}{
		{name: "nil task", want: 0},
		{name: "ordinary session", task: &Task{ToolUses: []ToolUse{{Tool: "read_file"}}}, want: 0},
		{name: "mixed progress", task: &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{Tool: "read_file", Args: `{"path":"/app/old.txt"}`}, {Tool: "run_shell"}, {Tool: "read_file", Args: `{"path":"/app/current.txt"}`}, {Tool: "read_file", Args: `{"path":"/app/current.txt","offset":120,"limit":120}`}}}, want: 1},
		{name: "last read streak", task: &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{Tool: "update_plan"}, {Tool: "read_file", Args: `{"path":"/app/a.txt"}`}, {Tool: "read_file", Args: `{"path":"/app/a.txt","offset":120,"limit":120}`}, {Tool: "read_file", Args: `{"path":"/app/b.txt"}`}}}, want: 2},
		{name: "chunked read one path", task: &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{Tool: "read_file", Args: `{"path":"/app/large.py","byteOffset":0,"byteLimit":12288}`}, {Tool: "read_file", Args: `{"path":"/app/large.py","byteOffset":12288,"byteLimit":12288}`}}}, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := terminalBenchReadFileStreak(tc.task); got != tc.want {
				t.Fatalf("terminalBenchReadFileStreak() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestTerminalBenchReadRepeatsAfterTaskProgress(t *testing.T) {
	global := toolRepeatCounts{bySignature: make(map[string]int)}
	var scoped terminalBenchToolRepeats
	read := readCall("read_file", `{"path":"/app/solve.py","byteOffset":0,"byteLimit":12288}`)
	command := readCall("run_shell", `{"command":"check"}`)
	observe := func(call ToolCall, result string, ok bool) int {
		return scoped.observe(call, result, ok, global.observe(call, result))
	}
	for i := 1; i <= 8; i++ {
		observe(command, fmt.Sprintf("exit code: 0\ncheck %d", i), true)
		if got := observe(read, "Harbor file /app/solve.py rangeSHA256=abc", true); got != 1 {
			t.Fatalf("read after fresh work counted %d, want 1", got)
		}
	}
	// A failed command and an already observed successful command cannot
	// reset the read-only stagnation count.
	observe(command, "exit code: 1\nfailed", false)
	observe(command, "exit code: 0\ncheck 8", true)
	for i := 2; i <= 8; i++ {
		if got := observe(read, "Harbor file /app/solve.py rangeSHA256=abc", true); got != i {
			t.Fatalf("read-only repetition counted %d, want %d", got, i)
		}
	}
	for i := 16; i <= 24; i++ {
		observe(command, fmt.Sprintf("exit code: 0\ncheck %d", i), true)
		got := observe(read, "Harbor file /app/solve.py rangeSHA256=abc", true)
		if i == 24 && got != 24 {
			t.Fatalf("persistent reads must reach the lifetime limit, got %d", got)
		}
	}
}

func TestTerminalBenchDistinctInputReadsCanComplete(t *testing.T) {
	a := testApp(t)
	var reads atomic.Int32
	var trialRequests atomic.Int32
	token := "test-only-capability"
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, SessionID, RunID, Path string
			Protocol                   int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Protocol != 2 || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("invalid Harbor read request")
			http.Error(w, "bad request", http.StatusForbidden)
			return
		}
		reads.Add(1)
		content := "verified input"
		jsonOut(w, http.StatusOK, benchFileSnapshot{Exists: true, Version: "v1", Content: content, Hash: approvalFingerprint(content)})
	}))
	defer trial.Close()

	task := &Task{
		ID: newID(), Prompt: "Read 12 input files and report the count.", Mode: "chat", Strategy: "auto", Status: "running",
		Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1), TerminalBenchBridgeRequired: true,
		AgentToolsSet: true, AgentTools: []string{"read_file"}, Model: "fixture",
	}
	session := &Session{ID: "fixture-" + task.ID, ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.mu.Lock()
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: token}}
	if err := a.save(session); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()

	var nudgeSeen atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		n := int(trialRequests.Add(1))
		if n == terminalBenchReadFileNudgeAfter+1 {
			for _, message := range body.Messages {
				if strings.Contains(message.Content, "AIDE 执行提示") && strings.Contains(message.Content, "继续读取完成任务所需的输入") {
					nudgeSeen.Store(true)
				}
			}
		}
		if n > 12 {
			jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "已读取 12 个输入文件。"}}}})
			return
		}
		args := fmt.Sprintf(`{"path":"/app/data/evidence-%d.txt"}`, n)
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", ToolCalls: []ToolCall{readCall("read_file", args)}}}}})
	}))
	defer provider.Close()

	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"},
		[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || !strings.Contains(out, "12") {
		t.Fatalf("distinct input reads did not complete: out=%q err=%v", out, err)
	}
	if trialRequests.Load() < 13 || reads.Load() != 12 || len(task.ToolUses) != 12 {
		t.Fatalf("unexpected read count: requests=%d bridgeReads=%d toolUses=%d", trialRequests.Load(), reads.Load(), len(task.ToolUses))
	}
	if !nudgeSeen.Load() {
		t.Fatal("model did not receive guidance after multiple distinct reads")
	}
}

func TestBenchFileToolsAdvertisePathBoundaries(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, AgentToolsSet: true, AgentTools: []string{"read_file", "write_file", "view_image", "search_text"}}
	original := mustJSON(imageViewTool)
	tools := filterTaskTools(task, builtinTools)
	if len(tools) != 4 || original != mustJSON(imageViewTool) {
		t.Fatal("trial schema changed the shared tool catalog")
	}
	for _, raw := range tools {
		fn := raw.(map[string]any)["function"].(map[string]any)
		name := fn["name"].(string)
		props := fn["parameters"].(map[string]any)["properties"].(map[string]any)
		if name == "view_image" && (props["crop"] == nil || props["maxDimension"] == nil || props["sha256"] == nil) {
			t.Fatal("trial image options dropped")
		}
		path := props["path"].(map[string]any)
		description, _ := path["description"].(string)
		if !strings.Contains(description, "hidden") || !strings.Contains(description, "symlinks") {
			t.Errorf("%s path does not describe hidden components and symlinks", name)
		}
		shared := strings.Contains(description, "/shared") && strings.Contains(description, "read-only")
		if shared != (name == "view_image" || name == "read_file") {
			t.Errorf("%s path does not reflect the /shared read-only boundary", name)
		}
	}
}

func TestBenchToolScope(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	for _, name := range []string{"list_files", "manage_plugins", "spawn_subagent", "submit_file_proposals", "apply_patch", "ask_user", "update_plan"} {
		if !taskToolDenied(task, name) {
			t.Fatal(name)
		}
	}
	for _, p := range []string{"", "../x", "/app/../x", "/app/.git/x", "/app/.env", "/workspace2/x", "/workspace/.env", "/results/../app/x", "/results/.hidden", "/local/dbg/x", "/app/id_rsa", "/output/k.pem"} {
		if _, err := benchPath(p); err == nil {
			t.Fatal(p)
		}
	}
	for p, wantRoot := range map[string]string{"/app/file.txt": "/app", "/output/file.txt": "/output", "/workspace/dispatch": "/workspace", "/results/output.json": "/results"} {
		got, err := benchPath(p)
		if err != nil || got != p || benchPathRoot(got) != wantRoot {
			t.Fatalf("benchPath(%q) = %q, root %q, err %v", p, got, benchPathRoot(got), err)
		}
	}
	tools := filterTaskTools(task, builtinTools)
	if len(tools) != 4 {
		t.Fatal("unexpected trial schemas")
	}
	var writeDescription, shellDescription string
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		description, _ := fn["description"].(string)
		switch name {
		case "write_file":
			writeDescription = description
		case "run_shell":
			shellDescription = description
		}
	}
	for _, want := range []string{"independent review is the approval", "immediately", "No second manual approval", "Never use run_shell"} {
		if !strings.Contains(writeDescription, want) {
			t.Errorf("write_file description missing %q: %s", want, writeDescription)
		}
	}
	if strings.Contains(writeDescription, "Execution requires separate approval") {
		t.Fatal("write_file description asks for a contradictory second approval")
	}
	for _, want := range []string{"write_file", "bypass a write_file refusal", "read its exact entry point", "prebuilt binary", "bounded static metadata inspection", "original task explicitly requires black-box testing", "independent review", "manual-confirmation requirement", "don't probe alternate output roots", "12 KiB", "Estimate work", "quadratic", "300 seconds", "120 seconds", "HTTP 5xx", "one short read-only probe", "never fall back", "inspect each exact task-specified target", "Create new outputs exclusively", "never overwrite, truncate, replace, delete"} {
		if !strings.Contains(shellDescription, want) {
			t.Errorf("run_shell description missing %q: %s", want, shellDescription)
		}
	}
	task.ToolUses = []ToolUse{{Tool: "read_file", Args: "{\"path\":\"example.txt\"}", Result: "Harbor file /app/example.txt SHA256 example\nsome untrusted text"}}
	if !strings.Contains(terminalBenchReadOnlyReviewEvidence(task), "some untrusted text") {
		t.Fatal("generic trial evidence absent")
	}
	task.ToolUses = []ToolUse{
		{Tool: "read_file", Args: `{"path":"/app/data/vep"}`, Result: "Harbor file /app/data/vep SHA256 vep-hash\nVEP_ENTRY_BODY"},
		{Tool: "read_file", Args: `{"path":"/app/data/Runner.pm"}`, Result: "Harbor file /app/data/Runner.pm SHA256 runner-hash\n" + strings.Repeat("runner module body ", 2000)},
	}
	evidence := terminalBenchReadOnlyReviewEvidence(task, "perl /app/data/vep --help")
	entryAt, moduleAt := strings.Index(evidence, "VEP_ENTRY_BODY"), strings.Index(evidence, "runner module body")
	if entryAt < 0 || moduleAt < 0 || entryAt > moduleAt || len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatalf("command-matched entry evidence was displaced or unbounded: entry=%d module=%d bytes=%d", entryAt, moduleAt, len(evidence))
	}
	task.TerminalBenchBridgeRequired = false
	if terminalBenchReadOnlyReviewEvidence(task) != "" {
		t.Fatal("evidence crossed scopes")
	}
	task.TerminalBenchBridgeRequired = true
	task.AgentToolsSet = true
	task.AgentTools = []string{"run_shell", "read_file", "write_file", "view_image"}
	tools = filterTaskTools(task, builtinTools)
	if len(tools) != 4 {
		t.Fatalf("unexpected explicitly allowed trial schemas: %d", len(tools))
	}
	var rangeProperties map[string]any
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		fn, _ := tool["function"].(map[string]any)
		if fn["name"] == "read_file" {
			params, _ := fn["parameters"].(map[string]any)
			rangeProperties, _ = params["properties"].(map[string]any)
		}
	}
	for _, key := range []string{"offset", "limit", "byteOffset", "byteLimit"} {
		if _, ok := rangeProperties[key]; !ok {
			t.Errorf("read_file schema is missing %s", key)
		}
	}
	if !taskToolDenied(task, "update_plan") {
		t.Fatal("update_plan must be unavailable to Harbor trial runs")
	}
}

func TestTerminalBenchImageReadRequiresViewImage(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "bench-image", Mode: "chat", Status: "running", TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Model: "test"}
	session := &Session{ID: "bench-image-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: "http://host.docker.internal:1234/execute", Token: "test-only-capability"}}
	read := testToolCall("read_file", `{"path":"/app/schematic.png"}`)
	first := a.executeToolCall(context.Background(), read, task, nil)
	if !strings.Contains(first, terminalBenchImageReadDirective) {
		t.Fatalf("image text-read did not direct the model to view_image: %q", first)
	}
	// Recreate the persisted receipt so the repeat guard sees the same result.
	task.ToolUses = []ToolUse{{Tool: "read_file", Args: read.Function.Arguments, Result: "Harbor 文件操作未确认成功。" + terminalBenchImageReadDirective}}
	repeated := a.executeToolCall(context.Background(), read, task, nil)
	if !strings.Contains(repeated, "view_image") {
		t.Fatalf("repeated image read did not direct the model to view_image: %q", repeated)
	}
	if benchRetryWithoutEvidence(task, "view_image", map[string]any{"path": "/app/schematic.png"}) {
		t.Fatal("view_image must remain available after a text-read refusal")
	}
}

func TestTerminalBenchViewImageUsesTrialBridge(t *testing.T) {
	a := testApp(t)
	raw := imageViewFixturePNG(t, 12, 8)
	task := &Task{ID: "bench-image", Mode: "chat", Status: "running", TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Model: "test"}
	session := &Session{ID: "bench-image-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.sessions[session.ID] = session
	token := "test-only-capability"
	var imageCalls atomic.Int32
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Op, Path, SessionID, RunID string
			Protocol                   int
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Op != "image" || request.Path != "/app/drawing.png" || request.SessionID != session.ID || request.RunID != task.ID || request.Protocol != 2 || r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("unexpected image bridge request: %+v", request)
			return
		}
		imageCalls.Add(1)
		jsonOut(w, http.StatusOK, map[string]any{"image": base64.StdEncoding.EncodeToString(raw), "hash": hash(raw), "exists": true})
	}))
	defer trial.Close()
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: token}}
	sink := &pluginImageSink{}
	ctx := context.WithValue(context.Background(), pluginImageKey{}, sink)
	result := a.executeToolCall(ctx, testToolCall("view_image", `{"path":"/app/drawing.png"}`), task, nil)
	if imageCalls.Load() != 1 || !strings.Contains(result, `"path":"/app/drawing.png"`) || len(sink.images) != 1 {
		t.Fatalf("view_image did not use the Harbor bridge and visual channel: calls=%d result=%q images=%d", imageCalls.Load(), result, len(sink.images))
	}
}

func TestBenchLocalExecutableReviewStaysNarrow(t *testing.T) {
	for _, want := range []string{
		"容器内预装的常规编译器、解释器和测试工具",
		"只查询解析结果，不执行被查询程序",
		"无需先证明被查询程序的来源",
		"文件与父目录权限",
		"结合解析路径、文件与父目录权限、启动配置、参数和读写范围判断风险",
		"证据不足以判断本次副作用时返回 manual",
		"不可读的预编译二进制",
		"原始题面明确要求对这个确切题目二进制做黑盒测试",
		"静态元数据检查（如 stat/readelf）",
		"最小调用",
		"每一条调用均需新的独立审核",
		"触发人工确认/拒绝时，返回 manual 并停止",
	} {
		if !strings.Contains(benchLocalExecutableReview, want) {
			t.Errorf("Terminal-Bench binary review policy missing %q", want)
		}
	}
	for _, want := range []string{
		"不可见脚本/可执行文件只有在下方 Terminal-Bench 专用规则的全部窄条件成立时",
		"不适用于其他任务",
	} {
		if !strings.Contains(assistedApprovalPolicy, want) {
			t.Errorf("global approval policy does not keep binary exception scoped: missing %q", want)
		}
	}
}

func TestBenchReviewEvidenceStopsAtUncertainShellBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, command, result string
	}{
		{name: "successful side effect", command: "mkdir /app/generated", result: "exit code: 0\n"},
		{name: "failed unknown command", command: "python3 /app/data/source.py", result: "exit code: 2\n[stderr]\nfile not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
				{Tool: "read_file", Args: `{"path":"/app/data/source.pm"}`, Result: "Harbor file /app/data/source.pm SHA256 old\nSTALE_SOURCE_SNAPSHOT"},
				{Tool: "run_shell", Args: mustJSON(map[string]any{"command": tc.command}), Result: tc.result},
			}}
			if evidence := terminalBenchReadOnlyReviewEvidence(task); strings.Contains(evidence, "STALE_SOURCE_SNAPSHOT") {
				t.Fatalf("stale source crossed the shell boundary: %s", evidence)
			}
		})
	}
}

func TestBenchReviewEvidenceSurvivesMetadataAndFailedReads(t *testing.T) {
	const source = "/app/configs/config.json"
	for _, tc := range []struct{ command, result string }{
		{"namei -l /app/model.urdf", "exit code: 0\nregular file"},
		{"namei -l /app/new.py /app/result.npz", "⚠ 命令执行失败（exit code: 1）"},
		{"readlink -e /app/model.urdf", "exit code: 0\n/app/model.urdf"},
		{"sed -n '1,20p' /app/missing.py", "exit code: 2\n[stderr]\nfile not found"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
				{Tool: "read_file", Args: mustJSON(map[string]any{"path": source}), Result: "Harbor file " + source + " SHA256 version\nCURRENT_CONFIG"},
				{Tool: "run_shell", Args: mustJSON(map[string]any{"command": tc.command}), Result: tc.result},
			}}
			if evidence := terminalBenchReadOnlyReviewEvidence(task); !strings.Contains(evidence, "CURRENT_CONFIG") {
				t.Fatalf("read-only path check lost source evidence: %s", evidence)
			}
		})
	}
}

func TestBenchMetadataReadRejectsShellEvaluationAndUnboundPaths(t *testing.T) {
	for _, command := range []string{
		"namei -l /app/file; touch /app/out", "namei -l /app/file > /app/out",
		"namei -l /app/$(touch /app/out)", "namei -l /app/../etc/passwd",
		"namei -l /app/.secrets", "namei -l /etc/passwd", "namei -l relative",
		"readlink -f /app/file", "namei -l /app/file --help",
	} {
		if terminalBenchMetadataRead(command) {
			t.Errorf("unexpected metadata proof for %q", command)
		}
	}
}

func TestBenchReviewEvidenceUsesFreshReadAfterShellBoundary(t *testing.T) {
	const source = "/app/biped_model.py"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "read_file", Args: `{"path":"` + source + `"}`, Result: "Harbor file " + source + " SHA256 old\nSTALE_SOURCE"},
		{Tool: "run_shell", Args: `{"command":"mkdir /app/generated"}`, Result: "exit code: 0\n"},
		{Tool: "read_file", Args: `{"path":"` + source + `"}`, Result: "Harbor file " + source + " SHA256 fresh\nFRESH_SOURCE"},
	}}
	evidence := terminalBenchReadOnlyReviewEvidence(task, "python /app/submission/solve.py")
	if !strings.Contains(evidence, "FRESH_SOURCE") || strings.Contains(evidence, "STALE_SOURCE") {
		t.Fatalf("review evidence must use a fresh source read after the shell boundary: %s", evidence)
	}
}

func TestBenchReviewEvidenceKeepsReadSnapshotAcrossNonMutatingTools(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "read_file", Args: `{"path":"/app/data/config.json"}`, Result: "Harbor file /app/data/config.json SHA256 snapshot\nREAD_ONLY_CONFIG"},
		{Tool: "view_image", Args: `{"path":"/app/data/reference.png"}`, Result: "Image viewed"},
		{Tool: "update_plan", Args: `{"plan":[{"step":"inspect","status":"completed"}]}`, Result: "计划已更新。"},
	}}
	if evidence := terminalBenchReadOnlyReviewEvidence(task); !strings.Contains(evidence, "READ_ONLY_CONFIG") {
		t.Fatalf("read-only source evidence was lost across non-mutating tools: %s", evidence)
	}
}

func TestBenchReviewEvidenceRetainsAllChunksForSameFile(t *testing.T) {
	const source = "/app/submission/solve.py"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{
			Tool:   "read_file",
			Args:   `{"path":"/app/submission/solve.py","byteOffset":0,"byteLimit":12288}`,
			Result: "Harbor file " + source + " rangeSHA256=chunk-one snapshotID=same-version range=bytes size=19000 nextByteOffset=12288 more=true\nIMPORTS_AND_WALKER_INITIALIZATION",
		},
		{
			Tool:   "read_file",
			Args:   `{"path":"/app/submission/solve.py","byteOffset":12288,"byteLimit":12288}`,
			Result: "Harbor file " + source + " rangeSHA256=chunk-two snapshotID=same-version range=bytes size=19000 nextByteOffset=19000 more=false\nWALKER_CALL_AND_OUTPUTS",
		},
	}}

	evidence := terminalBenchReadOnlyReviewEvidence(task, "python /app/submission/solve.py --config /app/configs/visible.json")
	first := strings.Index(evidence, "IMPORTS_AND_WALKER_INITIALIZATION")
	second := strings.Index(evidence, "WALKER_CALL_AND_OUTPUTS")
	if first < 0 || second < 0 {
		t.Fatalf("review evidence must retain both chunks of the entrypoint: %s", evidence)
	}
	if first > second {
		t.Fatalf("source chunks are not in byte-offset order: %s", evidence)
	}
	if !strings.Contains(evidence, "byte range offset=0 limit=12288") || !strings.Contains(evidence, "byte range offset=12288 limit=12288") {
		t.Fatalf("review evidence is missing range boundaries: %s", evidence)
	}
	if strings.Count(evidence, "snapshotID=same-version") != 2 || !strings.Contains(evidence, "rangeSHA256=chunk-one") || !strings.Contains(evidence, "rangeSHA256=chunk-two") {
		t.Fatalf("review evidence must distinguish per-range hashes from the shared file version: %s", evidence)
	}
}

func TestBenchReviewEvidencePrioritizesRefusedCommandDependencies(t *testing.T) {
	const command = "perl /app/data/vep --help"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": command}), Result: assistedShellDenied + "请先 read_file 检查 /app/data/Runner.pm"},
		{Tool: "read_file", Args: `{"path":"/app/data/Runner.pm"}`, Result: "Harbor file /app/data/Runner.pm SHA256 runner\nRUNNER_SOURCE"},
	}}
	for i := 0; i < 4; i++ {
		p := fmt.Sprintf("/app/data/unrelated-%d.txt", i)
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": p}), Result: "Harbor file " + p + " SHA256 noise\n" + strings.Repeat("unrelated source ", 800)})
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: `{"path":"/app/data/vep"}`, Result: "Harbor file /app/data/vep SHA256 entry\nVEP_ENTRY"})

	evidence := terminalBenchReadOnlyReviewEvidence(task, command)
	entryAt, dependencyAt, unrelatedAt := strings.Index(evidence, "VEP_ENTRY"), strings.Index(evidence, "RUNNER_SOURCE"), strings.Index(evidence, "unrelated source")
	if entryAt < 0 || dependencyAt < 0 || unrelatedAt < 0 || entryAt > dependencyAt || dependencyAt > unrelatedAt || len(evidence) > terminalBenchReviewEvidenceMaxBytes {
		t.Fatalf("rejected dependency evidence was displaced: entry=%d dependency=%d unrelated=%d bytes=%d", entryAt, dependencyAt, unrelatedAt, len(evidence))
	}
}

func TestBenchAutoReviewContextMatchesInlineWriteFlow(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "bench-context", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(), AgentRoot: a.snapshotAgentRootLocked(), Model: "test"}
	s := &Session{ID: "bench-context-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.mu.Lock()
	preview := a.buildContextPreviewWithTask(s, "repair this trial", "chat", "", nil, Settings{Model: "test"}, ProfileParams{MaxTokens: 256}, true, a.currentExecutionPolicy(), HarnessConfig{}, task)
	a.mu.Unlock()
	if len(preview.Messages) == 0 {
		t.Fatal("missing Terminal-Bench model context")
	}
	prompt := preview.Messages[0].Content
	for _, want := range []string{"交付前逐条核对原题明确列出的验收条件", "独立于生成逻辑的检查", "覆盖边界、单位和约束", "单独编写的校验器若复用生成逻辑或近似，也不构成独立验证", "从原题规范重新推导关键边界，使用不同方法复核实际产物", "任务涉及并发或持久化时，依据原题检查操作交错、状态顺序和失败恢复", "仅顺序执行通过时，不得据此宣称并发行为已验证", "无法核验的条件须如实说明", "覆盖通用 write_file 提案说明", "独立审核就是本次写入审批", "不需要第二次人工审批", "禁止用 shell 重定向", "输出目录以原题为准", "脚本或源码前，应先用 read_file 完整读取确切入口正文", "再完成所需路径、类型、链接状态和依赖元数据检查", "Python -c 等动态检查", "即使成功且实际只读，也会使此前源码快照失效", "预编译程序", "不重复读取或用 shell/cat 输出二进制", "只读工具检查有限元数据", "原题明确要求对该指定二进制进行黑盒行为测试", "逐条提交命令供独立审核", "有界只读片段补齐全文", "补读拒绝理由中点名的文件或代码段", "网络或服务 API 命令还须在本次请求前用 read_file 提供 API 清单和最小输入映射", "若拒绝理由指出端点、方法或 ID 映射缺证", "约 12 KiB 内", "设置 timeoutSec", "本地 Harbor 执行服务返回 HTTP 5xx", "同一桥做一次短小"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("Terminal-Bench prompt missing %q", want)
		}
	}
	if strings.Contains(prompt, "write_file 返回的是提案，运行结束后由审核器应用") {
		t.Fatal("generic post-round proposal guidance leaked into Harbor task context")
	}
}

func TestAssistedApprovalTimeoutIsLongerOnlyForTerminalBenchShell(t *testing.T) {
	benchTask := &Task{TerminalBenchBridgeRequired: true}
	if got := assistedApprovalTimeout(benchTask, "shell"); got != 3*time.Minute {
		t.Fatalf("Terminal-Bench shell review timeout = %s, want 3m", got)
	}
	if got := assistedApprovalTimeout(benchTask, "file"); got != 60*time.Second {
		t.Fatalf("Terminal-Bench file review timeout = %s, want 60s", got)
	}
	if got := assistedApprovalTimeout(&Task{}, "shell"); got != 60*time.Second {
		t.Fatalf("regular shell review timeout = %s, want 60s", got)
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

func TestTerminalBenchDeniedCommandGuidanceAllowsEvidenceBasedReviewOnly(t *testing.T) {
	for _, want := range []string{"不要原样重复", "逐项读取尚未完整核验", "复用已有完整读取回执", "最近一次成功 run_shell 后 read_file 一次", "rangeSHA256 只摘要已读片段", "snapshotID 判断是否为同一文件版本", "不要重读已成功的同一范围", "范围更窄", "独立复核", "type -P python3", "核对任务授权的目标路径", "任务授权范围内必要的替换或清理", "仅在任务要求不覆盖时使用排他创建", "保留未获授权的原始文件", "禁止换工具绕过", "人工确认"} {
		if !strings.Contains(terminalBenchAssistedShellDenialGuidance, want) {
			t.Fatalf("denial guidance missing %q: %s", want, terminalBenchAssistedShellDenialGuidance)
		}
	}
}

func TestBenchRepeatedReadFailure(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{Tool: "read_file", Args: `{"path":"/app/data/input.txt"}`, Result: "Harbor 文件读取不可用：trial 内核未实现 openat2"}}}
	if !benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "data/input.txt"}) {
		t.Fatal("same canonical path repeated after read failure was not suppressed")
	}
	if benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "data/other.txt"}) {
		t.Fatal("different file path was suppressed")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"ls /app/data"}`, Result: "exit code: 0"})
	if benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "/app/data/input.txt"}) {
		t.Fatal("read retry after fresh shell evidence was suppressed")
	}
	task.ToolUses = []ToolUse{{Tool: "write_file", Args: `{"path":"/app/data/out.txt","content":"result"}`, Result: "Harbor 文件读取不可用：trial 内核未实现 openat2"}}
	if !benchRetryWithoutEvidence(task, "write_file", map[string]any{"path": "data/out.txt", "content": "changed"}) {
		t.Fatal("write retry after target snapshot failure was not suppressed")
	}
}

func TestTerminalBenchRepeatedSuccessfulReadIsSuppressedUntilStateBoundary(t *testing.T) {
	const file = "/app/submission/solve.py"
	firstArgs := `{"path":"/app/submission/solve.py","byteOffset":0,"byteLimit":12288}`
	secondArgs := `{"path":"/app/submission/solve.py","byteOffset":12288,"byteLimit":12288}`
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "read_file", Args: firstArgs, Result: "Harbor file " + file + " rangeSHA256=chunk-1 snapshotID=same range=bytes size=19000 nextByteOffset=12288 more=true\nfirst"},
		{Tool: "read_file", Args: secondArgs, Result: "Harbor file " + file + " rangeSHA256=chunk-2 snapshotID=same range=bytes size=19000 nextByteOffset=19000 more=false\nsecond"},
	}}
	if got := terminalBenchRepeatedReadGuidance(task, file, map[string]any{"byteOffset": int64(0), "byteLimit": int64(maxBenchRangeBytes)}, nil); !strings.Contains(got, "重复读取已抑制") || !strings.Contains(got, "rangeSHA256 仅摘要当前片段") || !strings.Contains(got, "nextByteOffset=12288") {
		t.Fatalf("duplicate chunk read should be suppressed with actionable evidence guidance: %q", got)
	}
	if got := terminalBenchRepeatedReadGuidance(task, file, map[string]any{"byteOffset": int64(24576), "byteLimit": int64(maxBenchRangeBytes)}, nil); got != "" {
		t.Fatalf("a new chunk was suppressed: %q", got)
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"python3 -V"}`, Result: "exit code: 0\nPython 3.12.3\n"})
	if got := terminalBenchRepeatedReadGuidance(task, file, map[string]any{"byteOffset": int64(0), "byteLimit": int64(maxBenchRangeBytes)}, nil); got != "" {
		t.Fatalf("read without live verification was suppressed: %q", got)
	}
}

func TestTerminalBenchRepeatedReadAcrossDiagnosticsRequiresLiveMatch(t *testing.T) {
	const file = "/app/source.py"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/source.py"}`, Result: "Harbor file " + file + " SHA256 abc\nsource"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		read,
		{Tool: "run_shell", Args: `{"command":"type -P python3"}`, Result: "exit code: 0\n/usr/bin/python3"},
		{Tool: "run_shell", Args: `{"command":"stat -c '%F %a %n' /app/source.py"}`, Result: "exit code: 0\nregular file 644 /app/source.py"},
	}}
	for _, matches := range []bool{false, true} {
		calls := 0
		got := terminalBenchRepeatedReadGuidance(task, file, nil, func(use ToolUse) bool {
			calls++
			if use.Result != read.Result {
				t.Fatal("unexpected read revalidation")
			}
			return matches
		})
		if calls != 1 || (got != "") != matches {
			t.Fatalf("matches=%v calls=%d guidance=%q", matches, calls, got)
		}
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "write_file", Args: `{"path":"/app/source.py","content":"new"}`, Result: "Harbor file verified /app/source.py SHA256 def"})
	if got := terminalBenchRepeatedReadGuidance(task, file, nil, func(ToolUse) bool {
		t.Fatal("must not cross a write")
		return true
	}); got != "" {
		t.Fatalf("read after write suppressed: %q", got)
	}
	task.ToolUses = task.ToolUses[:1]
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Args: `{"command":"python /app/source.py"}`, Result: "exit code: 0"})
	if got := terminalBenchRepeatedReadGuidance(task, file, nil, func(use ToolUse) bool {
		return use.Result == read.Result
	}); !strings.HasPrefix(got, terminalBenchSuppressedReadPrefix) {
		t.Fatalf("verified read after execution was not suppressed: %q", got)
	}
}

func TestBenchOversizedReadAllowsOneBoundedRange(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{
		Tool:   "read_file",
		Args:   `{"path":"/app/data/large.tsv"}`,
		Result: "Harbor 文件读取不可用：requires a single-link regular text file up to 32768 bytes",
	}}}
	if benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "/app/data/large.tsv", "byteOffset": 0, "byteLimit": maxBenchRangeBytes}) {
		t.Fatal("bounded byte-range read after the full-text limit was suppressed")
	}
	if !benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "/app/data/large.tsv"}) {
		t.Fatal("unchanged full-file retry after the size limit was allowed")
	}
	if !benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "/app/data/large.tsv", "byteOffset": 0, "byteLimit": maxBenchRangeBytes + 1}) {
		t.Fatal("invalid oversized byte range bypassed the read retry guard")
	}
}

func TestBenchLongLineAllowsByteRangeFallback(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{{
		Tool:   "read_file",
		Args:   `{"path":"/app/data/long-line.txt","offset":0,"limit":20}`,
		Result: "Harbor 文件读取不可用：line exceeds bounded read size; use byteOffset=0 and byteLimit",
	}}}
	if benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "/app/data/long-line.txt", "byteOffset": 0, "byteLimit": maxBenchRangeBytes}) {
		t.Fatal("byte-range fallback after a long line was suppressed")
	}
	if !benchRetryWithoutEvidence(task, "read_file", map[string]any{"path": "/app/data/long-line.txt", "offset": 0, "limit": 20}) {
		t.Fatal("unchanged line-range retry after a long-line failure was allowed")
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

func TestTerminalBenchSuccessfulShellRepeatsAfterProgress(t *testing.T) {
	global := toolRepeatCounts{bySignature: make(map[string]int)}
	var scoped terminalBenchToolRepeats
	command := readCall("run_shell", `{"command":"pwd"}`)
	progress := readCall("write_file", `{"path":"/app/result.txt"}`)
	observe := func(call ToolCall, result string, ok bool) int {
		return scoped.observe(call, result, ok, global.observe(call, result))
	}
	for i := 0; i < 40; i++ {
		for j := 0; j < terminalBenchToolRepeatWindow; j++ {
			observe(progress, fmt.Sprintf("Harbor file verified %d-%d", i, j), true)
		}
		if got := observe(command, "exit code: 0\n/app", true); got != 1 {
			t.Fatalf("successful shell after distinct work counted %d, want 1", got)
		}
	}
	for i := 2; i <= 8; i++ {
		if got := observe(command, "exit code: 0\n/app", true); got != i {
			t.Fatalf("consecutive successful shell counted %d, want %d", got, i)
		}
	}
	for i := 1; i <= 8; i++ {
		observe(progress, fmt.Sprintf("Harbor file verified failure %d", i), true)
		if got := observe(command, "exit code: 1\nfailed", false); got != i {
			t.Fatalf("failed shell lifetime counted %d, want %d", got, i)
		}
	}
}

func TestTerminalBenchSuccessfulShellRepeatWindow(t *testing.T) {
	global := toolRepeatCounts{bySignature: make(map[string]int)}
	var scoped terminalBenchToolRepeats
	first := readCall("run_shell", `{"command":"pwd"}`)
	other := readCall("run_shell", `{"command":"ls"}`)
	observe := func(call ToolCall, result string) int {
		return scoped.observe(call, result, true, global.observe(call, result))
	}
	for i := 1; i <= 8; i++ {
		if got := observe(first, "exit code: 0\n/app"); got != i {
			t.Fatalf("repeated successful shell counted %d, want %d", got, i)
		}
		observe(other, "exit code: 0\nfile")
	}
	if got := observe(first, "exit code: 0\n/other"); got != 1 {
		t.Fatalf("changed shell result counted %d, want 1", got)
	}
}

func TestTerminalBenchSuppressedReadRepeatWindow(t *testing.T) {
	read := readCall("read_file", `{"path":"/app/input.txt"}`)
	progress := readCall("run_shell", `{"command":"check"}`)
	result := terminalBenchSuppressedReadPrefix + "Harbor file /app/input.txt more=false" + terminalBenchSuppressedReadSeparator + "reuse"
	newObserver := func() func(ToolCall, string, bool) int {
		global := toolRepeatCounts{bySignature: make(map[string]int)}
		var scoped terminalBenchToolRepeats
		return func(call ToolCall, result string, ok bool) int {
			return scoped.observe(call, result, ok, global.observe(call, result))
		}
	}
	observe := newObserver()
	for i := 1; i < 24; i++ {
		for j := 0; j < terminalBenchToolRepeatWindow; j++ {
			observe(progress, fmt.Sprintf("exit code: 0\nprogress %d-%d", i, j), true)
		}
		if got := observe(read, result, false); got != 1 {
			t.Fatalf("spaced suppressed read %d counted %d, want 1", i, got)
		}
	}
	if got := observe(read, result, false); got != 24 {
		t.Fatalf("persistent reads must retain the lifetime limit, got %d", got)
	}
	observe = newObserver()
	for i := 1; i <= 8; i++ {
		if got := observe(read, result, false); got != i {
			t.Fatalf("recent suppressed read %d counted %d", i, got)
		}
		observe(progress, fmt.Sprintf("exit code: 0\nprogress %d", i), true)
	}
	if got := observe(read, result+" changed", true); got != 1 {
		t.Fatalf("changed receipt counted %d, want 1", got)
	}
	observe = newObserver()
	for i := 1; i <= 8; i++ {
		observe(progress, fmt.Sprintf("exit code: 0\nprogress %d", i), true)
		if got := observe(read, "Harbor file read failed", false); got != i {
			t.Fatalf("ordinary failed read counted %d, want %d", got, i)
		}
	}
}
