package server

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"
)

func TestGlobalApprovalModeManualStopsReviewAcrossSessions(t *testing.T) {
	a := testApp(t)
	a.approvalPolicy = ApprovalPolicy{
		Enabled:  true,
		Revision: 12,
		Rules:    []ApprovalRule{{Kind: "shell", Workspace: a.wsID(), Fingerprint: approvalFingerprint("mkdir reports"), At: "2026-10-10T00:00:00Z"}},
	}
	policyEvents := make(chan string, 1)
	a.globalSubs[policyEvents] = struct{}{}

	var tasks []*Task
	var cancelChecks []<-chan struct{}
	for _, sessionID := range []string{"manual-switch-a", "manual-switch-b"} {
		ctx, cancel := context.WithCancel(context.Background())
		task := &Task{
			ID:                 sessionID + "-run",
			Status:             "awaiting_clarification",
			AutoReview:         true,
			ApprovalState:      "reviewing",
			PendingQuestion:    json.RawMessage(`{"approvalKind":"shell","command":"mkdir reports"}`),
			AnswerCh:           make(chan string, 1),
			WorkspaceID:        a.wsID(),
			approvalGeneration: 4,
			approvalCancel:     cancel,
		}
		a.sessions[sessionID] = &Session{ID: sessionID, Runs: []*Task{task}}
		tasks = append(tasks, task)
		cancelChecks = append(cancelChecks, ctx.Done())
	}

	w := request(a, "PUT", "/api/approval-policy", map[string]bool{"enabled": false})
	requireStatus(t, w, 200)
	for i, task := range tasks {
		if task.AutoReview || task.ApprovalState != "manual" || task.approvalGeneration != 5 {
			t.Fatalf("session %d task did not switch to manual: %+v", i, task)
		}
		select {
		case <-cancelChecks[i]:
		default:
			t.Fatalf("session %d in-flight review was not cancelled", i)
		}
		stored, err := os.ReadFile(SessionPath(a.dataPath, []string{"manual-switch-a", "manual-switch-b"}[i], "active"))
		if err != nil {
			t.Fatal(err)
		}
		var session Session
		if err := json.Unmarshal(stored, &session); err != nil {
			t.Fatal(err)
		}
		if len(session.Runs) != 1 || session.Runs[0].AutoReview || session.Runs[0].ApprovalState != "manual" {
			t.Fatalf("session %d manual mode was not persisted: %+v", i, session.Runs)
		}
	}
	if a.approvalPolicy.Enabled || a.approvalPolicy.Revision != 13 || len(a.approvalPolicy.Rules) != 1 {
		t.Fatalf("global mode change lost policy state: %+v", a.approvalPolicy)
	}
	var response struct {
		Enabled         bool   `json:"enabled"`
		Revision        uint64 `json:"revision"`
		RememberedRules int    `json:"rememberedRules"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Enabled || response.Revision != 13 || response.RememberedRules != 1 {
		t.Fatalf("unexpected global mode response: %+v", response)
	}
	select {
	case event := <-policyEvents:
		if event != "approval:" {
			t.Fatalf("unexpected cross-tab policy event %q", event)
		}
	default:
		t.Fatal("global approval change did not notify other tabs")
	}
}

func TestRememberedApprovalDoesNotCrossSSHRoot(t *testing.T) {
	a := testApp(t)
	task := &Task{
		WorkspaceID: a.wsID(),
		AgentRoot: AgentRoot{
			DisplayHost:  "builder-a:/srv/project",
			ContainerAbs: "/workspace",
			ID:           a.wsID(),
		},
	}
	a.mu.Lock()
	err := a.rememberApprovalLocked(task, "shell", "mkdir reports")
	if err == nil {
		task.AgentRoot.DisplayHost = "builder-b:/srv/project"
	}
	matchedOnOtherHost := err == nil && a.rememberedApprovalLocked(task, "shell", "mkdir reports")
	task.AgentRoot.DisplayHost = "builder-a:/srv/project"
	task.WorkspaceID = "another-workspace"
	matchedInOtherWorkspace := err == nil && a.rememberedApprovalLocked(task, "shell", "mkdir reports")
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if matchedOnOtherHost || matchedInOtherWorkspace {
		t.Fatalf("remembered SSH approval crossed identity boundary: host=%v workspace=%v", matchedOnOtherHost, matchedInOtherWorkspace)
	}
}

func TestGlobalApprovalModeAssistedDoesNotMarkPausedTasksReviewing(t *testing.T) {
	a := testApp(t)
	a.approvalPolicy = ApprovalPolicy{Enabled: false, Revision: 20}
	policyEvents := make(chan string, 1)
	a.globalSubs[policyEvents] = struct{}{}

	for _, sessionID := range []string{"assisted-switch-a", "assisted-switch-b"} {
		task := &Task{
			ID:                 sessionID + "-run",
			Status:             "paused",
			AutoReview:         false,
			ApprovalState:      "reviewing",
			WorkspaceID:        a.wsID(),
			approvalGeneration: 8,
		}
		a.sessions[sessionID] = &Session{ID: sessionID, Runs: []*Task{task}}
	}

	w := request(a, "PUT", "/api/approval-policy", map[string]bool{"enabled": true})
	requireStatus(t, w, 200)
	for _, sessionID := range []string{"assisted-switch-a", "assisted-switch-b"} {
		task := a.sessions[sessionID].Runs[0]
		if !task.AutoReview || task.ApprovalState != "" || task.approvalGeneration != 9 {
			t.Fatalf("session %s did not receive the global assisted mode: %+v", sessionID, task)
		}
		stored, err := os.ReadFile(SessionPath(a.dataPath, sessionID, "active"))
		if err != nil {
			t.Fatal(err)
		}
		var session Session
		if err := json.Unmarshal(stored, &session); err != nil {
			t.Fatal(err)
		}
		if len(session.Runs) != 1 || !session.Runs[0].AutoReview || session.Runs[0].ApprovalState != "" {
			t.Fatalf("session %s assisted mode was not persisted: %+v", sessionID, session.Runs)
		}
	}
	if !a.approvalPolicy.Enabled || a.approvalPolicy.Revision != 21 {
		t.Fatalf("global assisted mode was not persisted: %+v", a.approvalPolicy)
	}
	select {
	case event := <-policyEvents:
		if event != "approval:" {
			t.Fatalf("unexpected cross-tab policy event %q", event)
		}
	default:
		t.Fatal("global assisted mode did not notify other tabs")
	}
}

func TestApprovalPolicyBroadcastSurvivesFullGlobalEventQueue(t *testing.T) {
	a := testApp(t)
	events := make(chan string, 2)
	events <- "sessions:old-a"
	events <- "sessions:old-b"
	a.globalSubs[events] = struct{}{}

	a.broadcastApprovalPolicy()

	found := false
	for len(events) > 0 {
		if <-events == "approval:" {
			found = true
		}
	}
	if !found {
		t.Fatal("approval policy event was dropped behind a full global event queue")
	}
}

// ── approval_rules_test.go ──
func TestApprovalRememberExpiryFromAnswer(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "expiry", WorkspaceID: a.wsID(), AgentRoot: AgentRoot{ContainerAbs: "/workspace", ID: a.wsID()}, Status: "awaiting_clarification", AnswerCh: make(chan string, 1), answerRound: 1, PendingQuestion: json.RawMessage(`{"approvalKind":"shell","command":"mkdir reports","questionId":"expiry-question"}`)}
	a.sessions["expiry-session"] = &Session{ID: "expiry-session", Runs: []*Task{task}}
	endpoint := "/api/sessions/expiry-session/runs/expiry/answer"
	body := map[string]any{"answer": "确认", "remember": true, "round": "1", "questionId": "expiry-question", "expiresAt": "invalid"}
	w := request(a, "POST", endpoint, body)
	requireStatus(t, w, 400)
	if len(task.AnswerCh) != 0 || len(a.approvalPolicy.Rules) != 0 {
		t.Fatal("invalid deadline consumed answer or grant")
	}
	deadline := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	body["expiresAt"] = deadline
	w = request(a, "POST", endpoint, body)
	requireStatus(t, w, 200)
	if len(a.approvalPolicy.Rules) != 1 || a.approvalPolicy.Rules[0].ExpiresAt != deadline || len(task.AnswerCh) != 1 {
		t.Fatal("expiry not saved with explicit answer")
	}
	if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Source != "human" || task.ApprovalReviews[0].ExpiresAt != deadline {
		t.Fatal("human receipt missing")
	}
	w = request(a, "POST", endpoint, body)
	requireStatus(t, w, 409)
}

func TestApprovalRuleManagement(t *testing.T) {
	a := testApp(t)
	task := &Task{WorkspaceID: a.wsID(), AgentRoot: AgentRoot{ContainerAbs: "/workspace", ID: a.wsID()}}
	a.mu.Lock()
	if err := a.rememberApprovalLocked(task, "shell", "mkdir reports"); err != nil {
		t.Fatal(err)
	}
	rule := a.approvalPolicy.Rules[0]
	revision := a.approvalPolicy.Revision
	a.mu.Unlock()
	id := approvalRuleID(rule)
	w := request(a, "GET", "/api/approval-policy/rules", nil)
	requireStatus(t, w, 200)
	var data struct {
		Rules []struct {
			ID     string `json:"id"`
			Active bool   `json:"active"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data.Rules) != 1 || data.Rules[0].ID != id || !data.Rules[0].Active {
		t.Fatalf("list: %s", w.Body.String())
	}
	expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	w = request(a, "PUT", "/api/approval-policy/rules/"+id, map[string]any{"revision": revision, "expiresAt": expiry})
	requireStatus(t, w, 200)
	w = request(a, "DELETE", "/api/approval-policy/rules/"+id, map[string]any{"revision": revision})
	requireStatus(t, w, 409)
	a.mu.Lock()
	current := a.approvalPolicy.Rules[0]
	if current.ExpiresAt != expiry || approvalRuleID(current) != id || !a.rememberedApprovalLocked(task, "shell", "mkdir reports") {
		t.Fatal("expiry changed scope or matching")
	}
	if approvalRuleActive(current, time.Now().Add(2*time.Hour)) {
		t.Fatal("expired still active")
	}
	current.ExpiresAt = "invalid"
	if approvalRuleActive(current, time.Now()) {
		t.Fatal("invalid expiry active")
	}
	a.approvalPolicy.Rules[0].ExpiresAt = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
	if a.rememberedApprovalLocked(task, "shell", "mkdir reports") {
		t.Fatal("expired remembered match")
	}
	if err := a.rememberApprovalLocked(task, "shell", "mkdir reports"); err != nil {
		t.Fatal(err)
	}
	if len(a.approvalPolicy.Rules) != 1 || !a.rememberedApprovalLocked(task, "shell", "mkdir reports") {
		t.Fatal("explicit reapproval failed")
	}
	current = a.approvalPolicy.Rules[0]
	revision = a.approvalPolicy.Revision
	a.mu.Unlock()
	w = request(a, "PUT", "/api/approval-policy/rules/"+approvalRuleID(current), map[string]any{"revision": revision, "expiresAt": "yesterday"})
	requireStatus(t, w, 400)
	w = request(a, "DELETE", "/api/approval-policy/rules/"+approvalRuleID(current), map[string]any{"revision": revision})
	requireStatus(t, w, 200)
	if a.rememberedShellApproval(task, "mkdir reports") {
		t.Fatal("revocation ineffective")
	}
	if err := a.loadApprovalPolicy(); err != nil {
		t.Fatal(err)
	}
	if len(a.approvalPolicy.Rules) != 0 {
		t.Fatal("revocation not persisted")
	}
}

