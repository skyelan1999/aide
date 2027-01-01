package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const localMCPReadTool = "aide_read_workspace_file"
const localMCPDraftTool = "aide_propose_workspace_task"
const localMCPPreviewMax = 16 << 10
const localMCPReadBudget = 128 << 20

var localMCPProjectDenied = errors.New("Local MCP workspace capability not authorized")

func localMCPExactPath(p string) bool {
	if len(p) == 0 || len(p) > 1024 || !utf8.ValidString(p) || safePath(p) != nil || path.Clean(p) != p || strings.ContainsAny(p, ":*?[]") || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		name := strings.ToLower(part)
		if strings.HasPrefix(name, ".") || strings.TrimSpace(part) != part {
			return false
		}
		switch name {
		case "auth", "credentials", "secrets", "access-token", "id_rsa", "id_ed25519":
			return false
		}
		switch strings.ToLower(path.Ext(name)) {
		case ".pem", ".key", ".p12", ".pfx", ".kdbx", ".jks":
			return false
		}
	}
	return true
}

// Caller holds a.mu. Only ordinary current local workspaces, never reference sources.
func (a *App) localMCPProjectAvailableLocked(name, mode string) bool {
	if a.workspace == nil || a.workspaceMode() != "local" || toolDeniedIn(a.settings.DisabledTools, name) {
		return false
	}
	switch name {
	case localMCPReadTool:
		return !toolDeniedIn(a.settings.DisabledTools, "read_file")
	case localMCPDraftTool:
		return mode == localMCPReadWrite
	}
	return false
}

func (a *App) localMCPReadScopeLocked(paths, directories []string) (map[string]bool, map[string]bool, error) {
	if n := len(paths) + len(directories); n == 0 || n > 8 {
		return nil, nil, localMCPProjectDenied
	}
	files := make(map[string]bool, len(paths))
	dirs := make(map[string]bool, len(directories))
	for _, p := range paths {
		if !localMCPExactPath(p) || files[p] {
			return nil, nil, localMCPProjectDenied
		}
		f, err := boundFileOpener(a.workspace)(p)
		if err != nil {
			return nil, nil, localMCPProjectDenied
		}
		f.Close()
		files[p] = true
	}
	for _, p := range directories {
		if (p != "." && !localMCPExactPath(p)) || dirs[p] || files[p] {
			return nil, nil, localMCPProjectDenied
		}
		_, closeRoot, err := boundDirectoryRoot(a.workspace, p, false)
		if err != nil {
			return nil, nil, localMCPProjectDenied
		}
		closeRoot()
		dirs[p] = true
	}
	return files, dirs, nil
}

func (g *localMCPGrant) allowsReadPath(p string, list bool) bool {
	if !list && g.readFiles[p] {
		return true
	}
	for scope := range g.readDirs {
		if scope == "." || (list && p == scope) || strings.HasPrefix(p, scope+"/") {
			return true
		}
	}
	return false
}

// Never enumerate recursively; each listing returns one bounded set of immediate children.
func localMCPListDir(ctx context.Context, g *localMCPGrant, root *os.Root, p string, offset int64) (map[string]any, error) {
	dir, closeRoot, err := boundDirectoryRoot(root, p, false)
	if err != nil {
		return nil, localMCPProjectDenied
	}
	defer closeRoot()
	f, err := dir.Open(".")
	if err != nil {
		return nil, localMCPProjectDenied
	}
	defer f.Close()
	for offsetLeft := offset; offsetLeft > 0; {
		if ctx.Err() != nil || g.ctx.Err() != nil {
			return nil, localMCPProjectDenied
		}
		entries, err := f.ReadDir(int(min(128, offsetLeft)))
		if len(entries) == 0 || (err != nil && !errors.Is(err, io.EOF)) {
			return nil, localMCPProjectDenied
		}
		offsetLeft -= int64(len(entries))
	}
	names := make([]map[string]string, 0)
	const batch = 128
	rows, err := f.ReadDir(batch)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, localMCPProjectDenied
	}
	for _, row := range rows {
		if ctx.Err() != nil || g.ctx.Err() != nil {
			return nil, localMCPProjectDenied
		}
		name := path.Join(p, row.Name())
		if !localMCPExactPath(name) {
			continue
		}
		kind := "file"
		if row.IsDir() {
			kind = "directory"
		} else if !row.Type().IsRegular() {
			continue
		}
		names = append(names, map[string]string{"name": row.Name(), "path": name, "type": kind})
	}
	next := offset + int64(len(rows))
	result := map[string]any{"path": p, "mode": "list", "entries": names, "truncated": len(rows) == batch}
	if len(rows) == batch && next <= localMCPListOffsetMax {
		result["nextOffset"] = next
	}
	return result, nil
}

