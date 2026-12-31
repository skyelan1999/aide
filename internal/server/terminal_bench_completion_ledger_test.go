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

func TestBenchCompletionReviewRetainsGoalAndExecutionHistory(t *testing.T) {
	a := testApp(t)
	command := func(cmd, result string) ToolUse {
		return ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": cmd}), Result: result}
	}
	write := func(p, hash string) ToolUse {
		return ToolUse{Tool: "write_file", Args: mustJSON(map[string]any{"path": p}), Result: "Harbor file verified " + p + " SHA256 " + hash}
	}
	aHash, bHash := strings.Repeat("a", 64), strings.Repeat("b", 64)
	task := &Task{TerminalBenchBridgeRequired: true, Prompt: strings.Repeat("goal ", 1800) + "CHECK-TAIL-条件",
		ToolUses: []ToolUse{
			command("go test ./...", "⚠ 命令执行失败（exit code: 1）\nexit code: 0"),
			command("go test ./...", "exit code: 0\nverified previous state"),
			write("/app/main.go", aHash),
			command("ls", "exit code: 0"),
			write("/app/main.go", bHash),
			command("go test ./...", "approval declined\nexit code: 0"),
			write("/app/malformed.go", "invalid"),
		}}
	for range 21 {
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: "{}"})
	}
	review := a.agentCompletionReview(task)
	for _, want := range []string{task.Prompt, "#1 执行失败 exit=1", "#4 exit=0", "最后一次已核对写入 #5，之后有 0 条命令退出回执", "更早的验证对新版本已失效", "无可靠退出回执 1", "另有 1 次写入缺少有效写入回执"} {
		if !strings.Contains(review, want) {
			t.Errorf("review missing %q", boundedEvidenceText(want, 90))
		}
	}
	if strings.Count(review, "#1 执行失败") != 1 || strings.Contains(review, "malformed.go") {
		t.Fatal("duplicate or unverified evidence")
	}
	task.ToolUses = append(task.ToolUses, command("pwd", "exit code: 0\n⚠ 命令执行失败（exit code: 1）"), command("pytest", "exit code: 2"))
	review = a.agentCompletionReview(task)
	for _, want := range []string{"最后一次已核对写入 #5，之后有 2 条命令退出回执", "零退出 3，执行失败 2", "#29 exit=0", "#30 exit=2", "仅说明命令正常退出"} {
		if !strings.Contains(review, want) {
			t.Errorf("review missing %q", want)
		}
	}
	task.TerminalBenchBridgeRequired = false
	if review = a.agentCompletionReview(task); strings.Contains(review, "CHECK-TAIL-条件") || strings.Contains(review, "Harbor 命令历史") {
		t.Fatal("Harbor-only behavior leaked into ordinary task")
	}
}

func TestBenchCompletionHistorySkipsSubtasksAndPreservesStaleness(t *testing.T) {
	args := mustJSON(map[string]any{"path": "/app/test.ts", "oldText": "old", "content": "import('./widget')", "snapshotID": "v1"})
	digest := approvalFingerprint("import('./widget')")
	verified := ToolUse{Tool: "write_file", Args: args, Result: "Harbor file verified /app/test.ts SHA256 " + digest}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		verified,
		{Who: "sub", Tool: "run_shell", Args: `{"command":"pytest"}`, Result: "exit code: 0"},
		{Tool: "read_file", Args: args, Result: "Harbor file /app/test.ts rangeSHA256=" + strings.Repeat("a", 64) + " more=true\npartial"},
	}}
	ledger := terminalBenchCompletionFileLedger(task)
	if strings.Contains(ledger, "写入回执已失效") || strings.Contains(ledger, "动态导入") || !strings.Contains(ledger, "#1，之后有 0 条命令退出回执") {
		t.Fatal(ledger)
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: args, Result: "Harbor file /app/test.ts SHA256 " + approvalFingerprint("new") + "\nnew"})
	if !strings.Contains(terminalBenchCompletionFileLedger(task), "写入回执已失效") {
		t.Fatal("changed file was not reported")
	}
	task.ToolUses = append(task.ToolUses, verified)
	if strings.Contains(terminalBenchCompletionFileLedger(task), "写入回执已失效") {
		t.Fatal("new write did not supersede stale receipt")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: args, Result: "Harbor file missing: /app/test.ts (write_file can propose creation)"})
	if !strings.Contains(terminalBenchCompletionFileLedger(task), "写入回执已失效") {
		t.Fatal("missing file was not reported")
	}
}

func TestBenchCompletionReviewDoesNotRepeatUnchangedSeed(t *testing.T) {
	task := &Task{
		TerminalBenchBridgeRequired: true,
		Prompt:                      "Check the output file.",
		ToolUses:                    []ToolUse{{Tool: "run_shell", Result: "exit code: 0"}},
	}
	task.seedInitialPlan(&ContextPreview{})
	if task.AgentPlan == nil || !task.AgentPlan.Seeded || !agentReviewNeeded(task) {
		t.Fatal("missing first review of the generated checklist")
	}
	task.AgentReviewDone, task.AgentReviewCount, task.AgentReviewToolCount = true, 1, 1
	if agentReviewNeededForOutput(task, "The check returned exit code 0.") {
		t.Fatal("unchanged generated checklist requested the same review again")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Result: "verified"})
	if !agentReviewNeeded(task) {
		t.Fatal("new evidence must trigger a review")
	}
	task.AgentReviewToolCount = 2
	task.AgentPlan.Seeded = false
	if !agentReviewNeeded(task) {
		t.Fatal("an explicit unfinished plan must still be reviewed")
	}
}
