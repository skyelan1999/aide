package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestShellApprovalExecutionIntentKeepsUnknownsExplicit(t *testing.T) {
	intent := shellApprovalExecutionIntentFor("/workspace/project", "workspace-write", "local")
	if intent.Action == "" || intent.WorkingDirectory != "/workspace/project" || intent.TargetScopeWarning == "" || intent.Impact == "" {
		t.Fatalf("incomplete shell intent: %+v", intent)
	}
	if intent.SandboxMode != "workspace-write" || intent.WorkspaceMode != "local" || intent.ContainerIsolationNote == "" {
		t.Fatalf("execution environment omitted from intent: %+v", intent)
	}
	if shellApprovalExecutionIntent("/workspace/project").SandboxMode != "" {
		t.Fatal("compatibility intent unexpectedly claims environment facts")
	}
}

func TestShellApprovalIntentDescribesOnlyProvableGitRemoval(t *testing.T) {
	intent := shellApprovalExecutionIntentForCommand("git rm -- docs/old.md", "/workspace/project", "workspace-write", "local")
	if len(intent.CommandSteps) != 1 || intent.CommandSteps[0] != "git rm" {
		t.Fatalf("command not summarized: %+v", intent)
	}
	if len(intent.Targets) != 1 || intent.Targets[0].Path != "docs/old.md" || intent.ParseStatus == "" {
		t.Fatalf("literal target not summarized: %+v", intent)
	}
	unknown := shellApprovalExecutionIntentForCommand("git rm -- $(cat target)", "/workspace/project", "workspace-write", "local")
	if len(unknown.Targets) != 0 || unknown.ParseStatus == "" || unknown.TargetScopeWarning == "" {
		t.Fatalf("dynamic target was presented as known: %+v", unknown)
	}
}

func TestFileApprovalExecutionIntentMatchesPendingTargets(t *testing.T) {
	files := []Change{
		{Path: "new.md", Content: "new"},
		{Path: "existing.md", Content: "updated", Before: "old", BaseHash: "sha"},
		{Path: "done.md", Content: "done", Applied: true},
	}
	intent := fileApprovalExecutionIntent(files)
	if len(intent.Targets) != 2 {
		t.Fatalf("intent includes applied or omits pending files: %+v", intent.Targets)
	}
	if intent.Targets[0].Path != "new.md" || intent.Targets[0].Action != "创建新文件" {
		t.Fatalf("wrong new-file intent: %+v", intent.Targets[0])
	}
	if intent.Targets[1].Path != "existing.md" || intent.Targets[1].Action != "写入/修改文件" {
		t.Fatalf("wrong modification intent: %+v", intent.Targets[1])
	}
	if intent.Impact == "" {
		t.Fatal("missing write impact")
	}
}

func TestApprovalCommandNeedsManualUsesParsedExecutable(t *testing.T) {
	for _, command := range []string{"rm file.txt", "env X=1 sudo id", "echo safe && chmod 600 file", "git rm -r -- old-dir", "git rm -- .git/config"} {
		if reason, blocked := approvalCommandNeedsManual(command); !blocked || reason == "" {
			t.Errorf("dangerous command was not blocked: %q", command)
		}
	}
	for _, command := range []string{`echo "rm is a tool name"`, "cat ./chown-notes.txt", "printf 'sudo is prohibited'", "git status -- .gitignore", "git rm -- docs/old.md"} {
		if reason, blocked := approvalCommandNeedsManual(command); blocked {
			t.Errorf("safe parsed command was falsely blocked: %q (%s)", command, reason)
		}
	}
	if reason, blocked := approvalCommandNeedsManual("echo safe; rm file.txt"); !blocked || reason == "" {
		t.Fatalf("dangerous token in unsupported syntax was not kept manual: %q %v", reason, blocked)
	}
}