const localMCPListOffsetMax = 8192

func localMCPReadArguments(args map[string]string) (mode string, offset int64, err error) {
	if !localMCPExactPath(args["path"]) && !(args["path"] == "." && args["mode"] == "list") {
		return "", 0, localMCPProjectDenied
	}
	for k := range args {
		if k != "path" && k != "mode" && k != "offset" {
			return "", 0, localMCPProjectDenied
		}
	}
	mode = args["mode"]
	if mode == "" {
		mode = "metadata"
	}
	if mode != "metadata" && mode != "sha256" && mode != "text" && mode != "list" {
		return "", 0, localMCPProjectDenied
	}
	if v, ok := args["offset"]; ok {
		if len(v) == 0 || len(v) > 19 || strings.IndexFunc(v, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return "", 0, localMCPProjectDenied
		}
		offset, err = strconv.ParseInt(v, 10, 64)
		if (mode != "text" && mode != "list") || err != nil || offset < 0 || (mode == "list" && offset > localMCPListOffsetMax) {
			return "", 0, localMCPProjectDenied
		}
	}
	return mode, offset, nil
}

func (a *App) localMCPReadFile(ctx context.Context, g *localMCPGrant, args map[string]string, lockGen int64) (map[string]any, error) {
	mode, offset, err := localMCPReadArguments(args)
	if err != nil {
		return nil, err
	}
	acquire := func() (*os.Root, error) {
		a.localMCP.mu.Lock()
		defer a.localMCP.mu.Unlock()
		a.mu.Lock()
		defer a.mu.Unlock()
		ls := a.loadLockStateLocked()
		if !a.localMCPActiveLocked(g) || g.ctx.Err() != nil || ls.Locked || ls.Gen != lockGen || !g.tools[localMCPReadTool] || !g.allowsReadPath(args["path"], mode == "list") || g.workspaceID != a.wsID() || g.workspaceRev != a.wsRevision || !a.localMCPProjectAvailableLocked(localMCPReadTool, g.mode) || g.reads >= 64 {
			return nil, localMCPProjectDenied
		}
		g.reads++
		return a.workspace.OpenRoot(".")
	}
	root, err := acquire()
	if err != nil {
		return nil, localMCPProjectDenied
	}
	defer root.Close()
	if mode == "list" {
		return localMCPListDir(ctx, g, root, args["path"], offset)
	}
	f, err := boundFileOpener(root)(args["path"])
	if err != nil {
		return nil, errors.New("Workspace file unavailable or not an ordinary file")
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, errors.New("Workspace file unavailable")
	}
	result := map[string]any{"path": args["path"], "bytes": before.Size(), "modifiedAt": before.ModTime().UTC().Format(time.RFC3339Nano), "mode": mode}
	if mode == "text" && offset > before.Size() {
		return nil, errors.New("Byte offset is beyond the file")
	}
	cost := int64(0)
	if mode == "sha256" {
		cost = before.Size()
	} else if mode == "text" {
		cost = min(before.Size()-offset, int64(localMCPPreviewMax))
	}
	a.localMCP.mu.Lock()
	room := g.readBytes <= localMCPReadBudget && cost <= localMCPReadBudget-g.readBytes && a.localMCPActiveLocked(g) && g.ctx.Err() == nil
	if room {
		g.readBytes += cost
	}
	a.localMCP.mu.Unlock()
	if !room {
		return nil, errors.New("Workspace read budget exhausted")
	}
	switch mode {
	case "sha256":
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(localMCPContextReader{ctx, g.ctx, f}, cost+1))
		if err != nil || n != cost {
			return nil, errors.New("Workspace file changed or reading was cancelled")
		}
		result["sha256"] = hex.EncodeToString(h.Sum(nil))
	case "text":
		if _, err = f.Seek(offset, io.SeekStart); err != nil {
			return nil, errors.New("Cannot seek in workspace file")
		}
		data, err := io.ReadAll(io.LimitReader(localMCPContextReader{ctx, g.ctx, f}, cost))
		if err != nil || int64(len(data)) != cost {
			return nil, errors.New("Workspace file changed or reading was cancelled")
		}
		stop := offset + int64(len(data))
		if stop < before.Size() {
			// A page boundary may cut a rune. Don't drop an invalid interior byte or
			// silently advance past data on a malformed file.
			for i := 1; i <= 3 && i < len(data); i++ {
				tail := data[len(data)-i:]
				if utf8.RuneStart(tail[0]) && !utf8.FullRune(tail) {
					data = data[:len(data)-i]
					stop -= int64(i)
					break
				}
			}
		}
		if err := validateTextContent(data); err != nil {
			return nil, errors.New("Use UTF-8 text and an offset on a character boundary")
		}
		result["text"], result["offset"], result["nextOffset"], result["truncated"] = string(data), offset, stop, stop < before.Size()
	}
	after, err := f.Stat()
	// Reopen using the same no-symlink traversal to reject path replacement.
	current, openErr := boundFileOpener(root)(args["path"])
	if openErr != nil {
		return nil, errors.New("Workspace file changed during read")
	}
	defer current.Close()
	currentInfo, pathErr := current.Stat()
	if err != nil || pathErr != nil || !os.SameFile(before, currentInfo) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) ||
		before.Size() != currentInfo.Size() || !before.ModTime().Equal(currentInfo.ModTime()) {
		return nil, errors.New("Workspace file changed during read")
	}
	return result, nil
}

