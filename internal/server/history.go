package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type CoreHistoryItem struct {
	ID           string    `json:"id"`
	Type         string    `json:"type"`
	RunID        string    `json:"runId"`
	Status       string    `json:"status"`
	CreatedAt    string    `json:"createdAt,omitempty"`
	CheckpointID string    `json:"checkpointId,omitempty"`
	Messages     []Message `json:"messages"`
}

type CoreHistoryPage struct {
	SchemaVersion int               `json:"schemaVersion"`
	SessionID     string            `json:"sessionId"`
	Items         []CoreHistoryItem `json:"items"`
	NextCursor    string            `json:"nextCursor,omitempty"`
	HasMore       bool              `json:"hasMore"`
	Total         int               `json:"total"`
}

func encodeHistoryCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodeHistoryCursor(value string, total int) (int, error) {
	if value == "" {
		return total, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return 0, errors.New("history cursor 无效")
	}
	offset, err := strconv.Atoi(string(raw))
	if err != nil || offset < 0 || offset > total {
		return 0, errors.New("history cursor 超出当前历史范围")
	}
	return offset, nil
}

func (a *App) coreHistory(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		fail(w, 400, errors.New("history limit 须为 1–100"))
		return
	}
	cursor := r.URL.Query().Get("before")
	if cursor == "" {
		cursor = r.URL.Query().Get("cursor")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessionLocked(r.PathValue("id"))
	if s == nil {
		fail(w, 404, errors.New("会话不存在"))
		return
	}
	end, err := decodeHistoryCursor(cursor, len(s.Runs))
	if err != nil {
		fail(w, 400, err)
		return
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	page := CoreHistoryPage{SchemaVersion: CoreEventSchemaVersion, SessionID: s.ID, Items: []CoreHistoryItem{}, Total: len(s.Runs), HasMore: start > 0}
	if page.HasMore {
		page.NextCursor = encodeHistoryCursor(start)
	}
	itemIndexes := make(map[string]int, end-start)
	for _, run := range s.Runs[start:end] {
		if run == nil {
			continue
		}
		item := CoreHistoryItem{ID: run.ID, Type: "turn", RunID: run.ID, Status: run.Status, CreatedAt: run.Created, Messages: []Message{}}
		if len(run.CheckpointMessages) > 0 {
			item.CheckpointID = run.ID + ":checkpoint"
		}
		itemIndexes[run.ID] = len(page.Items)
		page.Items = append(page.Items, item)
	}
	// Group only the selected page in one pass. Re-scanning the complete message
	// history for every turn made pagination O(page size × total messages) while
	// holding the global session lock.
	for _, message := range s.Messages {
		if index, ok := itemIndexes[message.SourceRunID]; ok {
			page.Items[index].Messages = append(page.Items[index].Messages, message)
		}
	}
	jsonOut(w, 200, page)
}

func (a *App) forkSessionAt(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TurnID       string `json:"turnId"`
		CheckpointID string `json:"checkpointId"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	if (in.TurnID == "") == (in.CheckpointID == "") {
		fail(w, 400, errors.New("turnId 与 checkpointId 必须且只能提供一个"))
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	source := a.sessionLocked(r.PathValue("id"))
	if source == nil {
		fail(w, 404, errors.New("会话不存在"))
		return
	}
	for _, run := range source.Runs {
		if run != nil && (run.Status == "running" || run.Status == "awaiting_clarification" || run.Status == "awaiting_approval") {
			fail(w, 409, errors.New("运行中或等待处理的会话不能 fork"))
			return
		}
	}
	turnID := strings.TrimSpace(in.TurnID)
	checkpoint := in.CheckpointID != ""
	if checkpoint {
		turnID = strings.TrimSuffix(in.CheckpointID, ":checkpoint")
		if turnID == "" || turnID+":checkpoint" != in.CheckpointID {
			fail(w, 400, errors.New("checkpointId 格式无效"))
			return
		}
	}
	raw, err := json.Marshal(source)
	if err != nil {
		fail(w, 500, err)
		return
	}
	var clone Session
	if err := json.Unmarshal(raw, &clone); err != nil {
		fail(w, 500, err)
		return
	}
	runIndex := -1
	var target *Task
	for i, run := range clone.Runs {
		if run != nil && run.ID == turnID {
			runIndex, target = i, run
			break
		}
	}
	if target == nil {
		fail(w, 404, errors.New("分叉 turn 不存在"))
		return
	}
	if checkpoint {
		if len(target.CheckpointMessages) == 0 {
			fail(w, 409, errors.New("该 turn 没有可分叉的持久化 checkpoint"))
			return
		}
		clone.Messages = append([]Message(nil), target.CheckpointMessages...)
		target.Status, target.CanResume = "paused", true
	} else {
		last := -1
		for i, message := range clone.Messages {
			if message.SourceRunID == turnID {
				last = i
			}
		}
		if last < 0 {
			fail(w, 409, errors.New("该 turn 没有可分叉的消息历史"))
			return
		}
		clone.Messages = append([]Message(nil), clone.Messages[:last+1]...)
	}
	clone.Runs = append([]*Task(nil), clone.Runs[:runIndex+1]...)
	clone.Compact, clone.CompactedMessages, clone.CompactedAt, clone.LastCompaction = "", 0, "", nil
	clone.PendingPrompt, clone.MCPDraftWorkspace = "", ""
	now := time.Now().UTC().Format(time.RFC3339Nano)
	clone.ID, clone.Created, clone.Updated = newID(), now, now
	clone.Title, clone.TitleSource = source.Title+" (fork)", "manual"
	clone.ForkedFromSessionID, clone.ForkPoint = source.ID, in.TurnID+in.CheckpointID
	a.assignSessionNumber(&clone)
	if err := a.save(&clone); err != nil {
		fail(w, 500, err)
		return
	}
	a.sessions[clone.ID] = &clone
	a.broadcastSessionsChanged(clone.ID)
	jsonOut(w, http.StatusCreated, &clone)
}

func historyTurnCheckpointID(runID string) string {
	return fmt.Sprintf("%s:checkpoint", runID)
}
