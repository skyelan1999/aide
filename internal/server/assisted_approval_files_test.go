package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func checkFileRecommendationWindow(t *testing.T, task *Task, start time.Time, risk string, wait time.Duration) {
	t.Helper()
	deadline, err := time.Parse(time.RFC3339Nano, task.ApprovalDeadline)
	if err != nil || deadline.Before(start.Add(wait)) || deadline.After(time.Now().Add(wait)) {
		t.Fatalf("expected %s recommendation window for %s, got deadline %q after start %s", wait, risk, task.ApprovalDeadline, start)
	}
	if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Deadline != task.ApprovalDeadline || task.ApprovalReviews[0].Risk != risk {
		t.Fatalf("inconsistent file review: %+v", task.ApprovalReviews)
	}
}

func TestAssistedApprovalLocalFiles(t *testing.T) {
	for _, mode := range []string{"new", "medium", "existing", "update", "changed", "disabled", "readonly", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			a := testApp(t)
			prompt := "Create qa.md containing QA"
			if mode == "update" {
				prompt = "Update qa.md from its existing text to QA"
			}
			task := &Task{ID: "files-review", Prompt: prompt, Status: "awaiting_approval", AutoReview: true, WorkspaceID: a.wsID(), Files: []Change{{Path: "qa.md", Content: "QA"}}}
			s := &Session{ID: "files-owner", Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[s.ID] = s
			if mode == "existing" || mode == "update" {
				if err := os.WriteFile(filepath.Join(a.workPath, "qa.md"), []byte("original"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "update" {
				// A legitimate existing-file proposal carries the exact read version.
				task.Files[0].Before = "original"
				task.Files[0].BaseHash = hash([]byte("original"))
			}
			if mode == "readonly" {
				a.settings.SandboxMode = "read-only"
			}
			if mode == "symlink" {
				if err := os.WriteFile(filepath.Join(a.workPath, "target.txt"), []byte("untouched"), 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("target.txt", filepath.Join(a.workPath, "qa.md")); err != nil {
					t.Fatal(err)
				}
			}
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Messages []Message
					Tools    []any
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				request := payload.Messages[1].Content
				if len(payload.Tools) != 0 || !strings.Contains(request, prompt) {
					t.Error("missing authorization or reviewer tools")
				}
				if mode == "update" && (!strings.Contains(request, "original") || !strings.Contains(request, "baseHash")) {
					t.Error("reviewer did not receive the exact original and version")
				}
				a.mu.Lock()
				if mode == "changed" {
					task.Files[0].Content = "changed"
				}
				if mode == "disabled" {
					task.AutoReview = false
					task.approvalGeneration++
				}
				a.mu.Unlock()
				decision := `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"authorized exact local proposal"}`
				if mode == "medium" {
					decision = strings.Replace(decision, "low", "medium", 1)
				}
				if mode == "existing" {
					decision = `{"decision":"manual","risk":"medium","withinWorkspace":true,"authorized":false,"reason":"the user asked to create, not replace the existing file"}`
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: decision}}}})
			}))
			defer model.Close()
			a.settings.BaseURL = model.URL
			a.settings.Model = "test"
			start := time.Now()
			a.reviewPendingFiles(context.Background(), task)
			recommended := mode == "new" || mode == "update" || mode == "medium"
			if recommended {
				if task.ApprovalState != "recommended" || task.Applied {
					t.Fatal("missing recommendation window before apply", task.ApprovalState)
				}
				if mode == "medium" {
					checkFileRecommendationWindow(t, task, start, "medium", 30*time.Second)
				} else {
					checkFileRecommendationWindow(t, task, start, "low", 3*time.Second)
				}
				before, readErr := os.ReadFile(filepath.Join(a.workPath, "qa.md"))
				if mode != "update" && !os.IsNotExist(readErr) || mode == "update" && (readErr != nil || string(before) != "original") {
					t.Fatal("review mutated the file during the recommendation window", readErr)
				}
				// Exercise the timer callback without sleeping through the window.
				a.applyRecommendedFiles(s.ID, task.ID, task.approvalGeneration)
			}
			b, err := os.ReadFile(filepath.Join(a.workPath, "qa.md"))
			if recommended {
				if err != nil || string(b) != "QA" || !task.Applied || task.Status != "completed" {
					t.Fatalf("not applied: %s %v %+v", b, err, task)
				}
			} else if mode == "symlink" {
				if err != nil || string(b) != "untouched" || task.Applied {
					t.Fatalf("symlink proposal was applied: %s %v %+v", b, err, task)
				}
				info, statErr := os.Lstat(filepath.Join(a.workPath, "qa.md"))
				if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatal("symlink target was unexpectedly replaced")
				}
			} else if mode == "existing" {
				if string(b) != "original" || task.Applied {
					t.Fatal("unrequested replacement was applied")
				}
			} else if !os.IsNotExist(err) || task.Applied {
				t.Fatal("stale or forbidden proposal applied")
			}
		})
	}
}

