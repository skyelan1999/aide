package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	workspaceDiffPatchLimit = 8 << 20
	workspaceDiffFileLimit  = 200
)

type SessionGitBaseline struct {
	WorkspaceID string `json:"workspaceId"`
	RepoDir     string `json:"repoDir"`
	OID         string `json:"oid"`
	CapturedAt  string `json:"capturedAt"`
}

type WorkspaceDiffBaseline struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	OID   string `json:"oid"`
}

type WorkspaceDiffResult struct {
	Available   bool                   `json:"available"`
	Reason      string                 `json:"reason,omitempty"`
	Baseline    *WorkspaceDiffBaseline `json:"baseline,omitempty"`
	Files       []string               `json:"files"`
	Patch       string                 `json:"patch,omitempty"`
	Truncated   bool                   `json:"truncated,omitempty"`
	GeneratedAt string                 `json:"generatedAt"`
}

// findWorkspaceDiffRepo also supports linked Git worktrees selected through the
// host-path mount. Their .git pointer contains a host absolute path, which is
// not directly valid inside the container. Resolve it through the same bounded
// host-path mapping and pass explicit read-only Git locations; never rewrite the
// user's .git file or copy repository metadata into the workspace.
func (a *App) findWorkspaceDiffRepo(ctx context.Context, root *os.Root) (*gitHistoryRepo, string, error) {
	repo, reason, err := findGitHistoryRepo(ctx, root, ".aide-diff-root")
	if repo != nil || err != nil {
		return repo, reason, err
	}
	base, err := filepath.EvalSymlinks(root.Name())
	if err != nil {
		return nil, "", err
	}
	pointer := filepath.Join(base, ".git")
	info, statErr := os.Lstat(pointer)
	if statErr != nil || !info.Mode().IsRegular() || info.Size() > 32<<10 {
		return nil, reason, nil
	}
	raw, readErr := os.ReadFile(pointer)
	if readErr != nil {
		return nil, reason, nil
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, "gitdir:") || strings.ContainsAny(line, "\r\n") {
		return nil, reason, nil
	}
	hostGitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(hostGitDir) {
		return nil, reason, nil
	}
	mapped, _, mapErr := a.resolveHostPath(hostGitDir)
	if mapErr != nil || mapped == "" {
		return nil, "无法读取此 Git 仓库；关联工作树的元数据不在可访问的本机目录内。", nil
	}
	if mappedInfo, mappedErr := os.Stat(mapped); mappedErr != nil || !mappedInfo.IsDir() {
		return nil, "无法读取此 Git 仓库；关联工作树的元数据不可用。", nil
	}
	bin, lookupErr := exec.LookPath("git")
	if lookupErr != nil {
		return nil, "运行环境未安装 Git。", nil
	}
	repo = &gitHistoryRepo{bin: bin, base: base, dir: base, path: ".aide-diff-root", gitDir: mapped}
	top, commandErr := repo.command(ctx, 8192, "rev-parse", "--show-toplevel")
	if commandErr != nil {
		return nil, "无法读取此 Git 仓库。", nil
	}
	actual, evalErr := filepath.EvalSymlinks(strings.TrimSpace(string(top)))
	if evalErr != nil || actual != base {
		return nil, "Git 工作树与当前目录不一致。", nil
	}
	return repo, "", nil
}

func (a *App) captureSessionGitBaseline(ctx context.Context) *SessionGitBaseline {
	a.workspaceConfigMu.RLock()
	defer a.workspaceConfigMu.RUnlock()
	if a.wsConfig.Workspace.Mode == "ssh" {
		return nil
	}
	root, reason, err := a.gitHistoryRoot("", "workspace")
	if err != nil || root == nil || reason != "" {
		return nil
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	repo, reason, err := a.findWorkspaceDiffRepo(ctx, root)
	if err != nil || repo == nil || reason != "" {
		return nil
	}
	oid, err := repo.resolve(ctx, "HEAD")
	if err != nil {
		return nil
	}
	return &SessionGitBaseline{WorkspaceID: a.wsID(), RepoDir: repo.dir, OID: oid, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano)}
}