func TestApprovalGitRmTargetIsSingleSafeRelativePath(t *testing.T) {
	for _, command := range []string{"git rm file.txt", "git rm -- 'docs/old file.md'"} {
		if _, ok := approvalGitRmTarget(command); !ok {
			t.Errorf("valid literal Git removal rejected: %q", command)
		}
	}
	for _, command := range []string{"git rm -r -- dir", "git rm -- .git/config", "git rm -- ../outside", "git rm -- a b", "git rm -- file && git status", "git rm -- $(cat target)"} {
		if target, ok := approvalGitRmTarget(command); ok {
			t.Errorf("unsafe or ambiguous Git removal accepted: %q -> %q", command, target)
		}
	}
}

// ── approval_purpose_test.go ──
func TestApprovalPurposeForFileProposalAndReceipt(t *testing.T) {
	a := testApp(t)
	docs := bindProposalDocs(t, a, "purpose-docs")
	s, task := documentProposalTask(a)
	task.AutoReview = false
	purpose := map[string]string{"goal": "生成运维说明", "reason": "交付用户要求的处理流程"}
	for _, source := range []string{"", systemDocsSource} {
		args, _ := json.Marshal(map[string]any{"source": source, "path": "purpose.md", "content": "# Instructions\n", approvalPurposeField: purpose})
		if got := a.executeToolCall(context.Background(), readCall("write_file", string(args)), task, nil); !strings.Contains(got, "提案") {
			t.Fatal(got)
		}
	}
	if len(task.Files) != 2 {
		t.Fatal(task.Files)
	}
	for _, file := range task.Files {
		if file.ApprovalPurpose == nil || file.ApprovalPurpose.Goal != purpose["goal"] || file.ApprovalPurpose.Reason != purpose["reason"] {
			t.Fatalf("missing purpose for %q", proposalDisplayPath(file))
		}
	}
	for _, dir := range []string{docs, a.workPath} {
		if _, err := os.Stat(filepath.Join(dir, "purpose.md")); !os.IsNotExist(err) {
			t.Fatalf("a model purpose authorized a write: %v", err)
		}
	}
	original := approvalFilesFingerprint(task.Files)
	noPurpose := append([]Change(nil), task.Files...)
	for i := range noPurpose {
		noPurpose[i].ApprovalPurpose = nil
	}
	if original != approvalFilesFingerprint(noPurpose) {
		t.Fatal("explanation changed exact authorization fingerprints")
	}
	requireStatus(t, request(a, "POST", "/api/sessions/"+s.ID+"/runs/"+task.ID+"/apply", nil), 200)
	a.mu.Lock()
	raw, err := json.Marshal(s)
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var restored Session
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	records := restored.Runs[0].ApprovalReviews
	last := records[len(records)-1]
	if last.Fingerprint != approvalFingerprint(original) || len(last.FilePurposes) != 2 ||
		last.FilePurposes[0].Path == last.FilePurposes[1].Path || last.FilePurposes[0].Purpose.Goal != purpose["goal"] {
		t.Fatalf("incorrect persisted receipt: %+v", last)
	}
}

func TestApprovalPurposeIsBoundedAndDoesNotInventLegacyText(t *testing.T) {
	purpose := parseApprovalPurpose(map[string]any{"goal": " \u202e 备份\t 输出 ", "reason": strings.Repeat("需", 500)})
	if purpose.Goal != "备份 输出" || utf8.RuneCountInString(purpose.Reason) != approvalPurposeTextLimit {
		t.Fatalf("unexpected normalization: %+v", purpose)
	}
	if parseApprovalPurpose(map[string]any{"goal": "目的只有一半"}) != nil {
		t.Fatal("incomplete explanation was invented")
	}
	var old struct {
		Files   []Change         `json:"files"`
		Reviews []ApprovalReview `json:"reviews"`
	}
	if err := json.Unmarshal([]byte(`{"files":[{"path":"legacy.md","content":"old"}],"reviews":[{"command":"mkdir reports","status":"confirmed"}]}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Files[0].ApprovalPurpose != nil || old.Reviews[0].Purpose != nil {
		t.Fatal("old records must not acquire a fabricated explanation")
	}
}