func TestAssistedApprovalRoutineNewDocument(t *testing.T) {
	a := testApp(t)
	docs := bindProposalDocs(t, a, "docs")
	s, task := documentProposalTask(a)
	if _, err := proposeDocument(a, task, nil, "report.md", "# Report\n"); err != nil {
		t.Fatal(err)
	}
	// No model endpoint is configured: routine creation must not require a
	// second model response, while the bound target is still version checked.
	start := time.Now()
	a.reviewPendingFiles(context.Background(), task)
	checkFileRecommendationWindow(t, task, start, "low", 3*time.Second)
	if task.ApprovalState != "recommended" || task.Applied {
		t.Fatal("routine document skipped the recommendation window")
	}
	if _, err := os.Stat(filepath.Join(docs, "report.md")); !os.IsNotExist(err) {
		t.Fatal("routine document was written before the timer callback", err)
	}
	a.applyRecommendedFiles(s.ID, task.ID, task.approvalGeneration)
	b, err := os.ReadFile(filepath.Join(docs, "report.md"))
	if err != nil || string(b) != "# Report\n" || !task.Applied || task.Status != "completed" {
		t.Fatalf("routine document not applied: %q %v", b, err)
	}
	if n := len(task.ApprovalReviews); n != 1 || task.ApprovalReviews[0].Source != "system" || task.ApprovalReviews[0].Status != "approved" {
		t.Fatalf("approval receipt: %+v", task.ApprovalReviews)
	}
}

func TestRoutineNewDocumentBatchRejectsReplacementAndExecutable(t *testing.T) {
	for _, files := range [][]Change{
		{{Source: systemDocsSource, Path: "existing.md", Content: "x", BaseHash: "old"}},
		{{Source: systemDocsSource, Path: "script.sh", Content: "echo x"}},
		{{Source: systemDocsSource, Path: "../outside.md", Content: "x"}},
		{{Source: systemDocsSource, Path: "valid.md", Content: "x"}, {Path: "other.md", Content: "x"}},
	} {
		if routineNewDocumentBatch(files) {
			t.Fatalf("unsafe batch accepted: %+v", files)
		}
	}
}

func TestReviewedFileResult(t *testing.T) {
	for _, mode := range []string{"pending", "applied", "changed", "switched"} {
		t.Run(mode, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "receipt", AutoReview: true, Status: "completed", WorkspaceID: a.wsID(), Files: []Change{{Path: "qa.md", Content: "QA"}}}
			s := &Session{ID: "receipt-owner", Runs: []*Task{task}, Messages: []Message{{Role: "assistant", Content: "Earlier model answer"}}}
			a.sessions[s.ID] = s
			if mode != "pending" {
				task.Applied, task.Files[0].Applied = true, true
				content := "QA"
				if mode == "changed" {
					content = "changed"
				}
				if err := os.WriteFile(filepath.Join(a.workPath, "qa.md"), []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "switched" {
				task.WorkspaceID = "other-workspace"
			}
			pending := a.pendingNewFileRead(task, "./qa.md")
			if (mode == "pending") != strings.Contains(pending, "不是读取失败") {
				t.Fatalf("pending read: %q", pending)
			}
			if got := a.pendingNewFileRead(task, "unrelated.md"); got != "" {
				t.Fatal("unrelated reads intercepted")
			}
			a.recordReviewedFileResult(task)
			a.recordReviewedFileResult(task)
			if len(task.Steps) != 1 || len(s.Messages) != 2 || s.Messages[0].Content != "Earlier model answer" {
				t.Fatal("receipt duplicated or original answer rewritten")
			}
			content := task.Steps[0].Content
			switch mode {
			case "pending":
				if !strings.Contains(content, "尚未全部应用") || strings.Contains(content, "读回一致") {
					t.Fatal(content)
				}
			case "applied":
				if !strings.Contains(content, "读回一致，2 字节，SHA-256") {
					t.Fatal(content)
				}
			case "changed":
				if task.Steps[0].Status != "failed" || !strings.Contains(content, "内容已变化") {
					t.Fatal(content)
				}
			case "switched":
				if !strings.Contains(content, "未进行本地字节读回") || strings.Contains(content, "读回一致") {
					t.Fatal(content)
				}
			}
		})
	}
}

