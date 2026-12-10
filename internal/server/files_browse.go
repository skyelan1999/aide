package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ===== 目录浏览、搜索与条目操作（自 files.go 拆出，内容与顺序不变）=====

func (a *App) root(which string) (*os.Root, error) {
	if strings.HasPrefix(which, "mount:") {
		return a.mountRoot(which)
	}
	if which == "" || which == "workspace" {
		return a.workspace, nil
	}
	if which == "context" {
		return a.reference, nil
	}
	if which == "local" {
		return a.localRoot, nil
	}
	return nil, errors.New("未知根目录")
}
func (a *App) listFiles(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		p = "."
	}
	search, err := fileSearchFromRequest(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	which := r.URL.Query().Get("root")
	if which == "remote" {
		if a.workspaceMode() != "ssh" {
			fail(w, 400, errors.New("仅 SSH/SFTP 工作空间可以浏览远程目录"))
			return
		}
		if err := validateRemoteBrowsePath(p); err != nil {
			fail(w, 400, err)
			return
		}
		items, trunc, err := searchFileTree(p, search, func(dir string) ([]map[string]any, error) { return a.sftpListRemote(dir, dir) })
		if err != nil {
			fail(w, 400, err)
			return
		}
		setSearchTruncationHeaders(w, trunc)
		jsonOut(w, 200, items)
		return
	}
	if err := safePath(p); err != nil {
		fail(w, 400, err)
		return
	}
	if srcID := r.URL.Query().Get("source"); srcID != "" {
		a.mu.Lock()
		src, ok := a.findSource(srcID)
		a.mu.Unlock()
		if !ok || !src.Enabled {
			fail(w, 400, errors.New("来源不存在或已停用"))
			return
		}
		items, trunc, err := searchFileTree(p, search, func(dir string) ([]map[string]any, error) { return a.listSourceDir(src, dir) })
		if err != nil {
			fail(w, 400, err)
			return
		}
		setSearchTruncationHeaders(w, trunc)
		jsonOut(w, 200, items)
		return
	}
	if which == "workspace" && a.workspaceMode() == "ssh" {
		items, trunc, err := searchFileTree(p, search, a.listWorkspaceDir)
		if err != nil {
			fail(w, 400, err)
			return
		}
		setSearchTruncationHeaders(w, trunc)
		jsonOut(w, 200, items)
		return
	}
	root, err := a.root(which)
	if err != nil {
		fail(w, 400, err)
		return
	}
	items, trunc, err := searchFileTree(p, search, func(dir string) ([]map[string]any, error) { return a.listLocalDir(root, dir) })
	if err != nil {
		fail(w, 400, err)
		return
	}
	setSearchTruncationHeaders(w, trunc)
	jsonOut(w, 200, items)
}

const (
	maxFileSearchResults = 500
	maxFileSearchDirs    = 200
)

type fileSearch struct {
	term      string
	recursive bool
	exact     bool
}

func fileSearchFromRequest(r *http.Request) (fileSearch, error) {
	term := strings.TrimSpace(r.URL.Query().Get("search"))
	if term == "" {
		return fileSearch{}, nil
	}
	if len([]rune(term)) > 256 || strings.ContainsAny(term, "\x00\r\n") {
		return fileSearch{}, errors.New("搜索词无效")
	}
	scope := r.URL.Query().Get("scope")
	if scope != "" && scope != "folder" && scope != "recursive" {
		return fileSearch{}, errors.New("搜索范围无效")
	}
	match := r.URL.Query().Get("match")
	if match != "" && match != "fuzzy" && match != "exact" {
		return fileSearch{}, errors.New("匹配方式无效")
	}
	return fileSearch{term: term, recursive: scope == "recursive", exact: match == "exact"}, nil
}

// searchFileTree keeps recursive search inside the already selected safe root.
// It deliberately caps traversed folders and returned rows so a broad search on
// an SSH/SFTP workspace cannot make the file panel unresponsive.
// fileSearchTruncation reports which search caps were hit. It is carried alongside
// the (unchanged) JSON array so the HTTP layer can signal truncation via headers
// without breaking consumers that expect a bare array body.
type fileSearchTruncation struct {
	dirsHit    bool // 达到 maxFileSearchDirs 但仍有未遍历的子目录
	resultsHit bool // 达到 maxFileSearchResults 结果上限
}

func (t fileSearchTruncation) any() bool { return t.dirsHit || t.resultsHit }

