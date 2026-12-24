package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginRoutingSelectedDocument(t *testing.T) {
	query := pluginDocumentQuery("帮我核对这份计划", []Attachment{{Path: "目录/内容.PP", Source: "source:private"}, {Path: "records.zip", Directory: true}})
	if query != "帮我核对这份计划 .pp" || !routeContains(query, ".pp") || !routeContains("打开项目1.PP，查看排期", ".pp") {
		t.Fatal("attachment extension not routed correctly", query)
	}
	for _, q := range []string{"deck.pptx", "slides.PPT", "another.ppx", "plan.pp_backup"} {
		if routeContains(q, ".pp") {
			t.Errorf("incorrect extension match %q", q)
		}
	}
}

func TestPluginChangeReceiptInProposal(t *testing.T) {
	result := map[string]any{
		"proposal": map[string]any{"type": "file", "source": "source:s-demo", "path": "demo.pp", "content": "hidden private body"},
		"changeReceipt": map[string]any{
			"state": "applied", "fileSource": "workspace", "path": "wrong.pp", "baseHash": "v1",
			"records": []any{map[string]any{"id": "A1", "kind": "actions", "content": "hidden notes"}},
			"items":   []any{map[string]any{"field": "tasks", "ids": []any{"1", "2"}, "keys": []any{"name"}, "blob": "hidden bytes"}},
		},
	}
	text, props := normalizePluginResult(result)
	if len(props) != 1 || props[0]["content"] != "hidden private body" {
		t.Fatal("proposal lost")
	}
	for _, required := range []string{"pending_approval", "demo.pp", "source:s-demo", "A1", "tasks", "v1", "等待用户批准"} {
		if !strings.Contains(text, required) {
			t.Errorf("missing %q in %s", required, text)
		}
	}
	for _, forbidden := range []string{"hidden", "applied", "wrong.pp", "workspace"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("untrusted field %q included", forbidden)
		}
	}
	result["changeReceipt"].(map[string]any)["records"] = []any{map[string]any{"id": strings.Repeat("A", 5000)}}
	if text, _ = normalizePluginResult(result); len(text) > 4096 || !strings.Contains(text, "等待用户批准") {
		t.Error("unbounded receipt or lost approval")
	}
}

