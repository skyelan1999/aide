package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newFileApplyFollowupFixture(a *App, mode string) (*Session, *Task) {
	task := &Task{ID: "source-run", Mode: "chat", Model: "test", Prompt: "Create saved.txt and verify it; draft a report if needed.",
		Status: "awaiting_approval", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(),
		Files:      []Change{{Path: "saved.txt", Content: "verified bytes"}},
		AutoReview: mode == sessionApprovalAssistedAuto,
	}
	s := &Session{ID: "apply-followup", ApprovalMode: mode, Runs: []*Task{task},
		Messages: []Message{{Role: "user", Content: task.Prompt, SourceRunID: task.ID}}}
	a.sessions[s.ID] = s
	return s, task
}

func TestFileApplyFollowupToolsIncludeScopedDependencyRecovery(t *testing.T) {
	contains := func(tools []string, wanted string) bool {
		for _, tool := range tools {
			if tool == wanted {
				return true
			}
		}
		return false
	}
	if tools := fileApplyFollowupTools(&Task{}); !contains(tools, "install_python_dependencies") || !contains(tools, "submit_file_proposals") {
		t.Fatal("unrestricted follow-up lost dependency recovery or file handoff")
	}
	parent := &Task{AgentToolsSet: true, AgentTools: []string{"read_file", "install_python_dependencies"}}
	tools := fileApplyFollowupTools(parent)
	if !contains(tools, "read_file") || !contains(tools, "install_python_dependencies") || contains(tools, "run_shell") {
		t.Fatalf("follow-up did not preserve the parent tool scope: %v", tools)
	}
	parent.AgentTools = []string{"read_file", "run_shell"}
	if tools := fileApplyFollowupTools(parent); contains(tools, "install_python_dependencies") {
		t.Fatalf("follow-up expanded the parent tool scope: %v", tools)
	}
}

func TestFileApplyFollowupUsesScopedPPReader(t *testing.T) {
	contains := func(tools []string, wanted string) bool {
		for _, tool := range tools {
			if tool == wanted {
				return true
			}
		}
		return false
	}
	parent := &Task{
		Files:    []Change{{Path: "云端验收.pp", Source: "pp-write", Applied: true}},
		ToolUses: []ToolUse{{Tool: "pp_update"}},
	}
	tools := fileApplyFollowupTools(parent)
	if !contains(tools, "pp_open") || !contains(tools, "route_plugins") || contains(tools, "pp_update") {
		t.Fatalf("expected only project read access in follow-up: %v", tools)
	}
	parent.AgentToolsSet, parent.AgentTools = true, []string{"read_file", "route_plugins"}
	if tools := fileApplyFollowupTools(parent); contains(tools, "pp_open") {
		t.Fatalf("follow-up expanded the parent tool scope: %v", tools)
	}
	parent.AgentToolsSet = false
	parent.Files[0].Applied = false
	if tools := fileApplyFollowupTools(parent); contains(tools, "pp_open") {
		t.Fatalf("unapplied proposal exposed project tools: %v", tools)
	}
	parent.Files[0].Applied = true
	parent.ToolUses = nil
	if tools := fileApplyFollowupTools(parent); contains(tools, "pp_open") {
		t.Fatalf("unrelated file exposed project tools: %v", tools)
	}
}

func waitFileApplyFollowup(t *testing.T, a *App, session *Session, wanted string) *Task {
	t.Helper()
	return waitFileApplyFollowupWithin(t, a, session, wanted, 5*time.Second)
}

