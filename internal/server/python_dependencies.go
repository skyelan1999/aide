package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	pythonDependencyDir          = ".cache/aide/python-deps"
	maxPythonDependencyPackages  = 32
	maxPythonDependencyFileSize  = int64(256 << 20)
	maxPythonDependencyTotalSize = int64(512 << 20)
)

type pythonDependencyNetworkKey struct{}
type pythonDependencyApprovalKey struct{}

type pythonDependencyApproval struct {
	Packages   []string `json:"packages,omitempty"`
	LocalPaths []string `json:"localPaths,omitempty"`
	TargetDir  string   `json:"targetDir"`
	Online     bool     `json:"online"`
}

func pythonDependencyArgs(args map[string]any, key string) ([]string, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%s 必须是字符串数组", key)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		value, ok := item.(string)
		if !ok || strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("%s 必须只包含非空字符串", key)
		}
		out = append(out, value)
	}
	return out, nil
}

func validPythonPackageSpec(spec string) bool {
	if spec == "" || len(spec) > 256 || strings.TrimSpace(spec) != spec {
		return false
	}
	first := rune(spec[0])
	if !unicode.IsLetter(first) && !unicode.IsDigit(first) {
		return false
	}
	for _, r := range spec {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		switch r {
		case '_', '-', '.', '[', ']', '(', ')', ',', '=', '<', '>', '!', '~', '+', '*':
			continue
		default:
			return false
		}
	}
	return true
}

func pythonDependencyArchive(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".whl") || strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz")
}

func uniquePythonDependencyArgs(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func validatePythonLocalArchives(root *os.Root, paths []string) ([]string, error) {
	if len(paths) == 0 || len(paths) > maxPythonDependencyPackages {
		return nil, fmt.Errorf("localPaths 必须包含 1-%d 个本地安装包", maxPythonDependencyPackages)
	}
	cleaned := make([]string, 0, len(paths))
	var total int64
	for _, name := range paths {
		clean := path.Clean(strings.TrimSpace(name))
		if err := safePath(clean); err != nil {
			return nil, fmt.Errorf("安装包路径 %q 无效：%w", name, err)
		}
		if !pythonDependencyArchive(clean) {
			return nil, fmt.Errorf("安装包 %q 格式不支持，仅接受 .whl、.tar.gz、.zip", clean)
		}
		info, err := root.Lstat(clean)
		if err != nil {
			return nil, fmt.Errorf("安装包 %q 不可读取，请确认已通过聊天附件上传到当前工作区：%w", clean, err)
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("安装包 %q 必须是工作区内的普通文件，不接受目录或符号链接", clean)
		}
		if info.Size() <= 0 || info.Size() > maxPythonDependencyFileSize {
			return nil, fmt.Errorf("安装包 %q 大小无效，单包必须大于 0 且不超过 256 MiB", clean)
		}
		total += info.Size()
		if total > maxPythonDependencyTotalSize {
			return nil, fmt.Errorf("单次离线安装包总大小不能超过 512 MiB")
		}
		cleaned = append(cleaned, clean)
	}
	return uniquePythonDependencyArgs(cleaned), nil
}

func pythonDependencyArchiveBaseName(name string) string {
	base := path.Base(name)
	// Chat uploads are stored as chat-<UUID>-<original name>. pip requires the
	// original wheel/sdist filename, so restore it in a controlled staging dir.
	if len(base) <= 42 || !strings.HasPrefix(base, "chat-") || base[41] != '-' {
		return base
	}
	id := base[5:41]
	for i, r := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return base
			}
			continue
		}
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return base
		}
	}
	original := base[42:]
	if original == "" || !pythonDependencyArchive(original) {
		return base
	}
	return original
}

func stagePythonLocalArchives(root *os.Root, paths []string) ([]string, func(), error) {
	needsStaging := false
	for _, name := range paths {
		if pythonDependencyArchiveBaseName(name) != path.Base(name) {
			needsStaging = true
			break
		}
	}
	if !needsStaging {
		return paths, func() {}, nil
	}
	const parent = ".cache/aide/python-install"
	if err := root.MkdirAll(parent, 0700); err != nil {
		return nil, nil, fmt.Errorf("无法创建离线安装暂存目录：%w", err)
	}
	var stagingDir string
	for attempt := 0; attempt < 8; attempt++ {
		var random [12]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, nil, fmt.Errorf("无法生成离线安装暂存目录：%w", err)
		}
		candidate := parent + "/" + hex.EncodeToString(random[:])
		err := root.Mkdir(candidate, 0700)
		if err == nil {
			stagingDir = candidate
			break
		}
		if !os.IsExist(err) {
			return nil, nil, fmt.Errorf("无法创建离线安装暂存目录：%w", err)
		}
	}
	if stagingDir == "" {
		return nil, nil, fmt.Errorf("无法分配唯一的离线安装暂存目录")
	}
	cleanup := func() { _ = root.RemoveAll(stagingDir) }
	staged := make([]string, 0, len(paths))
	for _, source := range paths {
		target := stagingDir + "/" + pythonDependencyArchiveBaseName(source)
		if err := root.Link(source, target); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("无法为安装包 %q 恢复原始文件名：%w", source, err)
		}
		staged = append(staged, target)
	}
	return staged, cleanup, nil
}

