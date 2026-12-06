package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// TurnFileSnapshot is an application-scoped undo record. It is never reused as
// the provider request snapshot. Only local file proposals create these records;
// arbitrary Shell, SSH and external-source side effects are outside undo coverage.
type TurnFileSnapshot struct {
	Path        string `json:"path"`
	Before      string `json:"before,omitempty"`
	BeforeHash  string `json:"beforeHash,omitempty"`
	AfterHash   string `json:"afterHash"`
	Existed     bool   `json:"existed"`
	NoSymlinks  bool   `json:"noSymlinks,omitempty"`
	WorkspaceID string `json:"workspaceId"`
	AppliedAt   string `json:"appliedAt"`
	UndoneAt    string `json:"undoneAt,omitempty"`
}

func recordTurnFileSnapshotLocked(task *Task, change Change, bound bool) {
	if task == nil || change.Path == "" {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for i := range task.TurnFileSnapshots {
		snapshot := &task.TurnFileSnapshots[i]
		if snapshot.Path != change.Path || snapshot.UndoneAt != "" {
			continue
		}
		snapshot.AfterHash = hash([]byte(change.Content))
		snapshot.AppliedAt = now
		return
	}
	task.TurnFileSnapshots = append(task.TurnFileSnapshots, TurnFileSnapshot{
		Path: change.Path, Before: change.Before, BeforeHash: change.BaseHash,
		AfterHash: hash([]byte(change.Content)), Existed: change.BaseHash != "",
		NoSymlinks: bound, WorkspaceID: task.WorkspaceID, AppliedAt: now,
	})
}

func (a *App) undoRun(w http.ResponseWriter, r *http.Request) {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	a.mu.Lock()
	s := a.sessionLocked(r.PathValue("id"))
	var task *Task
	if s != nil {
		for _, run := range s.Runs {
			if run.ID == r.PathValue("run") {
				task = run
				break
			}
		}
	}
	if s == nil || task == nil {
		a.mu.Unlock()
		fail(w, 404, errors.New("会话或 turn 不存在"))
		return
	}
	if task.Status != "completed" || !task.Applied {
		a.mu.Unlock()
		fail(w, 409, errors.New("仅支持撤销已完整应用文件提案的已完成 turn"))
		return
	}
	if a.workspaceMode() != "local" {
		a.mu.Unlock()
		fail(w, 409, errors.New("按 turn 撤销仅支持本地工作区文件提案，不覆盖 SSH 或外部副作用"))
		return
	}
	if task.WorkspaceID == "" || task.WorkspaceID != a.wsID() {
		a.mu.Unlock()
		fail(w, 409, errors.New("turn 属于其他工作区，请切回原工作区后撤销"))
		return
	}
	if len(task.TurnFileSnapshots) == 0 {
		a.mu.Unlock()
		fail(w, 409, errors.New("该 turn 没有可撤销的本地文件快照；Shell 等副作用不在覆盖范围内"))
		return
	}
	root := a.workspace
	workspaceID := a.wsID()
	workspaceRev := a.wsRevision
	snapshots := append([]TurnFileSnapshot(nil), task.TurnFileSnapshots...)
	a.mu.Unlock()

	check := func(snapshot TurnFileSnapshot, expected string) error {
		if safePath(snapshot.Path) != nil {
			return errors.New("快照路径不安全")
		}
		if snapshot.NoSymlinks {
			return checkBoundVersion(root, snapshot.Path, expected)
		}
		return checkVersion(root, snapshot.Path, expected)
	}
	pending := 0
	for _, snapshot := range snapshots {
		if snapshot.UndoneAt != "" {
			continue
		}
		pending++
		if err := check(snapshot, snapshot.AfterHash); err != nil {
			fail(w, 409, fmt.Errorf("%s 已在该 turn 后被修改或删除，未写入任何撤销内容: %w", snapshot.Path, err))
			return
		}
	}
	if pending == 0 {
		jsonOut(w, 200, map[string]any{"ok": true, "alreadyUndone": true, "coverage": "local_file_proposals_only"})
		return
	}

	undone := make([]string, 0, pending)
	for i := range snapshots {
		snapshot := &snapshots[i]
		if snapshot.UndoneAt != "" {
			continue
		}
		if err := check(*snapshot, snapshot.AfterHash); err != nil {
			a.mu.Lock()
			task.Error = "撤销预写复核失败；已撤销 " + fmt.Sprint(len(undone)) + " 个文件: " + err.Error()
			_ = a.save(s)
			a.mu.Unlock()
			fail(w, 409, errors.New(task.Error))
			return
		}
		var writeErr error
		if snapshot.Existed {
			write := putText
			if snapshot.NoSymlinks {
				write = putBoundText
			}
			writeErr = write(root, snapshot.Path, []byte(snapshot.Before))
			if writeErr == nil {
				writeErr = check(*snapshot, snapshot.BeforeHash)
			}
		} else {
			writeErr = root.Remove(snapshot.Path)
			if writeErr == nil {
				if _, statErr := root.Stat(snapshot.Path); !errors.Is(statErr, os.ErrNotExist) {
					writeErr = errors.New("新建文件撤销后仍然存在或状态未知")
				}
			}
		}
		a.mu.Lock()
		if a.sessionLocked(s.ID) != s || a.wsID() != workspaceID || a.wsRevision != workspaceRev {
			a.mu.Unlock()
			fail(w, 409, errors.New("撤销期间会话或工作区已变化；已完成部分需按文件状态核对"))
			return
		}
		if writeErr != nil {
			task.Error = fmt.Sprintf("撤销部分完成（%d/%d）: %s: %v", len(undone), pending, snapshot.Path, writeErr)
			_ = a.save(s)
			a.mu.Unlock()
			fail(w, 500, errors.New(task.Error))
			return
		}
		snapshot.UndoneAt = time.Now().UTC().Format(time.RFC3339Nano)
		for j := range task.TurnFileSnapshots {
			if task.TurnFileSnapshots[j].Path == snapshot.Path && task.TurnFileSnapshots[j].UndoneAt == "" {
				task.TurnFileSnapshots[j].UndoneAt = snapshot.UndoneAt
			}
		}
		for j := range task.Files {
			if task.Files[j].Path == snapshot.Path {
				task.Files[j].Applied = false
			}
		}
		undone = append(undone, snapshot.Path)
		if err := a.save(s); err != nil {
			task.Error = "文件已撤销，但撤销记录保存失败: " + err.Error()
			a.mu.Unlock()
			fail(w, 500, errors.New(task.Error))
			return
		}
		a.mu.Unlock()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	task.Applied = false
	task.UndoneAt = time.Now().UTC().Format(time.RFC3339Nano)
	task.Error = ""
	if err := a.save(s); err != nil {
		fail(w, 500, fmt.Errorf("文件已撤销，但最终记录保存失败: %w", err))
		return
	}
	a.publishStream(task.ID, streamEvent{Event: "note", Text: "已撤销该 turn 的本地文件提案：" + strings.Join(undone, ", ")})
	jsonOut(w, 200, map[string]any{"ok": true, "undone": undone, "coverage": "local_file_proposals_only", "task": task})
}
