package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"aide/internal/workspacefs"
)

// ===== 读取原始内容、写入、重命名与版本校验（自 files.go 拆出，内容与顺序不变）=====

func (a *App) readFileRaw(w http.ResponseWriter, r *http.Request) {
	contentType, limit := generatedMediaRawType(r.URL.Query().Get("path"))
	if contentType == "" {
		contentType, limit = rawViewerContentType(r.URL.Query().Get("path")), 0
	}
	if a.streamViewerRaw(w, r, contentType, limit) {
		return
	}
	limit = rawViewerLimit(r.URL.Query().Get("path"))
	if isStepRaw(r.URL.Query().Get("path")) {
		select {
		case stepRemotePreviewGate <- struct{}{}:
			defer func() { <-stepRemotePreviewGate }()
		default:
			fail(w, 429, errors.New("已有远程 STEP 文件正在读取，请稍后重试"))
			return
		}
	}

	// #63：旧版 .doc 二进制在线查看不支持，尽早返回明确提示
	if pth := r.URL.Query().Get("path"); r.URL.Query().Get("source") == "" && isLegacyDoc(pth) {
		fail(w, 400, legacyDocError(pth))
		return
	}
	var b []byte
	var err error
	if r.URL.Query().Get("knowledgeOrigin") != "" || r.URL.Query().Get("source") == "" && r.URL.Query().Get("root") == "workspace" && a.workspaceMode() == "ssh" {
		q := r.URL.Query()
		b, err = a.knowledgeReadViewer(r.Context(), q.Get("root"), q.Get("source"), q.Get("path"), q.Get("knowledgeOrigin"), q.Get("knowledgeWorkspace"), limit)
	} else if srcID := r.URL.Query().Get("source"); srcID != "" {
		a.mu.Lock()
		src, ok := a.findSource(srcID)
		a.mu.Unlock()
		if !ok || !src.Enabled {
			fail(w, 400, errors.New("来源不存在或已停用"))
			return
		}
		if src.Type == "mcp" || src.Type == "pp365" {
			b, err = a.readSourceRaw(src, r.URL.Query().Get("path"))
		} else {
			b, err = a.knowledgeReadSource(r.Context(), src, r.URL.Query().Get("path"), limit)
		}
	} else {
		root, rootErr := a.root(r.URL.Query().Get("root"))
		if rootErr != nil {
			fail(w, 400, rootErr)
			return
		}
		b, err = readRawBytes(root, r.URL.Query().Get("path"))
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	if limit > 0 && int64(len(b)) > limit {
		err = fmt.Errorf("文件超过 %d MiB 限制", limit>>20)
		fail(w, 400, err)
		return
	}
	ct := contentType
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(ct, "audio/") || strings.HasPrefix(ct, "video/") {
		http.ServeContent(w, r, path.Base(r.URL.Query().Get("path")), time.Time{}, bytes.NewReader(b))
		return
	}
	w.Write(b)
}
func (a *App) readFile(w http.ResponseWriter, r *http.Request) {
	// #63：旧版 .doc 二进制在线查看不支持，尽早返回明确提示
	if pth := r.URL.Query().Get("path"); r.URL.Query().Get("source") == "" && isLegacyDoc(pth) {
		fail(w, 400, legacyDocError(pth))
		return
	}
	var b []byte
	var err error
	if origin := r.URL.Query().Get("knowledgeOrigin"); origin != "" {
		q := r.URL.Query()
		b, err = a.knowledgeReadViewer(r.Context(), q.Get("root"), q.Get("source"), q.Get("path"), origin, q.Get("knowledgeWorkspace"), maxExternalTextFile)
		if err == nil {
			b, err = validateTextFileContent(q.Get("path"), b)
		}
		if err != nil {
			fail(w, 409, err)
			return
		}
		jsonOut(w, 200, map[string]string{"content": string(b), "hash": hash(b)})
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
		if src.Type == "pp365" {
			data, version, e := a.readPP365(r.Context(), src, r.URL.Query().Get("path"), maxExternalTextFile)
			if e != nil {
				fail(w, 400, e)
				return
			}
			jsonOut(w, 200, map[string]string{"content": string(data), "hash": version, "workspaceId": "source:" + srcID})
			return
		}
		b, err = a.readSourceText(src, r.URL.Query().Get("path"))
		if err != nil {
			fail(w, 400, err)
			return
		}
		jsonOut(w, 200, map[string]string{"content": string(b), "hash": hash(b), "workspaceId": "source:" + srcID})
		return
	}
	if r.URL.Query().Get("root") == "workspace" && a.workspaceMode() == "ssh" {
		b, err = a.readWorkspaceText(r.URL.Query().Get("path"))
	} else {
		root, rootErr := a.root(r.URL.Query().Get("root"))
		if rootErr != nil {
			fail(w, 400, rootErr)
			return
		}
		pth := r.URL.Query().Get("path")
		// 懒加载分段：带 offset 参数时按字节窗口返回（前端编辑器后续配合）。
		if _, hasOff := r.URL.Query()["offset"]; hasOff {
			off, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
			lim, _ := strconv.ParseInt(r.URL.Query().Get("limit"), 10, 64)
			var window []byte
			var size int64
			window, size, err = readTextRange(root, pth, off, lim)
			if err != nil {
				fail(w, 400, err)
				return
			}
			jsonOut(w, 200, map[string]any{
				"content": string(window), "offset": off, "limit": len(window),
				"size": size, "partial": true,
				"workspaceId": a.wsID(),
			})
			return
		}
		b, err = readText(root, pth)
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	which := r.URL.Query().Get("root")
	if which == "workspace" {
		jsonOut(w, 200, map[string]string{"content": string(b), "hash": hash(b), "workspaceId": a.wsID()})
		return
	}
	jsonOut(w, 200, map[string]string{"content": string(b), "hash": hash(b)})
}
func fileWriteFailure(w http.ResponseWriter, err error, content string) {
	var archived *markdownPostWriteError
	if errors.As(err, &archived) {
		jsonOut(w, 400, map[string]any{"error": err.Error(), "saved": true, "hash": hash([]byte(content)), "historySaved": false})
		return
	}
	fail(w, 400, err)
}

func (a *App) writeFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path        string `json:"path"`
		Content     string `json:"content"`
		Hash        string `json:"hash"`
		Source      string `json:"source"`
		WorkspaceID string `json:"workspaceId"`
	}
	d := json.NewDecoder(r.Body)
	if err := d.Decode(&in); err != nil {
		fail(w, 400, err)
		return
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		fail(w, 400, errors.New("请求必须是单个 JSON 对象"))
		return
	}
	if err := safePath(in.Path); err != nil {
		fail(w, 400, err)
		return
	}
	// R02：保存必须携带读取时的工作区身份；缺失身份仅允许新建文件
	if in.Source == "" {
		if in.WorkspaceID != "" && in.WorkspaceID != a.wsID() {
			fail(w, 409, errors.New("工作区已切换：该文件属于其他项目，请重新打开后再保存"))
			return
		}
		if in.WorkspaceID == "" && in.Hash != "" && a.wsID() != defaultWorkspaceID {
			// 缺失身份仅当工作区从未定制（默认根）时兼容放行；定制后必须显式携带
			fail(w, 409, errors.New("缺少工作区身份：请重新打开文件后再保存"))
			return
		}
	} else if in.WorkspaceID != "" && in.WorkspaceID != "source:"+in.Source {
		fail(w, 409, errors.New("来源已切换：请重新打开文件后再保存"))
		return
	}
	// The relay checks the revision atomically. Don't block unrelated local files during I/O.
	if in.Source != "" {
		a.mu.Lock()
		src, ok := a.findSource(in.Source)
		a.mu.Unlock()
		if ok && src.Type == "pp365" {
			if !src.Enabled || !src.RW || in.WorkspaceID != "source:"+src.ID {
				fail(w, 403, errors.New("pp365 来源为只读或已变化"))
				return
			}
			next, err := a.writePP365(r.Context(), src, in.Path, in.Hash, []byte(in.Content))
			if err != nil {
				fail(w, 409, err)
				return
			}
			jsonOut(w, 200, map[string]string{"hash": next})
			return
		}
	}
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	if in.Source != "" {
		a.mu.Lock()
		src, ok := a.findSource(in.Source)
		a.mu.Unlock()
		if !ok || !src.Enabled {
			fail(w, 400, errors.New("来源不存在或已停用"))
			return
		}
		if !src.RW {
			fail(w, 403, errors.New("该来源为只读"))
			return
		}
		current, readErr := a.readSourceText(src, in.Path)
		if (readErr == nil && hash(current) != in.Hash) || (readErr != nil && (in.Hash != "" || (!errors.Is(readErr, os.ErrNotExist) && !isSFTPNotExistErr(readErr)))) {
			fail(w, 409, errors.New("来源文件已改变或无法确认版本，请重新打开后再保存"))
			return
		}
		if err := a.writeSourceText(src, in.Path, []byte(in.Content)); err != nil {
			fileWriteFailure(w, err, in.Content)
			return
		}
		jsonOut(w, 200, map[string]string{"hash": hash([]byte(in.Content))})
		return
	}
	if a.workspaceMode() == "ssh" {
		// 与本地 checkVersion 对齐区分“新建/覆盖”，但不能用 sftpExists(ls -l)：
		// sftp 的 `ls -l <file>` 在远端/桩里常退化为目录列表，无法可靠判断具体文件存在性。
		// 改为依据 `get` 的结果文本分类：
		//   - get 报 “No such file / Couldn't stat” → 远端确无此文件，允许新建；
		//   - get 成功但 validateTextContent 判为二进制 → 文件存在、无可比对内容，409；
		//   - get 成功且为文本 → 比对哈希，不一致 409。
		current, readErr := a.readWorkspaceText(in.Path)
		switch {
		case readErr == nil:
			if hash(current) != in.Hash {
				fail(w, 409, errors.New("文件已改变或已存在，请重新打开后再保存"))
				return
			}
		case isSFTPNotExistErr(readErr):
			// 远端确无此文件：新建。若客户端却带了旧哈希，说明已被删，409。
			if in.Hash != "" {
				fail(w, 409, errors.New("文件已被删除，请重新打开"))
				return
			}
		default:
			// 文件存在但无法作为文本读取（二进制等）：不绕过冲突检测，409。
			fail(w, 409, errors.New("文件已改变或已存在，请重新打开后再保存"))
			return
		}
		if err := a.writeWorkspaceText(in.Path, []byte(in.Content)); err != nil {
			fileWriteFailure(w, err, in.Content)
			return
		}
		jsonOut(w, 200, map[string]string{"hash": hash([]byte(in.Content))})
		return
	}
	if err := checkVersion(a.workspace, in.Path, in.Hash); err != nil {
		fail(w, 409, err)
		return
	}
	if err := a.writeWorkspaceText(in.Path, []byte(in.Content)); err != nil {
		fileWriteFailure(w, err, in.Content)
		return
	}
	jsonOut(w, 200, map[string]string{"hash": hash([]byte(in.Content))})
}

