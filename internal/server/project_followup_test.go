package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func projectFollowupFixture(t *testing.T, a *App) (*Session, *Task) {
	t.Helper()
	s, root := newFileApplyFollowupFixture(a, "")
	root.Status, root.Applied = "completed", true
	root.Prompt = "在方案设计中更新，新增两家供应商对比并写入主节点简报"
	root.Attachments = []Attachment{{Root: "workspace", Path: "example.pp"}}
	digest := strings.Repeat("a", 64)
	root.Files = []Change{{Path: "example.pp", Applied: true, VerifiedHash: digest, Project: &projectOutput{SHA256: digest, Size: 100}, Content: "PP v3\n" + `{"changes":[{"field":"createScheme","scheme":"draft-1"}]}`}}
	root.ToolUses = []ToolUse{{Tool: "pp_update", Args: `{"path":"example.pp","fileSource":"workspace","savePath":"example.pp"}`, Result: `变更提案（待审批） {"state":"pending_approval","path":"example.pp","fileSource":"workspace"}`}}
	a.pluginSurface = []byte(`{"plugins":[{"id":"professional-project","tools":[{"name":"pp_open","executable":true},{"name":"pp_update","executable":true}]}]}`)
	a.pluginRegistry.Plugins = []PluginManifest{{ID: "professional-project", Name: "PP", Enabled: true}}
	return s, root
}

func TestProjectFollowupAttachmentAndIntent(t *testing.T) {
	a := testApp(t)
	s, parent := projectFollowupFixture(t, a)
	if d := a.inspectTaskDeliveryLocked(&Task{Prompt: parent.Prompt, Attachments: parent.Attachments}, "已完成"); d == nil || d.State != "missing" {
		t.Fatal("attachment-only edit escaped delivery check")
	}
	for _, q := range []string{"只读查看项目更新记录", "不要修改这个项目", "如何修改项目排期", "请检查方案", "更新附件之外的说明", "查看方案更新记录", "项目修改了哪些内容", "从这个项目保存为 PDF"} {
		if attachedProjectEdit(&Task{Prompt: q, Attachments: parent.Attachments}) {
			t.Fatalf("spurious edit %q", q)
		}
	}
	before := &Task{ID: "research", Status: "completed", Model: parent.Model, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev, Attachments: slices.Clone(parent.Attachments), Steps: []Step{{Name: "chat", Status: "completed", Content: strings.Repeat("示例", 1200), Reasoning: "never send"}}}
	before.AgentRoot = parent.AgentRoot
	s.Runs = append([]*Task{before}, s.Runs...)
	if text := priorProjectAnswer(s, parent); len(text) < 4400 || len(text) > 4510 || strings.Contains(text, "never") {
		t.Fatal("unbounded or missing prior answer")
	}
	before.Attachments[0].Source = "other"
	if priorProjectAnswer(s, parent) != "" {
		t.Fatal("cross-source history")
	}
	scope, ok := projectApplyScope(s, parent)
	if !ok || !scope.NeedsEdit || scope.Scheme != "draft-1" {
		t.Fatalf("no continuation: %+v", scope)
	}
	parent.Delivery = &TaskDelivery{Kind: "file", State: "pending_approval"}
	a.finalizeProposalDeliveryLocked(parent)
	if parent.Delivery.State != "pending_execution" || !strings.Contains(parent.Delivery.Reason, "分支") {
		t.Fatalf("branch recorded as delivery: %+v", parent.Delivery)
	}
	parent.AgentToolsSet, parent.AgentTools = true, []string{"pp_open"}
	if _, ok := projectApplyScope(s, parent); ok {
		t.Fatal("widened allowlist")
	}
	parent.AgentToolsSet = false
	parent.ToolUses[0].Result = "错误：提案失败"
	if _, ok := projectApplyScope(s, parent); ok {
		t.Fatal("failed write granted update")
	}
	parent.ToolUses[0].Result = `{"state":"pending_approval","path":"example.pp","fileSource":"source:other"}`
	if _, ok := projectApplyScope(s, parent); ok {
		t.Fatal("foreign proposal receipt granted update")
	}
	parent.ToolUses[0].Result = `{"state":"pending_approval","path":"example.pp","fileSource":"workspace"}`
	parent.Prompt = "只新建方案分支，保留原正文"
	if scope, ok := projectApplyScope(s, parent); ok || scope == nil || scope.NeedsEdit {
		t.Fatal("branch-only request granted additional edit")
	}
	parent.Prompt = "只读核对示例项目"
	if _, ok := projectApplyScope(s, parent); ok {
		t.Fatal("read-only edit")
	}
	parent.Prompt = "更新项目正文"
	parent.Files[0].VerifiedHash = ""
	if scope, ok := projectApplyScope(s, parent); scope != nil || ok {
		t.Fatal("unverified project")
	}
}

