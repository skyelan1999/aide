package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func bindProposalDocs(t *testing.T, a *App, name string) string {
	t.Helper()
	dir := filepath.Join(a.workPath, name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "PUT", "/api/workspace-config", map[string]any{"docs": map[string]any{"location": "local", "path": "/workspace/" + name}}), 200)
	return dir
}
func documentProposalTask(a *App) (*Session, *Task) {
	task := &Task{ID: "doc-run", Status: "awaiting_approval", WorkspaceID: a.wsID(), AutoReview: true, Prompt: "Create report.md in the configured automatic documents directory"}
	s := &Session{ID: "doc-owner", Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[s.ID] = s
	return s, task
}
func proposeDocument(a *App, task *Task, versions map[string]Change, p, content string) (string, error) {
	return a.recordToolProposal(task, versions, map[string]any{"type": "file", "source": systemDocsSource, "path": p, "content": content})
}
func TestDocumentProposalBindingAndMixedPaths(t *testing.T) {
	a := testApp(t)
	docs := bindProposalDocs(t, a, "docs-A")
	s, task := documentProposalTask(a)
	if _, err := proposeDocument(a, task, nil, "report.md", "document"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.recordToolProposal(task, nil, map[string]any{"type": "file", "path": "report.md", "content": "workspace"}); err != nil {
		t.Fatal(err)
	}
	if len(task.Files) != 2 || task.Files[0].Source != systemDocsSource || task.Files[1].Source != "" {
		t.Fatalf("source collision: %+v", task.Files)
	}
	if _, err := os.Stat(filepath.Join(docs, "report.md")); !os.IsNotExist(err) {
		t.Fatal("proposal wrote before approval")
	}
	if a.pendingNewFileRead(task, "report.md", systemDocsSource) == "" {
		t.Fatal("missing pending source receipt")
	}
	before := approvalFilesFingerprint(task.Files)
	changed := append([]Change(nil), task.Files...)
	changed[0].TargetPath += "-other"
	if before == approvalFilesFingerprint(changed) {
		t.Fatal("approval ignores destination")
	}
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	for p, want := range map[string]string{filepath.Join(docs, "report.md"): "document", filepath.Join(a.workPath, "report.md"): "workspace"} {
		b, err := os.ReadFile(p)
		if err != nil || string(b) != want {
			t.Fatalf("%s: %s %v", p, b, err)
		}
	}
	a.recordReviewedFileResult(task)
	// Applying a file schedules an automatic verified receipt/follow-up. Keep
	// direct session-pointer assertions under the same ownership lock as that
	// background writer; normal API reads already take this lock.
	a.mu.Lock()
	defer a.mu.Unlock()
	if !strings.Contains(task.Steps[len(task.Steps)-1].Content, "自动系统文档 / report.md") || !strings.Contains(task.Steps[len(task.Steps)-1].Content, "读回一致") {
		t.Fatal("receipt did not use document binding")
	}
	// Persisted origin and destination survive normal session JSON round trips.
	raw, _ := json.Marshal(s)
	var restored Session
	if err := json.Unmarshal(raw, &restored); err != nil || restored.Runs[0].Files[0] != task.Files[0] {
		t.Fatal("destination not persisted")
	}
}
func TestDocumentProposalQualifiedConversationLink(t *testing.T) {
	a := testApp(t)
	docs := bindProposalDocs(t, a, "docs-A")
	s, task := documentProposalTask(a)
	name := "Design Spec/双相机 (方案B) #1.drawio"
	if err := os.MkdirAll(filepath.Join(docs, "Design Spec"), 0755); err != nil {
		t.Fatal(err)
	}
	out, err := proposeDocument(a, task, nil, name, "<mxfile/>")
	const href = "/sources/system-docs/Design%20Spec/%E5%8F%8C%E7%9B%B8%E6%9C%BA%20%28%E6%96%B9%E6%A1%88B%29%20%231.drawio"
	if err != nil || !strings.Contains(out, "[应用后打开文件](<"+href+">)") {
		t.Fatalf("proposal must return a source-qualified path without host details: %q, %v", out, err)
	}
	q := "?path=Design%20Spec/%E5%8F%8C%E7%9B%B8%E6%9C%BA%20%28%E6%96%B9%E6%A1%88B%29%20%231.drawio"
	requireStatus(t, request(a, "GET", "/api/file"+q+"&source=system-docs", nil), 400)
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	read := request(a, "GET", "/api/file"+q+"&source=system-docs", nil)
	requireStatus(t, read, 200)
	if !strings.Contains(read.Body.String(), "source:system-docs") || !strings.Contains(read.Body.String(), "mxfile") {
		t.Fatalf("unexpected source or content: %s", read.Body)
	}
	requireStatus(t, request(a, "GET", "/api/file"+q+"&root=workspace", nil), 400)
}

func TestDocumentProposalBindingChangeRejectsOldApproval(t *testing.T) {
	a := testApp(t)
	old := bindProposalDocs(t, a, "docs-A")
	s, task := documentProposalTask(a)
	if _, err := proposeDocument(a, task, nil, "report.md", "A"); err != nil {
		t.Fatal(err)
	}
	next := bindProposalDocs(t, a, "docs-B")
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 409)
	for _, dir := range []string{old, next} {
		if _, err := os.Stat(filepath.Join(dir, "report.md")); !os.IsNotExist(err) {
			t.Fatal("stale proposal wrote a file")
		}
	}
	if _, err := proposeDocument(a, task, nil, "report.md", "B"); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	b, _ := os.ReadFile(filepath.Join(next, "report.md"))
	if string(b) != "B" {
		t.Fatal("new binding not followed")
	}
}
func TestDocumentProposalExistingAttachmentAndVersion(t *testing.T) {
	a := testApp(t)
	dir := bindProposalDocs(t, a, "docs-A")
	s, task := documentProposalTask(a)
	p := filepath.Join(dir, "report.md")
	os.WriteFile(p, []byte("before"), 0644)
	if _, err := proposeDocument(a, task, nil, "report.md", "after"); err == nil {
		t.Fatal("unattached original accepted")
	}
	_, _, versions, err := a.attachmentContext([]Attachment{{Root: "source", Source: systemDocsSource, Path: "report.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = proposeDocument(a, task, versions, "report.md", "after"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	eligible := a.newProposalTargetEligibleLocked(task.Files[0])
	a.mu.Unlock()
	if eligible {
		t.Fatal("existing file auto-eligible")
	}
	s.ApprovalMode = sessionApprovalAssistedAuto
	task.Prompt = "Update the attached report.md"
	s.Messages[0].Content = task.Prompt
	a.reviewPendingFiles(context.Background(), task)
	if task.Applied || task.Status != "awaiting_approval" || task.ApprovalState != "manual" || len(task.ApprovalReviews) != 1 ||
		task.ApprovalReviews[0].Source != "system" || !strings.Contains(task.ApprovalReviews[0].Reason, "已有引用文件") {
		t.Fatalf("expected manual reference decision: %+v", task.ApprovalReviews)
	}
	os.WriteFile(p, []byte("outside edit"), 0644)
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 409)
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/ignore", map[string]string{"snapshot": ignoreFileSnapshot(s, task)}), 200)
	if task.Status != "cancelled" || task.Applied || len(a.humanApprovalEventsLocked()) != 0 {
		t.Fatal("ignored reference is still awaiting confirmation")
	}
	b, _ := os.ReadFile(p)
	if string(b) != "outside edit" {
		t.Fatal("version conflict overwritten")
	}
}
func TestDocumentProposalReadsExistingMarkdownFromSameSource(t *testing.T) {
	for _, test := range []struct {
		name   string
		before string
	}{
		{"complete", "# Existing report\n"},
		{"segmented", strings.Repeat("x", maxReadToolWindow) + "\n尾段\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := testApp(t)
			enableMarkdownHistory(t, a)
			dir := bindProposalDocs(t, a, "docs-A")
			s, task := documentProposalTask(a)
			const name = "report.md"
			const next = "# Updated report\n"
			target := filepath.Join(dir, name)
			if err := os.WriteFile(target, []byte(test.before), 0600); err != nil {
				t.Fatal(err)
			}
			read := func(offset *int) string {
				t.Helper()
				args := map[string]any{"source": systemDocsSource, "path": name}
				if offset != nil {
					args["byteOffset"] = *offset
				}
				raw, _ := json.Marshal(args)
				var call ToolCall
				call.Function.Name, call.Function.Arguments = "read_file", string(raw)
				return a.executeToolCall(context.Background(), call, task, nil)
			}
			out := read(nil)
			if test.name == "complete" {
				if out != test.before {
					t.Fatalf("read_file did not return the whole file: %q", out)
				}
			} else {
				offset := maxReadToolWindow
				if !strings.Contains(out, "byteOffset="+strconv.Itoa(offset)) {
					t.Fatalf("read_file omitted the continuation: %.300s", out)
				}
				if _, err := proposeDocument(a, task, nil, name, next); err == nil || !strings.Contains(err.Error(), "继续读取剩余字节") {
					t.Fatalf("incomplete read accepted: %v", err)
				}
				// Ranges observed at different versions cannot complete a snapshot.
				edited := []byte(test.before)
				edited[0] = 'y'
				if err := os.WriteFile(target, edited, 0600); err != nil {
					t.Fatal(err)
				}
				if out := read(&offset); !strings.HasSuffix(out, "\n尾段\n") || !strings.Contains(out, "本段已到文件末尾") {
					t.Fatalf("read_file omitted the remaining bytes: %.300s", out)
				}
				if _, err := proposeDocument(a, task, nil, name, next); err == nil {
					t.Fatal("ranges from different file versions accepted")
				}
				read(nil)
				test.before = string(edited)
			}
			if _, err := proposeDocument(a, task, nil, name, next); err != nil {
				t.Fatal(err)
			}
			if got := task.Files[0].BaseHash; got != hash([]byte(test.before)) {
				t.Fatalf("wrong full-file baseline: %s", got)
			}
			if current, err := os.ReadFile(target); err != nil || string(current) != test.before {
				t.Fatal("proposal changed the original before approval", err)
			}
			requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
			if current, err := os.ReadFile(target); err != nil || string(current) != next {
				t.Fatal("approved update did not reach the original", err)
			}
			identity, _, err := a.historyTarget(systemDocsSource, name)
			if err != nil {
				t.Fatal(err)
			}
			index, err := loadMarkdownIndex(a.markdownHistoryDir(identity), name)
			if err != nil || len(index.Versions) != 2 || index.Versions[0].Content != hash([]byte(test.before)) || index.Versions[1].Content != hash([]byte(next)) {
				t.Fatalf("history omitted the original or updated body: %+v %v", index.Versions, err)
			}
		})
	}
}

func TestDocumentProposalToolsRejectStaleOrReboundRead(t *testing.T) {
	for _, rebind := range []bool{false, true} {
		a := testApp(t)
		dir := bindProposalDocs(t, a, "docs-A")
		s, task := documentProposalTask(a)
		const name = "report.md"
		const before = "# Report\n"
		target := filepath.Join(dir, name)
		if err := os.WriteFile(target, []byte(before), 0600); err != nil {
			t.Fatal(err)
		}
		var read ToolCall
		read.Function.Name = "read_file"
		read.Function.Arguments = `{"source":"system-docs","path":"report.md"}`
		if got := a.executeToolCall(context.Background(), read, task, nil); got != before {
			t.Fatalf("unexpected read: %q", got)
		}
		if rebind {
			other := bindProposalDocs(t, a, "docs-B")
			if err := os.WriteFile(filepath.Join(other, name), []byte(before), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := proposeDocument(a, task, nil, name, "# Changed\n"); err == nil {
				t.Fatal("read baseline survived a change to the source binding")
			}
			continue
		}
		if _, err := proposeDocument(a, task, nil, name, "# Changed\n"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("# External edit\n"), 0600); err != nil {
			t.Fatal(err)
		}
		requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 409)
		if got, err := os.ReadFile(target); err != nil || string(got) != "# External edit\n" {
			t.Fatal("external edit overwritten", err)
		}
	}
}

func TestDocumentProposalRejectsUnavailableAndEscapedBinding(t *testing.T) {
	a := testApp(t)
	_, task := documentProposalTask(a)
	if _, err := proposeDocument(a, task, nil, "report.md", "x"); err == nil {
		t.Fatal("empty binding fell back")
	}
	dir := bindProposalDocs(t, a, "docs-A")
	task.WorkspaceID = a.wsID()
	for _, p := range []string{"../outside.md", "/absolute.md", "."} {
		if _, err := proposeDocument(a, task, nil, p, "x"); err == nil {
			t.Fatalf("unsafe %s", p)
		}
	}
	os.Symlink(t.TempDir(), filepath.Join(dir, "escape"))
	if _, err := proposeDocument(a, task, nil, "escape/report.md", "x"); err == nil {
		t.Fatal("escaping symlink accepted")
	}
	a.mu.Lock()
	for i := range a.sourceRegistry.Sources {
		if a.sourceRegistry.Sources[i].ID == systemDocsSource {
			a.sourceRegistry.Sources[i].AIHiddenWorkspaces = []string{a.wsID()}
		}
	}
	a.mu.Unlock()
	if _, err := proposeDocument(a, task, nil, "report.md", "x"); err == nil {
		t.Fatal("hidden documents accepted")
	}
}
func TestDocumentProposalIndependentReviewUsesBoundRoot(t *testing.T) {
	a := testApp(t)
	dir := bindProposalDocs(t, a, "docs-A")
	s, task := documentProposalTask(a)
	if _, err := proposeDocument(a, task, nil, "report.md", "reviewed"); err != nil {
		t.Fatal(err)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Messages []Message }
		json.NewDecoder(r.Body).Decode(&payload)
		if !strings.Contains(payload.Messages[1].Content, "/workspace/docs-A/report.md") {
			t.Error("review omitted configured destination")
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"low","withinWorkspace":true,"authorized":true,"reason":"authorized document target"}`}}}})
	}))
	defer model.Close()
	a.settings.BaseURL = model.URL
	a.settings.Model = "test"
	a.reviewPendingFiles(context.Background(), task)
	if task.ApprovalState != "recommended" || task.Applied {
		t.Fatal("bound document did not wait for the recommendation window")
	}
	if _, err := os.Stat(filepath.Join(dir, "report.md")); !os.IsNotExist(err) {
		t.Fatal("bound document written before its guarded callback", err)
	}
	a.applyRecommendedFiles(s.ID, task.ID, task.approvalGeneration)
	b, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil || string(b) != "reviewed" || !task.Applied {
		t.Fatalf("not applied to binding: %s %v %+v", b, err, task.ApprovalReviews)
	}
}

func TestSourceProposalVisibilityAndWriteLocks(t *testing.T) {
	for _, mode := range []string{"allowed", "readonly", "hidden", "disabled", "moved", "removed", "sandbox"} {
		t.Run(mode, func(t *testing.T) {
			a := testApp(t)
			dir := filepath.Join(a.workPath, "reference-a")
			os.MkdirAll(dir, 0755)
			source := sourceBody("chosen-ref", "Chosen reference", "local", map[string]any{"path": "/workspace/reference-a"}, true)
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []any{source}}), 200)
			s, task := documentProposalTask(a)
			args, _ := json.Marshal(map[string]any{"source": "chosen-ref", "path": "report.md", "content": "reference deliverable"})
			call := ToolCall{}
			call.Function.Name = "write_file"
			call.Function.Arguments = string(args)
			out := a.executeToolCall(context.Background(), call, task, nil)
			if !strings.Contains(out, "已生成文件修改提案") || len(task.Files) != 1 || task.Files[0].Source != "chosen-ref" {
				t.Fatalf("tool not routed to reference: %s", out)
			}
			if mode == "readonly" {
				source["rw"] = false
			}
			if mode == "hidden" {
				source["aiHiddenWorkspaces"] = []string{a.wsID()}
			}
			if mode == "disabled" {
				source["enabled"] = false
			}
			if mode == "moved" {
				os.MkdirAll(filepath.Join(a.workPath, "reference-b"), 0755)
				source["config"] = map[string]any{"path": "/workspace/reference-b"}
			}
			refs := []any{source}
			if mode == "removed" {
				refs = []any{}
			}
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": refs}), 200)
			if mode == "sandbox" {
				a.settings.SandboxMode = "read-only"
			}
			response := request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil)
			if mode == "allowed" {
				requireStatus(t, response, 200)
				b, err := os.ReadFile(filepath.Join(dir, "report.md"))
				if err != nil || string(b) != "reference deliverable" {
					t.Fatal("reference destination missing")
				}
			} else {
				if response.Code != 409 && response.Code != 403 {
					t.Fatalf("unlocked via %s: %d %s", mode, response.Code, response.Body)
				}
				if _, err := os.Stat(filepath.Join(dir, "report.md")); !os.IsNotExist(err) {
					t.Fatal("locked reference written")
				}
			}
			if _, err := os.Stat(filepath.Join(a.workPath, "report.md")); !os.IsNotExist(err) {
				t.Fatal("silently fell back to workspace")
			}
		})
	}
}
func TestSourceProposalRejectsLockedCreation(t *testing.T) {
	for _, mode := range []string{"readonly", "hidden", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			a := testApp(t)
			os.MkdirAll(filepath.Join(a.workPath, "reference"), 0755)
			src := sourceBody("ref", "Reference", "local", map[string]any{"path": "/workspace/reference"}, true)
			if mode == "readonly" {
				src["rw"] = false
			}
			if mode == "hidden" {
				src["aiHiddenWorkspaces"] = []string{a.wsID()}
			}
			if mode == "disabled" {
				src["enabled"] = false
			}
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []any{src}}), 200)
			_, task := documentProposalTask(a)
			if _, err := a.recordToolProposal(task, nil, map[string]any{"type": "file", "source": "ref", "path": "report.md", "content": "x"}); err == nil {
				t.Fatal("locked source accepted proposal")
			}
		})
	}
}
func TestSourceProposalIndependentSFTP(t *testing.T) {
	a := testApp(t)
	reliabilitySSHStub(t, a, true)
	remote := t.TempDir()
	attachOwnedSFTPProtocol(t, a, "", "", "")
	src := registerReliabilitySource(a, Source{ID: "remote-ref", RW: true, Config: SourceConfig{Path: remote, Host: "fixture.example", Username: "fixture", Auth: "none"}})
	log := filepath.Join(t.TempDir(), "batches")
	a.sftpBin = filepath.Join(t.TempDir(), "sftp")
	writeStub(t, a.sftpBin, `#!/bin/sh
while IFS= read -r line; do
 printf '%s\n' "$line" >> `+shellQuote(log)+`
 eval "set -- $line"
 case "$1" in
 get) if [ ! -f `+shellQuote(remote)+`/"$(basename "$2")" ]; then printf 'File "%s" not found.\n' "$2" >&2; exit 1; fi; cp `+shellQuote(remote)+`/"$(basename "$2")" "$3" || exit 1 ;;
 put) cp "$3" `+shellQuote(remote)+`/"$(basename "$4")" || exit 1 ;;
 rename) mv `+shellQuote(remote)+`/"$(basename "$2")" `+shellQuote(remote)+`/"$(basename "$3")" || exit 1 ;;
 esac
