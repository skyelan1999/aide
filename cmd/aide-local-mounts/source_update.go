package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// A source archive can be built, but only a Git worktree can be updated.
func maintenanceGitAvailable(root string) bool {
	git, err := os.Lstat(filepath.Join(root, ".git"))
	if err != nil || (!git.IsDir() && !git.Mode().IsRegular()) {
		return false
	}
	for _, name := range []string{"go.mod", "Dockerfile"} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func sourceBuildCommand(platform string) ([]string, error) {
	switch platform {
	case "darwin":
		return []string{"bash", "build.command"}, nil
	case "linux":
		return []string{"bash", "build.sh"}, nil
	case "windows":
		// Prefer the user's configured command processor. Windows desktop
		// launchers may inherit a trimmed PATH that omits System32.
		shell := strings.Trim(strings.TrimSpace(os.Getenv("COMSPEC")), "\"")
		if shell == "" {
			if systemRoot := strings.TrimSpace(os.Getenv("SystemRoot")); systemRoot != "" {
				shell = filepath.Join(systemRoot, "System32", "cmd.exe")
			} else {
				shell = "cmd.exe"
			}
		}
		return []string{shell, "/d", "/c", "call", "build.bat"}, nil
	default:
		return nil, errors.New("当前平台不支持源码构建")
	}
}

// Preflight the Windows shell and entry point before fetching. This avoids
// changing branches when the current installation cannot invoke its builder.
func sourceBuildPreflight(root, platform string) error {
	if platform != "windows" {
		return nil
	}
	script, err := os.Stat(filepath.Join(root, "build.bat"))
	if err != nil || !script.Mode().IsRegular() {
		return errors.New("Windows 源码工作树缺少 build.bat，尚未拉取提交")
	}
	command, err := sourceBuildCommand(platform)
	if err != nil {
		return err
	}
	if _, err = exec.LookPath(command[0]); err != nil {
		return errors.New("找不到 Windows 命令处理器，请检查 COMSPEC 或 SystemRoot，尚未拉取提交")
	}
	return nil
}

func sourceBuildFailureMessage(platform string) string {
	if platform == "windows" {
		return "原生构建未完成，请查看 .aide-data/native/maintenance-worker.log。已保留拉取后的源码"
	}
	return "原生构建未完成，请查看本机维护日志。已保留拉取后的源码"
}

// Use the official mirror only for the official repository. A fork or a
// locally configured remote must never be silently replaced with upstream.
func sourceUpdateRemotes(remote, address string) []string {
	value := strings.TrimSpace(address)
	var host, path string
	if strings.HasPrefix(value, "git@") && !strings.Contains(value, "://") {
		parts := strings.SplitN(strings.TrimPrefix(value, "git@"), ":", 2)
		if len(parts) == 2 {
			host, path = parts[0], parts[1]
		}
	} else if parsed, err := url.Parse(value); err == nil &&
		(parsed.Scheme == "https" || parsed.Scheme == "ssh") {
		host, path = parsed.Hostname(), parsed.Path
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if (strings.EqualFold(host, "github.com") && strings.EqualFold(path, "skyelan1999/aide")) ||
		(strings.EqualFold(host, "gitee.com") && strings.EqualFold(path, "skyelan/aide")) ||
		(strings.EqualFold(host, "atomgit.com") && strings.EqualFold(path, "skyelan/aide")) {
		return []string{"https://github.com/skyelan1999/aide.git", "https://atomgit.com/skyelan/aide.git", "https://gitee.com/skyelan/aide.git"}
	}
	return []string{remote}
}

func sourceGit(root string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = root
	// A Git transport helper may inherit stdout after Git is terminated.
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=Never")
	// Git errors can contain credentials or private remote URLs. Do not put
	// raw Git output into the maintenance receipt or log.
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// Git emits progress on stderr with --progress even without a terminal. Only
// activity is retained: Git messages can contain URLs and credentials.
type sourceGitActivity chan struct{}

func (a sourceGitActivity) Write(p []byte) (int, error) {
	if len(p) != 0 {
		select {
		case a <- struct{}{}:
		default:
		}
	}
	return len(p), nil
}

// A slow but progressing fetch must not be killed at the old 30s wall-clock
// limit. Abort a silent fetch after 25s and let the caller try the next host.
func sourceRunWithActivity(parent context.Context, root string, idle time.Duration, executable string, args ...string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=Never")
	cmd.WaitDelay = 2 * time.Second
	activity := make(sourceGitActivity, 1)
	cmd.Stdout, cmd.Stderr = io.Discard, activity
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-activity:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(idle)
		case <-timer.C:
			cancel()
			<-done
			return context.DeadlineExceeded
		case <-parent.Done():
			cancel()
			<-done
			return parent.Err()
		}
	}
}

// Probe only the advertised main ref first. An already-present commit needs
// no pack transfer, which is common when a user clicks update twice.
func sourceRemoteMain(root, remote string) (string, error) {
	output, err := sourceGit(root, 10*time.Second, "-c", "http.lowSpeedTime=10", "-c", "http.lowSpeedLimit=1024",
		"ls-remote", "--exit-code", "--heads", "--", remote, "refs/heads/main")
	fields := strings.Fields(output)
	if err != nil || len(fields) != 2 || fields[1] != "refs/heads/main" || len(fields[0]) != 40 {
		return "", errors.New("无法核对远程 main")
	}
	if _, err = hex.DecodeString(fields[0]); err != nil {
		return "", errors.New("远程提交标识无效")
	}
	return strings.ToLower(fields[0]), nil
}

func sourceFetchMain(root, remote, ref string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	return sourceRunWithActivity(ctx, root, 25*time.Second, "git", "-c", "http.lowSpeedTime=25", "-c", "http.lowSpeedLimit=1024",
		"fetch", "--progress", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--",
		remote, "refs/heads/main:"+ref)
}

func sourceAncestor(root, ancestor, descendant string) (bool, error) {
	_, err := sourceGit(root, 15*time.Second, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, errors.New("无法核对 Git 提交历史")
}

func sourceCheckout(root string) (branch, head string, err error) {
	if !maintenanceGitAvailable(root) {
		return "", "", errors.New("仅 Git 管理的源码安装支持此操作")
	}
	top, e := sourceGit(root, 15*time.Second, "rev-parse", "--show-toplevel")
	a, ae := os.Stat(root)
	b, be := os.Stat(top)
	if e != nil || ae != nil || be != nil || !os.SameFile(a, b) {
		return "", "", errors.New("无法确认 Aide 的 Git 工作树根目录")
	}
	branch, e = sourceGit(root, 15*time.Second, "symbolic-ref", "--quiet", "HEAD")
	if e != nil || !strings.HasPrefix(branch, "refs/heads/") {
		return "", "", errors.New("当前处于游离提交，请先切换到本地分支")
	}
	head, e = sourceGit(root, 15*time.Second, "rev-parse", "--verify", "HEAD^{commit}")
	if e != nil {
		return "", "", errors.New("无法读取当前 Git 提交")
	}
	status, e := sourceGit(root, 15*time.Second, "status", "--porcelain", "--untracked-files=no", "--ignore-submodules=none")
	if e != nil || status != "" {
		return "", "", errors.New("工作树有已跟踪的未提交改动，请先提交或自行保存后重试")
	}
	return branch, head, nil
}

// Prefer main's configured remote, then origin, then the current branch's
// remote. Custom repositories keep their configured remote.
func sourceMainRemote(root, branch string) (string, string, error) {
	names := []string{"branch.main.remote", "remote.origin.url", "branch." + strings.TrimPrefix(branch, "refs/heads/") + ".remote"}
	for _, key := range names {
		value, err := sourceGit(root, 15*time.Second, "config", "--get", key)
		if err != nil || value == "" || value == "." {
			continue
		}
		remote := value
		if key == "remote.origin.url" {
			remote = "origin"
		}
		if strings.HasPrefix(remote, "-") {
			continue
		}
		address, err := sourceGit(root, 15*time.Second, "remote", "get-url", remote)
		if err == nil && address != "" {
			return remote, address, nil
		}
	}
	return "", "", errors.New("无法找到可拉取 main 的远程仓库")
}

// sourceUpdateCheckout switches to main and permits only a fast-forward.
// The temporary ref avoids depending on FETCH_HEAD while another Git
// operation is running.
func sourceUpdateCheckout(root string, notify func(string)) (string, error) {
	return sourceUpdateCheckoutUsing(root, notify, sourceUpdateRemotes)
}

func sourceUpdateCheckoutUsing(root string, notify func(string), remotes func(string, string) []string) (string, error) {
	branch, head, err := sourceCheckout(root)
	if err != nil {
		return "", err
	}
	remote, address, err := sourceMainRemote(root, branch)
	if err != nil {
		return "", err
	}
	candidates := remotes(remote, address)
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return "", errors.New("无法创建更新标识")
	}
	ref := "refs/aide-source-update/" + hex.EncodeToString(random[:])
	defer func() { _, _ = sourceGit(root, 15*time.Second, "update-ref", "-d", ref) }()
	used := -1
	var target string
	for i, remote := range candidates {
		if i == 0 {
			notify("正在从主源拉取 main。")
		} else if i == 1 {
			notify("主源连接失败，正在从 AtomGit 备份拉取。")
		} else {
			notify("AtomGit 备份连接失败，正在从 Gitee 备份拉取。")
		}
		tip, probeErr := sourceRemoteMain(root, remote)
		if probeErr != nil {
			continue
		}
		if local, err := sourceGit(root, 15*time.Second, "rev-parse", "--verify", tip+"^{commit}"); err == nil && local == tip {
			target, used = tip, i
			break
		}
		if err := sourceFetchMain(root, remote, ref); err != nil {
			continue
		}
		if fetched, err := sourceGit(root, 15*time.Second, "rev-parse", "--verify", ref+"^{commit}"); err == nil {
			target, used = fetched, i
			break
		}
	}
	if used < 0 {
		return "", errors.New("远程拉取失败，工作树未更新。请检查网络和 main 分支")
	}
	againBranch, againHead, err := sourceCheckout(root)
	if err != nil || againBranch != branch || againHead != head {
		return "", errors.New("拉取期间本地分支或工作树发生变化，已停止更新")
	}
	const mainRef = "refs/heads/main"
	mainHead, mainErr := sourceGit(root, 15*time.Second, "rev-parse", "--verify", mainRef+"^{commit}")
	mainExists := mainErr == nil
	forward := false
	if mainExists && mainHead != target {
		// A lagging mirror or an unpublished local commit must never be reset.
		localAhead, err := sourceAncestor(root, target, mainHead)
		if err != nil {
			return "", err
		}
		if localAhead {
			notify("远程 main 早于本地，已保留本地提交。")
		} else {
			forward, err = sourceAncestor(root, mainHead, target)
			if err != nil || !forward {
				return "", errors.New("本地与远程 main 历史已分叉，已保留本地提交")
			}
		}
	}
	if branch != mainRef {
		notify("正在切换到 main，保留原分支及其提交。")
		if mainExists {
			_, err = sourceGit(root, 2*time.Minute, "switch", "--no-guess", "--no-overwrite-ignore", "main")
		} else {
			_, err = sourceGit(root, 2*time.Minute, "switch", "--no-guess", "--no-overwrite-ignore", "--no-track", "-c", "main", target)
		}
		if err != nil {
			return "", errors.New("无法切换到 main，可能存在冲突文件或其他工作树正在使用该分支")
		}
		if !mainExists {
			// Configure tracking without depending on a remote-tracking ref.
			_, remoteErr := sourceGit(root, 15*time.Second, "config", "--local", "branch.main.remote", remote)
			_, mergeErr := sourceGit(root, 15*time.Second, "config", "--local", "branch.main.merge", mainRef)
			if remoteErr != nil || mergeErr != nil {
				notify("已创建 main，但无法设置远程跟踪，请检查 Git 配置。")
			}
		}
	}
	if forward {
		currentBranch, currentHead, err := sourceCheckout(root)
		if err != nil || currentBranch != mainRef || currentHead != mainHead {
			return "", errors.New("切换期间 main 或工作树发生变化，已停止更新")
		}
		if _, err = sourceGit(root, 2*time.Minute, "merge", "--ff-only", "--no-edit", "--no-autostash", "--no-overwrite-ignore", target); err != nil {
			// Restore the original branch only if it is still safe to do so.
			currentBranch, currentHead, checkErr := sourceCheckout(root)
			if branch != mainRef && checkErr == nil && currentBranch == mainRef && currentHead == mainHead {
				if original, e := sourceGit(root, 15*time.Second, "rev-parse", "--verify", branch+"^{commit}"); e == nil && original == head {
					_, _ = sourceGit(root, 2*time.Minute, "switch", "--no-guess", "--no-overwrite-ignore", strings.TrimPrefix(branch, "refs/heads/"))
				}
			}
			return "", errors.New("Git 快进失败，可能存在冲突文件，请检查工作树")
		}
	}
	if used == 2 {
		return "Gitee 备份", nil
	}
	if used == 1 {
		return "AtomGit 备份", nil
	}
	return "主源", nil
}

func runSourceUpdate(root, docker, id string, notify func(string)) (string, error) {
	if !maintenanceID.MatchString(id) {
		return "", errors.New("更新请求标识无效")
	}
	command, err := sourceBuildCommand(runtime.GOOS)
	if err != nil {
		return "", err
	}
	if err := sourceBuildPreflight(root, runtime.GOOS); err != nil {
		return "", err
	}
	source, err := sourceUpdateCheckout(root, notify)
	if err != nil {
		return "", err
	}
	notify(fmt.Sprintf("已从%s核对源码，正在执行本机原生构建。", source))
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "AIDE_LAUNCHER_NO_PAUSE=1")
	if runtime.GOOS != "windows" {
		cmd.Env = append(cmd.Env, "AIDE_DOCKER_BIN="+docker, "DOCKER_BIN="+docker)
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err = cmd.Run(); err != nil {
		return source, errors.New(sourceBuildFailureMessage(runtime.GOOS))
	}
	return source, nil
}

// The worker outlives the service it rebuilds and keeps a durable status.
func executeSourceUpdate(root, docker, id string) error {
	if !maintenanceID.MatchString(id) {
		return errors.New("更新请求标识无效")
	}
	dir := filepath.Join(root, ".aide-data/storage/data/local-mounts")
	var mu sync.Mutex
	message := "正在检查 Git 工作树。"
	notify := func(value string) {
		mu.Lock()
		defer mu.Unlock()
		message = value
		_ = maintenanceResult(dir, id, "source-update", "running", message)
	}
	notify(message)
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				mu.Lock()
				_ = maintenanceResult(dir, id, "source-update", "running", message)
				mu.Unlock()
			}
		}
	}()
	source, err := runSourceUpdate(root, docker, id, notify)
	close(done)
	<-stopped
	if err != nil {
		_ = maintenanceResult(dir, id, "source-update", "error", err.Error())
		return err
	}
	message = "源码已核对，原生构建已完成。"
	if source == "AtomGit 备份" || source == "Gitee 备份" {
		message = "已使用 " + source + " 核对源码并完成构建，备份站可能尚未同步最新提交。"
	}
	return maintenanceResult(dir, id, "source-update", "done", message)
}
