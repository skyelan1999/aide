package server

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func nativeTestSession(t *testing.T, a *App) *Session {
	t.Helper()
	w := request(a, "POST", "/api/sessions", map[string]string{})
	requireStatus(t, w, 201)
	var session Session
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	return a.sessions[session.ID]
}

func nativeTestCall(t *testing.T, a *App, task *Task, name string, args any) (string, error) {
	t.Helper()
	body, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	call := ToolCall{}
	call.Function.Name = name
	call.Function.Arguments = string(body)
	return a.executeNativeCapability(context.Background(), call, task)
}

func nativeTestObject(t *testing.T, raw string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("invalid native result: %s (%v)", raw, err)
	}
	return result
}

func TestNativeGoalTodoPlanAndFeedback(t *testing.T) {
	a := testApp(t)
	session := nativeTestSession(t, a)
	task := &Task{ID: "native-run", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Status: "running"}
	a.mu.Lock()
	session.Runs = []*Task{task}
	if err := a.save(session); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()

	if _, err := nativeTestCall(t, a, task, "goal-create", map[string]any{"title": "", "criteria": []string{"有效"}}); err == nil {
		t.Fatal("empty goal title was accepted")
	}
	created, err := nativeTestCall(t, a, task, "goal-create", map[string]any{
		"title": "交付原生能力", "description": "使用现有目标验收存储",
		"deliverables": []string{"可验证的原生实现"}, "criteria": []string{"目标可由用户逐项验收"},
	})
	if err != nil {
		t.Fatal(err)
	}
	goal := nativeTestObject(t, created)["goal"].(map[string]any)
	goalID := goal["id"].(string)
	if goal["runId"] != task.ID || goal["workspaceId"] != a.wsID() {
		t.Fatal(created)
	}
	status, err := nativeTestCall(t, a, task, "goal-status", map[string]any{"goalId": goalID})
	if err != nil || !strings.Contains(status, "goalProjection") && !strings.Contains(status, "accepted") {
		t.Fatal(status, err)
	}
	if _, err = nativeTestCall(t, a, task, "todo-update", map[string]any{"id": goalID, "status": "completed"}); err == nil {
		t.Fatal("model marked a task complete without user acceptance")
	}
	if _, err = nativeTestCall(t, a, task, "todo-update", map[string]any{"id": goalID, "status": "closed"}); err != nil {
		t.Fatal(err)
	}
	listed, err := nativeTestCall(t, a, task, "todo-list", map[string]any{})
	if err != nil || !strings.Contains(listed, goalID) || !strings.Contains(listed, `"closed"`) {
		t.Fatal(listed, err)
	}

	planned, err := nativeTestCall(t, a, task, "plan-make", map[string]any{"explanation": "native test", "steps": []string{"实现", "验证"}})
	if err != nil || !strings.Contains(planned, "in_progress") {
		t.Fatal(planned, err)
	}
	reviewed, err := nativeTestCall(t, a, task, "plan-review", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	review := nativeTestObject(t, reviewed)
	if review["valid"] != true || review["statusProof"] != false {
		t.Fatal(reviewed)
	}

	captured, err := nativeTestCall(t, a, task, "feedback-capture", map[string]any{"category": "suggestion", "content": "以后保留现有验收语义", "context": "native migration"})
	if err != nil {
		t.Fatal(err)
	}
	feedback := nativeTestObject(t, captured)["feedback"].(map[string]any)
	feedbackID := feedback["id"].(string)
	summary, err := nativeTestCall(t, a, task, "feedback-summary", map[string]any{"status": "open"})
	if err != nil || !strings.Contains(summary, feedbackID) {
		t.Fatal(summary, err)
	}
	if _, err = nativeTestCall(t, a, task, "feedback-capture", map[string]any{"action": "resolve", "id": feedbackID, "content": "已纳入原生实现"}); err != nil {
		t.Fatal(err)
	}
	summary, err = nativeTestCall(t, a, task, "feedback-summary", map[string]any{"status": "resolved"})
	if err != nil || !strings.Contains(summary, "已纳入原生实现") {
		t.Fatal(summary, err)
	}

	disk, err := readSessionHistory(SessionPath(a.dataPath, session.ID, "active"), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.Feedback) != 1 || disk.Feedback[0].Status != "resolved" {
		t.Fatalf("native state was not persisted: %+v %+v", disk.Feedback, disk.Plan)
	}
	closedGoal, implementing, validating := false, false, false
	for _, item := range disk.Plan {
		switch {
		case item.Source == "user" && item.Title == "交付原生能力" && item.Status == "closed":
			closedGoal = true
		case item.Title == "实现" && item.Status == "in_progress":
			implementing = true
		case item.Title == "验证" && item.Status == "pending":
			validating = true
		}
	}
	if !closedGoal || !implementing || !validating {
		t.Fatalf("goal projection or plan steps were not persisted: %+v", disk.Plan)
	}
	requireStatus(t, request(a, "POST", "/api/feedback", map[string]any{"runId": task.ID, "rating": "bad", "prompt": "p", "answer": "a"}), 200)
	disk, err = readSessionHistory(SessionPath(a.dataPath, session.ID, "active"), session.ID)
	if err != nil || len(disk.Feedback) != 2 || disk.Feedback[1].Category != "issue" {
		t.Fatalf("legacy rating did not enter native feedback: %+v %v", disk.Feedback, err)
	}
}

func TestNativeEnvironmentGuideNeedsNoPlugin(t *testing.T) {
	a := testApp(t)
	if err := a.workspace.WriteFile("native-note.txt", []byte("PRIVATE BODY"), 0600); err != nil {
		t.Fatal(err)
	}
	guide := a.environmentGuide()
	if !strings.Contains(guide, "native-note.txt") || strings.Contains(guide, "PRIVATE BODY") {
		t.Fatal(guide)
	}
}

func TestNativeCapabilityMigrationAndRetiredBoundaries(t *testing.T) {
	a := testApp(t)
	a.settings.SkillLibraryMigrated = false
	for id := range retiredNativeCapabilityPluginIDs {
		manifest := PluginManifest{ID: id, Name: id, Main: "index.js", Enabled: true}
		if id == "skill" {
			manifest.Settings = map[string]any{"repositories": []any{"legacy/skills"}, "catalogTTLMinutes": float64(90)}
		}
		a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins, manifest)
	}
	a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins, PluginManifest{ID: "ordinary", Name: "ordinary", Main: "index.js", Enabled: true})
	if err := a.migrateNativeCapabilityPlugins(); err != nil {
		t.Fatal(err)
	}
	if len(a.pluginRegistry.Plugins) != 1 || a.pluginRegistry.Plugins[0].ID != "ordinary" {
		t.Fatalf("ordinary plugin was not preserved: %+v", a.pluginRegistry.Plugins)
	}
	if !a.settings.SkillLibraryMigrated || len(a.settings.SkillLibrary.Repositories) != 1 || a.settings.SkillLibrary.Repositories[0] != "legacy/skills" || a.settings.SkillLibrary.CatalogTTLMinutes != 90 {
		t.Fatalf("old skill settings were not migrated: %+v", a.settings.SkillLibrary)
	}
	for id := range retiredNativeCapabilityPluginIDs {
		if !slices.Contains(a.pluginRegistry.RemovedBuiltins, id) {
			t.Fatal("missing removed builtin marker", id)
		}
		requireStatus(t, request(a, "POST", "/api/plugins", map[string]any{"id": id, "name": id, "code": "module.exports={apply(){}};"}), 410)
		requireStatus(t, request(a, "PUT", "/api/plugins/"+id, map[string]bool{"enabled": true}), 410)
		requireStatus(t, request(a, "PUT", "/api/plugins/"+id+"/settings", map[string]any{"settings": map[string]any{}}), 410)
	}
	if err := a.migrateNativeCapabilityPlugins(); err != nil {
		t.Fatal(err)
	}
	if len(a.pluginRegistry.Plugins) != 1 {
		t.Fatal("migration is not idempotent")
	}
}

