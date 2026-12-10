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
	pythonVenvDir                = ".cache/aide/venv"
	pythonUVBootstrapDir         = ".cache/aide/uv-bootstrap"
	pythonManagedRuntimeDir      = ".cache/aide/python-runtimes"
	pythonUVCacheDir             = ".cache/aide/uv-cache"
	maxPythonDependencyPackages  = 32
	maxPythonDependencyFileSize  = int64(256 << 20)
	maxPythonDependencyTotalSize = int64(512 << 20)
	maxPythonDependencyTimeout   = 3600
)

type pythonDependencyNetworkKey struct{}
type pythonDependencyApprovalKey struct{}
type pythonDependencyTimeoutKey struct{}

func pythonDependencyPolicyCommand(ctx context.Context, command string) string {
	if _, dedicatedInstall := ctx.Value(pythonDependencyApprovalKey{}).(*pythonDependencyApproval); dedicatedInstall {
		// 命令来自固定模板，所有包规格、路径和本地包均已校验。避免合法目录名中的
		// eval 等子串触发普通 Shell 关键字误判；审批与执行仍使用原始 command。
		return "python3 -m pip install"
	}
	return command
}

type pythonDependencyApproval struct {
	Packages      []string `json:"packages,omitempty"`
	LocalPaths    []string `json:"localPaths,omitempty"`
	TargetDir     string   `json:"targetDir,omitempty"`
	VenvDir       string   `json:"venvDir,omitempty"`
	PythonVersion string   `json:"pythonVersion,omitempty"`
	TimeoutSec    int      `json:"timeoutSec"`
	Online        bool     `json:"online"`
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

func pythonVenvTarget(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return pythonVenvDir, nil
	}
	clean := path.Clean(strings.TrimSpace(value))
	if err := safePath(clean); err != nil {
		return "", fmt.Errorf("venvDir 无效：%w", err)
	}
	if clean != pythonVenvDir && !strings.HasSuffix(clean, "/"+pythonVenvDir) {
		return "", fmt.Errorf("venvDir 必须是 %s 或任务子目录下的 %s", pythonVenvDir, pythonVenvDir)
	}
	return clean, nil
}