// setSearchTruncationHeaders emits the truncation signal only when a cap was hit.
// The body stays a bare JSON array; these headers let the file panel show a notice.
func setSearchTruncationHeaders(w http.ResponseWriter, trunc fileSearchTruncation) {
	if !trunc.any() {
		return
	}
	w.Header().Set("X-Search-Truncated", "1")
	w.Header().Set("X-Search-Dir-Limit", strconv.Itoa(maxFileSearchDirs))
	w.Header().Set("X-Search-Result-Limit", strconv.Itoa(maxFileSearchResults))
}

func searchFileTree(base string, search fileSearch, list func(string) ([]map[string]any, error)) ([]map[string]any, fileSearchTruncation, error) {
	var trunc fileSearchTruncation
	if search.term == "" {
		items, err := list(base)
		return items, trunc, err
	}
	queue := []string{base}
	seen := map[string]bool{base: true}
	items := make([]map[string]any, 0)
	for len(queue) > 0 && len(seen) <= maxFileSearchDirs && len(items) < maxFileSearchResults {
		dir := queue[0]
		queue = queue[1:]
		entries, err := list(dir)
		if err != nil {
			return nil, trunc, err
		}
		for _, entry := range entries {
			name, _ := entry["name"].(string)
			entryPath, _ := entry["path"].(string)
			isDir, _ := entry["dir"].(bool)
			if fileNameMatches(name, search) {
				items = append(items, entry)
				if len(items) >= maxFileSearchResults {
					trunc.resultsHit = true
					break
				}
			}
			if search.recursive && isDir && entryPath != "" && !seen[entryPath] {
				if len(seen) < maxFileSearchDirs {
					seen[entryPath] = true
					queue = append(queue, entryPath)
				} else {
					trunc.dirsHit = true
				}
			}
		}
	}
	return items, trunc, nil
}

func fileNameMatches(name string, search fileSearch) bool {
	if search.exact {
		return strings.EqualFold(name, search.term)
	}
	return strings.Contains(strings.ToLower(name), strings.ToLower(search.term))
}

// validateRemoteBrowsePath keeps a directory-picker path safe for an SFTP
// batch command. Unlike workspace file paths, absolute paths and ".." are
// allowed here: choosing the workspace root must be able to navigate anywhere
// the authenticated remote account itself may access.
func validateRemoteBrowsePath(p string) error {
	if strings.ContainsAny(p, "\x00\r\n") {
		return errors.New("远程目录不能包含反斜杠、换行或空字符")
	}
	p = strings.TrimSpace(p)
	if p == "" {
		return errors.New("远程目录不能为空")
	}
	if strings.Contains(p, "\\") {
		return errors.New("远程目录不能包含反斜杠、换行或空字符")
	}
	return nil
}

type directoryRequest struct {
	Root    string `json:"root"`
	Source  string `json:"source,omitempty"`
	Path    string `json:"path"`
	Parent  string `json:"parentPath"`
	Name    string `json:"name"`
	NewName string `json:"newName"`
}