func TestProjectFollowupChecksScopeAndDelivery(t *testing.T) {
	a := testApp(t)
	s, parent := projectFollowupFixture(t, a)
	p, allowed := projectApplyScope(s, parent)
	if p == nil || !allowed {
		t.Fatal("scope missing")
	}
	task := &Task{ID: "child", FileAppliedFrom: parent.ID, ProjectFollowup: p, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev, AgentRoot: parent.AgentRoot, AgentToolsSet: true, AgentTools: []string{"pp_open", "pp_update"}}
	parent.FileApplyFollowupID = task.ID
	s.Runs = append(s.Runs, task)
	args := func() map[string]any {
		return map[string]any{"path": p.Path, "savePath": p.Path, "expectedHash": p.Digest, "designOperations": []any{map[string]any{"action": "setMarkdown", "schemeId": p.Scheme}}}
	}
	if a.checkProjectFollowupCall(task, "pp_update", args()) == nil {
		t.Fatal("update before reading")
	}
	if err := a.checkProjectFollowupCall(task, "pp_open", map[string]any{"path": p.Path}); err != nil {
		t.Fatal(err)
	}
	task.ToolUses = []ToolUse{{Tool: "pp_open", Result: fmt.Sprintf(`{"path":"example.pp","fileSource":"workspace","contentSHA256":%q}`, p.Digest)}}
	if err := a.checkProjectFollowupCall(task, "pp_update", args()); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{"path": "another.pp", "savePath": "new.pp", "saveSource": "source:other", "fileSource": "source:other", "project": map[string]any{}, "expectedHash": "old", "changes": map[string]any{"deleteTaskIds": []any{"1"}}, "designOperations": []any{map[string]any{"action": "createScheme", "schemeId": p.Scheme}}} {
		arg := args()
		arg[k] = v
		if a.checkProjectFollowupCall(task, "pp_update", arg) == nil {
			t.Fatalf("unsafe %s accepted", k)
		}
	}
	if !errors.Is(a.checkTaskDelivery(task, "全部完成"), errDeliveryIncomplete) {
		t.Fatal("branch alone counted as delivery")
	}
	p.NeedsEdit = false
	if !errors.Is(a.checkTaskDelivery(task, "尚未完成的部分：未提供 pp_update，正文未写入。"), errDeliveryIncomplete) {
		t.Fatal("blocked update reported complete")
	}
	if err := a.checkTaskDelivery(task, "已回读确认正文和两个节点。"); err != nil || task.Delivery.State != "delivered" {
		t.Fatalf("readback should suffice: %v", err)
	}
	p.NeedsEdit = true
	task.Files = []Change{{Path: p.Path, BaseHash: p.Digest, Project: &projectOutput{SHA256: strings.Repeat("b", 64), Size: 111}, Content: "PP v3\n" + `{"changes":[{"field":"setMarkdown","scheme":"draft-1"}]}`}}
	if err := a.checkTaskDelivery(task, "已提交新提案"); err != nil || task.Delivery.State != "pending_approval" {
		t.Fatalf("proposal lost: %v", err)
	}
	task.Files[0].BaseHash = "different"
	if !errors.Is(a.checkTaskDelivery(task, "已完成"), errDeliveryIncomplete) {
		t.Fatal("stale proposal accepted")
	}
	parent.FileApplyFollowupID = "wrong"
	if a.checkProjectFollowupCall(task, "pp_update", args()) == nil {
		t.Fatal("broken ancestry")
	}
}