func TestReviewedFileResultRefreshesAfterManualApplication(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "receipt-refresh", AutoReview: true, Status: "awaiting_approval", WorkspaceID: a.wsID(), Files: []Change{{Path: "qa.md", Content: "QA"}}}
	s := &Session{ID: "receipt-refresh-owner", Runs: []*Task{task}, Messages: []Message{{Role: "assistant", Content: "Original answer"}}}
	a.sessions[s.ID] = s
	a.recordReviewedFileResult(task)
	if len(task.Steps) != 1 || !strings.Contains(task.Steps[0].Content, "尚未全部应用") {
		t.Fatal("missing initial pending receipt")
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "qa.md"), []byte("QA"), 0644); err != nil {
		t.Fatal(err)
	}
	task.Applied, task.Files[0].Applied = true, true
	a.recordReviewedFileResult(task)
	if len(task.Steps) != 1 || len(s.Messages) != 2 || !strings.Contains(task.Steps[0].Content, "读回一致") || s.Messages[1].Content != task.Steps[0].Content {
		t.Fatalf("stale receipt after apply: %+v %+v", task.Steps, s.Messages)
	}
}

func TestManualApplyRefreshesPendingDocumentReceipt(t *testing.T) {
	a := testApp(t)
	docs := bindProposalDocs(t, a, "docs")
	s, task := documentProposalTask(a)
	if _, err := proposeDocument(a, task, nil, "report.md", "# Report\n"); err != nil {
		t.Fatal(err)
	}
	a.recordReviewedFileResult(task)
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	if _, err := os.Stat(filepath.Join(docs, "report.md")); err != nil {
		t.Fatal(err)
	}
	if len(task.Steps) != 1 || !strings.Contains(task.Steps[0].Content, "读回一致") || strings.Contains(task.Steps[0].Content, "尚未全部应用") {
		t.Fatalf("manual application left stale receipt: %+v", task.Steps)
	}
}

