package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRememberedApprovalReceiptAndOutcome(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "receipt", Status: "running", WorkspaceID: a.wsID(), AgentRoot: AgentRoot{ContainerAbs: "/workspace", ID: a.wsID()}}
	session := &Session{ID: "receipt-session", Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.mu.Lock()
	err := a.rememberApprovalLocked(task, "shell", "mkdir reports")
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	matched, err := a.approveRememberedShell(task, "mkdir reports", nil)
	if err != nil || !matched || len(task.ApprovalReviews) != 1 {
		t.Fatalf("match %v %v", matched, err)
	}
	record := task.ApprovalReviews[0]
	if record.Source != "remembered" || record.RuleID == "" || record.Workspace != task.WorkspaceID || record.Fingerprint != approvalFingerprint("mkdir reports") {
		t.Fatal(record)
	}
	w := request(a, "GET", "/api/sessions/receipt-session/runs/receipt/outcome", nil)
	requireStatus(t, w, 200)
	var outcome struct {
		Approvals []ApprovalReview `json:"approvals"`
		Note      string           `json:"approvalNote"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &outcome); err != nil {
		t.Fatal(err)
	}
	if len(outcome.Approvals) != 1 || outcome.Approvals[0].RuleID != record.RuleID || outcome.Note == "" {
		t.Fatal(outcome)
	}
	snapshot, _, _, err := a.outcomeTaskSnapshot(session.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	task.ApprovalReviews[0].Reason = "changed"
	if snapshot.ApprovalReviews[0].Reason == "changed" {
		t.Fatal("approval snapshot aliases live task")
	}
	matched, err = a.approveRememberedShell(task, "mkdir different", nil)
	if err != nil || matched || len(task.ApprovalReviews) != 1 {
		t.Fatal("nonmatching payload recorded")
	}
	oldData := a.dataPath
	badPath := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(badPath, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	a.dataPath = badPath
	matched, err = a.approveRememberedShell(task, "mkdir reports", nil)
	if err == nil || matched || len(task.ApprovalReviews) != 1 {
		t.Fatal("failed persistence released command or changed history")
	}
	a.dataPath = oldData
	// A valid rule without a durable session receipt must not release an operation.
	delete(a.sessions, session.ID)
	matched, err = a.approveRememberedShell(task, "mkdir reports", nil)
	if err == nil || matched {
		t.Fatal("missing session granted approval")
	}
}

// ── approval_reviewer_test.go ──
func TestApprovalReviewerThinkingBudget(t *testing.T) {
	cfg := Settings{BaseURL: "https://ark.cn-beijing.volces.com/api/v3", Model: "deepseek-v4-1-flash-261214", ReasoningEffort: "max"}
	messages := []Message{{Role: "user", Content: "Review the proposed file changes."}}
	for _, tc := range []struct {
		name   string
		config Settings
		want   [2]int
	}{
		{"ark thinking", cfg, [2]int{4096, 8192}},
		{"ark off", Settings{BaseURL: cfg.BaseURL, Model: cfg.Model, ReasoningEffort: "off"}, [2]int{512, 2048}},
		{"unrelated provider", Settings{BaseURL: "https://example.invalid/v1", Model: cfg.Model, ReasoningEffort: "max"}, [2]int{512, 2048}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := approvalOutputBudgets(tc.config, messages); got != tc.want {
				t.Fatalf("budgets %v want %v", got, tc.want)
			}
		})
	}
}

func TestApprovalReviewerFilteredResponseStops(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{
			"finish_reason": "content_filter", "message": Message{Role: "assistant"},
		}}})
	}))
	defer server.Close()
	ok, reason, _ := reviewApproval(t.Context(), Settings{BaseURL: server.URL, Model: "test"}, []Message{{Role: "user", Content: "Review the proposed file changes."}})
	if ok || requests.Load() != 1 || !strings.Contains(reason, "内容过滤") {
		t.Fatalf("filtered response: approved=%v requests=%d reason=%q", ok, requests.Load(), reason)
	}
}

func TestApprovalReviewerBoundedRecovery(t *testing.T) {
	approve := `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"任务内常规操作"}`
	for _, tc := range []struct {
		name, first, second string
		want                bool
		calls               int
	}{
		{"empty", "", approve, true, 2}, {"invalid", "not-json", approve, true, 2}, {"manual", `{"decision":"manual","reason":"需要确认"}`, approve, false, 1},
		{"manual-no-reason", `{"decision":"manual"}`, approve, false, 1}, {"invalid-twice", "bad", "bad", false, 2},
		{"unauthorized", `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":false,"reason":"未授权"}`, approve, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := n.Add(1)
				var body struct {
					MaxTokens int `json:"max_tokens"`
					Tools     []any
					Effort    string `json:"reasoning_effort"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				expected := 512
				if call == 2 {
					expected = 2048
				}
				if body.MaxTokens != expected || len(body.Tools) != 0 || body.Effort != "high" {
					t.Errorf("unexpected review request: %+v", body)
				}
				text := tc.first
				if call > 1 {
					text = tc.second
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "length", "message": Message{Role: "assistant", Content: text}}}, "usage": map[string]int{"prompt_tokens": 5, "completion_tokens": 7, "total_tokens": 12}})
			}))
			defer server.Close()
			ok, reason, usage := reviewApproval(context.Background(), Settings{BaseURL: server.URL, Model: "test", ReasoningEffort: "high"}, []Message{{Role: "system", Content: assistedApprovalPolicy}, {Role: "user", Content: "mkdir reports"}})
			if ok != tc.want || int(n.Load()) != tc.calls || strings.TrimSpace(reason) == "" {
				t.Fatalf("result %v %q calls %d", ok, reason, n.Load())
			}
			if usage.Total != 12*tc.calls {
				t.Fatalf("lost review attempt usage: %+v", usage)
			}
		})
	}
}
func TestApprovalReviewerErrorsNeverApprove(t *testing.T) {
	for _, mode := range []string{"http", "tools", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			var n atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				if mode == "http" {
					http.Error(w, "upstream unavailable", 503)
					return
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{readCall("run_shell", `{"command":"touch x"}`)}}}}})
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancelled" {
				cancel()
			}
			approved, reason, _ := reviewApproval(ctx, Settings{BaseURL: server.URL, Model: "test"}, []Message{{Role: "user", Content: "mkdir reports"}})
			expected := int32(1)
			if mode == "http" {
				expected = 2
			}
			if mode == "cancelled" {
				expected = 0
			}
			if approved || n.Load() != expected || reason == "" {
				t.Fatalf("unsafe reviewer result %v %q calls%d", approved, reason, n.Load())
			}
		})
	}
}

func TestApprovalReviewerTransientRetry(t *testing.T) {
	const approve = `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"任务内常规操作"}`
	const manual = `{"decision":"manual","reason":"需要人工确认"}`
	for _, tc := range []struct {
		name        string
		statuses    []int
		verdict     string
		wantCalls   int
		wantApprove bool
	}{
		{"unavailable then approve", []int{503}, approve, 2, true},
		{"rate limited then manual", []int{429}, manual, 2, false},
		{"unavailable twice", []int{503, 503}, approve, 2, false},
		{"unauthorized", []int{401}, approve, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			bodies := make(chan string, 3)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				bodies <- string(body)
				i := int(count.Add(1)) - 1
				if i < len(tc.statuses) {
					http.Error(w, "synthetic provider failure", tc.statuses[i])
					return
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: tc.verdict}}}})
			}))
			defer server.Close()
			approved, reason, _ := reviewApproval(context.Background(), Settings{BaseURL: server.URL, Model: "test"}, []Message{{Role: "user", Content: "create report"}})
			if approved != tc.wantApprove || reason == "" || int(count.Load()) != tc.wantCalls {
				t.Fatalf("approved=%v reason=%q calls=%d", approved, reason, count.Load())
			}
			first := <-bodies
			if tc.wantCalls == 2 && <-bodies != first {
				t.Fatal("transient retry changed the review request")
			}
		})
	}
}

func TestApprovalReviewerCancellationDuringRetry(t *testing.T) {
	var count atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		http.Error(w, "synthetic unavailable", http.StatusServiceUnavailable)
		cancel()
	}))
	defer server.Close()
	approved, reason, _ := reviewApproval(ctx, Settings{BaseURL: server.URL, Model: "test"}, []Message{{Role: "user", Content: "create report"}})
	if approved || reason == "" || count.Load() != 1 {
		t.Fatalf("approved=%v reason=%q calls=%d", approved, reason, count.Load())
	}
}

func TestAssistedBasicCommandRecoversAndExecutesOnce(t *testing.T) {
	a := testApp(t)
	var n atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := n.Add(1)
		text := ""
		if call > 1 {
			text = `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"用户授权在任务目录内创建报告目录"}`
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "length", "message": Message{Role: "assistant", Content: text}}}})
	}))
	defer model.Close()
	a.settings.BaseURL = model.URL
	a.settings.Model = "test"
	task := &Task{ID: "basic-command", Prompt: "在当前工程创建 reports 目录用于保存报告", Status: "running", AutoReview: true, WorkspaceID: a.wsID()}
	s := &Session{ID: "basic-owner", Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[s.ID] = s
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result, ok := a.approvedShell(ctx, task, "mkdir reports", 0)
	if !ok || !strings.Contains(result, "exit code: 0") {
		t.Fatalf("recovered reviewer did not release command: %s", result)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if n.Load() != 2 || len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "approved" {
		t.Fatalf("unexpected attempts/receipt %d %+v", n.Load(), task.ApprovalReviews)
	}
	if info, err := os.Stat(filepath.Join(a.workPath, "reports")); err != nil || !info.IsDir() {
		t.Fatal("approved directory was not created")
	}
}

func TestAssistedExportScriptHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, decision, recovery string
		wantHint                 bool
	}{
		{"unverified-script", "manual", exportScriptRecovery, true},
		{"ordinary-refusal", "manual", "", false},
		{"unknown-recovery", "manual", "other", false},
		{"invalid-approval", "approve", exportScriptRecovery, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			var calls atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				verdict, _ := json.Marshal(approvalVerdict{Decision: tc.decision, Reason: "审核无法核实导出脚本正文", Recovery: tc.recovery})
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: string(verdict)}}}})
			}))
			defer model.Close()
			a.settings.Model, a.settings.BaseURL = "test", model.URL
			task := &Task{ID: "export", Prompt: "从结果数据新建 XLSX", AutoReview: true, Status: "running", WorkspaceID: a.wsID()}
			s := &Session{ID: "export-owner", ApprovalMode: sessionApprovalAssistedAuto, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[s.ID] = s
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, ran := a.approvedShell(ctx, task, "python3 export.py", 0)
			a.mu.Lock()
			defer a.mu.Unlock()
			if tc.name == "ordinary-refusal" && !strings.Contains(result, assistedShellDenied+"审核无法核实导出脚本正文") {
				t.Fatalf("missing reason for rejected command: %q", result)
			}
			if ran || calls.Load() != 1 || len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "declined" ||
				strings.Contains(result, exportScriptHint) != tc.wantHint || strings.Contains(task.ApprovalReviews[0].Reason, exportScriptHint) != tc.wantHint {
				t.Fatalf("unexpected shell result %q, receipts %+v", result, task.ApprovalReviews)
			}
		})
	}
}

func TestTerminalBenchDoesNotUseExportScriptRecovery(t *testing.T) {
	verdict := approvalVerdict{Decision: "manual", Recovery: exportScriptRecovery}
	if assistedExportScriptHandoffAllowed(&Task{TerminalBenchBridgeRequired: true}, verdict) {
		t.Fatal("spreadsheet export recovery must not redirect a Terminal-Bench task")
	}
	if !assistedExportScriptHandoffAllowed(&Task{}, verdict) {
		t.Fatal("ordinary assisted export recovery should remain available")
	}
}

func TestAssistedAutoApprovesContinuationWithStaleFlag(t *testing.T) {
	a := testApp(t)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"用户授权在任务目录内创建续接报告目录"}`}}}})
	}))
	defer model.Close()
	a.settings.BaseURL = model.URL
	a.settings.Model = "test"
	a.settings.SandboxMode = "danger-full-access"
	parent := &Task{ID: "previous-run", Prompt: "在当前工程创建 continuation-reports 目录用于保存续接报告", Applied: true, FileApplyFollowupID: "continuation-stale-flag", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision}
	task := &Task{ID: "continuation-stale-flag", Prompt: "在当前工程创建 continuation-reports 目录用于保存续接报告", Status: "running", AutoReview: false, FileAppliedFrom: parent.ID, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision}
	s := &Session{ID: "continuation-stale-owner", ApprovalMode: sessionApprovalAssistedAuto, Runs: []*Task{parent, task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[s.ID] = s
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result, ok := a.approvedShell(ctx, task, "mkdir continuation-reports", 0)
	if !ok || !strings.Contains(result, "exit code: 0") {
		t.Fatalf("session assisted-auto did not release continuation command: %s", result)
	}
	if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "approved" {
		t.Fatalf("unexpected continuation review receipt: %+v", task.ApprovalReviews)
	}
}