done
`)
	s, task := documentProposalTask(a)
	if _, err := a.recordToolProposal(task, nil, map[string]any{"type": "file", "source": src.ID, "path": "report.md", "content": "remote document"}); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	b, err := os.ReadFile(filepath.Join(remote, "report.md"))
	if err != nil || string(b) != "remote document" {
		t.Fatalf("SFTP destination: %s %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(a.workPath, "report.md")); !os.IsNotExist(err) {
		t.Fatal("source proposal wrote into workspace instead of source root")
	}
	entries, err := os.ReadDir(remote)
	if err != nil || len(entries) != 1 {
		t.Fatalf("source write left staging files: %v %v", entries, err)
	}
}

func TestAppliedBoundSourceLeavesRequestedArtifactPendingExecution(t *testing.T) {
	a := testApp(t)
	docs := bindProposalDocs(t, a, "docs-A")
	s, task := documentProposalTask(a)
	task.Prompt = "生成 STEP 文件"
	task.WorkspaceRev = a.wsRevision
	task.Mode = "chat"
	const source = "# fixture generator; never executed\n"
	if _, err := proposeDocument(a, task, nil, "build.py", source); err != nil {
		t.Fatal(err)
	}
	if err := a.prepareTaskDeliveryBaseline(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if err := a.checkTaskDelivery(task, "源码等待正常应用"); err != nil || task.Delivery == nil || task.Delivery.State != "pending_approval" {
		t.Fatalf("approval handoff failed: %v %+v", err, task.Delivery)
	}
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	got, err := os.ReadFile(filepath.Join(docs, "build.py"))
	if err != nil || string(got) != source || !task.Applied {
		t.Fatalf("bound source was not saved: %v, applied=%v", err, task.Applied)
	}
	if task.Delivery == nil || task.Delivery.State != "pending_execution" || len(task.Delivery.Artifacts) != 0 || task.DeliveryBaseline == nil {
		t.Fatalf("bound source stayed awaiting approval or was mistaken for STEP: %+v", task.Delivery)
	}
}
