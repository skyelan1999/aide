package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// This subprocess exercises progress handling without relying on network speed.
func TestSourceActivityHelper(t *testing.T) {
	switch os.Getenv("AIDE_TEST_SOURCE_ACTIVITY") {
	case "progress":
		for range 20 {
			fmt.Fprint(os.Stderr, ".")
			time.Sleep(100 * time.Millisecond)
		}
		os.Exit(0)
	case "stall":
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}
}

func TestSourceActivityAllowsProgressAndStopsStalls(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"progress", "stall"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("AIDE_TEST_SOURCE_ACTIVITY", mode)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			// A race-instrumented subprocess can wait one second on exit.
			err := sourceRunWithActivity(ctx, t.TempDir(), 1500*time.Millisecond, self, "-test.run=^TestSourceActivityHelper$")
			if mode == "progress" && err != nil {
				t.Fatalf("progressing command stopped: %v", err)
			}
			if mode == "stall" && err != context.DeadlineExceeded {
				t.Fatalf("silent command should time out: %v", err)
			}
		})
	}
}

func TestSourceRemoteMain(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	want := sourceTestGit(t, origin, "rev-parse", "HEAD")
	got, err := sourceRemoteMain(checkout, origin)
	if err != nil || got != want {
		t.Fatalf("remote main: %q, %v", got, err)
	}
	if _, err := sourceRemoteMain(checkout, filepath.Join(origin, "missing")); err == nil {
		t.Fatal("missing source accepted")
	}
}

func sourceTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Aide Test", "-c", "user.email=test@example.invalid"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(t.TempDir(), "absent"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func sourceTestWrite(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func sourceTestCheckout(t *testing.T) (origin, checkout string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required")
	}
	origin, checkout = t.TempDir(), filepath.Join(t.TempDir(), "checkout")
	sourceTestGit(t, origin, "init", "-b", "main")
	for _, name := range []string{"go.mod", "Dockerfile", "tracked.txt"} {
		sourceTestWrite(t, origin, name, "initial")
	}
	sourceTestGit(t, origin, "add", ".")
	sourceTestGit(t, origin, "commit", "-m", "initial")
	sourceTestGit(t, filepath.Dir(checkout), "clone", origin, checkout)
	return
}

func TestSourceUpdateRemoteAndBuildSelection(t *testing.T) {
	for _, address := range []string{
		"https://github.com/skyelan1999/aide.git", "git@github.com:skyelan1999/aide.git",
		"ssh://git@gitee.com/skyelan/aide.git", "git@atomgit.com:skyelan/aide.git",
	} {
		remotes := sourceUpdateRemotes("origin", address)
		if len(remotes) != 3 || !strings.Contains(remotes[0], "github.com/skyelan1999/aide") ||
			remotes[1] != "https://atomgit.com/skyelan/aide.git" || remotes[2] != "https://gitee.com/skyelan/aide.git" {
			t.Fatalf("unexpected official sources for %q: %v", address, remotes)
		}
	}
	for _, address := range []string{"https://github.com/other/aide.git", "https://github.com.evil/skyelan1999/aide", "/local/repo"} {
		remotes := sourceUpdateRemotes("origin", address)
		if len(remotes) != 1 || remotes[0] != "origin" {
			t.Fatalf("replaced a custom remote %q: %v", address, remotes)
		}
	}
	for platform, expected := range map[string]string{
		"darwin": "bash build.command", "linux": "bash build.sh",
	} {
		cmd, err := sourceBuildCommand(platform)
		if err != nil || strings.Join(cmd, " ") != expected {
			t.Fatalf("%s: %v, %v", platform, cmd, err)
		}
	}
	t.Setenv("COMSPEC", "")
	t.Setenv("SystemRoot", "")
	cmd, err := sourceBuildCommand("windows")
	if err != nil || strings.Join(cmd, " ") != "cmd.exe /d /c call build.bat" {
		t.Fatalf("windows fallback command: %v, %v", cmd, err)
	}
	if _, err := sourceBuildCommand("unknown"); err == nil {
		t.Fatal("unsupported platform accepted")
	}
}

