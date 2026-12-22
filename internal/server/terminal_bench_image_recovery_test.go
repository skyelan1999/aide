package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTerminalBenchImageRecoveryPath(t *testing.T) {
	tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
	claim := "实际调用 `view_image` 查看 `/app/fixture/diagram.png` 时返回错误。"
	evidence := ToolUse{Tool: "run_shell", Result: "exit code: 0\nregular file 644 1234 /app/fixture/diagram.png\n"}
	tests := []struct {
		name, output, want string
		tools              []any
		uses               []ToolUse
	}{
		{"verified", claim, "/app/fixture/diagram.png", tools, []ToolUse{evidence}},
		{"no evidence", claim, "", tools, nil},
		{"failed command", claim, "", tools, []ToolUse{{Tool: "run_shell", Result: "exit code: 1\nregular file /app/fixture/diagram.png\n"}}},
		{"different file", claim, "", tools, []ToolUse{{Tool: "run_shell", Result: "exit code: 0\nregular file /app/fixture/diagram.png.bak\n"}}},
		{"not regular", claim, "", tools, []ToolUse{{Tool: "run_shell", Result: "exit code: 0\ndirectory /app/fixture/diagram.png\n"}}},
		{"not offered", claim, "", nil, []ToolUse{evidence}},
		{"already called", claim, "", tools, []ToolUse{evidence, {Tool: "view_image", Result: "error"}}},
		{"two paths", claim + " /app/other.jpg", "", tools, []ToolUse{evidence}},
		{"conditional", "如果 view_image 返回错误，请检查 /app/fixture/diagram.png。", "", tools, []ToolUse{evidence}},
		{"hidden", "view_image returned an error for /app/.hidden.png", "", tools, []ToolUse{{Tool: "run_shell", Result: "exit code: 0\nregular file /app/.hidden.png\n"}}},
		{"traversal", "view_image returned an error for /app/../secret.png", "", tools, []ToolUse{{Tool: "run_shell", Result: "exit code: 0\nregular file /app/../secret.png\n"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := terminalBenchImageRecoveryPath(tc.output, "", tc.tools, tc.uses); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestTerminalBenchImageRecoveryExplicitRequest(t *testing.T) {
	tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
	claim := "I could not verify it. `view_image` returned: No execution environment is selected for this turn."
	for _, tc := range []struct{ name, prompt, output, want string }{
		{"direct", "Use view_image to inspect /app/fixture/diagram.png.", claim, "/app/fixture/diagram.png"},
		{"Chinese", "请调用 view_image 查看 /app/fixture/diagram.png", claim, "/app/fixture/diagram.png"},
		{"quoted", "> Use view_image on /app/fixture/diagram.png", claim, ""},
		{"example", "Example: use view_image on /app/fixture/diagram.png", claim, ""},
		{"ambiguous", "Use view_image on /app/fixture/diagram.png or /app/other.jpg", claim, ""},
		{"different", "Use view_image on /app/fixture/diagram.png", claim + " /app/other.jpg", ""},
		{"traversal", "Use view_image on /app/../secret.png", claim, ""},
		{"conditional", "Use view_image on /app/fixture/diagram.png", "If view_image returns an error, retry.", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := terminalBenchImageRecoveryPath(tc.output, tc.prompt, tools, nil); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	if got := terminalBenchImageRecoveryPath(claim, "Use view_image on /app/fixture/diagram.png", nil, nil); got != "" {
		t.Fatalf("disabled tool recovered: %q", got)
	}
	if got := terminalBenchImageRecoveryPath(claim, "Use view_image on /app/fixture/diagram.png", tools, []ToolUse{{Tool: "view_image", Result: "error"}}); got != "" {
		t.Fatalf("previously called tool recovered: %q", got)
	}
}

func TestTerminalBenchImageRecoveryGenericFailure(t *testing.T) {
	tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
	const request = "Use view_image to inspect /app/fixture/diagram.png."
	for _, tc := range []struct {
		name, output, prompt, want string
		tools                      []any
		uses                       []ToolUse
	}{
		{"english", "unable to inspect the image.", request, "/app/fixture/diagram.png", tools, nil},
		{"environment", "unable to determine: no execution environment is selected.", request, "/app/fixture/diagram.png", tools, nil},
		{"chinese", "无法查看图像。", "请使用 view_image 查看 /app/fixture/diagram.png。", "/app/fixture/diagram.png", tools, nil},
		{"not offered", "unable to inspect the image.", request, "", nil, nil},
		{"already called", "unable to inspect the image.", request, "", tools, []ToolUse{{Tool: "view_image", Result: "error"}}},
		{"quoted request", "unable to inspect the image.", "> " + request, "", tools, nil},
		{"multiple paths", "unable to inspect the image.", request + " /app/other.png", "", tools, nil},
		{"access denied", "access to the image was denied.", request, "", tools, nil},
		{"unverified answer", "red", request, "/app/fixture/diagram.png", tools, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := terminalBenchImageRecoveryPath(tc.output, tc.prompt, tc.tools, tc.uses); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestTerminalBenchImageRecoveryDispatchesVerifiedRead(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "shell evidence", true: "explicit request"}[explicit], func(t *testing.T) {
			testTerminalBenchImageRecoveryDispatch(t, explicit, false)
		})
	}
}

func TestTerminalBenchImageRecoveryDispatchesGenericFailure(t *testing.T) {
	testTerminalBenchImageRecoveryDispatch(t, true, true)
}

func testTerminalBenchImageRecoveryDispatch(t *testing.T, explicit, generic bool) {
	a := testApp(t)
	raw := imageViewFixturePNG(t, 12, 8)
	var imageCalls, requests atomic.Int32
	var pixels atomic.Bool
	const token = "test-only-capability"
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "image" || req.Path != "/app/fixture/diagram.png" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("invalid Harbor image request")
			http.Error(w, "invalid request", http.StatusForbidden)
			return
		}
		imageCalls.Add(1)
		jsonOut(w, http.StatusOK, map[string]any{"image": base64.StdEncoding.EncodeToString(raw), "hash": hash(raw), "exists": true})
	}))
	defer trial.Close()
	task := &Task{ID: newID(), Mode: "chat", Prompt: "Inspect the image", Status: "running",
		TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1),
		AgentToolsSet: true, AgentTools: []string{"view_image"},
		ToolUses: []ToolUse{{Tool: "run_shell", Result: "exit code: 0\nregular file 644 1234 /app/fixture/diagram.png\n"}}}
	if explicit {
		task.Prompt = "Use view_image to inspect /app/fixture/diagram.png."
		task.ToolUses = nil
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
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(body), "data:image/png;base64,") {
			pixels.Store(true)
		}
		msg := Message{Role: "assistant", Content: "Image inspected."}
		if requests.Add(1) == 1 {
			msg.Content = "实际调用 `view_image` 查看 `/app/fixture/diagram.png` 时返回错误。"
			if explicit {
				msg.Content = "`view_image` returned: No execution environment is selected for this turn."
			}
			if generic {
				msg.Content = "unable to inspect the image."
			}
		}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "fixture-vision", Models: []ModelRef{{ID: "fixture-vision", Vision: true}}}
	out, _, err := a.toolLoop(context.Background(), cfg, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || out != "Image inspected." || imageCalls.Load() != 1 || !pixels.Load() {
		t.Fatalf("out=%q err=%v imageCalls=%d pixels=%t", out, err, imageCalls.Load(), pixels.Load())
	}
}

func TestTerminalBenchImageRecoveryStatReceipt(t *testing.T) {
	tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
	claim := "view_image returned an error for /app/fixture/diagram.png"
	for _, tc := range []struct {
		name, receipt, want string
	}{
		{"stat quoted", "regular file /app/fixture/diagram.png -> '/app/fixture/diagram.png'", "/app/fixture/diagram.png"},
		{"listing", "-rw-r--r-- 1 user group 12 /app/fixture/diagram.png", "/app/fixture/diagram.png"},
		{"symlink", "symbolic link /app/fixture/diagram.png -> '/app/other.png'", ""},
		{"different target", "regular file /app/fixture/diagram.png -> '/app/other.png'", ""},
		{"non-file", "directory /app/fixture/diagram.png", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uses := []ToolUse{{Tool: "run_shell", Result: "exit code: 0\n" + tc.receipt + "\n"}}
			if got := terminalBenchImageRecoveryPath(claim, "", tools, uses); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestTerminalBenchImageRecoveryFromPartialStat(t *testing.T) {
	tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
	const claim = "实际调用 `view_image` 查看 `/app/input/diagram.png` 时返回错误。"
	const output = "⚠ 命令执行失败（exit code: 1）\n--- 原始输出 ---\nregular file /app/input/diagram.png\nstat: cannot statx '/app/output/new.txt': No such file or directory\n"
	for _, tc := range []struct{ name, command, result, want string }{
		{"partial stat", "stat -c '%F %n' -- /app/input/diagram.png /app/output/new.txt", output, "/app/input/diagram.png"},
		{"unrelated command", "python /app/check.py", output, ""},
		{"different file", "stat -c '%F %n' -- /app/other.png /app/output/new.txt", output, ""},
		{"not regular", "stat -c '%F %n' -- /app/input/diagram.png /app/output/new.txt", strings.Replace(output, "regular file", "directory", 1), ""},
		{"shell expression", "stat -c '%F %n' -- /app/input/diagram.png; echo x", output, ""},
		{"newline command", "stat -c '%F %n' -- /app/input/diagram.png\n/app/output/new.txt", output, ""},
		{"wrong missing path", "stat -c '%F %n' -- /app/input/diagram.png /app/output/new.txt", strings.Replace(output, "/app/output/new.txt", "/app/other.txt", 1), ""},
		{"permission denied", "stat -c '%F %n' -- /app/input/diagram.png /app/output/new.txt", strings.Replace(output, "No such file or directory", "Permission denied", 1), ""},
		{"extra output", "stat -c '%F %n' -- /app/input/diagram.png /app/output/new.txt", output + "unexpected output\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			use := ToolUse{Tool: "run_shell", Args: mustJSON(map[string]string{"command": tc.command}), Result: tc.result}
			if got := terminalBenchImageRecoveryPath(claim, "", tools, []ToolUse{use}); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	use := ToolUse{Tool: "run_shell", Args: mustJSON(map[string]string{"command": "stat -c '%F %n' -- /app/input/diagram.png /app/output/new.txt"}), Result: output}
	if got := terminalBenchImageRecoveryPath("view_image returned an error for /app/input/diagram.png: permission denied", "", tools, []ToolUse{use}); got != "" {
		t.Fatalf("access denied must not trigger recovery: %q", got)
	}
}