func TestProjectFollowupReferenceVersion(t *testing.T) {
	p := projectFollowup{Path: "example.pp", Source: "ref", Digest: strings.Repeat("1", 64)}
	receipt := ToolUse{Tool: "pp_open", Result: fmt.Sprintf(`{"path":"example.pp","fileSource":"source:ref","contentSHA256":%q,"pp365":{"hash":"version.new","writable":true}}`, p.Digest)}
	if v, rw := p.readback([]ToolUse{receipt}); v != "version.new" || !rw {
		t.Fatal("remote version lost")
	}
	stale := receipt
	stale.Result = strings.ReplaceAll(receipt.Result, "source:ref", "source:other")
	if v, _ := p.readback([]ToolUse{receipt, stale}); v != "" {
		t.Fatal("old receipt reused after target changed")
	}
}

func TestProjectFollowupBlockedPauses(t *testing.T) {
	a := testApp(t)
	s, root := projectFollowupFixture(t, a)
	block := func() (string, []ToolCall) { return "仅建立分支，正文尚未写入。", nil }
	provider := newToolProvider(t, []func() (string, []ToolCall){block, block, block})
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	a.startFileApplyFollowup(s.ID, root.ID)
	child := waitFileApplyFollowup(t, a, s, "paused")
	if !child.CanResume || child.Delivery == nil || child.Delivery.State != "missing" || taskToolDenied(child, "pp_update") || !taskToolDenied(child, "run_shell") || !taskToolDenied(child, "list_files") {
		t.Fatalf("bad handoff scope %v delivery %+v", child.AgentTools, child.Delivery)
	}
	encoded, err := json.Marshal(child)
	var saved Task
	if err != nil || json.Unmarshal(encoded, &saved) != nil || saved.ProjectFollowup == nil || !saved.ProjectFollowup.NeedsEdit || !saved.CanResume {
		t.Fatal("missing persisted scope or checkpoint")
	}
}

func TestProjectFollowupRestrictedRoute(t *testing.T) {
	a, _ := routingFixture(t)
	_, task := projectFollowupFixture(t, a)
	task.AgentToolsSet = true
	task.AgentTools = []string{"route_plugins", "pp_open"}
	result := a.executePluginRouting(context.Background(), task, "pp_update", "")
	if !strings.Contains(result, `"restrictedTools":["pp_update"]`) || !taskToolDenied(task, "pp_update") {
		t.Fatal(result)
	}
}

