package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeclarativePermissionDenyPriorityAndSources(t *testing.T) {
	now := time.Now()
	task := &Task{WorkspaceID: "ws-one"}
	rules := []DeclarativeRule{
		{ID: "managed-allow", Decision: "allow", Tool: "read_file", Source: "managed", Paths: []string{"src/**"}},
		{ID: "project-allow", Decision: "allow", Tool: "read_file", Source: "project", Paths: []string{"src/**"}},
		{ID: "user-deny", Decision: "deny", Tool: "read_file", Source: "user", Paths: []string{"src/private/**"}},
	}
	match, ok := selectDeclarativeRule(rules, task, "read_file", map[string]any{"path": "src/private/key.txt"}, now)
	if !ok || match.Rule.ID != "user-deny" {
		t.Fatalf("deny did not override higher-source allow: %+v", match)
	}
	match, ok = selectDeclarativeRule(rules, task, "read_file", map[string]any{"path": "src/public/main.go"}, now)
	if !ok || match.Rule.ID != "managed-allow" {
		t.Fatalf("managed source did not win without deny: %+v", match)
	}
	match, ok = selectDeclarativeRule(rules, task, "read_file", map[string]any{"path": "src/public/main.go"}, now)
	_ = match
	_ = ok
	if permissionGlobMatch("src/**", "../secret") || !permissionGlobMatch("src/**", "src/a/b/c.go") || permissionGlobMatch("src/*.go", "src/a/b.go") {
		t.Fatal("file glob boundary mismatch")
	}
	expired := []DeclarativeRule{{ID: "expired", Decision: "deny", Tool: "read_file", Source: "managed", ExpiresAt: now.Add(-time.Minute).Format(time.RFC3339)}}
	if _, ok := selectDeclarativeRule(expired, task, "read_file", map[string]any{"path": "src/private/key.txt"}, now); ok {
		t.Fatal("expired rule still matched")
	}
}

func TestDeclarativePermissionRejectsBroadAllow(t *testing.T) {
	file := declarativePermissionFile{Version: 1, Rules: []DeclarativeRule{{ID: "broad", Decision: "allow", Tool: "run_shell"}}}
	if err := validateDeclarativePermissionFile(file, "user"); err == nil {
		t.Fatal("broad shell allow was accepted")
	}
	file.Rules[0] = DeclarativeRule{ID: "compound", Decision: "allow", Tool: "run_shell", Commands: []string{"git status && rm -rf build"}}
	if err := validateDeclarativePermissionFile(file, "user"); err == nil {
		t.Fatal("compound command prefix was accepted")
	}
	file.Rules[0] = DeclarativeRule{ID: "write", Decision: "allow", Tool: "write_file"}
	if err := validateDeclarativePermissionFile(file, "user"); err == nil {
		t.Fatal("unbounded write allow was accepted")
	}
}

func TestDeclarativeDenyBlocksReadAsTypedToolFailure(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode, task.WorkspaceID = "local", a.wsID()
	task.ProjectPermissionRules = []DeclarativeRule{{ID: "deny-secret", Decision: "deny", Tool: "read_file", Paths: []string{"secret.txt"}, Source: "project"}}
	if err := a.workspace.WriteFile("secret.txt", []byte("DO_NOT_RETURN"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := a.executeToolResult(context.Background(), testToolCall("read_file", `{"path":"secret.txt"}`), task, map[string]Change{})
	if result.OK || result.Status != ToolResultError || result.ErrorCode != "PERMISSION_DENIED" || strings.Contains(result.Content, "DO_NOT_RETURN") || !strings.Contains(result.Content, "deny-secret") {
		t.Fatalf("deny did not fail closed: %+v", result)
	}
}

func TestDeclarativeShellAllowAndCompoundDowngrade(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	task.WorkspaceMode, task.WorkspaceID = "local", a.wsID()
	task.ProjectPermissionRules = []DeclarativeRule{{ID: "allow-go-version", Decision: "allow", Tool: "run_shell", Commands: []string{"go version"}, Source: "project"}}
	output, ok := a.approvedShell(context.Background(), task, "go version", 30*time.Second)
	if !ok || !strings.Contains(output, "go version") {
		t.Fatalf("restricted prefix allow did not execute: ok=%t output=%s", ok, output)
	}
	rule, err := a.evaluateDeclarativePermission(task, "compound", "run_shell", map[string]any{"command": "go version && printf COMPOUND_SHOULD_NOT_AUTO_RUN"})
	if err != nil || rule.Decision != "ask" {
		t.Fatalf("compound command did not downgrade allow to ask: rule=%+v err=%v", rule, err)
	}
	task.ProjectPermissionRules[0].Decision = "deny"
	output, ok = a.approvedShell(context.Background(), task, "go version && printf COMPOUND_SHOULD_NOT_AUTO_RUN", time.Second)
	if ok || strings.Contains(output, "COMPOUND_SHOULD_NOT_AUTO_RUN") {
		t.Fatalf("compound command bypassed deny: ok=%t output=%s", ok, output)
	}
}

func TestDeclarativeFileAllowUsesGuardedApply(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "declarative-files", Status: "awaiting_approval", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: "local",
		Files:                  []Change{{Path: "declarative.txt", Content: "approved"}},
		ProjectPermissionRules: []DeclarativeRule{{ID: "allow-file", Decision: "allow", Tool: "write_file", Paths: []string{"declarative.txt"}, Source: "project"}}}
	session := &Session{ID: "declarative-session", Runs: []*Task{task}}
	a.sessions[session.ID] = session
	if !a.applyDeclarativeFiles(task) {
		t.Fatal("declarative file allow was not handled")
	}
	if !task.Applied || task.Status != "completed" {
		t.Fatalf("declarative file allow did not apply: status=%q state=%q error=%q", task.Status, task.ApprovalState, task.Error)
	}
	content, err := os.ReadFile(filepath.Join(a.workPath, "declarative.txt"))
	if err != nil || string(content) != "approved" {
		t.Fatalf("unexpected applied content %q: %v", content, err)
	}
	if len(task.ApprovalReviews) == 0 || task.ApprovalReviews[len(task.ApprovalReviews)-1].Source != "declarative" {
		t.Fatalf("missing declarative approval receipt: %+v", task.ApprovalReviews)
	}
}

func TestDeclarativePermissionAPIRevisionAndExpiry(t *testing.T) {
	a := testApp(t)
	body := `{"version":1,"revision":0,"rules":[{"id":"read-docs","decision":"allow","tool":"read_file","paths":["docs/**"]}]}`
	r := httptest.NewRequest(http.MethodPut, "/api/permissions", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.declarativePermissionsAPI(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT permissions: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	a.declarativePermissionsAPI(w, httptest.NewRequest(http.MethodPut, "/api/permissions", strings.NewReader(body)))
	if w.Code != http.StatusConflict {
		t.Fatalf("stale revision was accepted: %d %s", w.Code, w.Body.String())
	}
	stored, err := os.ReadFile(filepath.Join(a.dataPath, "config", "permissions.json"))
	if err != nil || !json.Valid(stored) {
		t.Fatalf("permission file not persisted atomically: %v %s", err, stored)
	}
	w = httptest.NewRecorder()
	a.declarativePermissionsAPI(w, httptest.NewRequest(http.MethodGet, "/api/permissions", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"source":"user"`) {
		t.Fatalf("GET permissions: %d %s", w.Code, w.Body.String())
	}
}
