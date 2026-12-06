package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceDiffIncludesHeadAndUntrackedFiles(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.email", "aide@example.invalid")
	runGit("config", "user.name", "Aide Test")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "tracked.txt")
	runGit("commit", "-qm", "initial")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("after\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	repo := &gitHistoryRepo{bin: "git", base: dir, dir: dir}
	oid, err := repo.resolve(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	result, err := buildWorkspaceDiff(context.Background(), repo, root, oid)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(result.Files, ",")
	if !strings.Contains(joined, "tracked.txt") || !strings.Contains(joined, "new.txt") {
		t.Fatalf("missing changed files: %#v", result.Files)
	}
	if !strings.Contains(result.Patch, "-before") || !strings.Contains(result.Patch, "+after") || !strings.Contains(result.Patch, "+new") {
		t.Fatalf("missing tracked or untracked patch:\n%s", result.Patch)
	}
	_, defaultOID, err := resolveWorkspaceDefaultBranch(context.Background(), repo)
	if err != nil || defaultOID != oid {
		t.Fatalf("local default branch fallback failed: %q, %v", defaultOID, err)
	}
}

func TestWorkspaceDiffSupportsLinkedWorktreeGitDir(t *testing.T) {
	parent := t.TempDir()
	mainDir := filepath.Join(parent, "main")
	workDir := filepath.Join(parent, "linked")
	if err := os.Mkdir(mainDir, 0700); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	runGit(mainDir, "init", "-q")
	runGit(mainDir, "config", "user.email", "aide@example.invalid")
	runGit(mainDir, "config", "user.name", "Aide Test")
	if err := os.WriteFile(filepath.Join(mainDir, "tracked.txt"), []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(mainDir, "add", "tracked.txt")
	runGit(mainDir, "commit", "-qm", "initial")
	runGit(mainDir, "worktree", "add", "-q", workDir)
	pointer, err := os.ReadFile(filepath.Join(workDir, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(pointer))
	if !strings.HasPrefix(line, "gitdir:") {
		t.Fatalf("unexpected worktree pointer: %q", line)
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if err := os.WriteFile(filepath.Join(workDir, "tracked.txt"), []byte("after\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "new.txt"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	repo := &gitHistoryRepo{bin: "git", base: workDir, dir: workDir, gitDir: gitDir}
	oid, err := repo.resolve(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	result, err := buildWorkspaceDiff(context.Background(), repo, root, oid)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(result.Files, ",")
	if !strings.Contains(joined, "tracked.txt") || !strings.Contains(joined, "new.txt") {
		t.Fatalf("linked worktree changes missing: %#v", result.Files)
	}
	if !strings.Contains(result.Patch, "-before") || !strings.Contains(result.Patch, "+after") || !strings.Contains(result.Patch, "+new") {
		t.Fatalf("linked worktree patch missing:\n%s", result.Patch)
	}
}