func TestNativeWorkflowCreatesIndependentRun(t *testing.T) {
	a := testApp(t)
	a.settings.Model = "test"
	session := nativeTestSession(t, a)
	task := &Task{ID: "workflow-parent", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Status: "running"}
	a.mu.Lock()
	session.Runs = []*Task{task}
	if err := a.save(session); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()
	started, err := nativeTestCall(t, a, task, "workflow-start", map[string]any{"task": "验证原生工作流", "phase": "verify", "title": "原生工作流测试"})
	if err != nil {
		t.Fatal(err)
	}
	result := nativeTestObject(t, started)
	workflow := result["workflow"].(map[string]any)
	runID, sessionID := workflow["runId"].(string), workflow["sessionId"].(string)
	if runID == "" || sessionID == "" || sessionID == session.ID || result["completed"] != false {
		t.Fatal(started)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.mu.Lock()
		child := a.sessions[sessionID]
		var run *Task
		if child != nil {
			for _, candidate := range child.Runs {
				if candidate.ID == runID {
					run = candidate
					break
				}
			}
		}
		status := ""
		if run != nil {
			status = run.Status
		}
		a.mu.Unlock()
		if run == nil {
			t.Fatal("independent workflow run missing")
		}
		if status != "running" && status != "pending" || time.Now().After(deadline) {
			if status == "running" || status == "pending" {
				t.Fatal("workflow did not reach a terminal state with the test model configuration")
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	status, err := nativeTestCall(t, a, task, "workflow-status", map[string]any{})
	if err != nil || !strings.Contains(status, runID) || !strings.Contains(status, `"finished":true`) {
		t.Fatal(status, err)
	}
}

func TestNativeSubagentCompatibilityUsesRealRuntime(t *testing.T) {
	a := testApp(t)
	session := nativeTestSession(t, a)
	task := &Task{ID: "subagent-parent", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Status: "running"}
	a.mu.Lock()
	session.Runs = []*Task{task}
	if err := a.save(session); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()
	started, err := nativeTestCall(t, a, task, "subagent-spawn", map[string]any{"task": "检查子代理原生运行入口", "background": true})
	if err != nil {
		t.Fatal(err)
	}
	result := nativeTestObject(t, started)
	childID, _ := result["sessionId"].(string)
	if childID == "" || childID == session.ID {
		t.Fatal(started)
	}
	report, err := nativeTestCall(t, a, task, "subagent-report", map[string]any{"sessionId": childID, "wait": false})
	if err != nil || !strings.Contains(report, childID) {
		t.Fatal(report, err)
	}
	if !strings.Contains(report, "status") {
		t.Fatal(report)
	}
}

func TestNativeToolSurfaceDoesNotRequirePluginBundles(t *testing.T) {
	a := testApp(t)
	encoded, _ := json.Marshal(builtinTools)
	for _, name := range []string{"goal-create", "goal-status", "todo-list", "todo-update", "plan-make", "plan-review", "feedback-capture", "feedback-summary", "subagent-spawn", "subagent-report", "workflow-start", "workflow-status", "skill_library"} {
		if !strings.Contains(string(encoded), `"`+name+`"`) {
			t.Fatal("native tool missing", name)
		}
	}
	assistant, _ := json.Marshal(a.assistantAgentTools(false))
	if !strings.Contains(string(assistant), `"skill_library"`) {
		t.Fatal("assistant native skill tool missing")
	}
}

func TestNativeSettingsValidation(t *testing.T) {
	a := testApp(t)
	w := request(a, "PUT", "/api/settings", map[string]any{"skillLibrary": map[string]any{"repositories": []string{"openai/skills"}, "catalogTTLMinutes": 75}})
	requireStatus(t, w, 200)
	config := request(a, "GET", "/api/config", nil)
	requireStatus(t, config, 200)
	var public struct {
		SkillLibrary SkillLibrarySettings `json:"skillLibrary"`
	}
	if err := json.Unmarshal(config.Body.Bytes(), &public); err != nil || public.SkillLibrary.CatalogTTLMinutes != 75 {
		t.Fatalf("native skill settings missing from config: %s %v", config.Body.String(), err)
	}
	if a.settings.SkillLibrary.CatalogTTLMinutes != 75 || len(a.settings.SkillLibrary.Repositories) != 1 {
		t.Fatal(a.settings.SkillLibrary)
	}
	w = request(a, "PUT", "/api/settings", map[string]any{"skillLibrary": map[string]any{"repositories": []string{"bad repo"}, "catalogTTLMinutes": 75}})
	requireStatus(t, w, 400)
	if _, err := os.Stat(SettingsPath(a.dataPath)); err != nil {
		t.Fatal(err)
	}
}