func validPythonVersion(value string) bool {
	if value == "" {
		return true
	}
	parts := strings.Split(value, ".")
	if len(parts) != 2 || parts[0] != "3" || parts[1] == "" || len(parts[1]) > 2 {
		return false
	}
	if len(parts[1]) > 1 && parts[1][0] == '0' {
		return false
	}
	for _, r := range parts[1] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func pythonVenvCreateCommand(venvDir, pythonVersion string, allowBootstrap bool) string {
	create := "python3 -m venv " + shellQuote(venvDir)
	if pythonVersion == "" {
		return create
	}
	interpreter := "python" + pythonVersion
	uvEnvironment := "UV_PYTHON_INSTALL_DIR=" + shellQuote(pythonManagedRuntimeDir) + " UV_CACHE_DIR=" + shellQuote(pythonUVCacheDir)
	uvCreate := uvEnvironment + " uv venv --seed --python " + shellQuote(pythonVersion) + " " + shellQuote(venvDir)
	bootstrapUV := shellQuote(pythonUVBootstrapDir + "/bin/uv")
	bootstrapCreate := "printf '%s\\n' " + shellQuote("离线模式缺少 "+interpreter+" 和 uv；请先用在线安装创建该 Python 环境，或提供已存在的解释器") + " >&2; exit 1"
	if allowBootstrap {
		bootstrapCreate = "python3 -m venv " + shellQuote(pythonUVBootstrapDir) + " && " +
			shellQuote(pythonUVBootstrapDir+"/bin/python") + " -m pip install --disable-pip-version-check uv==0.5.31 && " +
			uvEnvironment + " " + bootstrapUV + " venv --seed --python " + shellQuote(pythonVersion) + " " + shellQuote(venvDir)
	}
	return "if command -v " + shellQuote(interpreter) + " >/dev/null 2>&1; then " + interpreter + " -m venv " + shellQuote(venvDir) +
		"; elif command -v uv >/dev/null 2>&1; then " + uvCreate + "; else " + bootstrapCreate + "; fi"
}

func pythonVenvVersionCheck(pythonVersion string) string {
	if pythonVersion == "" {
		return "import sys"
	}
	parts := strings.Split(pythonVersion, ".")
	return "import sys; assert sys.version_info[:2] == (" + parts[0] + ", " + parts[1] + "), sys.version"
}

func (a *App) installPythonDependencies(ctx context.Context, task *Task, root *os.Root, mode string, packages, localPaths []string, targetValue, venvValue, pythonVersion string, timeoutSec int) (string, error) {
	if task == nil || root == nil {
		return "", fmt.Errorf("依赖安装需要有效的本地任务工作区")
	}
	if mode == "ssh" {
		return "", fmt.Errorf("当前版本不支持 SSH 工作区的自主依赖安装，请在远程环境中手动安装，或切换到本地工作区后重试")
	}
	if strings.TrimSpace(targetValue) != "" && strings.TrimSpace(venvValue) != "" {
		return "", fmt.Errorf("targetDir 与 venvDir 互斥：新任务请使用 venvDir，targetDir 仅用于兼容旧 PYTHONPATH 环境")
	}
	legacyTarget := strings.TrimSpace(targetValue) != "" && strings.TrimSpace(venvValue) == ""
	if !validPythonVersion(pythonVersion) {
		return "", fmt.Errorf("pythonVersion 必须为空或 3.x 次版本，例如 3.10、3.11、3.12")
	}
	if legacyTarget && pythonVersion != "" {
		return "", fmt.Errorf("pythonVersion 只支持 venvDir 模式，不能用于旧 targetDir")
	}
	if timeoutSec == 0 {
		timeoutSec = 900
	}
	if timeoutSec < 60 || timeoutSec > maxPythonDependencyTimeout {
		return "", fmt.Errorf("timeoutSec 必须在 60-%d 秒之间", maxPythonDependencyTimeout)
	}
	var targetDir, venvDir string
	var err error
	if legacyTarget {
		targetDir, err = pythonDependencyTarget(targetValue)
	} else {
		venvDir, err = pythonVenvTarget(venvValue)
	}
	if err != nil {
		return "", err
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
	var command string
	if legacyTarget {
		command = "python3 -m pip install --disable-pip-version-check --target " + shellQuote(targetDir)
	} else {
		pythonExecutable := venvDir + "/bin/python"
		// approvedShell prepends the previous task dependency environment. Do
		// not let a legacy --target directory leak into a new isolated venv.
		command = "export PYTHONPATH= VIRTUAL_ENV=; if [ ! -x " + shellQuote(pythonExecutable) + " ]; then " + pythonVenvCreateCommand(venvDir, pythonVersion, online) + "; fi && " +
			shellQuote(pythonExecutable) + " -c " + shellQuote(pythonVenvVersionCheck(pythonVersion)) + " && " +
			shellQuote(pythonExecutable) + " -m pip install --disable-pip-version-check"
	}
	if !online {
		command += " --no-index"
	}
	command += " " + strings.Join(quoted, " ")
	ctx = context.WithValue(ctx, pythonDependencyApprovalKey{}, &pythonDependencyApproval{
		Packages: packages, LocalPaths: localPaths, TargetDir: targetDir, VenvDir: venvDir,
		PythonVersion: pythonVersion, TimeoutSec: timeoutSec, Online: online,
	})
	ctx = context.WithValue(ctx, pythonDependencyTimeoutKey{}, timeoutSec)
	if online {
		ctx = context.WithValue(ctx, pythonDependencyNetworkKey{}, true)
	}
	result, ok := a.approvedShell(ctx, task, command, 0)
	if !ok {
		return result, nil
	}
	a.mu.Lock()
	if legacyTarget {
		task.PythonDependencyDir = targetDir
		task.PythonVenvDir = ""
	} else {
		task.PythonVenvDir = venvDir
		task.PythonDependencyDir = ""
	}
	a.mu.Unlock()
	modeLabel := "离线本地包"
	if online {
		modeLabel = "在线软件源"
	}
	if legacyTarget {
		return result + fmt.Sprintf("\n\nPython 依赖安装完成（%s）。兼容隔离目录：%s；后续普通本地 Python 命令通过 PYTHONPATH 加载，无需修改 Dockerfile。", modeLabel, targetDir), nil
	}
	versionLabel := pythonVersion
	if versionLabel == "" {
		versionLabel = "当前默认 Python"
	}
	return result + fmt.Sprintf("\n\nPython 依赖安装完成（%s）。任务级虚拟环境：%s；解释器：%s。后续普通 python3/python 命令会自动使用该 venv，依赖、受管解释器和缓存均位于工作区挂载目录，不改系统 Python 或 Docker 镜像。请立即用实际导入/版本命令验证后再继续原任务。", modeLabel, venvDir, versionLabel), nil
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

func (a *App) taskPythonVenvDir(task *Task) string {
	if task == nil {
		return ""
	}
	a.mu.Lock()
	value := task.PythonVenvDir
	a.mu.Unlock()
	if value == "" {
		return ""
	}
	target, err := pythonVenvTarget(value)
	if err != nil {
		return ""
	}
	return target
}

func (a *App) taskPythonShellPrefix(task *Task, workspaceDir string, pinned bool) string {
	if !pinned {
		if venvDir := a.taskPythonVenvDir(task); venvDir != "" {
			venvPath := filepath.Join(workspaceDir, filepath.FromSlash(venvDir))
			return "export PYTHONPATH= PATH=" + shellQuote(filepath.Join(venvPath, "bin")) + ":$PATH VIRTUAL_ENV=" + shellQuote(venvPath) + "; "
		}
	}
	return "export PYTHONPATH=" + shellQuote(a.taskPythonDependencyPath(task, workspaceDir)) + "; "
}
