package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
)

type groupedFileAudit struct {
	Snapshot string                 `json:"snapshot"`
	Revision int                    `json:"revision"`
	Groups   []groupedFileAuditItem `json:"groups"`
}

type groupedFileAuditItem struct {
	ID         string `json:"id"`
	Indexes    []int  `json:"indexes"`
	Incomplete []int  `json:"incomplete,omitempty"`
	Decision   string `json:"decision,omitempty"`
	Note       string `json:"note,omitempty"`
}

func fileAuditType(name string) string {
	name = strings.ToLower(name)
	base, ext := path.Base(name), path.Ext(name)
	parts := strings.Split(name, "/")
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "test", "tests", "__tests__", "testdata", "fixtures":
			return "test"
		}
	}
	if strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "test_") ||
		strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
		return "test"
	}
	if strings.HasPrefix(name, "docs/") || strings.HasPrefix(base, "readme") || strings.HasPrefix(base, "changelog") ||
		ext == ".md" || ext == ".rst" || ext == ".adoc" {
		return "docs"
	}
	if strings.HasPrefix(name, ".github/") || strings.HasPrefix(base, "dockerfile") ||
		base == "makefile" || base == "go.mod" || base == "go.sum" || base == "package.json" || base == "package-lock.json" {
		return "config"
	}
	switch ext {
	case ".go", ".js", ".ts", ".tsx", ".jsx", ".py", ".sh", ".bash", ".ps1", ".bat", ".rs", ".c", ".cc", ".cpp", ".h", ".hpp", ".java", ".cs", ".swift", ".kt", ".rb", ".php", ".sql":
		return "code"
	case ".json", ".toml", ".yaml", ".yml", ".ini", ".lock":
		return "config"
	case ".css", ".scss", ".html", ".svg", ".png", ".jpeg", ".jpg", ".webp", ".ico", ".gif":
		return "asset"
	}
	return "other"
}

func fileAuditSnapshot(task *Task) string {
	// The normal approval covers destinations, hashes, and new bytes. Include
	// the displayed original in the audit proof, even when this is a preview.
	before := make([]string, 0, len(task.Files))
	for _, f := range task.Files {
		before = append(before, hash([]byte(f.Before)))
	}
	payload, _ := json.Marshal([]any{task.ID, task.WorkspaceID, task.WorkspaceRev, task.AgentRoot, approvalFingerprint(approvalFilesFingerprint(task.Files)), before})
	return approvalFingerprint(string(payload))
}

func newGroupedFileAudit(task *Task, snapshot string) *groupedFileAudit {
	groups := map[string]*groupedFileAuditItem{}
	ids := []string{"code", "test", "docs", "config", "asset", "other"}
	for i, file := range task.Files {
		id := fileAuditType(file.Path)
		if groups[id] == nil {
			groups[id] = &groupedFileAuditItem{ID: id}
		}
		item := groups[id]
		item.Indexes = append(item.Indexes, i)
		if (file.BaseHash != "" && hash([]byte(file.Before)) != file.BaseHash) || (file.BaseHash == "" && file.Before != "") {
			item.Incomplete = append(item.Incomplete, i)
		}
	}
	audit := &groupedFileAudit{Snapshot: snapshot, Revision: 1}
	for _, id := range ids {
		if item := groups[id]; item != nil {
			audit.Groups = append(audit.Groups, *item)
		}
	}
	return audit
}

func fileAuditApplyError(task *Task, snapshot string, revision int) error {
	audit := task.FileAudit
	if audit == nil {
		if snapshot != "" {
			return errors.New("分块审计记录已失效，请刷新")
		}
		return nil
	}
	if snapshot == "" || snapshot != audit.Snapshot || revision != audit.Revision || snapshot != fileAuditSnapshot(task) {
		return errors.New("分块审计已启用，或审计内容已变化；请从审计面板确认当前版本")
	}
	if len(audit.Groups) == 0 {
		return errors.New("没有可批准的分块")
	}
	for _, group := range audit.Groups {
		if group.Decision != "approve" || len(group.Incomplete) != 0 {
			return errors.New("所有分块均需完成审计并获批准，未批准或要求重改的文件不会应用")
		}
	}
	return nil
}