func resolveWorkspaceDefaultBranch(ctx context.Context, repo *gitHistoryRepo) (string, string, error) {
	if raw, err := repo.command(ctx, 4096, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(string(raw))
		if strings.HasPrefix(ref, "refs/remotes/origin/") && !strings.Contains(ref, "..") {
			if oid, e := repo.command(ctx, 256, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); e == nil {
				value := strings.TrimSpace(string(oid))
				if gitHistoryObject.MatchString(value) {
					return ref, value, nil
				}
			}
		}
	}
	for _, ref := range []string{"refs/remotes/origin/main", "refs/remotes/origin/master", "refs/heads/main", "refs/heads/master"} {
		oid, err := repo.command(ctx, 256, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err == nil && gitHistoryObject.MatchString(strings.TrimSpace(string(oid))) {
			return ref, strings.TrimSpace(string(oid)), nil
		}
	}
	return "", "", errors.New("无法解析默认分支；未读取远程网络，也不会猜测其他分支")
}

func buildWorkspaceDiff(ctx context.Context, repo *gitHistoryRepo, root *os.Root, oid string) (WorkspaceDiffResult, error) {
	result := WorkspaceDiffResult{Available: true, Files: []string{}, GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	patch, err := repo.command(ctx, workspaceDiffPatchLimit, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--find-renames", "--unified=3", oid, "--")
	if err != nil {
		if !strings.Contains(err.Error(), "超过读取上限") {
			return result, errors.New("Git 差异生成失败")
		}
		result.Truncated = true
	} else {
		result.Patch = string(patch)
	}
	names, err := repo.command(ctx, 1<<20, "diff", "--name-only", "-z", oid, "--")
	if err != nil {
		return result, errors.New("无法读取 Git 差异文件列表")
	}
	seen := map[string]bool{}
	for _, name := range bytes.Split(bytes.TrimSuffix(names, []byte{0}), []byte{0}) {
		if len(name) > 0 && safePath(string(name)) == nil && !seen[string(name)] {
			seen[string(name)] = true
			result.Files = append(result.Files, string(name))
		}
	}
	untracked, err := repo.command(ctx, 1<<20, "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		return result, errors.New("无法读取未跟踪文件列表")
	}
	for _, raw := range bytes.Split(bytes.TrimSuffix(untracked, []byte{0}), []byte{0}) {
		name := string(raw)
		if name == "" || seen[name] || safePath(name) != nil {
			continue
		}
		if len(result.Files) >= workspaceDiffFileLimit {
			result.Truncated = true
			break
		}
		seen[name] = true
		result.Files = append(result.Files, name)
		if result.Truncated || len(result.Patch) >= workspaceDiffPatchLimit {
			result.Truncated = true
			continue
		}
		file, openErr := root.Open(name)
		if openErr != nil {
			continue
		}
		content, readErr := io.ReadAll(io.LimitReader(file, gitHistoryTextLimit+1))
		file.Close()
		if readErr != nil || len(content) > gitHistoryTextLimit || validateTextContent(content) != nil {
			result.Truncated = true
			continue
		}
		fileRepo := *repo
		fileRepo.path = name
		patch, compareErr := fileRepo.compare(ctx, gitHistorySide{}, gitHistorySide{Ref: "worktree", Exists: true, Content: string(content)})
		if compareErr != nil || len(result.Patch)+len(patch) > workspaceDiffPatchLimit {
			result.Truncated = true
			continue
		}
		result.Patch += patch
	}
	if len(result.Files) > workspaceDiffFileLimit {
		result.Files = result.Files[:workspaceDiffFileLimit]
		result.Truncated = true
	}
	return result, nil
}

func (a *App) workspaceDiffAPI(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("baseline")
	if kind == "" {
		kind = "head"
	}
	if kind != "head" && kind != "default" && kind != "session" {
		fail(w, 400, errors.New("比较基线仅支持 head、default、session"))
		return
	}
	a.workspaceConfigMu.RLock()
	defer a.workspaceConfigMu.RUnlock()
	root, reason, err := a.gitHistoryRoot("", "workspace")
	if err != nil {
		fail(w, 400, err)
		return
	}
	if root == nil || reason != "" {
		jsonOut(w, 200, WorkspaceDiffResult{Reason: reason, Files: []string{}, GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano)})
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	repo, reason, err := a.findWorkspaceDiffRepo(ctx, root)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if repo == nil || reason != "" {
		jsonOut(w, 200, WorkspaceDiffResult{Reason: reason, Files: []string{}, GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano)})
		return
	}
	baseline := &WorkspaceDiffBaseline{Kind: kind}
	switch kind {
	case "head":
		baseline.Label = "HEAD"
		baseline.OID, err = repo.resolve(ctx, "HEAD")
	case "default":
		baseline.Label, baseline.OID, err = resolveWorkspaceDefaultBranch(ctx, repo)
	case "session":
		sessionID := r.URL.Query().Get("sessionId")
		a.mu.Lock()
		session := a.sessions[sessionID]
		var saved *SessionGitBaseline
		if session != nil && session.GitBaseline != nil {
			copy := *session.GitBaseline
			saved = &copy
		}
		a.mu.Unlock()
		if saved == nil {
			err = errors.New("该会话没有创建时的 Git 基线；旧会话或特殊会话不会伪造会话起点")
		} else if saved.WorkspaceID != a.wsID() || saved.RepoDir != repo.dir {
			err = errors.New("会话起点属于其他工作区或 Git 工作树，未用于当前比较")
		} else {
			baseline.Label = fmt.Sprintf("会话起点 · %s", saved.CapturedAt)
			baseline.OID = saved.OID
		}
	}
	if err != nil || !gitHistoryObject.MatchString(baseline.OID) {
		reason := "基线提交编号无效"
		if err != nil {
			reason = err.Error()
		}
		jsonOut(w, 200, WorkspaceDiffResult{Reason: "当前基线不可比较：" + reason, Files: []string{}, GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano)})
		return
	}
	result, err := buildWorkspaceDiff(ctx, repo, root, baseline.OID)
	if err != nil {
		fail(w, 500, err)
		return
	}
	result.Baseline = baseline
	jsonOut(w, 200, result)
}