// uploadFile writes one browser-selected raw file to the current writable workspace
// or reference source. It intentionally rejects replacement: a dropped file must not
// silently overwrite a project artifact. Local, SSH workspace, and writable source
// destinations all reuse their existing atomic write channels.
func (a *App) uploadFile(w http.ResponseWriter, r *http.Request) { a.legacyLargeUpload(w, r) }

// isSFTPNotExistErr 判断 sftp 读取失败是否因“远端文件不存在”。
// sftpBatch 把 stdout+stderr 合并进错误文本；OpenSSH sftp 对缺失文件报
// “Couldn't stat remote file: No such file” 或 “File \"...\" not found.”。
// 只接受明确的不存在诊断；Couldn't stat 本身也可能表示权限不足。
func isSFTPNotExistErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	for _, line := range strings.Split(err.Error(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "sftp>") {
			continue
		}
		if strings.HasSuffix(line, ": No such file") || strings.HasSuffix(line, ": No such file or directory") {
			return true
		}
		if strings.Contains(line, `File "`) && strings.HasSuffix(line, `" not found.`) {
			return true
		}
	}
	return false
}

func checkVersion(root *os.Root, p, expected string) error {
	return workspacefs.CheckVersion(root, p, expected)
}

func checkReadVersion(b []byte, err error, expected string) error {
	return workspacefs.CheckReadVersion(b, err, expected)
}
func putText(root *os.Root, p string, b []byte) error {
	return workspacefs.WriteText(root, p, b)
}