// Old proposals may contain only the first 16 KiB of the baseline. For
// ordinary local workspace files, recover an exact base under the existing
// no-symlink boundary. Changes on disk are not treated as the audited base.
func (a *App) hydrateFileAuditBasesLocked(task *Task) {
	if a.workspace == nil || a.workspaceMode() != "local" {
		return
	}
	budget := 512 << 10
	open := boundFileOpener(a.workspace)
	for i := range task.Files {
		if budget <= 0 {
			break
		}
		file := &task.Files[i]
		if file.Source != "" || file.Binding != "" || file.TargetPath != "" || safePath(file.Path) != nil ||
			file.BaseHash == "" || hash([]byte(file.Before)) == file.BaseHash {
			continue
		}
		f, err := open(file.Path)
		if err != nil {
			continue
		}
		maximum := min(budget, 256<<10)
		data, err := io.ReadAll(io.LimitReader(f, int64(maximum)+1))
		_ = f.Close()
		budget -= len(data)
		if err == nil && len(data) <= maximum && validateTextContent(data) == nil && hash(data) == file.BaseHash {
			file.Before = string(data)
		}
	}
}

func (a *App) updateGroupedFileAudit(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action   string `json:"action"`
		Snapshot string `json:"snapshot"`
		Revision int    `json:"revision"`
		Group    string `json:"group"`
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := decode(w, r, &input); err != nil {
		fail(w, 400, err)
		return
	}
	input.Note = strings.TrimSpace(input.Note)
	if len(input.Note) > 2048 {
		fail(w, 400, errors.New("审计意见不能超过 2048 字节"))
		return
	}
	// Use the same writer lock order as apply. A decision cannot change
	// after validation while the versioned apply path unlocks a.mu for I/O.
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	session := a.sessionLocked(r.PathValue("id"))
	var task *Task
	if session != nil && !session.Deleted && (session.Kind != assistantSessionKind || a.isAssistantUnlocked(session.ID)) {
		for _, t := range session.Runs {
			if t.ID == r.PathValue("run") {
				task = t
				break
			}
		}
	}
	if task == nil {
		fail(w, 404, errors.New("任务不存在"))
		return
	}
	if sessionApprovalDenies(session.ApprovalMode) {
		fail(w, 409, errors.New(sessionApprovalDeniedMessage))
		return
	}
	if task.Status != "awaiting_approval" || len(task.Files) == 0 || !((task.WorkspaceID == "" && a.wsID() == defaultWorkspaceID) || task.WorkspaceID == a.wsID()) {
		fail(w, 409, errors.New("任务没有属于当前工作区的待审批文件"))
		return
	}
	previous := task.FileAudit
	var previousFiles []Change
	snapshot := fileAuditSnapshot(task)
	switch input.Action {
	case "start":
		if previous != nil && previous.Snapshot == snapshot {
			jsonOut(w, 200, previous)
			return
		}
		for _, file := range task.Files {
			if file.Applied || file.HistoryPending {
				fail(w, 409, errors.New("已部分写入的历史提案不能开启新审计"))
				return
			}
		}
		previousFiles = append([]Change(nil), task.Files...)
		a.hydrateFileAuditBasesLocked(task)
		task.FileAudit = newGroupedFileAudit(task, fileAuditSnapshot(task))
		if previous != nil {
			task.FileAudit.Revision = previous.Revision + 1
		}
	case "decide":
		if previous == nil || input.Snapshot != snapshot || previous.Snapshot != snapshot || input.Revision != previous.Revision {
			fail(w, 409, errors.New("审计内容已变化，请刷新或重新开始审计"))
			return
		}
		if input.Decision != "" && input.Decision != "approve" && input.Decision != "rework" {
			fail(w, 400, errors.New("未知审计决定"))
			return
		}
		if input.Decision == "rework" && input.Note == "" {
			fail(w, 400, errors.New("请填写重改意见"))
			return
		}
		next := *previous
		next.Groups = append([]groupedFileAuditItem(nil), previous.Groups...)
		found := false
		for i := range next.Groups {
			group := &next.Groups[i]
			if group.ID != input.Group {
				continue
			}
			if input.Decision == "approve" && len(group.Incomplete) != 0 {
				fail(w, 409, errors.New("此分块的旧版本预览不完整，不能批准；请生成可完整审查的提案"))
				return
			}
			found = true
			group.Note, group.Decision = input.Note, input.Decision
			break
		}
		if !found {
			fail(w, 404, errors.New("审计分块不存在"))
			return
		}
		next.Revision++
		task.FileAudit = &next
	default:
		fail(w, 400, errors.New("未知审计操作"))
		return
	}
	state, deadline := task.ApprovalState, task.ApprovalDeadline
	task.ApprovalState, task.ApprovalDeadline = "manual", ""
	if err := a.save(session); err != nil {
		task.FileAudit, task.ApprovalState, task.ApprovalDeadline = previous, state, deadline
		if previousFiles != nil {
			task.Files = previousFiles
		}
		fail(w, 500, err)
		return
	}
	if input.Action == "start" {
		task.approvalGeneration++
	}
	a.broadcastSessionsChanged(session.ID)
	jsonOut(w, 200, task.FileAudit)
}
