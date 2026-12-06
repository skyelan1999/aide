package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func instructionFixture(files map[string]string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		body, ok := files[name]
		if !ok {
			return nil, os.ErrNotExist
		}
		return []byte(body), nil
	}
}

func TestProjectInstructionsLayerImportsAndDedup(t *testing.T) {
	files := map[string]string{
		"AIDE.md":               "ROOT_RULE\n@shared/common.md",
		"AGENTS.md":             "MUST_NOT_WIN_WHEN_AIDE_EXISTS",
		"shared/common.md":      "SHARED_RULE",
		"pkg/AGENTS.md":         "PKG_RULE\n@../shared/common.md",
		"pkg/api/AGENTS.md":     "API_RULE",
		"pkg/api/AIDE.md":       "LOCAL_AIDE_WINS",
		"pkg/other/AGENTS.md":   "SHARED_RULE",
		"pkg/other/ignored.txt": "not loaded",
	}
	sections, err := loadProjectInstructionSections([]string{".", "pkg", "pkg/api"}, instructionFixture(files))
	if err != nil {
		t.Fatal(err)
	}
	got := renderProjectInstructions(sections)
	for _, want := range []string{"ROOT_RULE", "SHARED_RULE", "PKG_RULE", "LOCAL_AIDE_WINS"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
	for _, unwanted := range []string{"MUST_NOT_WIN_WHEN_AIDE_EXISTS", "API_RULE"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("unexpected %q in %s", unwanted, got)
		}
	}
	if strings.Count(got, "SHARED_RULE") != 1 {
		t.Fatalf("shared import was not content/path deduplicated: %s", got)
	}
}

func TestProjectInstructionsRejectCyclesTraversalAndOversize(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"cycle":     {"AIDE.md": "@nested/AIDE.md", "nested/AIDE.md": "@../AIDE.md"},
		"traversal": {"AIDE.md": "@../../secret.md", "../../secret.md": "SECRET"},
		"oversize":  {"AIDE.md": strings.Repeat("x", projectInstructionFileLimit+1)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadProjectInstructionSections([]string{"."}, instructionFixture(files))
			if err == nil {
				t.Fatal("expected invalid project instructions to be rejected")
			}
		})
	}
}

func TestProjectInstructionMissingFile(t *testing.T) {
	sections, err := loadProjectInstructionSections([]string{"."}, func(string) ([]byte, error) { return nil, errors.New("permission denied") })
	if err == nil || sections != nil {
		t.Fatal("non-missing read errors must not be treated as empty instructions")
	}
}

func TestProjectInstructionRootSnapshotAndDirectoryInjection(t *testing.T) {
	a := testApp(t)
	root := a.workspace.Name()
	if err := os.WriteFile(filepath.Join(root, "AIDE.md"), []byte("ROOT_SENTINEL_ONE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg", "api"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "AGENTS.md"), []byte("PKG_SENTINEL"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "api", "AIDE.md"), []byte("API_SENTINEL"), 0o600); err != nil {
		t.Fatal(err)
	}
	sections, err := a.loadRootProjectInstructions()
	if err != nil {
		t.Fatal(err)
	}
	task := &Task{ID: "instructions", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(), ProjectInstructionContext: renderProjectInstructions(sections)}
	recordProjectInstructionSources(task, sections)
	a.mu.Lock()
	preview := a.buildContextPreviewWithTask(nil, "do work", "chat", "", nil, a.settings, ProfileParams{}, true, a.currentExecutionPolicy(), HarnessConfig{}, task)
	a.mu.Unlock()
	if len(preview.Messages) == 0 || !strings.Contains(preview.Messages[0].Content, "ROOT_SENTINEL_ONE") {
		t.Fatal("root instruction missing from first provider context")
	}
	if err := os.WriteFile(filepath.Join(root, "AIDE.md"), []byte("ROOT_SENTINEL_CHANGED"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	rebuilt := a.buildContextPreviewWithTask(nil, "continue after compaction", "chat", "", nil, a.settings, ProfileParams{}, true, a.currentExecutionPolicy(), HarnessConfig{}, task)
	a.mu.Unlock()
	if !strings.Contains(rebuilt.Messages[0].Content, "ROOT_SENTINEL_ONE") || strings.Contains(rebuilt.Messages[0].Content, "ROOT_SENTINEL_CHANGED") {
		t.Fatal("run snapshot did not keep a stable root instruction prefix")
	}
	call := testToolCall("read_file", `{"path":"pkg/api/code.go"}`)
	call.ID = "read-api"
	messages := a.projectInstructionMessagesForRead(task, call, ToolResult{OK: true})
	joined := ""
	for _, message := range messages {
		joined += message.Content
	}
	for _, want := range []string{"PKG_SENTINEL", "API_SENTINEL"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing directory instruction %q: %s", want, joined)
		}
	}
	if again := a.projectInstructionMessagesForRead(task, call, ToolResult{OK: true}); len(again) != 0 {
		t.Fatalf("directory instructions injected twice: %#v", again)
	}
}
