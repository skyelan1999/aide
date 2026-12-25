package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchCompletionReviewIncludesVerifiedFileHistory(t *testing.T) {
	a := testApp(t)
	digest := strings.Repeat("a", 64)
	uses := []ToolUse{
		{Tool: "read_file", Args: mustJSON(map[string]any{"path": "/app/module.py"}), Result: "Harbor file /app/module.py SHA256 abc\nsource"},
		{Tool: "write_file", Args: mustJSON(map[string]any{"path": "/app/module.py"}), Result: "Harbor file verified /app/module.py SHA256 " + digest},
		{Tool: "write_file", Args: mustJSON(map[string]any{"path": "/app/check.py"}), Result: "Harbor file verified /app/check.py SHA256 " + digest},
		{Tool: "write_file", Args: mustJSON(map[string]any{"path": "/app/failed.py"}), Result: "write failed"},
	}
	for i := 0; i < 20; i++ {
		uses = append(uses, ToolUse{Tool: "run_shell", Args: "{}", Result: "exit code: 0"})
	}
	task := &Task{TerminalBenchBridgeRequired: true, Prompt: "Repair the existing modules in place.", ToolUses: uses}
	review := a.agentCompletionReview(task)
	for _, want := range []string{"Harbor 已核对写入", "/app/module.py", "/app/check.py", "首次写入前未见读取"} {
		if !strings.Contains(review, want) {
			t.Errorf("completion review missing %q", want)
		}
	}
	if strings.Contains(review, "/app/failed.py") {
		t.Fatal("failed writes must not appear in the verified ledger")
	}
	task.TerminalBenchBridgeRequired = false
	if strings.Contains(a.agentCompletionReview(task), "Harbor 已核对写入") {
		t.Fatal("Harbor ledger appeared outside a Harbor task")
	}
}

func TestBenchCompletionFileLedgerBoundaries(t *testing.T) {
	digest := strings.Repeat("a", 64)
	pathArgs := func(p string) string { return mustJSON(map[string]any{"path": p}) }
	uses := []ToolUse{
		{Tool: "read_file", Args: pathArgs("/app/new.py"), Result: "Harbor file missing: /app/new.py (write_file can propose creation)"},
		{Tool: "write_file", Args: pathArgs("/app/new.py"), Result: "Harbor file verified /app/new.py SHA256 " + digest},
		{Tool: "write_file", Args: pathArgs("/app/bad.py"), Result: "Harbor file verified /app/bad.py SHA256 invalid"},
		{Tool: "write_file", Args: pathArgs("/app/../outside"), Result: "Harbor file verified /app/../outside SHA256 " + digest},
		{Tool: "write_file", Args: pathArgs("/app/new.py"), Result: "Harbor file verified /app/new.py SHA256 " + digest},
	}
	for i := 0; i < 35; i++ {
		p := fmt.Sprintf("/app/file%d.py", i)
		uses = append(uses, ToolUse{Tool: "write_file", Args: pathArgs(p), Result: "Harbor file verified " + p + " SHA256 " + digest})
	}
	ledger := terminalBenchCompletionFileLedger(&Task{TerminalBenchBridgeRequired: true, ToolUses: uses})
	if !strings.Contains(ledger, "首次写入前读取显示文件不存在") ||
		!strings.Contains(ledger, "另有 4 个文件写入记录省略") ||
		strings.Count(ledger, "/app/new.py") != 1 ||
		strings.Contains(ledger, "/app/bad.py") || strings.Contains(ledger, "/app/../outside") {
		t.Fatalf("invalid bounded ledger: %s", ledger)
	}
}

func TestBenchCompletionReviewRequestsPostWriteValidation(t *testing.T) {
	path := "/app/module.py"
	use := ToolUse{Tool: "write_file", Args: mustJSON(map[string]any{"path": path}),
		Result: "Harbor file verified " + path + " SHA256 " + strings.Repeat("a", 64)}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{use}}
	ledger := terminalBenchCompletionFileLedger(task)
	for _, want := range []string{"最后一次修改后", "适用的测试", "边界样例"} {
		if !strings.Contains(ledger, want) {
			t.Errorf("post-write validation guidance missing %q", want)
		}
	}
	task.TerminalBenchBridgeRequired = false
	if terminalBenchCompletionFileLedger(task) != "" {
		t.Fatal("Harbor guidance must remain scoped to Harbor tasks")
	}
	task.TerminalBenchBridgeRequired = true
	task.ToolUses[0].Result = "write failed"
	if terminalBenchCompletionFileLedger(task) != "" {
		t.Fatal("failed writes must not produce validation guidance")
	}
}

func TestBenchCompletionReviewChecksLazyImports(t *testing.T) {
	makeWrite := func(path, content string, verified bool) ToolUse {
		result := "write failed"
		if verified {
			result = "Harbor file verified " + path + " SHA256 " + approvalFingerprint(content)
		}
		return ToolUse{Tool: "write_file", Args: mustJSON(map[string]any{"path": path, "content": content}), Result: result}
	}
	lazy := makeWrite("/app/component.tsx", "const load = () => import('./panel');", true)
	static := makeWrite("/app/component.tsx", "import { panel } from './panel';", true)
	bad := lazy
	bad.Result = "Harbor file verified /app/component.tsx SHA256 " + strings.Repeat("0", 64)
	for _, tc := range []struct {
		name   string
		bridge bool
		uses   []ToolUse
		want   bool
	}{
		{"verified lazy import", true, []ToolUse{lazy}, true},
		{"static import only", true, []ToolUse{static}, false},
		{"unverified content", true, []ToolUse{bad}, false},
		{"overwritten import", true, []ToolUse{lazy, static}, false},
		{"non Harbor task", false, []ToolUse{lazy}, false},
		{"non JavaScript file", true, []ToolUse{makeWrite("/app/notes.txt", "import('./panel')", true)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Contains(terminalBenchCompletionFileLedger(&Task{TerminalBenchBridgeRequired: tc.bridge, ToolUses: tc.uses}), "动态导入")
			if got != tc.want {
				t.Fatalf("lazy-import guidance = %v, want %v", got, tc.want)
			}
		})
	}
}
