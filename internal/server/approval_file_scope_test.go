package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const scopedFilePrompt = "请用 write_file 在工作目录新建 example-dir/scope.txt，内容只写一行 AP1228OK。不要修改其他文件。仅调用这一次 write_file，不用命令或其他工具。"

func TestApprovalIntentScopedFileReview(t *testing.T) {
	a := testApp(t)
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var payload struct{ Messages []Message }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Messages) < 2 || !strings.Contains(payload.Messages[1].Content, scopedFilePrompt) {
			t.Error("independent reviewer must see the complete original scope restriction")
		}
		// A scoped request still needs approval. A negative verdict must stand.
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"manual","risk":"medium","withinWorkspace":true,"authorized":false,"reason":"reviewer declined"}`}}}})
	}))
	defer model.Close()
	a.settings.BaseURL, a.settings.Model = model.URL, "test"
	task := &Task{ID: "scope", Prompt: scopedFilePrompt, Status: "awaiting_approval", AutoReview: true, WorkspaceID: a.wsID(),
		Files: []Change{{Path: "example-dir/scope.txt", Content: "AP1228OK"}}}
	a.sessions["s"] = &Session{ID: "s", Runs: []*Task{task}}
	a.reviewPendingFiles(context.Background(), task)
	if requests.Load() != 1 || task.ApprovalState != "manual" || task.Applied || task.ApprovalDeadline != "" {
		t.Fatalf("reviews=%d receipts=%+v", requests.Load(), task.ApprovalReviews)
	}
}

func TestApprovalIntentScopedFileBoundaries(t *testing.T) {
	const prompt = "请新建 docs/报告.md，不要修改其他文件。"
	file := Change{Path: "docs/报告.md"}
	for _, tc := range []struct {
		prompt string
		files  []Change
		review bool
	}{
		{prompt, []Change{file}, true},
		{"只更新 `docs/报告.md`，不要改动其它文件。", []Change{file}, true},
		{"新建文件 docs/报告.md，不要修改其他文件。", []Change{file}, true},
		{"修改 `docs/报告.md`，别改其他文件", []Change{file}, true},
		{"修改 `docs/报告.md`，别改其他文件", []Change{{Path: "docs/报告2.md"}}, false},
		{"修改 `docs/报告.md`，别改其他文件", []Change{file, {Path: "extra.txt"}}, false},
		{"修改 `docs/报告.md`，别改其他文件", nil, false},
		{"新建文件 docs/报告.md，别改其他文件。只读。", []Change{file}, false},
		{"Create docs/报告.md. Do not modify any other files.", []Change{{Path: "other.md"}}, false},
		{"新建文件 docs/报告.md，别改其他文件。改成 docs/另外.md。", []Change{file}, false},
		{"新建文件 docs/报告.md，别改其他文件。取消操作。", []Change{file}, false},
		{"新建文件 docs/报告.md，别改其他文件。改为只预览。", []Change{file}, false},
		{"新建文件 docs/报告.md，别改其他文件。不要新建。", []Change{file}, false},
		{"Create docs/报告.md. Do not edit any other files.", []Change{file}, true},
		{prompt, []Change{file, {Path: "extra.txt"}}, false},
		{prompt, []Change{{Path: "报告.md"}}, false},
		{prompt, []Change{{Path: "docs/报告.md.old"}}, false},
		{prompt, []Change{{Path: file.Path, Source: systemDocsSource}}, false},
		{prompt, []Change{{Path: file.Path, TargetPath: "other.md"}}, false},
		{prompt, []Change{{Path: file.Path, BaseHash: "existing"}}, false},
		{"新建 docs/报告.md.bak，不要修改其他文件。", []Change{file}, false},
		{"新建 ../docs/报告.md，不要修改其他文件。", []Change{{Path: "../docs/报告.md"}}, false},
		{"新建 .git/config，不要修改其他文件。", []Change{{Path: ".git/config"}}, false},
		{"不要新建 docs/报告.md，不要修改其他文件。", []Change{file}, false},
		{"只读，请新建 docs/报告.md，不要修改其他文件。", []Change{file}, false},
		{"新建 docs/报告.md，不要修改其他文件和这份报告。", []Change{file}, false},
		{"查看 docs/报告.md，不要修改其他文件。", []Change{file}, false},
		{"请在引用中新建 docs/报告.md，不要修改其他文件。", []Change{file}, false},
		{prompt + "不要写入。", []Change{file}, false},
		{prompt + "只读。", []Change{file}, false},
		{prompt + "\n用户插话（更正优先）：改成另一份文档。", []Change{file}, false},
		{"只读，请查看文档。不要修改其他文件。", nil, false},
	} {
		task := &Task{Status: "awaiting_approval", Prompt: tc.prompt, Files: tc.files}
		if got := approvalIntentRestriction(task, tc.prompt) == ""; got != tc.review {
			t.Errorf("%s %+v got review=%v", tc.prompt, tc.files, got)
		}
	}
	task := &Task{ID: "scope", Status: "awaiting_approval", Prompt: prompt, Files: []Change{file}, Steers: []SteerMsg{{Content: "改成另一份文档。"}}}
	a := &App{sessions: map[string]*Session{"s": {ID: "s", Runs: []*Task{task}}}}
	if _, ok := a.approvalAuthorizationLocked(task); ok {
		t.Error("ignored delivered correction")
	}
}
