package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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
		// Only the fixed filename is interpreted by cmd. The root is passed as
		// the process working directory, including when it contains shell syntax.
		return []string{"cmd.exe", "/d", "/c", "call", "build.bat"}, nil
	default:
		return nil, errors.New("当前平台不支持源码构建")
	}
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
		(strings.EqualFold(host, "gitee.com") && strings.EqualFold(path, "skyelan/aide")) {
		return []string{"https://github.com/skyelan1999/aide.git", "https://gitee.com/skyelan/aide.git"}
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
		return "", "", errors.New("当前处于游离提交，请先切换到有上游的分支")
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

// sourceUpdateCheckout performs a fast-forward only. The temporary ref avoids
// depending on FETCH_HEAD while another Git operation is running.
func sourceUpdateCheckout(root string, notify func(string)) (string, error) {
	return sourceUpdateCheckoutUsing(root, notify, sourceUpdateRemotes)
}

func sourceUpdateCheckoutUsing(root string, notify func(string), remotes func(string, string) []string) (string, error) {
	branch, head, err := sourceCheckout(root)
	if err != nil {
		return "", err
	}
	upstream, err := sourceGit(root, 15*time.Second, "for-each-ref",
		"--format=%(upstream:remotename)%00%(upstream:remoteref)", branch)
	fields := strings.Split(upstream, "\x00")
	if err != nil || len(fields) != 2 || fields[0] == "" || fields[0] == "." ||
		!strings.HasPrefix(fields[1], "refs/heads/") {
		return "", errors.New("当前分支没有可用的远程跟踪分支")
	}
	if _, err = sourceGit(root, 15*time.Second, "check-ref-format", fields[1]); err != nil {
		return "", errors.New("远程分支名称无效")
	}
	address, err := sourceGit(root, 15*time.Second, "remote", "get-url", fields[0])
	if err != nil {
		return "", errors.New("无法读取当前分支的远程仓库")
	}
	candidates := remotes(fields[0], address)
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return "", errors.New("无法创建更新标识")
	}
	ref := "refs/aide-source-update/" + hex.EncodeToString(random[:])
	defer func() { _, _ = sourceGit(root, 15*time.Second, "update-ref", "-d", ref) }()
	used := -1
	for i, remote := range candidates {
		if i == 0 {
			notify("正在从主源拉取当前分支。")
		} else {
			notify("主源连接失败，正在从 Gitee 备份拉取。")
		}
		timeout := 2 * time.Minute
		if len(candidates) > 1 && i == 0 {
			timeout = 30 * time.Second
		}
		_, fetchErr := sourceGit(root, timeout, "-c", "http.lowSpeedTime=30", "-c", "http.lowSpeedLimit=1024",
			"fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--",
			remote, fields[1]+":"+ref)
		if fetchErr == nil {
			used = i
			break
		}
	}
	if used < 0 {
		return "", errors.New("远程拉取失败，工作树未更新。请检查网络和跟踪分支")
	}
	target, err := sourceGit(root, 15*time.Second, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", errors.New("无法核对拉取的提交")
	}
	againBranch, againHead, err := sourceCheckout(root)
	if err != nil || againBranch != branch || againHead != head {
		return "", errors.New("拉取期间本地分支或工作树发生变化，已停止更新")
	}
	// A lagging mirror or an unpublished local commit must never be reset.
	behind, err := sourceAncestor(root, target, head)
	if err != nil {
		return "", err
	}
	if !behind {
		forward, err := sourceAncestor(root, head, target)
		if err != nil || !forward {
			return "", errors.New("本地与远程历史已分叉，已保留本地提交")
		}
		if _, err = sourceGit(root, 2*time.Minute, "merge", "--ff-only", "--no-edit", "--no-autostash", "--no-overwrite-ignore", target); err != nil {
			return "", errors.New("Git 快进失败，可能存在冲突文件，请检查工作树")
		}
	} else if target != head {
		notify("远程提交早于本地，已保留本地提交。")
	}
	if used > 0 {
		return "Gitee 备份", nil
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
		return source, errors.New("原生构建未完成，请查看本机维护日志。已保留拉取后的源码")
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
	if source == "Gitee 备份" {
		message = "已使用 Gitee 备份核对源码并完成构建，备份站可能尚未同步最新提交。"
	}
	return maintenanceResult(dir, id, "source-update", "done", message)
}