func TestProjectFollowupBoundReference(t *testing.T) {
	a := testApp(t)
	s, parent := projectFollowupFixture(t, a)
	src := Source{ID: "ref", Type: "pp365", Enabled: true, RW: true}
	src.Config.PPFile = "example.pp"
	a.sourceRegistry.Sources = []Source{src}
	_, binding, err := a.proposalSourceLocked(src.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := &parent.Files[0]
	f.Source, f.Binding, f.TargetPath = src.ID, binding, sourceProposalPath(src, f.Path)
	parent.Attachments[0].Source = src.ID
	parent.ToolUses[0].Args = strings.ReplaceAll(parent.ToolUses[0].Args, "workspace", "source:ref")
	parent.ToolUses[0].Result = strings.ReplaceAll(parent.ToolUses[0].Result, "workspace", "source:ref")
	p, allowed := projectApplyScope(s, parent)
	if p == nil || !allowed {
		t.Fatal("missing scoped proposal")
	}
	child := &Task{ID: "continuation", FileAppliedFrom: parent.ID, ProjectFollowup: p, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev, AgentRoot: parent.AgentRoot, AgentToolsSet: true, AgentTools: []string{"pp_open", "pp_update"}}
	parent.FileApplyFollowupID = child.ID
	s.Runs = append(s.Runs, child)
	receipt := fmt.Sprintf(`{"path":"example.pp","fileSource":"source:ref","contentSHA256":%q,"pp365":{"hash":"version.new","writable":true}}`, p.Digest)
	child.ToolUses = []ToolUse{{Tool: "pp_open", Result: receipt}}
	args := map[string]any{"path": p.Path, "fileSource": "source:ref", "savePath": p.Path, "expectedHash": p.Digest, "designOperations": []any{map[string]any{"action": "setMarkdown", "schemeId": p.Scheme}}}
	check := func(allow bool) {
		t.Helper()
		if err := a.checkProjectFollowupCall(child, "pp_update", args); (err == nil) != allow {
			t.Fatalf("allow=%t got %v", allow, err)
		}
	}
	check(false)
	args["expectedHash"] = "version.new"
	check(true)
	if args["saveSource"] != "source:ref" {
		t.Fatal("lost reference")
	}
	child.ToolUses[0].Result = strings.ReplaceAll(receipt, "true", "false")
	check(false)
	child.ToolUses[0].Result = receipt
	a.sourceRegistry.Sources[0].RW = false
	check(false)
	a.sourceRegistry.Sources[0].RW = true
	f.Binding = "changed"
	check(false)
}

func TestProjectFollowupStagedDraftAndFinalScope(t *testing.T) {
	a := testApp(t)
	s, parent := projectFollowupFixture(t, a)
	p, _ := projectApplyScope(s, parent)
	f := Change{Path: p.Path, BaseHash: p.Digest, Project: &projectOutput{SHA256: strings.Repeat("b", 64), Size: 123}}
	for _, summary := range []string{`{"changes":[{"field":"setMarkdown","scheme":"other"}]}`, `{"changes":[{"field":"createScheme","scheme":"draft-1"}]}`, `{"changes":[]}`} {
		f.Content = "PP v3\n" + summary
		if p.accepts(f) {
			t.Fatal("unrelated change accepted")
		}
	}
	f.Content = "PP v3\n" + `{"changes":[{"field":"setMarkdown","scheme":"draft-1"}]}`
	if !p.accepts(f) {
		t.Fatal("draft content lost")
	}
	f.Applied, f.VerifiedHash = true, f.Project.SHA256
	next := &Task{ID: "applied-child", Applied: true, FileAppliedFrom: parent.ID, ProjectFollowup: p, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev, AgentRoot: parent.AgentRoot, ToolUses: parent.ToolUses, Files: []Change{f}}
	parent.FileApplyFollowupID = next.ID
	s.Runs = append(s.Runs, next)
	verify, edit := projectApplyScope(s, next)
	if verify == nil || edit || verify.NeedsEdit || verify.Scheme != p.Scheme || verify.Digest != f.VerifiedHash {
		t.Fatalf("final verification scope %+v, edit=%t", verify, edit)
	}
}

func TestProjectFollowupInvalidDesignHelp(t *testing.T) {
	args := map[string]any{"designOperations": []any{map[string]any{"action": "createScheme", "schemeId": "invalid"}}}
	const invalid = "错误：插件工具失败: 无效的方案操作"
	hint := projectDesignErrorHint("professional-project", "pp_update", args, "方案版本已变化，请重新读取后编辑")
	if !strings.Contains(hint, "不会自动合并") || !strings.Contains(hint, "expectedRevision") || !strings.Contains(hint, "reason 仅放顶层") {
		t.Fatal(hint)
	}
	got := projectDesignErrorHint("professional-project", "pp_update", args, invalid)
	if !strings.HasPrefix(got, invalid) || !strings.Contains(got, "id（新方案 ID）") || !strings.Contains(got, "父方案版本") || !strings.Contains(got, "勿传 schemeId") || !strings.Contains(got, "setMarkdown") {
		t.Fatal(got)
	}
	for _, tt := range []struct {
		plugin, name, msg string
		args              map[string]any
	}{
		{"other", "pp_update", invalid, args},
		{"professional-project", "pp_open", invalid, args},
		{"professional-project", "pp_update", "写入被拒绝", args},
		{"professional-project", "pp_update", invalid, nil},
	} {
		if got := projectDesignErrorHint(tt.plugin, tt.name, tt.args, tt.msg); got != tt.msg {
			t.Fatal(got)
		}
	}
}