func TestSessionFileReviewRecoversOnlyWithoutVerdict(t *testing.T) {
	const approve = `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"requested local edit"}`
	for _, tc := range []struct {
		name, first, second string
		calls               int32
		status              string
	}{
		{"truncated", "", approve, 2, "approved"},
		{"invalid-twice", "{", "{", 2, "manual"},
		{"manual", `{"decision":"manual","reason":"needs confirmation","risk":"medium"}`, approve, 1, "manual"},
		{"reject", `{"decision":"reject","reason":"out of scope","risk":"high"}`, approve, 1, "declined"},
		{"outside", `{"decision":"approve","reason":"outside","risk":"low","authorized":true,"withinWorkspace":false}`, approve, 1, "manual"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "file-review", Prompt: "Create example.txt in the workspace", Status: "awaiting_approval", AutoReview: true, WorkspaceID: a.wsID(), Files: []Change{{Path: "example.txt", Content: "example"}}}
			s := &Session{ID: "file-owner", ApprovalMode: sessionApprovalAssistedAuto, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[s.ID] = s
			var n atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				text := tc.first
				if n.Add(1) > 1 {
					text = tc.second
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "length", "message": Message{Role: "assistant", Content: text}}}})
			}))
			defer model.Close()
			a.settings.Model, a.settings.BaseURL = "test", model.URL
			a.reviewPendingFiles(context.Background(), task)
			b, err := os.ReadFile(filepath.Join(a.workPath, "example.txt"))
			if n.Load() != tc.calls || task.Applied != (tc.status == "approved") || len(task.ApprovalReviews) != 1 {
				t.Fatalf("calls %d, applied %v, receipts %d", n.Load(), task.Applied, len(task.ApprovalReviews))
			}
			review := task.ApprovalReviews[0]
			if tc.status == "approved" {
				if err != nil || string(b) != "example" || task.ApprovalReviews[0].Risk != "low" {
					t.Fatalf("file or receipt mismatch: %q %v %+v", b, err, task.ApprovalReviews[0])
				}
			} else if !os.IsNotExist(err) || review.Status != tc.status || task.ApprovalState != tc.status || review.Reason == "" {
				t.Fatalf("unexpected file review: %v %+v", err, review)
			} else if tc.status == "manual" {
				a.reviewPendingFiles(context.Background(), task)
				if task.Status != "awaiting_approval" || task.ApprovalDeadline != "" || task.Error != "" || review.Recommendation != "manual" ||
					len(a.humanApprovalEventsLocked()) != 1 || ignoreFileSnapshot(s, task) == "" || len(task.ApprovalReviews) != 1 || n.Load() != tc.calls {
					t.Fatalf("missing or repeated manual handoff: %s %+v", task.Status, review)
				}
			} else if review.Recommendation != "reject" || task.Status != "failed" || !strings.Contains(task.Error, "out of scope") || len(a.humanApprovalEventsLocked()) != 0 {
				t.Fatalf("explicit refusal not respected: %s %+v", task.Status, review)
			}
		})
	}
}

func TestSessionFileReviewTimeoutAndLateAnswer(t *testing.T) {
	for _, completed := range []bool{false, true} {
		a := testApp(t)
		s, task := documentProposalTask(a)
		s.ApprovalMode = sessionApprovalAssistedAuto
		task.Prompt = "Create example.txt"
		s.Messages[0].Content = task.Prompt
		task.Files = []Change{{Path: "example.txt", Content: "example"}}
		ctx, cancel := context.WithCancel(context.Background())
		model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a.mu.Lock()
			if completed {
				task.Status, task.ApprovalState = "cancelled", "declined"
				invalidateApprovalLocked(task)
			}
			cancel()
			a.mu.Unlock()
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","authorized":true,"withinWorkspace":true,"reason":"OK"}`}}}})
		}))
		a.settings.Model, a.settings.BaseURL = "test", model.URL
		a.reviewPendingFiles(ctx, task)
		model.Close()
		cancel()
		if task.Applied || task.Error != "" || task.ApprovalDeadline != "" {
			t.Fatalf("unexpected action after cancellation: %s %s", task.Status, task.Error)
		}
		if completed {
			if task.Status != "cancelled" || task.ApprovalState != "declined" || len(a.humanApprovalEventsLocked()) != 0 {
				t.Fatal("late answer changed a finished proposal")
			}
		} else if task.Status != "awaiting_approval" || task.ApprovalState != "manual" || len(a.humanApprovalEventsLocked()) != 1 {
			t.Fatal("interrupted review lost the pending proposal")
		}
	}
}