func putAtomicFile(root *os.Root, p string, b []byte, mode os.FileMode) error {
	return workspacefs.WriteAtomic(root, p, b, mode)
}

// renameFile 在同一目录内重命名文件/文件夹（不允许跨目录移动、不允许覆盖已存在目标）。
func (a *App) renameFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Root    string `json:"root"`
		Source  string `json:"source"`
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, errors.New("请求格式错误"))
		return
	}
	if err := safePath(body.Path); err != nil {
		fail(w, 400, err)
		return
	}
	if body.Source != "" {
		a.sourceFileAction(w, body.Root, body.Source, body.Path, "rename", body.NewName)
		return
	}
	if body.Root != "workspace" || body.Source != "" {
		fail(w, 403, errors.New("仅工作目录支持重命名"))
		return
	}
	if strings.ContainsAny(body.NewName, "\x00\r\n") {
		fail(w, 400, errors.New("文件名无效"))
		return
	}
	newName := strings.TrimSpace(body.NewName)
	if newName == "" || newName == "." || newName == ".." ||
		strings.ContainsAny(newName, `/\`+"\x00") {
		fail(w, 400, errors.New("文件名无效"))
		return
	}
	dir := path.Dir(body.Path)
	newPath := path.Join(dir, newName)
	if err := safePath(newPath); err != nil {
		fail(w, 400, err)
		return
	}
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	if a.workspaceMode() == "ssh" {
		if _, err := a.workspaceFileProperties(body.Path); err != nil {
			fail(w, 400, err)
			return
		}
		if a.sftpExists(a.workspaceRemotePath(newPath)) {
			fail(w, 409, errors.New("已存在同名文件或文件夹"))
			return
		}
		if err := a.sftpRenameDirectory(a.workspaceRemotePath(body.Path), a.workspaceRemotePath(newPath)); err != nil {
			fail(w, 400, err)
			return
		}
	} else {
		if _, err := a.workspace.Stat(newPath); err == nil {
			fail(w, 409, errors.New("已存在同名文件或文件夹"))
			return
		}
		if err := a.workspace.Rename(body.Path, newPath); err != nil {
			fail(w, 500, err)
			return
		}
	}
	jsonOut(w, 200, map[string]any{"path": newPath, "name": newName})
}