func TestConcurrentApprovalExpiryAndRevocationUseRevisionGuard(t *testing.T) {
	a := testApp(t)
	task := &Task{WorkspaceID: a.wsID(), AgentRoot: AgentRoot{ContainerAbs: "/workspace", ID: a.wsID()}}
	a.mu.Lock()
	if err := a.rememberApprovalLocked(task, "shell", "mkdir reports"); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	rule := a.approvalPolicy.Rules[0]
	revision := a.approvalPolicy.Revision
	a.mu.Unlock()
	id := approvalRuleID(rule)
	expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	start := make(chan struct{})
	type result struct {
		method string
		status int
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, method := range []string{"PUT", "DELETE"} {
		method := method
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			body := map[string]any{"revision": revision}
			if method == "PUT" {
				body["expiresAt"] = expiry
			}
			w := request(a, method, "/api/approval-policy/rules/"+id, body)
			results <- result{method: method, status: w.Code}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	successes, conflicts := 0, 0
	for got := range results {
		if got.status == 200 {
			successes++
		} else if got.status == 409 {
			conflicts++
		} else {
			t.Fatalf("concurrent %s returned %d", got.method, got.status)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("expected one winning mutation and one stale-revision conflict, got success=%d conflict=%d", successes, conflicts)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch len(a.approvalPolicy.Rules) {
	case 0: // Revocation won; expiry edit must not re-create the permission.
	case 1: // Expiry edit won; stale revocation cannot remove a newer revision.
		if a.approvalPolicy.Rules[0].ExpiresAt != expiry {
			t.Fatalf("expiry update lost after concurrent mutation: %+v", a.approvalPolicy.Rules[0])
		}
	default:
		t.Fatalf("unexpected concurrent rule state: %+v", a.approvalPolicy.Rules)
	}
}

// ── approval_tier_test.go ──
func TestFullAutoConfirmableKinds(t *testing.T) {
	for _, kind := range []string{"shell", "environment", environmentShellKind, "browser-site", "browser-action", "computer-app", "computer-action", "tool"} {
		if !fullAutoConfirmableKind(kind) {
			t.Fatalf("full-auto must answer approval kind %q", kind)
		}
	}
	for _, kind := range []string{"", "files", "unknown-kind"} {
		if fullAutoConfirmableKind(kind) {
			t.Fatalf("full-auto must not answer approval kind %q", kind)
		}
	}
}