func TestAssistedAutoReviewsFileApplyFollowupProposal(t *testing.T) {
	a := testApp(t)
	source := &Task{ID: "applied-source", Prompt: "Create followup.txt after verifying the applied source", FileApplyFollowupID: "original-followup", Status: "completed", Applied: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision}
	original := &Task{ID: "original-followup", FileAppliedFrom: source.ID, Status: "resumed", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision}
	task := &Task{ID: "followup-review", ResumedFrom: original.ID, FileAppliedFrom: source.ID, FileApplyFollowupID: "already-dispatched",
		Prompt: "Create followup.txt after verifying the applied source", Status: "awaiting_approval", AutoReview: true,
		WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Files: []Change{{Path: "followup.txt", Content: "followup"}}}
	s := &Session{ID: "followup-owner", ApprovalMode: sessionApprovalAssistedAuto, Runs: []*Task{source, original, task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[s.ID] = s
	var reviewed atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []Message }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		for _, message := range request.Messages {
			if message.Role == "system" && strings.Contains(message.Content, "本次待审对象是 files 提案") {
				reviewed.Store(true)
			}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"authorized follow-up file"}`}}}})
	}))
	defer model.Close()
	a.settings.Model, a.settings.BaseURL = "test", model.URL
	a.reviewPendingFiles(context.Background(), task)
	content, err := os.ReadFile(filepath.Join(a.workPath, "followup.txt"))
	if !reviewed.Load() || !task.Applied || err != nil || string(content) != "followup" {
		t.Fatalf("follow-up proposal stayed stuck: reviewed=%v applied=%v content=%q err=%v status=%s state=%s reviews=%+v", reviewed.Load(), task.Applied, content, err, task.Status, task.ApprovalState, task.ApprovalReviews)
	}
	if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "approved" {
		t.Fatalf("missing assisted follow-up verdict: %+v", task.ApprovalReviews)
	}
}

func TestFileApplyParentResumeRejectsBrokenHandoff(t *testing.T) {
	source := &Task{ID: "source", FileApplyFollowupID: "original", Applied: true, WorkspaceID: "workspace", WorkspaceRev: 1}
	original := &Task{ID: "original", FileAppliedFrom: source.ID, WorkspaceID: "workspace", WorkspaceRev: 1}
	resumed := &Task{ID: "resumed", ResumedFrom: original.ID, FileAppliedFrom: source.ID, WorkspaceID: "workspace", WorkspaceRev: 1}
	s := &Session{Runs: []*Task{source, original, resumed}}
	if fileApplyParent(s, resumed) != source {
		t.Fatal("valid resume chain lost its verified file handoff")
	}
	resumed.WorkspaceID = "other"
	if fileApplyParent(s, resumed) != nil {
		t.Fatal("cross-workspace resume inherited authorization")
	}
	resumed.WorkspaceID = "workspace"
	original.FileAppliedFrom = "different-source"
	if fileApplyParent(s, resumed) != nil {
		t.Fatal("inconsistent resume chain inherited authorization")
	}
	original.FileAppliedFrom = source.ID
	source.FileApplyFollowupID = "unrelated"
	original.ResumedFrom = resumed.ID
	if fileApplyParent(s, resumed) != nil {
		t.Fatal("cyclic ancestry without a verified handoff was accepted")
	}
}

func TestAssistedReviewRehydratesLargeWorkspacePreview(t *testing.T) {
	a := testApp(t)
	original := strings.Repeat("<n/>", 5900) + "old ending"
	after := strings.TrimSuffix(original, "old ending") + "new ending"
	path := "large.xml"
	if err := os.WriteFile(filepath.Join(a.workPath, path), []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	task := &Task{ID: "large-review", Prompt: "Update large.xml ending", Status: "awaiting_approval", AutoReview: true, WorkspaceID: a.wsID()}
	a.rememberWorkspaceRead(task, path, []byte(original))
	f := task.readSnapshots[path]
	f.Content = after
	task.Files = []Change{f}
	session := &Session{ID: "large-owner", Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[session.ID] = session
	var checked atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []Message }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) < 2 {
			t.Error("missing reviewer input")
			return
		}
		var input struct{ Files []Change }
		text := request.Messages[1].Content
		if len(text) > 64000 || json.Unmarshal([]byte(text), &input) != nil || len(input.Files) != 1 ||
			input.Files[0].Before != original || input.Files[0].Content != after || input.Files[0].BaseHash != hash([]byte(original)) {
			t.Error("incomplete or oversized independent review evidence")
		}
		checked.Store(true)
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"exact authorized update"}`}}}})
	}))
	defer model.Close()
	a.settings.BaseURL, a.settings.Model = model.URL, "test"
	a.reviewPendingFiles(context.Background(), task)
	if !checked.Load() || task.ApprovalState != "recommended" || task.Applied {
		t.Fatalf("expected independent review and normal application gate, got %s", task.ApprovalState)
	}
	// Change the bytes beyond the retained prefix, after the recommendation.
	if err := os.WriteFile(filepath.Join(a.workPath, path), []byte(original+" changed"), 0644); err != nil {
		t.Fatal(err)
	}
	a.applyRecommendedFiles(session.ID, task.ID, task.approvalGeneration)
	b, err := os.ReadFile(filepath.Join(a.workPath, path))
	if err != nil || string(b) != original+" changed" || task.Applied {
		t.Fatal("overwrote a stale base")
	}
}