func TestWindowsSourceBuildPreflightUsesComspecBeforeFetch(t *testing.T) {
	root := t.TempDir()
	shell := filepath.Join(t.TempDir(), "cmd path", "cmd.exe")
	if err := os.MkdirAll(filepath.Dir(shell), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shell, []byte("windows command processor fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build.bat"), []byte("@echo off\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COMSPEC", "\""+shell+"\"")
	t.Setenv("SystemRoot", "")
	if err := sourceBuildPreflight(root, "windows"); err != nil {
		t.Fatalf("valid Windows builder rejected: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "build.bat")); err != nil {
		t.Fatal(err)
	}
	if err := sourceBuildPreflight(root, "windows"); err == nil || !strings.Contains(err.Error(), "build.bat") {
		t.Fatalf("missing Windows build entry point not reported before fetch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "build.bat"), []byte("@echo off\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COMSPEC", filepath.Join(t.TempDir(), "missing-cmd.exe"))
	if err := sourceBuildPreflight(root, "windows"); err == nil || !strings.Contains(err.Error(), "命令处理器") {
		t.Fatalf("missing Windows command processor not reported before fetch: %v", err)
	}
}

func TestWindowsSourceBuildFailureShowsNativeLog(t *testing.T) {
	if got := sourceBuildFailureMessage("windows"); !strings.Contains(got, ".aide-data/native/maintenance-worker.log") {
		t.Fatalf("Windows build failure has no usable log path: %q", got)
	}
	if got := sourceBuildFailureMessage("darwin"); !strings.Contains(got, "本机维护日志") {
		t.Fatalf("non-Windows build failure changed: %q", got)
	}
}

func TestSourceUpdateFastForwardsWithFallback(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestWrite(t, origin, "tracked.txt", "updated")
	sourceTestGit(t, origin, "commit", "-am", "update")
	want := sourceTestGit(t, origin, "rev-parse", "HEAD")
	var messages []string
	source, err := sourceUpdateCheckoutUsing(checkout, func(m string) { messages = append(messages, m) },
		func(_, _ string) []string { return []string{filepath.Join(origin, "missing"), origin} })
	if err != nil || source != "AtomGit 备份" || len(messages) != 2 {
		t.Fatalf("fallback: %q, %v, %v", source, err, messages)
	}
	if got := sourceTestGit(t, checkout, "rev-parse", "HEAD"); got != want {
		t.Fatalf("not fast-forwarded: %s != %s", got, want)
	}
	if refs := sourceTestGit(t, checkout, "for-each-ref", "--format=%(refname)", "refs/aide-source-update/"); refs != "" {
		t.Fatalf("temporary refs retained: %s", refs)
	}
}

func TestSourceUpdateGiteeFallback(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestWrite(t, origin, "tracked.txt", "updated")
	sourceTestGit(t, origin, "commit", "-am", "update")
	var messages []string
	source, err := sourceUpdateCheckoutUsing(checkout, func(m string) { messages = append(messages, m) },
		func(_, _ string) []string {
			return []string{filepath.Join(origin, "missing"), filepath.Join(origin, "second-missing"), origin}
		})
	if err != nil || source != "Gitee 备份" || len(messages) != 3 || !strings.Contains(messages[2], "Gitee") {
		t.Fatalf("second fallback: %q, %v, %v", source, err, messages)
	}
	if sourceTestGit(t, checkout, "rev-parse", "HEAD") != sourceTestGit(t, origin, "rev-parse", "HEAD") {
		t.Fatal("failed to fast-forward using Gitee")
	}
}

func TestSourceUpdatePreservesLocalWork(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	before := sourceTestGit(t, checkout, "rev-parse", "HEAD")
	sourceTestWrite(t, checkout, "tracked.txt", "local edits")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err == nil || !strings.Contains(err.Error(), "未提交") {
		t.Fatalf("dirty checkout accepted: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(checkout, "tracked.txt"))
	if string(data) != "local edits" || sourceTestGit(t, checkout, "rev-parse", "HEAD") != before {
		t.Fatal("local work changed")
	}
	sourceTestGit(t, checkout, "commit", "-am", "local")
	sourceTestWrite(t, origin, "tracked.txt", "remote edits")
	sourceTestGit(t, origin, "commit", "-am", "remote")
	local := sourceTestGit(t, checkout, "rev-parse", "HEAD")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err == nil || !strings.Contains(err.Error(), "分叉") {
		t.Fatalf("divergent checkout accepted: %v", err)
	}
	if sourceTestGit(t, checkout, "rev-parse", "HEAD") != local {
		t.Fatal("local commit was replaced")
	}
}

func TestSourceUpdateLaggingAndUnavailableSources(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestWrite(t, checkout, "tracked.txt", "local commit")
	sourceTestGit(t, checkout, "commit", "-am", "local")
	head := sourceTestGit(t, checkout, "rev-parse", "HEAD")
	// A mirror that has not yet caught up must not roll back local commits.
	source, err := sourceUpdateCheckoutUsing(checkout, func(string) {},
		func(_, _ string) []string { return []string{filepath.Join(origin, "missing"), origin} })
	if err != nil || source != "AtomGit 备份" || sourceTestGit(t, checkout, "rev-parse", "HEAD") != head {
		t.Fatalf("lagging mirror changed local history: %q, %v", source, err)
	}
	_, err = sourceUpdateCheckoutUsing(checkout, func(string) {},
		func(_, _ string) []string {
			return []string{filepath.Join(origin, "missing"), filepath.Join(origin, "also-missing")}
		})
	if err == nil || !strings.Contains(err.Error(), "远程拉取失败") || sourceTestGit(t, checkout, "rev-parse", "HEAD") != head {
		t.Fatalf("failed sources changed local history: %v", err)
	}
	if refs := sourceTestGit(t, checkout, "for-each-ref", "--format=%(refname)", "refs/aide-source-update/"); refs != "" {
		t.Fatalf("temporary refs retained: %s", refs)
	}
}

func TestSourceUpdateRequiresAttachedHeadAndRemote(t *testing.T) {
	_, checkout := sourceTestCheckout(t)
	sourceTestGit(t, checkout, "checkout", "--detach", "HEAD")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err == nil || !strings.Contains(err.Error(), "游离") {
		t.Fatalf("detached HEAD accepted: %v", err)
	}
	sourceTestGit(t, checkout, "checkout", "-b", "untracked-branch")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err != nil {
		t.Fatalf("branch without upstream could not update main: %v", err)
	}
	if branch := sourceTestGit(t, checkout, "branch", "--show-current"); branch != "main" {
		t.Fatalf("expected main, got %s", branch)
	}
	sourceTestGit(t, checkout, "remote", "remove", "origin")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err == nil || !strings.Contains(err.Error(), "远程仓库") {
		t.Fatalf("missing remote accepted: %v", err)
	}
}

func TestSourceUpdateSwitchesToMainAndPreservesFeature(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestGit(t, checkout, "switch", "-c", "feature")
	sourceTestWrite(t, checkout, "feature.txt", "local feature")
	sourceTestGit(t, checkout, "add", "feature.txt")
	sourceTestGit(t, checkout, "commit", "-m", "feature work")
	feature := sourceTestGit(t, checkout, "rev-parse", "HEAD")
	sourceTestWrite(t, origin, "tracked.txt", "new main")
	sourceTestGit(t, origin, "commit", "-am", "main update")
	main := sourceTestGit(t, origin, "rev-parse", "HEAD")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := sourceTestGit(t, checkout, "branch", "--show-current"); got != "main" {
		t.Fatalf("built on %s instead of main", got)
	}
	if got := sourceTestGit(t, checkout, "rev-parse", "HEAD"); got != main {
		t.Fatalf("main not updated: %s != %s", got, main)
	}
	if got := sourceTestGit(t, checkout, "rev-parse", "feature"); got != feature {
		t.Fatal("feature commit changed")
	}
}

func TestSourceUpdateCreatesMainAndTracksRemote(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestGit(t, checkout, "switch", "-c", "feature")
	sourceTestGit(t, checkout, "branch", "-D", "main")
	sourceTestWrite(t, origin, "tracked.txt", "new main")
	sourceTestGit(t, origin, "commit", "-am", "main update")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := sourceTestGit(t, checkout, "rev-parse", "HEAD"); got != sourceTestGit(t, origin, "rev-parse", "HEAD") {
		t.Fatal("new main does not match remote")
	}
	if got := sourceTestGit(t, checkout, "config", "branch.main.remote"); got != "origin" {
		t.Fatalf("wrong upstream remote: %s", got)
	}
	if got := sourceTestGit(t, checkout, "config", "branch.main.merge"); got != "refs/heads/main" {
		t.Fatalf("wrong upstream branch: %s", got)
	}
}

func TestSourceUpdateDoesNotSwitchWhenMainDiverges(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestWrite(t, checkout, "tracked.txt", "local main")
	sourceTestGit(t, checkout, "commit", "-am", "local main")
	localMain := sourceTestGit(t, checkout, "rev-parse", "HEAD")
	sourceTestGit(t, checkout, "switch", "-c", "feature")
	sourceTestWrite(t, origin, "tracked.txt", "remote main")
	sourceTestGit(t, origin, "commit", "-am", "remote main")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err == nil || !strings.Contains(err.Error(), "分叉") {
		t.Fatalf("divergent main accepted: %v", err)
	}
	if sourceTestGit(t, checkout, "branch", "--show-current") != "feature" ||
		sourceTestGit(t, checkout, "rev-parse", "main") != localMain {
		t.Fatal("divergent local branches changed")
	}
}

func TestSourceUpdateRestoresBranchOnUntrackedCollision(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestGit(t, checkout, "switch", "-c", "feature")
	sourceTestWrite(t, origin, "new.txt", "remote")
	sourceTestGit(t, origin, "add", "new.txt")
	sourceTestGit(t, origin, "commit", "-m", "new")
	sourceTestWrite(t, checkout, "new.txt", "local")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err == nil {
		t.Fatal("untracked collision accepted")
	}
	if sourceTestGit(t, checkout, "branch", "--show-current") != "feature" {
		t.Fatal("original branch was not restored")
	}
	if data, _ := os.ReadFile(filepath.Join(checkout, "new.txt")); string(data) != "local" {
		t.Fatal("untracked file changed")
	}
}

func TestSourceUpdateProtectsUntrackedAndRelease(t *testing.T) {
	origin, checkout := sourceTestCheckout(t)
	sourceTestWrite(t, origin, "new.txt", "remote")
	sourceTestGit(t, origin, "add", "new.txt")
	sourceTestGit(t, origin, "commit", "-m", "new")
	sourceTestWrite(t, checkout, "new.txt", "local untracked")
	if _, err := sourceUpdateCheckout(checkout, func(string) {}); err == nil {
		t.Fatal("conflicting untracked file was overwritten")
	}
	data, _ := os.ReadFile(filepath.Join(checkout, "new.txt"))
	if string(data) != "local untracked" {
		t.Fatal("untracked file changed")
	}
	release := t.TempDir()
	sourceTestWrite(t, release, "go.mod", "source archive")
	sourceTestWrite(t, release, "Dockerfile", "source archive")
	if maintenanceGitAvailable(release) {
		t.Fatal("source archive accepted as a Git checkout")
	}
	if err := executeSourceUpdate(release, "docker", "0123456789abcdef0123456789abcdef"); err == nil {
		t.Fatal("release update accepted")
	}
}

func TestSourceUpdateRunsNativeBuildAndReportsResult(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("POSIX build fixture")
	}
	_, checkout := sourceTestCheckout(t)
	build := "build.sh"
	if runtime.GOOS == "darwin" {
		build = "build.command"
	}
	sourceTestWrite(t, checkout, build, "printf built > build-result.txt\n")
	const id = "0123456789abcdef0123456789abcdef"
	if err := executeSourceUpdate(checkout, "docker", id); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(checkout, "build-result.txt")); string(data) != "built" {
		t.Fatal("native build was not executed")
	}
	result := filepath.Join(checkout, ".aide-data/storage/data/local-mounts/maintenance-result.json")
	raw, err := os.ReadFile(result)
	var receipt map[string]any
	if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt["state"] != "done" {
		t.Fatalf("bad result: %s, %v", raw, err)
	}
	sourceTestWrite(t, checkout, build, "exit 7\n")
	if err := executeSourceUpdate(checkout, "docker", id); err == nil {
		t.Fatal("failed build reported success")
	}
	raw, _ = os.ReadFile(result)
	if json.Unmarshal(raw, &receipt) != nil || receipt["state"] != "error" {
		t.Fatalf("bad failure result: %s", raw)
	}
}