func TestProjectDeliveryReadbackIntent(t *testing.T) {
	for _, q := range []string{"只读验收。先读取工作区测试文件 示例交付验收-1.pp。查询交付日报和交付概览，汇总进度和风险，不写入。", "请只读查询 示例交付验收-2.pp 的日报，不写入。", "读取方案.pp，不要修改", "只读核对交付物及计划.pp", "查看 plan.pp，无需保存", "Read delivery.pp, do not save"} {
		if requiredDeliveryKind(q) != "" {
			t.Error("read triggered an output requirement", q)
		}
	}
	for _, q := range []string{"读取原文件，更新并保存 plan.pp", "修改 PP交付验收.pp", "计划.pp 需要补充排期", "先读取，后生成一个 PP 文件"} {
		if requiredDeliveryKind(q) != "file" {
			t.Error("write dropped", q)
		}
	}
}
func TestPluginRoutingPacksAndSkill(t *testing.T) {
	var m PluginManifest
	if err := json.Unmarshal([]byte(`{"id":"fixture-01","enabled":true,"name":"Fixture","toolRouting":{"keywords":["任务规划"],"extensions":[".plan"],"summary":"项目计划","skill":true,"groups":[{"tools":["demo_open","demo_update"]},{"tools":["demo_inventory"],"keywords":["库存"]}]}}`), &m); err != nil {
		t.Fatal(err)
	}
	if m.discovery() == nil {
		t.Fatal("lost routing metadata")
	}
	root := t.TempDir()
	path := filepath.Join(root, m.ID, "SKILL.md")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("local guide"), 0600); err != nil {
		t.Fatal(err)
	}
	if skill := pluginSkillInfo(root, m); skill["content"] != "local guide" {
		t.Fatal(skill)
	}
	m.Enabled = false
	if pluginSkillInfo(root, m) != nil {
		t.Fatal("disabled plugin document visible")
	}
	m.Enabled = true
	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxPluginSkill+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if pluginSkillInfo(root, m) != nil {
		t.Fatal("oversized guide visible")
	}
	schema := func(n string, k int) any {
		return map[string]any{"function": map[string]any{"name": n, "parameters": map[string]any{"type": "object", "enum": []string{strings.Repeat("x", k)}}}}
	}
	pack := []any{schema("demo_open", 100), schema("demo_update", 100), schema("demo_inventory", 400), schema("unlisted", 0)}
	task := &Task{}
	pick := func(query string) []any {
		used := 0
		return m.appendRoutedPacks(task, nil, pack, query, map[string]bool{}, &used, func(n string) bool { return n != "demo_update" })
	}
	if got := pick("任务规划"); len(got) != 1 || pluginSchemaName(got[0]) != "demo_open" {
		t.Fatal("core group or deny filter lost")
	}
	for _, q := range []string{"库存", "demo_inventory"} {
		if len(pick(q)) != 2 {
			t.Error("did not activate secondary pack", q)
		}
	}
	pack[2] = schema("demo_inventory", pluginSchemaContextBudget)
	if len(pick("库存")) != 1 || len(task.pluginRouteSkipped) != 1 {
		t.Fatal("budget overflow hid core group or missing notice")
	}
	m.ToolRouting.Groups[1].Tools = []string{"demo_open"}
	if validateToolRouting(m.ToolRouting) == nil {
		t.Fatal("duplicate tools accepted")
	}
}

func TestPluginWorkflowKeepsToolProposal(t *testing.T) {
	for _, source := range []string{"s-test", ""} {
		a, s, task, versions := fileContractFixture(t)
		proposeContractFile(t, a, task, versions, "out.txt", "new")
		if source != "" {
			task.Files[0].Source = source
			task.Files[0].Binding = "pending-reference"
			task.Files[0].TargetPath = "pp365:s-test/out.txt"
		}
		before, _ := json.Marshal(task.Files)
		calls := 0
		review := func(name, prompt string, tools bool) (string, error) {
			calls++
			if name != "review" || tools || !strings.Contains(prompt, "等待审批") {
				t.Fatalf("unexpected step %q with tools %t", name, tools)
			}
			return "pending", nil
		}
		res, err := a.finishPlannedWorkflow(s, task, versions, review)
		after, _ := json.Marshal(task.Files)
		if err != nil || calls != 1 || res != "pending" || string(before) != string(after) {
			t.Fatalf("lost proposed files or binding: %v, %v", calls, err)
		}
		task.Files[0].FileContract.State = "unknown"
		if _, err := a.finishPlannedWorkflow(s, task, versions, review); err == nil || calls != 1 {
			t.Fatal("workflow continued with an unknown file action")
		}
		requireContractBytes(t, a, "out.txt", "old")
	}
}

func TestPluginWorkflowWithoutToolProposal(t *testing.T) {
	a, s, task, versions := fileContractFixture(t)
	calls := []string{}
	_, err := a.finishPlannedWorkflow(s, task, versions, func(name, _ string, tools bool) (string, error) {
		calls = append(calls, name)
		if name == "propose" && !tools {
			return `{"files":[{"path":"out.txt","content":"new"}]}`, nil
		}
		if name != "review" || !tools {
			t.Fatalf("bad step %s, tools %t", name, tools)
		}
		return "reviewed", nil
	})
	if err != nil || strings.Join(calls, ",") != "propose,review" || len(task.Files) != 1 || task.Files[0].Content != "new" || task.Files[0].FileContract == nil {
		t.Fatalf("ordinary workflow failed: %v %v", calls, err)
	}
}