func TestAssistedPreviewRequiresExactPrefixAndHash(t *testing.T) {
	a := testApp(t)
	original := strings.Repeat("a", maxReadSnapshotPreview-1) + "语尾"
	p := "split.txt"
	if err := os.WriteFile(filepath.Join(a.workPath, p), []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	preview := workspaceReadPreview([]byte(original), int64(len(original)))
	base := hash([]byte(original))
	for _, tc := range []struct {
		before, digest string
		valid          bool
	}{
		{preview, base, true}, {string([]rune(preview)), base, true},
		{"b" + preview[1:], base, false}, {preview, hash([]byte("other")), false},
		{strings.TrimSuffix(preview, readSnapshotTruncated), base, false},
	} {
		f, ok := a.prepareAssistedLocalProposalLocked(Change{Path: p, BaseHash: tc.digest, Before: tc.before})
		if ok != tc.valid || ok && f.Before != original {
			t.Fatalf("unexpected preparation: %t, want %t", ok, tc.valid)
		}
	}
}

func TestAssistedFileReviewRetainsTextSizeLimit(t *testing.T) {
	a := testApp(t)
	task := &Task{ID: "large-input", Prompt: "Create large.xml", Status: "awaiting_approval", AutoReview: true, WorkspaceID: a.wsID(), Files: []Change{{Path: "large.xml", Content: strings.Repeat("<n/>", 16001)}}}
	s := &Session{ID: "owner", Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[s.ID] = s
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("oversized proposal reached the reviewer") }))
	defer model.Close()
	a.settings.BaseURL, a.settings.Model = model.URL, "test"
	a.reviewPendingFiles(context.Background(), task)
	if task.Applied || len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Source != "system" || !strings.Contains(task.ApprovalReviews[0].Reason, "限额") {
		t.Fatal("oversized proposal was not held for manual review")
	}
}

func TestFileReviewBatchesPreserveScopeAndRequireEveryVerdict(t *testing.T) {
	for _, decline := range []bool{false, true} {
		a := testApp(t)
		prompt := "Create a.txt and b.txt following job/instruction.md"
		task := &Task{ID: "batch", Prompt: prompt, Status: "awaiting_approval", AutoReview: true, WorkspaceID: a.wsID(), Files: []Change{{Path: "a.txt", Content: strings.Repeat("<甲>", 7000)}, {Path: "b.txt", Content: strings.Repeat("<乙>", 7000)}}, readSnapshots: map[string]Change{}}
		doc := "Create two test files."
		task.readSnapshots["job/instruction.md"] = Change{Path: "job/instruction.md", Before: doc, BaseHash: hash([]byte(doc))}
		session := &Session{ID: "owner", Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: prompt}}}
		a.sessions[session.ID] = session
		n := 0
		m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct{ Messages []Message }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			input := body.Messages[len(body.Messages)-1].Content
			var v struct {
				UserRequest             string
				Files                   []Change
				ReferencedTaskDocuments map[string]string
				ExecutionIntent         approvalExecutionIntent
			}
			if err := json.Unmarshal([]byte(input), &v); err != nil || len(input) > 64000 || len(v.Files) != 1 || !strings.Contains(v.UserRequest, prompt) || v.ReferencedTaskDocuments["job/instruction.md"] != doc || len(v.ExecutionIntent.Targets) != 2 || n >= 2 || v.Files[0].Content != task.Files[n].Content {
				t.Error("incomplete review evidence")
				return
			}
			for _, f := range task.Files {
				if _, err := os.Stat(filepath.Join(a.workPath, f.Path)); !os.IsNotExist(err) {
					t.Error("early apply")
				}
			}
			n++
			verdict := `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"eligible"}`
			if decline && n == 2 {
				verdict = `{"decision":"manual","risk":"medium","reason":"needs more context"}`
			}
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: verdict}}}})
		}))
		a.settings.BaseURL, a.settings.Model = m.URL, "test"
		a.reviewPendingFiles(context.Background(), task)
		m.Close()
		if n != 2 || len(task.ApprovalReviews) != 1 || !strings.Contains(task.ApprovalReviews[0].Reason, "2/2") || (!decline) != (task.ApprovalState == "recommended") {
			t.Fatalf("wrong aggregate: %d %+v", n, task.ApprovalReviews)
		}
	}
}