type localMCPContextReader struct {
	call, grant context.Context
	src         io.Reader
}

func (r localMCPContextReader) Read(p []byte) (int, error) {
	if err := r.call.Err(); err != nil {
		return 0, err
	}
	if err := r.grant.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

func localMCPDraftArguments(args map[string]string) bool {
	if len(args) < 1 || len(args) > 2 {
		return false
	}
	for k := range args {
		if k != "prompt" && k != "title" {
			return false
		}
	}
	p, t := args["prompt"], args["title"]
	return strings.TrimSpace(p) != "" && len(p) <= 8000 && utf8.ValidString(p) && !strings.ContainsRune(p, 0) &&
		len(t) <= 160 && utf8.ValidString(t) && strings.IndexFunc(t, unicode.IsControl) < 0
}

// A draft is not a run, has no runner or scheduler and cannot bypass the normal
// workbench send action. Explicit approval is a separate authenticated request.
func (a *App) localMCPProposeTask(g *localMCPGrant, args map[string]string, lockGen int64) (map[string]any, error) {
	a.localMCP.mu.Lock()
	defer a.localMCP.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	ls := a.loadLockStateLocked()
	if !a.localMCPActiveLocked(g) || g.ctx.Err() != nil || ls.Locked || ls.Gen != lockGen || !g.tools[localMCPDraftTool] ||
		g.workspaceID != a.wsID() || g.workspaceRev != a.wsRevision || !a.localMCPProjectAvailableLocked(localMCPDraftTool, g.mode) || g.drafts >= 3 || !localMCPDraftArguments(args) {
		return nil, localMCPProjectDenied
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	title := "MCP 待审任务"
	if t := strings.TrimSpace(args["title"]); t != "" {
		title += " · " + t
	}
	s := &Session{ID: newID(), Title: title, TitleSource: "manual", Created: now, Updated: now, Messages: []Message{}, Runs: []*Task{},
		PendingPrompt: strings.TrimSpace(args["prompt"]), MCPDraftWorkspace: g.workspaceID}
	a.assignSessionNumber(s)
	if err := a.save(s); err != nil {
		return nil, errors.New("Could not save the local task draft")
	}
	a.sessions[s.ID] = s
	g.drafts++
	a.broadcastSessionsChanged(s.ID)
	return map[string]any{"status": "draft_pending", "sessionId": s.ID, "sessionNumber": s.Number, "started": false}, nil
}

// Explicit frontend confirmation distinguishes a reviewed action from voice,
// schedules, other native APIs or crafted requests attempting to launch a draft.
func (a *App) rejectMCPDraftStartLocked(w http.ResponseWriter, s *Session, reviewed, assistantManaged bool) bool {
	if s.MCPDraftWorkspace == "" {
		return false
	}
	if !reviewed || assistantManaged || a.loadLockStateLocked().Locked || a.workspaceMode() != "local" || s.MCPDraftWorkspace != a.wsID() {
		fail(w, http.StatusForbidden, errors.New("请回到原工作区，查看并手动发送 MCP 任务草稿"))
		return true
	}
	return false
}