func pythonDependencyTarget(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return pythonDependencyDir, nil
	}
	clean := path.Clean(strings.TrimSpace(value))
	if err := safePath(clean); err != nil {
		return "", fmt.Errorf("targetDir 无效：%w", err)
	}
	if clean != pythonDependencyDir && !strings.HasSuffix(clean, "/"+pythonDependencyDir) {
		return "", fmt.Errorf("targetDir 必须是 %s 或任务子目录下的 %s", pythonDependencyDir, pythonDependencyDir)
	}
	return clean, nil
}

func (a *App) installPythonDependencies(ctx context.Context, task *Task, root *os.Root, mode string, packages, localPaths []string, targetValue string) (string, error) {
	if task == nil || root == nil {
		return "", fmt.Errorf("依赖安装需要有效的本地任务工作区")
	}
	targetDir, err := pythonDependencyTarget(targetValue)
	if err != nil {
		return "", err
	}
	if mode == "ssh" {
		return "", fmt.Errorf("当前版本不支持 SSH 工作区的自主依赖安装，请在远程环境中手动安装，或切换到本地工作区后重试")
	}
	online := len(packages) > 0
	if online == (len(localPaths) > 0) {
		return "", fmt.Errorf("packages 与 localPaths 必须且只能提供一项：在线安装使用 packages，离线安装使用 localPaths")
	}
	args := make([]string, 0, len(packages)+len(localPaths))
	if online {
		if len(packages) > maxPythonDependencyPackages {
			return "", fmt.Errorf("单次最多安装 %d 个 Python 包", maxPythonDependencyPackages)
		}
		for _, spec := range packages {
			if !validPythonPackageSpec(spec) {
				return "", fmt.Errorf("包规格 %q 无效：只接受 PyPI 包名、extras 和版本约束，不接受命令选项、URL、路径或 Shell 表达式", spec)
			}
			args = append(args, spec)
		}
	} else {
		validated, err := validatePythonLocalArchives(root, localPaths)
		if err != nil {
			return "", err
		}
		staged, cleanup, err := stagePythonLocalArchives(root, validated)
		if err != nil {
			return "", err
		}
		defer cleanup()
		args = append(args, staged...)
	}
	args = uniquePythonDependencyArgs(args)
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, shellQuote(arg))
	}
	command := "python3 -m pip install --disable-pip-version-check --target " + shellQuote(targetDir)
	if !online {
		command += " --no-index"
	}
	command += " " + strings.Join(quoted, " ")
	ctx = context.WithValue(ctx, pythonDependencyApprovalKey{}, &pythonDependencyApproval{
		Packages: packages, LocalPaths: localPaths, TargetDir: targetDir, Online: online,
	})
	if online {
		ctx = context.WithValue(ctx, pythonDependencyNetworkKey{}, true)
	}
	result, ok := a.approvedShell(ctx, task, command, 0)
	if !ok {
		return result, nil
	}
	a.mu.Lock()
	task.PythonDependencyDir = targetDir
	a.mu.Unlock()
	modeLabel := "离线本地包"
	if online {
		modeLabel = "在线软件源"
	}
	return result + fmt.Sprintf("\n\nPython 依赖安装完成（%s）。隔离目录：%s；后续普通本地 Python 命令会自动通过 PYTHONPATH 加载，无需修改 Dockerfile。", modeLabel, targetDir), nil
}

func pythonDependencyNetworkFailure(output string) bool {
	lower := strings.ToLower(output)
	markers := []string{
		"name or service not known", "temporary failure in name resolution",
		"could not resolve host", "network is unreachable", "connection timed out",
		"connect timeout", "read timeout", "connection refused", "connection reset",
		"proxyerror", "ssl: certificate_verify_failed", "failed to establish a new connection",
		"no route to host", "retries (retry(", "软件源", "网络不可达",
	}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (a *App) taskPythonDependencyPath(task *Task, workspaceDir string) string {
	value := pythonDependencyDir
	if task != nil {
		a.mu.Lock()
		if task.PythonDependencyDir != "" {
			value = task.PythonDependencyDir
		}
		a.mu.Unlock()
	}
	target, err := pythonDependencyTarget(value)
	if err != nil {
		target = pythonDependencyDir
	}
	return filepath.Join(workspaceDir, filepath.FromSlash(target))
}