func TestFileReviewBatchesShowDependencyInAnotherBatch(t *testing.T) {
	files := []Change{
		{Path: "evaluate.py", Before: strings.Repeat("a", 24000), Content: "from metrics import compute_metrics\n" + strings.Repeat("#", 14000)},
		{Path: "metrics.py", Before: strings.Repeat("b", 24000), Content: "def compute_metrics(): pass\n" + strings.Repeat("#", 14000)},
	}
	payloads, err := fileReviewBatches("Update evaluator", "/workspace", "workspace-write", "local", nil, files)
	if err != nil || len(payloads) != 2 {
		t.Fatalf("batches=%d err=%v", len(payloads), err)
	}
	for i, p := range payloads {
		var in struct{ Files, RelatedProposedFiles []Change }
		if len(p) > 64000 || json.Unmarshal([]byte(p), &in) != nil || len(in.Files) != 1 || len(in.RelatedProposedFiles) != 1 {
			t.Fatal("incomplete batch")
		}
		if in.Files[0] != files[i] || in.RelatedProposedFiles[0].Content != files[1-i].Content || in.RelatedProposedFiles[0].Path != files[1-i].Path {
			t.Fatal("wrong after-image or incomplete full review")
		}
	}
}

func TestFileReviewKeepsRelatedEditsTogether(t *testing.T) {
	var files []Change
	for i, name := range []string{"a.js", "b.js", "c.js"} {
		lines := []int{430, 490, 1270}[i]
		start := strings.Repeat("let x = 1;\r\n", lines)
		end := strings.Repeat("深色 <&>\n", lines)
		before, after := start+"old();\n"+end, start+"updated();\n"+end
		files = append(files, Change{Path: name, Before: before, Content: after, BaseHash: hash([]byte(before)), NoSymlinks: true})
	}
	batches, err := fileReviewBatches("Update all three scripts", "/workspace", "workspace-write", "local", nil, files)
	if err != nil || len(batches) != 1 || len(batches[0]) > 64000 {
		t.Fatalf("group should fit a single bounded review: %d batches, %v", len(batches), err)
	}
	var request struct {
		ExecutionIntent approvalExecutionIntent
		Files           []struct {
			Change
			CommonPrefix, CommonSuffix string
		}
	}
	if err := json.Unmarshal([]byte(batches[0]), &request); err != nil || len(request.Files) != len(files) || len(request.ExecutionIntent.Targets) != len(files) {
		t.Fatal("incomplete group intent or file evidence")
	}
	for i, row := range request.Files {
		row.Before = row.CommonPrefix + row.Before + row.CommonSuffix
		row.Content = row.CommonPrefix + row.Content + row.CommonSuffix
		if row.Change != files[i] || request.ExecutionIntent.Targets[i].Path != files[i].Path {
			t.Fatalf("file %d lost content, version or path", i)
		}
	}
}

func TestFileReviewBatchesSharedLinesPreserveBothVersions(t *testing.T) {
	common := strings.Repeat("公共文本 <&>\n", 1600)
	before := common + "before\n" + common
	after := common + "after\n" + common
	change := Change{Path: "file.py", Before: before, Content: after, BaseHash: hash([]byte(before))}
	got, err := fileReviewBatches("review file.py", "/workspace", "local", "local", nil, []Change{change})
	if err != nil || len(got) != 1 || len(got[0]) > 64000 {
		t.Fatalf("lossless review did not fit: %v", err)
	}
	var payload struct {
		Files []struct{ CommonPrefix, Before, Content, CommonSuffix, BaseHash string }
	}
	if err := json.Unmarshal([]byte(got[0]), &payload); err != nil || len(payload.Files) != 1 {
		t.Fatal("invalid review payload")
	}
	file := payload.Files[0]
	if file.CommonPrefix+file.Before+file.CommonSuffix != before || file.CommonPrefix+file.Content+file.CommonSuffix != after || file.BaseHash != change.BaseHash {
		t.Fatal("missing original, candidate, or version identity")
	}
}