func validDirectoryName(name string) (string, error) {
	if strings.ContainsAny(name, "\x00\r\n") {
		return "", errors.New("文件夹名称无效")
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\\`) {
		return "", errors.New("文件夹名称无效")
	}
	return name, nil
}

func directoryPath(root, p string) error {
	if root == "remote" {
		return validateRemoteBrowsePath(p)
	}
	return safePath(p)
}

func (a *App) remoteDirectory(remotePath string) (bool, error) {
	items, err := a.sftpListRemote(path.Dir(remotePath), path.Dir(remotePath))
	if err != nil {
		return false, err
	}
	name := path.Base(remotePath)
	for _, item := range items {
		if item["name"] == name {
			dir, _ := item["dir"].(bool)
			return dir, nil
		}
	}
	return false, nil
}

func fileInfoPayload(p string, info os.FileInfo) map[string]any {
	typ := "文件"
	if info.IsDir() {
		typ = "文件夹"
	}
	return map[string]any{"name": path.Base(p), "path": p, "type": typ, "dir": info.IsDir(), "size": info.Size(), "modified": info.ModTime().Format(time.RFC3339)}
}

func (a *App) workspaceFileProperties(p string) (map[string]any, error) {
	if err := safePath(p); err != nil {
		return nil, err
	}
	if a.workspaceMode() != "ssh" {
		info, err := a.workspace.Stat(p)
		if err != nil {
			return nil, err
		}
		return fileInfoPayload(p, info), nil
	}
	parent := path.Dir(p)
	items, err := a.sftpListRemote(a.workspaceRemotePath(parent), parent)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item["name"] == path.Base(p) {
			isDir, _ := item["dir"].(bool)
			typ := "文件"
			if isDir {
				typ = "文件夹"
			}
			return map[string]any{"name": item["name"], "path": p, "type": typ, "dir": isDir, "size": item["size"], "modified": item["modified"]}, nil
		}
	}
	return nil, os.ErrNotExist
}

func (a *App) fileProperties(w http.ResponseWriter, r *http.Request) {
	if source := r.URL.Query().Get("source"); source != "" {
		a.sourceFileAction(w, r.URL.Query().Get("root"), source, r.URL.Query().Get("path"), "properties", "")
		return
	}
	if r.URL.Query().Get("root") != "workspace" || r.URL.Query().Get("source") != "" {
		fail(w, 403, errors.New("仅工作目录支持属性查看"))
		return
	}
	info, err := a.workspaceFileProperties(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, 400, err)
		return
	}
	jsonOut(w, 200, info)
}

func (a *App) deleteWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Root   string `json:"root"`
		Source string `json:"source"`
		Path   string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, errors.New("请求格式错误"))
		return
	}
	if body.Source != "" {
		a.sourceFileAction(w, body.Root, body.Source, body.Path, "delete", "")
		return
	}
	if body.Root != "workspace" || body.Path == "." || safePath(body.Path) != nil {
		fail(w, 400, errors.New("需要工作目录内的有效路径"))
		return
	}
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	info, err := a.workspaceFileProperties(body.Path)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if a.workspaceMode() == "ssh" {
		if err := a.sftpRemoveWorkspacePath(body.Path, info["dir"] == true); err != nil {
			fail(w, 400, err)
			return
		}
	} else if err := a.workspace.RemoveAll(body.Path); err != nil {
		fail(w, 400, err)
		return
	}
	jsonOut(w, 200, map[string]string{"path": body.Path})
}

func (a *App) createDirectory(w http.ResponseWriter, r *http.Request) {
	var body directoryRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, errors.New("请求格式错误"))
		return
	}
	if body.Parent == "" {
		body.Parent = "."
	}
	if err := directoryPath(body.Root, body.Parent); err != nil {
		fail(w, 400, err)
		return
	}
	name, err := validDirectoryName(body.Name)
	if err != nil {
		fail(w, 400, err)
		return
	}
	newPath := path.Join(body.Parent, name)
	if body.Source != "" {
		if body.Root != "" && body.Root != "context" {
			fail(w, 400, errors.New("引用来源与目录根不匹配"))
			return
		}
		a.mu.Lock()
		src, ok := a.findSource(body.Source)
		a.mu.Unlock()
		if !ok || !src.Enabled {
			fail(w, 400, errors.New("来源不存在或已停用"))
			return
		}
		if !src.RW {
			fail(w, 403, errors.New("该来源为只读"))
			return
		}
		switch src.Type {
		case "local", "skill":
			root, err := a.localSourceRoot(src)
			if err == nil {
				err = root.Mkdir(newPath, 0755)
				root.Close()
			}
			if err != nil {
				fail(w, 400, err)
				return
			}
		case "relay":
			if err := a.relayMutateSource(src, "mkdir", newPath, ""); err != nil {
				fail(w, 400, err)
				return
			}
		case "sftp":
			if err := a.mutateSFTP(src.ID, sourceSocket(src.ID), nil, func(fs *transferFS) error { return fs.Mkdir(newPath) }); err != nil {
				fail(w, 400, err)
				return
			}
		case "workspace-sftp":
			if err := a.sftpMakeDirectory(a.workspaceRemoteSourcePath(src.Config.Path, newPath)); err != nil {
				fail(w, 400, err)
				return
			}
		default:
			fail(w, 400, errors.New("该类型来源不支持创建文件夹"))
			return
		}
		jsonOut(w, 200, map[string]string{"path": newPath, "name": name})
		return
	}
	if body.Root == "remote" || (body.Root == "workspace" && a.workspaceMode() == "ssh") {
		remotePath := newPath
		if body.Root == "workspace" {
			remotePath = a.workspaceRemotePath(newPath)
		}
		if err := a.sftpMakeDirectory(remotePath); err != nil {
			fail(w, 400, err)
			return
		}
		jsonOut(w, 200, map[string]string{"path": newPath, "name": name})
		return
	}
	root, err := a.root(body.Root)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if err := root.Mkdir(newPath, 0755); err != nil {
		fail(w, 400, err)
		return
	}
	jsonOut(w, 200, map[string]string{"path": newPath, "name": name})
}

func (a *App) renameDirectory(w http.ResponseWriter, r *http.Request) {
	var body directoryRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, errors.New("请求格式错误"))
		return
	}
	if err := directoryPath(body.Root, body.Path); err != nil || body.Path == "." || body.Path == "/" {
		if err == nil {
			err = errors.New("不能重命名根目录")
		}
		fail(w, 400, err)
		return
	}
	name, err := validDirectoryName(body.NewName)
	if err != nil {
		fail(w, 400, err)
		return
	}
	newPath := path.Join(path.Dir(body.Path), name)
	if body.Root == "remote" || (body.Root == "workspace" && a.workspaceMode() == "ssh") {
		oldRemote, newRemote := body.Path, newPath
		if body.Root == "workspace" {
			oldRemote, newRemote = a.workspaceRemotePath(body.Path), a.workspaceRemotePath(newPath)
		}
		isDir, err := a.remoteDirectory(oldRemote)
		if err != nil {
			fail(w, 400, err)
			return
		}
		if !isDir {
			fail(w, 400, errors.New("只能重命名文件夹"))
			return
		}
		if err := a.sftpRenameDirectory(oldRemote, newRemote); err != nil {
			fail(w, 400, err)
			return
		}
		jsonOut(w, 200, map[string]string{"path": newPath, "name": name})
		return
	}
	root, err := a.root(body.Root)
	if err != nil {
		fail(w, 400, err)
		return
	}
	info, err := root.Stat(body.Path)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if !info.IsDir() {
		fail(w, 400, errors.New("只能重命名文件夹"))
		return
	}
	if _, err := root.Stat(newPath); err == nil {
		fail(w, 409, errors.New("已存在同名文件或文件夹"))
		return
	}
	if err := root.Rename(body.Path, newPath); err != nil {
		fail(w, 400, err)
		return
	}
	jsonOut(w, 200, map[string]string{"path": newPath, "name": name})
}

// listLocalDir 列本地目录（目录优先、名称升序；≤2000 项）。
func (a *App) listLocalDir(root *os.Root, p string) ([]map[string]any, error) {
	f, err := root.Open(p)
	if err != nil {
		// Docker Desktop 的 Windows 盘符 bind mount 在 Go Root.Open(".") 上可能
		// 返回 fstatat permission denied，即使该挂载中的子目录可正常访问。
		// 根目录本身已在 os.OpenRoot 时固定；这里仅回退为读取该根，不扩展可访问范围。
		if p == "." && root == a.localRoot {
			// os.ReadDir("/local") 在同一种 drvfs 上也会走 Go 的 fstatat，仍会失败。
			// GNU find 直接读取目录流可用；仅在已固定的 /local 根目录降级使用，
			// 不接收任何用户提供的命令或路径，因此不扩大访问范围。
			if items, readErr := listDockerDesktopLocalRoot(); readErr == nil {
				return items, nil
			}
		}
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(2000)
	if err != nil && err != io.EOF {
		if p == "." && root == a.localRoot {
			if items, readErr := listDockerDesktopLocalRoot(); readErr == nil {
				return items, nil
			}
		}
		return nil, err
	}
	return localDirItems(entries, p), nil
}

// listDockerDesktopLocalRoot 是 Windows Docker Desktop drvfs 根目录的兼容降级。
// 镜像运行于 Linux，find 来自基础系统；NUL 分隔避免文件名中的空格或制表符破坏解析。
func listDockerDesktopLocalRoot() ([]map[string]any, error) {
	out, err := exec.Command("find", "/local", "-mindepth", "1", "-maxdepth", "1", "-printf", "%y\\000%f\\000").Output()
	if err != nil {
		return nil, err
	}
	parts := bytes.Split(out, []byte{0})
	items := []map[string]any{}
	for i := 0; i+1 < len(parts) && len(items) < 2000; i += 2 {
		kind, name := string(parts[i]), string(parts[i+1])
		if kind != "d" || name == "" || safePath(name) != nil || strings.HasPrefix(name, ".DS_Store") {
			continue
		}
		items = append(items, map[string]any{"name": name, "path": name, "dir": true})
	}
	sort.Slice(items, func(i, j int) bool { return items[i]["name"].(string) < items[j]["name"].(string) })
	return items, nil
}

// localDirItems 将目录项转换为前端可用、安全的列表。
func localDirItems(entries []os.DirEntry, p string) []map[string]any {
	items := []map[string]any{}
	readUnix := newFileUnixReader()
	for _, e := range entries {
		ep := path.Join(p, e.Name())
		if safePath(ep) != nil || strings.HasPrefix(e.Name(), ".DS_Store") {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		item := map[string]any{"name": e.Name(), "path": ep, "dir": e.IsDir()}
		if metadata := readUnix(e); metadata != nil {
			item["unix"] = metadata
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i]["dir"] != items[j]["dir"] {
			return items[i]["dir"].(bool)
		}
		return items[i]["name"].(string) < items[j]["name"].(string)
	})
	return items
}