func waitFileApplyFollowupWithin(t *testing.T, a *App, session *Session, wanted string, timeout time.Duration) *Task {
	t.Helper()
	for end := time.Now().Add(timeout); time.Now().Before(end); {
		a.mu.Lock()
		if len(session.Runs) >= 2 {
			run := session.Runs[1]
			// Full-auto can apply the child proposal before a 10ms poll observes the
			// transient awaiting_approval state. The applied terminal state proves
			// the same follow-up ran, so accept it instead of requiring that window.
			applied := run.Status == "completed" && run.Applied && len(run.Files) == 1 && run.Files[0].Applied
			if run.Status == wanted || applied {
				out := *run
				a.mu.Unlock()
				return &out
			}
		}
		a.mu.Unlock()
		time.Sleep(time.Millisecond * 10)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var stat []string
	for _, run := range session.Runs {
		stat = append(stat, run.Status+":"+run.Error)
	}
	t.Fatalf("missing continuation status %s: %v", wanted, stat)
	return nil
}

func TestFileApplyFollowupReadsSavedBytesAndAutoAppliesUnderFullAuto(t *testing.T) {
	a := testApp(t)
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) {
			return "", []ToolCall{readCall("read_file", `{"path":"saved.txt"}`)}
		},
		func() (string, []ToolCall) {
			call := readCall("write_file", `{"path":"report.txt","content":"new reviewable proposal"}`)
			call.ID = "call-2"
			return "", []ToolCall{call}
		},
		func() (string, []ToolCall) { return "Saved file verified; proposed a report.", nil },
		func() (string, []ToolCall) { return "Report applied; original task complete.", nil },
	})
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s, task := newFileApplyFollowupFixture(a, sessionApprovalFullAuto)
	a.reviewPendingFiles(context.Background(), task)
	child := waitFileApplyFollowup(t, a, s, "awaiting_approval")
	if child.FileAppliedFrom != task.ID || child.AutoReview || len(child.Files) != 1 ||
		child.Files[0].Path != "report.txt" {
		t.Fatalf("unsafe follow-up result: %+v", child)
	}
	if b, err := os.ReadFile(filepath.Join(a.workPath, "saved.txt")); err != nil || string(b) != "verified bytes" {
		t.Fatalf("original patch not applied: %q %v", b, err)
	}
	// 全部通过模式下，续接 run 自己产生的新提案同样走自动应用，不再等人工点按。
	applied := false
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		a.mu.Lock()
		cur := a.sessionLocked(s.ID).Runs[1]
		applied = cur.Applied && len(cur.Files) == 1 && cur.Files[0].Applied
		a.mu.Unlock()
		if applied {
			break
		}
	}
	if !applied {
		a.mu.Lock()
		cur := a.sessionLocked(s.ID).Runs[1]
		state := cur.Status + " | " + cur.ApprovalState + " | " + cur.Error
		a.mu.Unlock()
		t.Fatalf("follow-up proposal was not auto-applied under full auto: %s", state)
	}
	if b, err := os.ReadFile(filepath.Join(a.workPath, "report.txt")); err != nil || string(b) != "new reviewable proposal" {
		t.Fatalf("unexpected report content: %q %v", b, err)
	}
	foundReceipt, foundRead := false, false
	for _, messages := range provider.snapshotRequests() {
		for _, m := range messages {
			if m.Role == "user" && strings.Contains(m.Content, "approved_files_applied_and_verified") &&
				strings.Contains(m.Content, hash([]byte("verified bytes"))) && strings.Contains(m.Content, "saved.txt") && !strings.Contains(m.Content, "verified bytes") {
				foundReceipt = true
			}
			if m.Role == "tool" && strings.Contains(m.Content, "verified bytes") {
				foundRead = true
			}
		}
	}
	if !foundReceipt || !foundRead {
		t.Fatalf("model did not receive separate apply receipt and tool read: receipt=%v read=%v", foundReceipt, foundRead)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		a.mu.Lock()
		done := len(s.Runs) == 3 && s.Runs[2].Status == "completed"
		a.mu.Unlock()
		if done {
			break
		}
	}
	a.startFileApplyFollowup(s.ID, task.ID) // duplicated signal must never dispatch again
	a.mu.Lock()
	if len(s.Runs) != 3 || s.Runs[2].Status != "completed" || task.FileApplyFollowupID != child.ID || task.Status != "completed" {
		count := len(s.Runs)
		a.mu.Unlock()
		t.Fatalf("follow-up was duplicated or changed source status: %d", count)
	}
	foundSystem := false
	for _, step := range task.Steps {
		if step.Name == "file_application_receipt" && strings.Contains(step.Content, "读回一致") {
			foundSystem = true
		}
	}
	a.mu.Unlock()
	if !foundSystem {
		t.Fatal("full-auto missing verified system receipt")
	}
	modelRequests := len(provider.snapshotRequests())
	a.Close()
	restarted, err := New(a.workPath, a.reference.Name(), a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	restarted.startFileApplyFollowup(s.ID, task.ID)
	restarted.mu.Lock()
	restored := restarted.sessionLocked(s.ID)
	count, linked := len(restored.Runs), restored.Runs[0].FileApplyFollowupID
	restarted.mu.Unlock()
	if count != 3 || linked != child.ID || len(provider.snapshotRequests()) != modelRequests {
		t.Fatal("persisted reservation did not survive restart")
	}
}