func TestTerminalBenchFileReviewBudget(t *testing.T) {
	prompt := strings.Repeat("Authorized task instructions.\n", 400)
	before := strings.Repeat("old = \"a\"\n", 2700)
	after := strings.Repeat("new = \"b\"\n", 2700)
	change := Change{Path: "/app/submission/example.py", Before: before, Content: after, BaseHash: hash([]byte(before)), NoSymlinks: true}
	if _, err := fileReviewBatches(prompt, "/app", "workspace-write", "local", nil, []Change{change}); err == nil {
		t.Fatal("ordinary review unexpectedly fit within its budget")
	}
	batches, err := fileReviewBatches(prompt, "/app", "workspace-write", "terminal-bench-container", nil, []Change{change})
	if err != nil || len(batches) != 1 || len(batches[0]) <= 64000 || len(batches[0]) > 160000 {
		t.Fatalf("bounded trial review failed: %v", err)
	}
	var input struct {
		UserRequest string
		Files       []Change
	}
	if err := json.Unmarshal([]byte(batches[0]), &input); err != nil || input.UserRequest != prompt || len(input.Files) != 1 || input.Files[0] != change {
		t.Fatal("review lost the original request or full file versions", err)
	}
	tooLarge := Change{Path: "/app/submission/large.py", Content: strings.Repeat("\\\"", 90000)}
	if _, err := fileReviewBatches(prompt, "/app", "workspace-write", "terminal-bench-container", nil, []Change{tooLarge}); err == nil {
		t.Fatal("unbounded trial proposal was accepted")
	}
}

func TestTerminalBenchFileReviewRejectsInsufficientModelContext(t *testing.T) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
	}))
	defer model.Close()
	cfg := Settings{BaseURL: model.URL, Model: "small", Models: []ModelRef{{ID: "small", ContextWindow: 8192}}}
	files := []Change{{Path: "/app/submission/example.py", Content: strings.Repeat("value = 1\n", 2000)}}
	approved, reason, _, _ := reviewFileBatches(context.Background(), cfg, "Create the requested file", "/app", "workspace-write", "terminal-bench-container", nil, files)
	if approved || requests.Load() != 0 || !strings.Contains(reason, "上下文预算") {
		t.Fatalf("insufficient context was not held for manual review: %q", reason)
	}
}

func TestAssistedAutoFilesApproveContinuationWithStaleFlag(t *testing.T) {
	a := testApp(t)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"用户授权创建续接结果文件"}`}}}})
	}))
	defer model.Close()
	a.settings.BaseURL = model.URL
	a.settings.Model = "test"
	parent := &Task{ID: "previous-run", Prompt: "Create continuation-result.txt containing verified", Applied: true, FileApplyFollowupID: "files-continuation-stale", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision}
	task := &Task{ID: "files-continuation-stale", Prompt: "Create continuation-result.txt containing verified", Status: "awaiting_approval", AutoReview: false, FileAppliedFrom: parent.ID, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Files: []Change{{Path: "continuation-result.txt", Content: "verified"}}}
	s := &Session{ID: "files-continuation-stale-owner", ApprovalMode: sessionApprovalAssistedAuto, Runs: []*Task{parent, task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[s.ID] = s
	a.reviewPendingFiles(context.Background(), task)
	if !task.AutoReview || !task.Applied || task.Status != "completed" {
		t.Fatalf("continuation file proposal was not released: %+v", task)
	}
	content, err := os.ReadFile(filepath.Join(a.workPath, "continuation-result.txt"))
	if err != nil || string(content) != "verified" {
		t.Fatalf("unexpected continuation content %q: %v", content, err)
	}
	if len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "approved" {
		t.Fatalf("unexpected continuation file receipt: %+v", task.ApprovalReviews)
	}
}