func TestFileApplyFollowupChainsWithoutLosingGoalOrProfile(t *testing.T) {
	a := testApp(t)
	requireStatus(t, request(a, "PUT", "/api/profiles", map[string]any{
		"strategy": "manual", "activeProfile": "long",
		"profiles": []any{map[string]any{"id": "long", "name": "Long", "params": map[string]any{"max_tokens": 16384}}},
	}), http.StatusOK)
	var requests atomic.Int32
	var wrongBudget atomic.Bool
	var sawChainedContext atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages  []Message `json:"messages"`
			Tools     []any     `json:"tools"`
			MaxTokens int       `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if len(in.Tools) == 0 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "主题"}}}})
			return
		}
		if in.MaxTokens != 16384 {
			wrongBudget.Store(true)
		}
		for _, message := range in.Messages {
			if message.Role == "user" && strings.Contains(message.Content, "approved_files_applied_and_verified") &&
				strings.Contains(message.Content, "SECOND_PROPOSAL_DONE") &&
				strings.Contains(message.Content, "Create saved.txt and verify it; draft a report if needed.") {
				sawChainedContext.Store(true)
			}
		}
		out := Message{Role: "assistant"}
		switch requests.Add(1) {
		case 1:
			out.ToolCalls = []ToolCall{readCall("write_file", `{"path":"second.txt","content":"second"}`)}
		case 2:
			out.Content = "SECOND_PROPOSAL_DONE"
		case 3:
			out.ToolCalls = []ToolCall{readCall("write_file", `{"path":"third.txt","content":"third"}`)}
		case 4:
			out.Content = "THIRD_PROPOSAL_DONE"
		default:
			out.Content = "ALL_DONE"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": out}}})
	}))
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalFullAuto)
	parent.Strategy, parent.Profile, parent.TokenBudget = "manual", "long", 50000
	parent.PythonVenvDir = ".cache/aide/venv"
	parent.PythonDependencyDir = ".cache/aide/python-deps"
	a.reviewPendingFiles(context.Background(), parent)
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		a.mu.Lock()
		done := len(s.Runs) == 4 && s.Runs[3].Status == "completed"
		a.mu.Unlock()
		if done {
			break
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(s.Runs) != 4 || s.Runs[1].Status != "completed" || s.Runs[2].Status != "completed" || s.Runs[3].Status != "completed" || requests.Load() != 5 {
		states := []string{}
		for _, run := range s.Runs {
			states = append(states, run.ID+" status="+run.Status+" applied="+fmt.Sprint(run.Applied)+" from="+run.FileAppliedFrom+" followup="+run.FileApplyFollowupID+" files="+fmt.Sprint(len(run.Files))+" tools="+fmt.Sprint(len(run.ToolUses))+" error="+run.Error)
		}
		t.Fatalf("apply chain did not finish: states=%v requests=%d", states, requests.Load())
	}
	second, third := s.Runs[1], s.Runs[2]
	if second.FileAppliedFrom != parent.ID || third.FileAppliedFrom != second.ID ||
		parent.FileApplyFollowupID != second.ID || second.FileApplyFollowupID != third.ID ||
		third.Profile != "long" || third.TokenBudget != parent.TokenBudget ||
		second.PythonVenvDir != parent.PythonVenvDir || third.PythonVenvDir != parent.PythonVenvDir ||
		second.PythonDependencyDir != parent.PythonDependencyDir || third.PythonDependencyDir != parent.PythonDependencyDir || wrongBudget.Load() {
		t.Fatalf("broken chain or profile inheritance: second=%+v third=%+v wrongBudget=%v", second, third, wrongBudget.Load())
	}
	if !sawChainedContext.Load() || fileApplyParent(s, third) != parent {
		t.Fatalf("chained follow-up lost its original goal or verified root: context=%v", sawChainedContext.Load())
	}
	for path, want := range map[string]string{"saved.txt": "verified bytes", "second.txt": "second", "third.txt": "third"} {
		if content, err := os.ReadFile(filepath.Join(a.workPath, path)); err != nil || string(content) != want {
			t.Fatalf("applied file %s = %q, %v", path, content, err)
		}
	}
	second.FileAppliedFrom = "tampered-parent"
	if fileApplyParent(s, third) != nil {
		t.Fatal("broken intermediate handoff inherited the root authorization")
	}
}

func TestFileApplyFollowupDoesNotRunForDeniedStaleFailedOrManualApply(t *testing.T) {
	for _, scenario := range []string{"denied", "stale", "failed", "readback changed", "stopped before follow-up", "newer run active", "switched to assisted reject", "switched to reject all"} {
		t.Run(scenario, func(t *testing.T) {
			a := testApp(t)
			var requests atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"deny","risk":"high","withinWorkspace":true,"authorized":false,"reason":"fixture rejects"}`}}}})
			}))
			defer provider.Close()
			a.settings.BaseURL, a.settings.Model = provider.URL, "test"
			mode := sessionApprovalFullAuto
			if scenario == "denied" {
				mode = sessionApprovalAssistedAuto
			}
			s, task := newFileApplyFollowupFixture(a, mode)
			apply := func(code int) {
				requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), code)
			}
			switch scenario {
			case "denied":
				a.reviewPendingFiles(context.Background(), task)
			case "stale":
				if err := os.WriteFile(filepath.Join(a.workPath, "saved.txt"), []byte("someone else's file"), 0644); err != nil {
					t.Fatal(err)
				}
				apply(409)
			case "failed":
				a.settings.SandboxMode = "read-only"
				apply(403)
			case "newer run active":
				if err := os.WriteFile(filepath.Join(a.workPath, "saved.txt"), []byte(task.Files[0].Content), 0644); err != nil {
					t.Fatal(err)
				}
				task.Applied, task.Files[0].Applied, task.Status = true, true, "completed"
				s.Runs = append(s.Runs, &Task{ID: "newer", Status: "running"})
				a.startFileApplyFollowup(s.ID, task.ID)
			case "switched to assisted reject", "switched to reject all":
				if err := os.WriteFile(filepath.Join(a.workPath, "saved.txt"), []byte(task.Files[0].Content), 0644); err != nil {
					t.Fatal(err)
				}
				task.Applied, task.Files[0].Applied, task.Status = true, true, "completed"
				s.ApprovalMode = sessionApprovalAssistedReject
				if scenario == "switched to reject all" {
					s.ApprovalMode = sessionApprovalRejectAll
				}
				a.startFileApplyFollowup(s.ID, task.ID)
			case "stopped before follow-up":
				if err := os.WriteFile(filepath.Join(a.workPath, "saved.txt"), []byte(task.Files[0].Content), 0644); err != nil {
					t.Fatal(err)
				}
				task.Applied, task.Files[0].Applied, task.Status, task.StopRequested = true, true, "completed", true
				a.startFileApplyFollowup(s.ID, task.ID)
			case "readback changed":
				if err := os.WriteFile(filepath.Join(a.workPath, "saved.txt"), []byte("different after application"), 0644); err != nil {
					t.Fatal(err)
				}
				task.Applied, task.Files[0].Applied, task.Status = true, true, "completed"
				a.startFileApplyFollowup(s.ID, task.ID)
			}
			a.Close() // drain registered continuations before observing effects.
			expected := int32(0)
			if scenario == "denied" {
				expected = 1
			}
			wantRuns := 1
			if scenario == "newer run active" {
				wantRuns = 2
			}
			if requests.Load() != expected || len(s.Runs) != wantRuns {
				t.Fatalf("unexpected model follow-up/review: requests=%d runs=%d", requests.Load(), len(s.Runs))
			}
			if scenario == "denied" || scenario == "failed" {
				if _, err := os.Stat(filepath.Join(a.workPath, "saved.txt")); !os.IsNotExist(err) {
					t.Fatalf("wrote after denied/failed: %v", err)
				}
			}
		})
	}
}

func TestFileApplyFollowupAssistedApprovalDoesNotCarryOverToTestCommand(t *testing.T) {
	a := testApp(t)
	var reviewerRequests, continuationRequests, commandReviews atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []Message `json:"messages"`
			Tools    []any     `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		var out Message
		out.Role = "assistant"
		if len(in.Tools) == 0 {
			isReview := false
			for _, m := range in.Messages {
				if m.Role == "system" && strings.Contains(m.Content, "本次待审对象是 files 提案") {
					isReview = true
				}
			}
			if isReview {
				reviewerRequests.Add(1)
				out.Content = `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"exact authorized file"}`
			} else {
				if strings.Contains(in.Messages[0].Content, "独立的操作审批员") {
					commandReviews.Add(1)
					if !strings.Contains(in.Messages[1].Content, "Create saved.txt") {
						t.Error("missing original authorization")
					}
					out.Content = `{"decision":"manual","risk":"high","authorized":false,"reason":"outside task"}`
				} else {
					out.Content = "Fixture subject"
				}
			}
		} else {
			switch continuationRequests.Add(1) {
			case 1:
				found := false
				for _, m := range in.Messages {
					if strings.Contains(m.Content, "approved_files_applied_and_verified") {
						found = true
					}
				}
				if !found {
					t.Error("missing verified application result after assisted approval")
				}
				out.ToolCalls = []ToolCall{readCall("run_shell", `{"command":"touch unauthorized.txt"}`)}
			default:
				out.Content = "File was saved; the additional shell operation was declined."
			}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": out}}})
	}))
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s, original := newFileApplyFollowupFixture(a, sessionApprovalAssistedAuto)
	a.reviewPendingFiles(context.Background(), original)
	child := waitFileApplyFollowup(t, a, s, "completed")
	if !child.AutoReview || continuationRequests.Load() < 2 || reviewerRequests.Load() != 1 || commandReviews.Load() != 1 {
		t.Fatalf("fresh reviews: files %d commands %d", reviewerRequests.Load(), commandReviews.Load())
	}
	if _, err := os.Stat(filepath.Join(a.workPath, "unauthorized.txt")); !os.IsNotExist(err) {
		t.Fatalf("declined command wrote: %v", err)
	}
}

func TestFollowupPythonExecutesOnlyReviewedBytes(t *testing.T) {
	a := testApp(t)
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalAssistedAuto)
	root := &Task{ID: "root", Applied: true, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev}
	parent.FileAppliedFrom = root.ID
	s.Runs = append([]*Task{root}, s.Runs...)
	script := "import os, sys\nif sys.argv[1] == 'isolated':\n assert os.getcwd() not in sys.path and os.path.abspath('runtime') not in sys.path\nprint(__name__, sys.argv[1])\n"
	f := Change{Path: "job.py", Content: script, Applied: true}
	parent.Applied, parent.Files, parent.FileApplyFollowupID = true, []Change{f}, "child"
	child := &Task{ID: "child", FileAppliedFrom: parent.ID, AutoReview: true, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev}
	s.Runs = append(s.Runs, child)
	filename := filepath.Join(a.workPath, "job.py")
	if err := os.WriteFile(filename, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	e, cmd := a.followupScriptLocked(child, "python3 job.py ok")
	if e == nil || e.Source != script || e.SHA256 != hash([]byte(script)) {
		t.Fatal("missing approval evidence")
	}
	originalCommand := "python3 job.py ok"
	if err := shellSandboxPolicy("workspace-write", originalCommand, false, false); err != nil {
		t.Fatalf("approved original command rejected: %v", err)
	}
	if err := shellSandboxPolicy("workspace-write", cmd, false, false); err == nil {
		t.Fatal("test requires the raw internal loader to trip the shell exec guard")
	}
	policyCtx := withShellPolicyTranslation(context.Background(), originalCommand, cmd)
	if got := shellPolicyCommand(policyCtx, cmd); got != originalCommand {
		t.Fatalf("approved translation lost original policy command: %q", got)
	}
	if err := shellSandboxPolicy("workspace-write", shellPolicyCommand(policyCtx, cmd), false, false); err != nil {
		t.Fatalf("translated approved command rejected: %v", err)
	}
	mismatched := cmd + " && pwd"
	if got := shellPolicyCommand(policyCtx, mismatched); got != mismatched {
		t.Fatal("policy translation was reused for a different command")
	}
	if err := shellSandboxPolicy("workspace-write", shellPolicyCommand(policyCtx, mismatched), false, false); err == nil {
		t.Fatal("mismatched command bypassed the shell exec guard")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("requires python3")
	}
	run := func() (string, error) {
		c := exec.Command("sh", "-c", cmd)
		c.Dir = a.workPath
		b, e := c.CombinedOutput()
		return string(b), e
	}
	if out, err := run(); err != nil || strings.TrimSpace(out) != "__main__ ok" {
		t.Fatalf("approved: %s %v", out, err)
	}
	isolated, checked := a.followupScriptLocked(child, "PYTHONPATH=runtime python3 -I -B job.py isolated")
	if isolated == nil || !isolated.IsolatedImports {
		t.Fatal("missing isolated-import evidence")
	}
	check := exec.Command("sh", "-c", checked)
	check.Dir = a.workPath
	if out, err := check.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "__main__ isolated" {
		t.Fatalf("isolated: %s %v", out, err)
	}
	parent.AgentRoot = a.snapshotAgentRootLocked()
	child.AgentRoot = parent.AgentRoot
	for _, from := range []string{parent.ID, ""} {
		if from == "" {
			child.WorkspaceRev++
		}
		child.FileAppliedFrom = from
		ev, checked := a.followupScriptLocked(child, "PYTHONPATH=runtime python3 -B job.py ok")
		if ev == nil || ev.SHA256 != e.SHA256 || !strings.HasPrefix(checked, "PYTHONPATH=runtime python3 -B -I -c ") {
			t.Fatal("missing pinned bytecode-disabled invocation")
		}
	}
	if err := os.WriteFile(filename, []byte("print('replacement')"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil || !strings.Contains(out, "reviewed script changed") {
		t.Fatalf("changed: %s %v", out, err)
	}
	for _, raw := range []string{"python3 job.py ok", "python3 job.py && pwd", "cd ../elsewhere && python3 job.py", "python3 /etc/job.py"} {
		if e, c := a.followupScriptLocked(child, raw); e != nil || c != raw {
			t.Errorf("unexpected evidence for %s", raw)
		}
	}
}

func TestFollowupNodeLargeHTMLReview(t *testing.T) {
	a := testApp(t)
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalAssistedAuto)
	const script = "const path = require('path'); const page = path.join(__dirname, 'workbench.html'); console.log('verified')"
	const raw = "node test.js"
	parent.Applied, parent.FileApplyFollowupID = true, "child"
	parent.Files = []Change{{Path: "test.js", Content: script, Applied: true}}
	child := &Task{ID: "child", FileAppliedFrom: parent.ID, AutoReview: true, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev}
	s.Runs = append(s.Runs, child)
	put := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put("test.js", script)
	const name = "workbench.html"
	const tail = "<script>console.log('工作台')</script>"
	_, nodeErr := exec.LookPath("node")
	for _, size := range []int{37863, 64000, 64001} {
		body := strings.Repeat(" ", size-len(tail)) + tail
		put(name, body)
		a.rememberWorkspaceReadRange(child, name, hash([]byte(body)), []byte(body), 1, 0, 1, int64(size))
		e, cmd := a.followupScriptLocked(child, raw)
		if e == nil {
			t.Fatal("missing test entry")
		}
		if size > 64000 {
			if len(e.Related) != 0 {
				t.Fatal("oversized HTML was included in evidence")
			}
			continue
		}
		if len(e.Related) != 1 || e.Related[0].Source != body || !strings.Contains(cmd, hash([]byte(body))) {
			t.Fatalf("missing complete page evidence for %d bytes", size)
		}
		if nodeErr != nil {
			continue
		}
		run := func() (string, error) {
			c := exec.Command("sh", "-c", cmd)
			c.Dir = a.workPath
			out, err := c.CombinedOutput()
			return string(out), err
		}
		if out, err := run(); err != nil || strings.TrimSpace(out) != "verified" {
			t.Fatalf("valid page rejected: %s %v", out, err)
		}
		put(name, body+"x")
		if out, err := run(); err == nil || !strings.Contains(out, "reviewed script changed") {
			t.Fatal("appended bytes escaped the execution-time check")
		}
	}
}

func TestFollowupNodeNewReadAfterEarlierApplication(t *testing.T) {
	a := testApp(t)
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalAssistedAuto)
	parent.Applied = true
	parent.Files = []Change{{Path: "check.js", Content: "console.log('old')", Applied: true}}
	task := &Task{ID: "fresh", AutoReview: true, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev}
	s.Runs = append(s.Runs, task)
	put := func(name, content string, size int, read bool) {
		t.Helper()
		b := []byte(content + strings.Repeat(" ", size-len(content)))
		if err := os.WriteFile(filepath.Join(a.workPath, name), b, 0644); err != nil {
			t.Fatal(err)
		}
		if read {
			a.rememberWorkspaceRead(task, name, b)
		}
	}
	const raw = "node check.js"
	const entry = "require('./a.js');require('./b.js');require('./c.js');path.join(__dirname,'page.html')"
	missing := func() {
		t.Helper()
		if e, cmd := a.followupScriptLocked(task, raw); e != nil || cmd != raw {
			t.Fatal("used a stale read or replaced a handoff")
		}
	}
	put("check.js", entry, len(entry), false)
	missing()
	put("check.js", entry, len(entry), true)
	put("a.js", "require('./engine.js')", 12220, true)
	put("b.js", "require('./engine.js')", 10074, true)
	put("c.js", "", 26481, true)
	put("page.html", "<main>test</main>", 38021, true)
	put("engine.js", "", 16365, true)
	e, cmd := a.followupScriptLocked(task, raw)
	if e == nil || e.Source != entry || !strings.Contains(cmd, hash([]byte(entry))) || len(e.Related) != 5 {
		t.Fatal("expected the fresh script, all four modules and the HTML page")
	}
	for _, dep := range e.Related {
		if !strings.Contains(cmd, hash([]byte(dep.Source))) {
			t.Fatal("unbound dependency", dep.Path)
		}
	}
	put("engine.js", "", 16762, true) // JS total is one byte over 64 KiB.
	if e, _ := a.followupScriptLocked(task, raw); e == nil || len(e.Related) != 4 || e.Related[3].Path != "page.html" {
		t.Fatal("module cap must remain independent of page evidence")
	}
	task.FileAppliedFrom = parent.ID
	missing()
	task.FileAppliedFrom = ""
	put("check.js", "console.log('drift')", len(entry), false)
	missing()
}

func TestFollowupNodeExecutesOnlyReviewedBytes(t *testing.T) {
	a := testApp(t)
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalAssistedAuto)
	const script = "const path = require('path'); const page = path.join(__dirname, '..', 'page.html'); console.log(require('./helper.cjs'), require.main === module, process.argv[2])"
	parent.Applied, parent.FileApplyFollowupID = true, "child"
	parent.Files = []Change{{Path: "tests/check.js", Content: script, Applied: true}}
	child := &Task{ID: "child", FileAppliedFrom: parent.ID, AutoReview: true, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev}
	s.Runs = append(s.Runs, child)
	dir := filepath.Join(a.workPath, "tests")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "check.js")
	if err := os.WriteFile(filename, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "helper.cjs"), []byte("module.exports = 'local'"), 0644); err != nil {
		t.Fatal(err)
	}
	const page = "<script>document.title = 'test'</script>"
	pageFile := filepath.Join(a.workPath, "page.html")
	if err := os.WriteFile(pageFile, []byte(page), 0644); err != nil {
		t.Fatal(err)
	}
	a.rememberWorkspaceRead(child, "page.html", []byte(page))
	a.rememberWorkspaceRead(child, "unrelated.html", []byte("unrelated"))
	const raw = "cd tests && node check.js ok"
	evidence, checked := a.followupScriptLocked(child, raw)
	if evidence == nil || evidence.Path != "tests/check.js" || evidence.Source != script || evidence.SHA256 != hash([]byte(script)) {
		t.Fatal("missing Node approval evidence")
	}
	if len(evidence.Related) != 1 || evidence.Related[0].Path != "page.html" || evidence.Related[0].Source != page {
		t.Fatal("expected only the previously read page")
	}
	for _, unsupported := range []string{"node --require x tests/check.js", "node tests/check.js && pwd", "node ../tests/check.js", "node /tests/check.js"} {
		if e, cmd := a.followupScriptLocked(child, unsupported); e != nil || cmd != unsupported {
			t.Errorf("unexpected evidence for %s", unsupported)
		}
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node")
	}
	run := func() (string, error) {
		c := exec.Command("sh", "-c", checked)
		c.Dir = a.workPath
		b, err := c.CombinedOutput()
		return string(b), err
	}
	if out, err := run(); err != nil || strings.TrimSpace(out) != "local true ok" {
		t.Fatalf("approved: %s %v", out, err)
	}
	if err := os.WriteFile(pageFile, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil || !strings.Contains(out, "reviewed script changed") {
		t.Fatalf("changed dependency: %s %v", out, err)
	}
	if e, _ := a.followupScriptLocked(child, raw); e == nil || len(e.Related) != 0 {
		t.Fatal("stale related source received evidence")
	}
	if err := os.WriteFile(pageFile, []byte(page), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte("console.log('replacement')"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil || !strings.Contains(out, "reviewed script changed") || strings.Contains(out, "replacement") {
		t.Fatalf("changed: %s %v", out, err)
	}
	if e, cmd := a.followupScriptLocked(child, raw); e != nil || cmd != raw {
		t.Fatal("stale script received evidence")
	}
}

func TestFollowupPythonUsesCompleteReadEvidence(t *testing.T) {
	a := testApp(t)
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalAssistedAuto)
	parent.Applied = true // An unrelated application must not hide newer read evidence.
	script := "import sys\nprint(sys.argv[1])\n"
	if err := os.WriteFile(filepath.Join(a.workPath, "read_job.py"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	child := &Task{ID: "read-child", FileAppliedFrom: parent.ID, AutoReview: true,
		WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode()}
	s.Runs = append(s.Runs, child)
	child.AgentRoot = a.snapshotAgentRootLocked()
	if got := a.executeToolCall(context.Background(), readCall("read_file", `{"path":"read_job.py"}`), child, nil); got != script {
		t.Fatalf("real read_file did not return the complete script: %q", got)
	}
	if _, ok := child.readSnapshots["read_job.py"]; !ok {
		t.Fatal("real read_file did not record a complete-read snapshot")
	}
	e, checked := a.followupScriptLocked(child, "python3 read_job.py ok")
	if e == nil || e.Source != script || e.SHA256 != hash([]byte(script)) || checked == "" {
		t.Fatalf("complete read evidence was not reusable: evidence=%+v command=%q", e, checked)
	}
	if _, err := exec.LookPath("python3"); err == nil {
		cmd := exec.Command("sh", "-c", checked)
		cmd.Dir = a.workPath
		if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("read-evidence execution: %s %v", out, err)
		}
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "read_job.py"), []byte("print('changed')\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if e, checked := a.followupScriptLocked(child, "python3 read_job.py ok"); e != nil || checked != "python3 read_job.py ok" {
		t.Fatal("changed file must not reuse stale read evidence")
	}
	a.rememberWorkspaceRead(child, "read_job.py", []byte("print('changed')\n"))
	child.WorkspaceID = "different-workspace"
	if e, checked := a.followupScriptLocked(child, "python3 read_job.py ok"); e != nil || checked != "python3 read_job.py ok" {
		t.Fatal("workspace mismatch must fail closed")
	}
}

func TestFollowupPythonUsesCompleteReadEvidenceWithGlobalReview(t *testing.T) {
	a := testApp(t)
	a.approvalPolicy.Enabled = true
	s, _ := newFileApplyFollowupFixture(a, "")
	script := "print('global review evidence')\n"
	if err := os.WriteFile(filepath.Join(a.workPath, "global_read.py"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	child := &Task{ID: "global-read-child", AutoReview: true,
		WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(),
		AgentRoot: a.snapshotAgentRootLocked()}
	s.Runs = append(s.Runs, child)
	if got := a.executeToolCall(context.Background(), readCall("read_file", `{"path":"global_read.py"}`), child, nil); got != script {
		t.Fatalf("real read_file did not return the complete script: %q", got)
	}
	e, checked := a.followupScriptLocked(child, "python3 global_read.py")
	if e == nil || e.Source != script || e.SHA256 != hash([]byte(script)) || checked == "" {
		t.Fatalf("global assisted review did not receive complete-read evidence: evidence=%+v command=%q", e, checked)
	}
}

func TestFileApplyFollowupStillRequiresTheRequestedArtifact(t *testing.T) {
	a := testApp(t)
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) { return "STEP 已生成：[下载](part.step)", nil },
	})
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalFullAuto)
	parent.Prompt = "请生成 STEP 文件"
	parent.Delivery = &TaskDelivery{State: "pending_approval", Kind: "file"}
	a.reviewPendingFiles(context.Background(), parent)
	child := waitFileApplyFollowup(t, a, s, "paused")
	if child.FileAppliedFrom != parent.ID || !child.CanResume || child.Delivery == nil || child.Delivery.State != "missing" {
		t.Fatalf("unverified delivery was not paused: status=%s canResume=%v delivery=%+v", child.Status, child.CanResume, child.Delivery)
	}
	if _, err := os.Stat(filepath.Join(a.workPath, "part.step")); !os.IsNotExist(err) {
		t.Fatalf("unexpected artifact state: %v", err)
	}
}

func TestFileApplyFollowupCanDeliverANewVerifiedArtifact(t *testing.T) {
	a := testApp(t)
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) {
			// Test delivery lineage and file verification only, not CAD geometry.
			err := putText(a.workspace, "part.step", []byte("ISO-10303-21;\nEND-ISO-10303-21;\n"))
			if err != nil {
				t.Errorf("write fixture artifact: %v", err)
			}
			return "STEP 已生成：[下载](part.step)", nil
		},
	})
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalFullAuto)
	parent.Prompt = "请生成 STEP 文件"
	parent.Delivery = &TaskDelivery{State: "pending_approval", Kind: "file"}
	a.reviewPendingFiles(context.Background(), parent)
	child := waitFileApplyFollowup(t, a, s, "completed")
	if child.FileAppliedFrom != parent.ID || child.Delivery == nil || child.Delivery.State != "delivered" ||
		len(child.Delivery.Artifacts) != 1 || child.Delivery.Artifacts[0] != "part.step" {
		t.Fatalf("new artifact not delivered: status=%s delivery=%+v", child.Status, child.Delivery)
	}
}

func TestFileApplyFollowupBudgetFromExecutionPolicy(t *testing.T) {
	for _, tc := range []struct {
		name          string
		sec, rounds   int
		wantSec, want int
	}{
		{"inherit source", 0, 0, 2700, 200},
		{"operator override", 1800, 250, 1800, 250},
		{"independent options", 0, 60, 2700, 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			provider := newToolProvider(t, []func() (string, []ToolCall){
				func() (string, []ToolCall) { return "Verified.", nil },
			})
			defer provider.Close()
			a.settings.BaseURL, a.settings.Model = provider.URL, "test"
			p := defaultExecutionPolicy(200)
			p.ChatBudgetSec = 2700
			p.FileApplyFollowupBudgetSec, p.FileApplyFollowupMaxRounds = tc.sec, tc.rounds
			requireStatus(t, request(a, "PUT", "/api/execution-policy", p), http.StatusOK)
			a.mu.Lock()
			s, parent := newFileApplyFollowupFixture(a, sessionApprovalFullAuto)
			snap, err := a.loadExecutionPolicy()
			parent.ExecutionPolicy = &snap
			a.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			a.reviewPendingFiles(context.Background(), parent)
			child := waitFileApplyFollowup(t, a, s, "completed")
			got := taskExecutionPolicy(child)
			if got.ChatBudgetSec != tc.wantSec || got.ToolMaxRounds != tc.want ||
				got.CompletionReviews != 0 || got.ResearchCorrections != 0 {
				t.Fatalf("wrong linked segment limits: %+v", got)
			}
			if snap.ChatBudgetSec != 2700 || snap.ToolMaxRounds != 200 {
				t.Fatalf("modified source task policy: %+v", snap)
			}
		})
	}
}

func TestFileApplyFollowupBudgetPolicyAPICompatibility(t *testing.T) {
	a := testApp(t)
	out := func() map[string]ExecutionPolicy {
		t.Helper()
		r := request(a, "GET", "/api/execution-policy", nil)
		requireStatus(t, r, http.StatusOK)
		var result map[string]json.RawMessage
		if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		got := make(map[string]ExecutionPolicy)
		for _, key := range []string{"policy", "effectivePolicy", "defaults"} {
			var p ExecutionPolicy
			if err := json.Unmarshal(result[key], &p); err != nil {
				t.Fatal(err)
			}
			got[key] = p
		}
		return got
	}
	p := defaultExecutionPolicy(200)
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]any
	if err := json.Unmarshal(b, &old); err != nil {
		t.Fatal(err)
	}
	delete(old, "fileApplyFollowupBudgetSec")
	delete(old, "fileApplyFollowupMaxRounds")
	requireStatus(t, request(a, "PUT", "/api/execution-policy", old), http.StatusOK)
	if got := out()["policy"]; got.FileApplyFollowupBudgetSec != 0 || got.FileApplyFollowupMaxRounds != 0 || got.ToolMaxRounds != 200 {
		t.Fatalf("legacy JSON did not inherit: %+v", got)
	}
	old["fileApplyFollowupBudgetSec"], old["fileApplyFollowupMaxRounds"] = 7200, 10000
	requireStatus(t, request(a, "PUT", "/api/execution-policy", old), http.StatusOK)
	requireStatus(t, request(a, "PUT", "/api/execution-policy/workspace", map[string]int{"fileApplyFollowupMaxRounds": 99}), http.StatusOK)
	for _, invalid := range []any{nil, -1, 29, 7201, 10.5, "120"} {
		old["fileApplyFollowupBudgetSec"] = invalid
		requireStatus(t, request(a, "PUT", "/api/execution-policy", old), http.StatusBadRequest)
	}
	for _, invalid := range []any{nil, -1, 10001, 8.5, "8"} {
		old["fileApplyFollowupBudgetSec"], old["fileApplyFollowupMaxRounds"] = 7200, invalid
		requireStatus(t, request(a, "PUT", "/api/execution-policy", old), http.StatusBadRequest)
	}
	got := out()
	if saved, effective := got["policy"], got["effectivePolicy"]; saved.FileApplyFollowupBudgetSec != 7200 || saved.FileApplyFollowupMaxRounds != 10000 || effective.FileApplyFollowupMaxRounds != 99 {
		t.Fatalf("bad durable settings or layering: %+v", got)
	}
}

func TestFileApplyFollowupBudgetRefreshOnResume(t *testing.T) {
	a := testApp(t)
	provider := newToolProvider(t, []func() (string, []ToolCall){
		func() (string, []ToolCall) { return "Resumed.", nil },
	})
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalFullAuto)
	parent.Status, parent.Applied = "completed", true
	p := defaultExecutionPolicy(200)
	p.ChatBudgetSec = 2700
	parent.ExecutionPolicy = &p
	old := p
	old.ChatBudgetSec, old.ToolMaxRounds = 120, 8
	isolated := &Task{
		ID: "paused-followup", Status: "paused", Mode: "chat", Model: "test",
		Prompt: "continue", Profile: "default", FileAppliedFrom: parent.ID,
		WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(),
		ExecutionPolicy: &old, CheckpointStep: "chat", CanResume: true,
		CheckpointMessages: []Message{{Role: "user", Content: "continue"}},
	}
	parent.FileApplyFollowupID = isolated.ID
	s.Runs = append(s.Runs, isolated)
	current := defaultExecutionPolicy(60)
	current.FileApplyFollowupBudgetSec = 900
	requireStatus(t, request(a, "PUT", "/api/execution-policy", current), http.StatusOK)
	r := request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+isolated.ID+"/resume", nil)
	requireStatus(t, r, http.StatusAccepted)
	var resumed Task
	if err := json.Unmarshal(r.Body.Bytes(), &resumed); err != nil {
		t.Fatal(err)
	}
	got := taskExecutionPolicy(&resumed)
	if got.ChatBudgetSec != 900 || got.ToolMaxRounds != 200 || got.CompletionReviews != 0 {
		t.Fatalf("resumed run did not refresh only linked budgets: %+v", got)
	}
	if resumed.FileAppliedFrom != parent.ID || old.ChatBudgetSec != 120 || old.ToolMaxRounds != 8 {
		t.Fatal("source link or paused run policy was modified")
	}
}

func TestFileApplyFollowupInheritsWorkflowTimeNotChatTime(t *testing.T) {
	p := defaultExecutionPolicy(200)
	p.WorkflowBudgetSec = 1500
	source := fileApplyFollowupSourcePolicy(&Task{Mode: "workflow", ExecutionPolicy: &p})
	got := fileApplyFollowupPolicy(source, source, source)
	if got.ChatBudgetSec != 1500 || got.ToolMaxRounds != 200 || p.ChatBudgetSec != 7200 {
		t.Fatalf("follow-up didn't inherit the workflow's actual execution time: %+v", got)
	}
}

func TestFileApplyFollowupStartsAfterManualApply(t *testing.T) {
	a := testApp(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "已读回落盘文件，继续执行原任务。"}}}})
	}))
	defer provider.Close()
	a.settings.BaseURL, a.settings.Model = provider.URL, "test"
	s, task := newFileApplyFollowupFixture(a, "")
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	child := waitFileApplyFollowup(t, a, s, "completed")
	if child.FileAppliedFrom != task.ID || len(s.Runs) != 2 {
		t.Fatalf("manual apply did not start the model continuation: %+v", child)
	}
}

func TestFileApplyPreviousProgressRetainsSixteenRecentReceipts(t *testing.T) {
	parent := &Task{Steps: []Step{{Name: "assistant", Content: "completed proposal"}}}
	for i := 0; i < 20; i++ {
		parent.ToolUses = append(parent.ToolUses, ToolUse{
			Tool: "read_file", Args: fmt.Sprintf(`{"index":%d}`, i), Result: fmt.Sprintf("receipt-%d", i),
		})
	}
	output, receipts := fileApplyPreviousProgress(parent)
	if output != "completed proposal" || len(receipts) != 16 {
		t.Fatalf("unexpected bounded progress: output=%q receipts=%d", output, len(receipts))
	}
	if receipts[0].Args != `{"index":4}` || receipts[0].Result != "receipt-4" ||
		receipts[15].Args != `{"index":19}` || receipts[15].Result != "receipt-19" {
		t.Fatalf("wrong recent ledger window: first=%+v last=%+v", receipts[0], receipts[15])
	}
}

func TestFollowupNodeSharedDependencyEvidence(t *testing.T) {
	a := testApp(t)
	s, parent := newFileApplyFollowupFixture(a, sessionApprovalAssistedAuto)
	const entry = "require('../lib/a.js');require('../lib/b.cjs');require('../lib/c.js');console.log('ok')"
	parent.Applied, parent.FileApplyFollowupID = true, "child"
	parent.Files = []Change{{Path: "tests/check.js", Content: entry, Applied: true}}
	child := &Task{ID: "child", FileAppliedFrom: parent.ID, AutoReview: true, WorkspaceID: parent.WorkspaceID, WorkspaceRev: parent.WorkspaceRev}
	s.Runs = append(s.Runs, child)
	for _, dir := range []string{"lib", "tests"} {
		if err := os.Mkdir(filepath.Join(a.workPath, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	put := func(name, body string, size int, read bool) {
		t.Helper()
		b := []byte(body + strings.Repeat(" ", size-len(body)))
		if err := os.WriteFile(filepath.Join(a.workPath, name), b, 0644); err != nil {
			t.Fatal(err)
		}
		if read {
			a.rememberWorkspaceRead(child, name, b)
		}
	}
	put("tests/check.js", entry, len(entry), false)
	put("lib/a.js", "require('./engine.js');require('../tests/check.js')", 10804, true)
	put("lib/b.cjs", "require('./engine.js');if(false)require('./dynamic.js'+name)", 9402, true)
	put("lib/c.js", "if(false)require('./budget.js')", 26090, true)
	put("lib/engine.js", "if(false)require('./third.js')", 16365, false)
	put("lib/third.js", "", 20, true)
	put("lib/dynamic.js", "", 20, true)
	// Even without engine.js, the extra import exceeds the module budget by one byte.
	put("lib/budget.js", "", nodeRelatedJSBytes-10804-9402-26090+1, true)
	const cmd = "cd tests && node check.js"
	check := func(want int) string {
		t.Helper()
		evidence, checked := a.followupScriptLocked(child, cmd)
		if evidence == nil || len(evidence.Related) != want {
			t.Fatalf("expected %d reviewed sources", want)
		}
		for i, name := range []string{"lib/a.js", "lib/b.cjs", "lib/c.js", "lib/engine.js"}[:want] {
			got := evidence.Related[i]
			if got.Path != name || got.SHA256 != hash([]byte(got.Source)) || !strings.Contains(checked, got.SHA256) {
				t.Fatalf("wrong source or missing guard for %s", name)
			}
		}
		return checked
	}
	check(3) // No evidence for the unread module.
	put("lib/engine.js", "if(false)require('./third.js')", 16365, true)
	checked := check(4)
	put("lib/engine.js", "module.exports = 2", 16365, false)
	check(3) // Same size, different bytes.
	if _, err := exec.LookPath("node"); err == nil {
		c := exec.Command("sh", "-c", checked)
		c.Dir = a.workPath
		if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "reviewed script changed") {
			t.Fatal("changed indirect dependency did not block execution")
		}
	}
	child.WorkspaceRev++
	if got := a.relatedNodeSourcesLocked(child, &reviewedEntryScript{Path: "tests/check.js", Source: entry}); len(got) != 0 {
		t.Fatal("evidence crossed workspace revision")
	}
}
