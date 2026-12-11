package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
)

func (a *App) contextCompactionProgressHandler(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	a.mu.Lock()
	s := a.sessionLocked(sessionID)
	if s == nil {
		a.mu.Unlock()
		fail(w, 404, errors.New("会话不存在"))
		return
	}
	if s.Kind == assistantSessionKind && !a.isAssistantUnlocked(s.ID) {
		a.mu.Unlock()
		fail(w, 403, errors.New("请先解锁小秘会话"))
		return
	}
	record, ok := a.contextCompactionProgress[sessionID]
	if ok && record.Event.Phase != "started" && record.Event.Phase != "folding" && time.Since(record.UpdatedAt) > time.Minute {
		delete(a.contextCompactionProgress, sessionID)
		ok = false
	}
	a.mu.Unlock()
	if !ok {
		jsonOut(w, 200, map[string]any{"active": false})
		return
	}
	active := record.Event.Phase == "started" || record.Event.Phase == "folding"
	jsonOut(w, 200, map[string]any{"active": active, "event": record.Event, "updatedAt": record.UpdatedAt.UnixMilli()})
}

// recordContextCompactionProgressLocked updates only the main App's session.
// Temporary environments use their execution result instead of this map.
func (a *App) recordContextCompactionProgressLocked(sessionID string, event streamEvent) streamEvent {
	event.SessionID = sessionID
	if previous, ok := a.contextCompactionProgress[sessionID]; ok && event.StartedAt == 0 {
		event.StartedAt = previous.Event.StartedAt
	}
	if event.StartedAt == 0 && (event.Phase == "started" || event.Phase == "folding") {
		event.StartedAt = time.Now().UnixMilli()
	}
	event.UpdatedAt = time.Now().UnixMilli()
	if a.contextCompactionProgress == nil {
		a.contextCompactionProgress = map[string]contextCompactionProgress{}
	}
	a.contextCompactionProgress[sessionID] = contextCompactionProgress{Event: event, UpdatedAt: time.Now()}
	return event
}

func (a *App) setContextCompactionProgressLocked(sessionID string, event streamEvent) {
	if environment := a.executionEnvironment; environment != nil && environment.pool != nil {
		event.SessionID = sessionID
		event.EnvironmentID = environment.id
		event.UpdatedAt = time.Now().UnixMilli()
		environment.pool.publishCompaction(environment.id, event)
		environment.pool.parent.publishStream(environment.pool.task.ID, event)
		return
	}
	event = a.recordContextCompactionProgressLocked(sessionID, event)
	a.publishStream(sessionID, event)
}

func (a *App) setContextCompactionProgress(sessionID string, event streamEvent) {
	a.mu.Lock()
	if environment := a.executionEnvironment; environment != nil && environment.pool != nil {
		event.SessionID = sessionID
		event.EnvironmentID = environment.id
		event.UpdatedAt = time.Now().UnixMilli()
		a.mu.Unlock()
		environment.pool.publishCompaction(environment.id, event)
		environment.pool.parent.publishStream(environment.pool.task.ID, event)
		return
	}
	event = a.recordContextCompactionProgressLocked(sessionID, event)
	a.mu.Unlock()
	a.publishStream(sessionID, event)
}

// compactSessionForContext compacts the oldest history before a request is rejected for exceeding
// the model window. The model call is outside a.mu; commit is allowed only if the session snapshot
// is unchanged. Caller must not hold a.mu.
func (a *App) compactSessionForContext(ctx context.Context, sessionID string, cfg Settings, outputReserve int, historyBudget ...int) error {
	a.mu.Lock()
	sess := a.sessionLocked(sessionID)
	if sess == nil {
		a.mu.Unlock()
		return errors.New("会话不存在")
	}
	if a.compactingSessions[sessionID] {
		a.mu.Unlock()
		return errors.New("该会话正在压缩，请稍后重试")
	}
	if err := a.materializeConversationLocked(sess); err != nil {
		a.mu.Unlock()
		return err
	}
	a.compactingSessions[sessionID] = true
	// Leave headroom for the new prompt, system/tool schemas, compacted summary,
	// and estimation error. A 4608-token allowance was too tight for a 16k
	// window with an 8192-token output reserve: the first compacted retry could
	// still exceed the limit by a few tokens even with old history available.
	keepBudget := a.modelWindow(cfg.Model) - outputReserve - compactRequestAllowance
	if keepBudget > compactKeepTokens {
		keepBudget = compactKeepTokens
	}
	if len(historyBudget) > 0 && historyBudget[0] < keepBudget {
		keepBudget = historyBudget[0]
	}
	snap, split := a.snapshotForCompactBudget(sess, keepBudget)
	if split == 0 && len(sess.Messages) > 0 {
		// This path is entered only after the complete calibrated request was
		// already over its window. Provider usage can exceed the DSH history
		// estimate by enough that the nominal history budget still looks valid.
		// Fold one safe boundary instead of deadlocking with "nothing to fold".
		snap, split = a.snapshotForCompactBudget(sess, sessionContextTokens(sess)-1)
	}
	baseLen := len(sess.Messages)
	beforeTokens := sessionContextTokens(sess)
	if a.contextCompactionProgress == nil {
		a.contextCompactionProgress = map[string]contextCompactionProgress{}
	}
	a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "started", StartedAt: time.Now().UnixMilli(), BeforeTokens: beforeTokens, Folded: split, Preflight: true})
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.compactingSessions, sessionID)
		a.mu.Unlock()
	}()
	if split == 0 {
		a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", Phase: "failed", BeforeTokens: beforeTokens, Text: "历史消息不足以压缩，原会话内容已保留", Preflight: true})
		return errors.New("历史消息不足以压缩")
	}
	summary, err := a.buildCompactionSummary(ctx, snap.summaryInput, cfg, snap.prevCompact, func(stage string, batch, batches, retryAttempt int, retryDelay time.Duration) {
		a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", Phase: "started", BeforeTokens: beforeTokens, Folded: split, Preflight: true, BatchStage: stage, Batch: batch, Batches: batches, RetryAttempt: retryAttempt, RetryDelayMs: retryDelay.Milliseconds()})
	})
	if err != nil {
		phase, message := compactionErrorPhase(ctx, err, "摘要请求未完成，原会话内容已保留")
		a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", Phase: phase, BeforeTokens: beforeTokens, Folded: split, Text: message, Preflight: true})
		return err
	}
	a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", Phase: "folding", BeforeTokens: beforeTokens, Folded: split, Preflight: true})
	a.mu.Lock()
	defer a.mu.Unlock()
	sess = a.sessionLocked(sessionID)
	if sess == nil || len(sess.Messages) != baseLen {
		a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: "会话在压缩期间发生变化，本次折叠已取消", Preflight: true})
		return errors.New("压缩期间会话已变化")
	}
	if !compactSnapshotMatches(sess.Messages[:split], snap.messages) {
		a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: "会话内容在压缩期间发生变化，本次折叠已取消", Preflight: true})
		return errors.New("压缩期间会话已变化")
	}
	candidate := compactedSessionCandidate(sess, snap, split, summary, beforeTokens)
	if err := a.save(&candidate); err != nil {
		a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: "压缩结果保存失败，会话原历史已保留", Preflight: true})
		return err
	}
	*sess = candidate
	a.resetCompactionCircuitLocked(compactionCircuitKey{sessionID: sessionID, model: cfg.Model})
	a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "completed", BeforeTokens: beforeTokens, AfterTokens: candidate.LastCompaction.AfterTokens, Folded: split, Preflight: true})
	return nil
}

type compactSnapshot struct {
	summaryInput []Message
	prevCompact  string
	prevCount    int
	messages     []Message
}

func (a *App) snapshotForCompact(sess *Session) (compactSnapshot, int) {
	return a.snapshotForCompactBudget(sess, compactKeepTokens)
}

func (a *App) snapshotForCompactBudget(sess *Session, keepBudget int) (compactSnapshot, int) {
	// 历史摘要也随每次请求发送；压缩触发量与近期保留预算都应包含它。
	compactTokens := 0
	if sess.Compact != "" {
		compactTokens = contextMessageTokens(Message{Role: "system", Content: "历史摘要（已压缩 " + fmt.Sprint(sess.CompactedMessages) + " 条消息）:\n" + sess.Compact})
	}
	total := compactTokens
	for _, m := range sess.Messages {
		total += contextMessageTokens(m)
	}
	if keepBudget < 0 {
		keepBudget = 0
	}
	if total <= keepBudget {
		return compactSnapshot{}, 0
	}
	split := len(sess.Messages)
	keep := compactTokens
	for split > 0 {
		next := contextMessageTokens(sess.Messages[split-1])
		if keep+next > keepBudget {
			break
		}
		split--
		keep += next
	}
	if split <= 0 {
		return compactSnapshot{}, 0
	}
	// Do not extend a tool exchange past this pass's hard message cap. If
	// its final result is outside the cap, keep the whole exchange for later.
	limit := min(len(sess.Messages), compactMaxFolded)
	split = safeCompactionSplit(sess.Messages[:limit], split)
	if split == 0 {
		return compactSnapshot{}, 0
	}
	original := cloneCompactMessages(sess.Messages[:split])
	return compactSnapshot{prevCompact: sess.Compact, prevCount: sess.CompactedMessages, messages: original, summaryInput: historyForModel(original, sess.Runs)}, split
}

func cloneCompactMessages(messages []Message) []Message {
	copied := append([]Message(nil), messages...)
	for i := range copied {
		copied[i].ToolCalls = append([]ToolCall(nil), messages[i].ToolCalls...)
	}
	return copied
}

func compactSnapshotMatches(current, snapshot []Message) bool {
	if len(current) != len(snapshot) {
		return false
	}
	for i := range snapshot {
		if current[i].Role != snapshot[i].Role || current[i].Content != snapshot[i].Content ||
			current[i].Type != snapshot[i].Type || current[i].ReminderID != snapshot[i].ReminderID || current[i].SourceRunID != snapshot[i].SourceRunID ||
			current[i].ToolCallID != snapshot[i].ToolCallID || !reflect.DeepEqual(current[i].ToolCalls, snapshot[i].ToolCalls) {
			return false
		}
	}
	return true
}

// CompactionReceipt measures the active history, excluding the system prompt, tools and output reserve.
type CompactionReceipt struct {
	Folded       int `json:"folded"`
	Kept         int `json:"kept"`
	BeforeTokens int `json:"beforeTokens"`
	AfterTokens  int `json:"afterTokens"`
}

func compactedSessionCandidate(sess *Session, snap compactSnapshot, split int, summary string, beforeTokens int) Session {
	candidate := *sess
	candidate.ExecutionEvidence = cloneCandidateEvidence(sess.ExecutionEvidence)
	candidate.Compact = summary
	candidate.CompactedMessages = snap.prevCount + split
	candidate.CompactedAt = time.Now().UTC().Format(time.RFC3339Nano)
	candidate.Messages = append([]Message(nil), sess.Messages[split:]...)
	candidate.LastCompaction = &CompactionReceipt{Folded: split, Kept: len(candidate.Messages), BeforeTokens: beforeTokens, AfterTokens: sessionContextTokens(&candidate)}
	return candidate
}

func (a *App) compactSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sessionID := r.PathValue("id")
	a.mu.Lock()
	sess := a.sessionLocked(sessionID)
	if sess == nil {
		a.mu.Unlock()
		fail(w, 404, errors.New("会话不存在"))
		return
	}
	if sess.Kind == assistantSessionKind && !a.isAssistantUnlocked(sess.ID) {
		a.mu.Unlock()
		fail(w, 403, errors.New("请先解锁小秘会话"))
		return
	}
	cfg, err := a.selectionSettingsLocked(a.sessionModelSelectionLocked(sess))
	if err != nil {
		a.mu.Unlock()
		fail(w, 400, err)
		return
	}
	if cfg.Model == "" {
		a.mu.Unlock()
		fail(w, 400, errors.New("请先配置模型"))
		return
	}
	if a.compactingSessions[sessionID] {
		a.mu.Unlock()
		fail(w, 409, errors.New("该会话正在压缩，请稍后重试"))
		return
	}
	if err := a.materializeConversationLocked(sess); err != nil {
		a.mu.Unlock()
		fail(w, 500, err)
		return
	}
	snap, split := a.snapshotForCompact(sess)
	if split == 0 && len(sess.Messages) > 0 {
		// Manual compaction uses the same full-request calibration as automatic
		// recovery. Raw history alone omits provider usage, system prompts and
		// tool schemas, and can incorrectly report that an over-window session
		// is below threshold.
		observedOverflow := false
		for i := len(sess.Runs) - 1; i >= 0; i-- {
			anchor := sess.Runs[i].ContextAnchor
			if anchor == nil || anchor.Usage.Estimated || anchor.Usage.Prompt <= 0 {
				continue
			}
			model := anchor.Usage.Model
			if model == "" {
				model = sess.Runs[i].Model
			}
			// A past call on another model or before a saved compaction cannot
			// establish that the remaining history overflows this window.
			observedOverflow = (model == "" || model == cfg.Model) && anchor.Scope == "" &&
				anchor.CompactedAt == sess.CompactedAt && anchor.Usage.Prompt > a.modelWindow(cfg.Model)
			break
		}
		preview := a.buildContextPreview(sess, "", "chat", "", nil, cfg, ProfileParams{}, false)
		if preview.OverLimit || observedOverflow {
			currentSession := &Session{ID: sess.ID, Kind: sess.Kind}
			current := a.buildContextPreview(currentSession, "", "chat", "", nil, cfg, ProfileParams{}, false)
			if !current.OverLimit {
				keepBudget := current.ContextWindow - current.OutputReserve - current.InputEstimate - 512
				if keepBudget > compactKeepTokens {
					keepBudget = compactKeepTokens
				}
				if keepBudget < 0 {
					keepBudget = 0
				}
				snap, split = a.snapshotForCompactBudget(sess, keepBudget)
				if split == 0 {
					snap, split = a.snapshotForCompactBudget(sess, sessionContextTokens(sess)-1)
				}
			}
		}
	}
	if split == 0 {
		summary := sess.Compact
		a.mu.Unlock()
		jsonOut(w, 200, map[string]any{"ok": true, "folded": 0, "compact": summary})
		return
	}
	if modelKey, keyErr := a.modelAPIKeyForConfigLocked(cfg); keyErr != nil {
		a.mu.Unlock()
		fail(w, 400, keyErr)
		return
	} else {
		cfg.APIKey = modelKey
	}
	a.compactingSessions[sessionID] = true
	baseLen := len(sess.Messages)
	beforeTokens := sessionContextTokens(sess)
	if a.contextCompactionProgress == nil {
		a.contextCompactionProgress = map[string]contextCompactionProgress{}
	}
	a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "started", StartedAt: time.Now().UnixMilli(), BeforeTokens: beforeTokens, Folded: split})
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.compactingSessions, sessionID)
		a.mu.Unlock()
	}()
	hookDirectives, hookErr := a.runPreCompactHooks(ctx, sess, "")
	if hookErr != nil {
		a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: hookErr.Error()})
		fail(w, 400, hookErr)
		return
	}
	snap.summaryInput = appendHarnessHookContext(snap.summaryInput, hookDirectives)
	summary, err := a.buildCompactionSummary(ctx, snap.summaryInput, cfg, snap.prevCompact, func(stage string, batch, batches, retryAttempt int, retryDelay time.Duration) {
		a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", Phase: "started", BeforeTokens: beforeTokens, Folded: split, BatchStage: stage, Batch: batch, Batches: batches, RetryAttempt: retryAttempt, RetryDelayMs: retryDelay.Milliseconds()})
	})
	if err != nil {
		phase, message := compactionErrorPhase(ctx, err, "摘要请求未完成，原会话内容已保留")
		a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", Phase: phase, BeforeTokens: beforeTokens, Folded: split, Text: message})
		fail(w, 400, err)
		return
	}
	a.setContextCompactionProgress(sessionID, streamEvent{Event: "compaction", Phase: "folding", BeforeTokens: beforeTokens, Folded: split})
	a.mu.Lock()
	defer a.mu.Unlock()
	if sess.Kind == assistantSessionKind && !a.isAssistantUnlocked(sess.ID) {
		a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: "小秘会话已锁定，压缩结果未保存"})
		fail(w, 403, errors.New("请先解锁小秘会话"))
		return
	}
	// 提交校验：消息前缀必须仍与快照一致（未被并发修改）
	if len(sess.Messages) != baseLen {
		a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: "会话已被修改，压缩取消；原会话内容已保留"})
		fail(w, 409, errors.New("会话已被修改，压缩取消；请重试"))
		return
	}
	if !compactSnapshotMatches(sess.Messages[:split], snap.messages) {
		a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: "会话内容已被修改，压缩取消；原会话内容已保留"})
		fail(w, 409, errors.New("会话已被修改，压缩取消；请重试"))
		return
	}
	candidate := compactedSessionCandidate(sess, snap, split, summary, beforeTokens)
	if err := a.save(&candidate); err != nil {
		a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "failed", BeforeTokens: beforeTokens, Folded: split, Text: "压缩结果保存失败，会话原历史已保留"})
		fail(w, 500, err)
		return
	}
	*sess = candidate
	a.resetCompactionCircuitLocked(compactionCircuitKey{sessionID: sessionID, model: cfg.Model})
	afterTokens := candidate.LastCompaction.AfterTokens
	a.setContextCompactionProgressLocked(sessionID, streamEvent{Event: "compaction", SessionID: sessionID, Phase: "completed", BeforeTokens: beforeTokens, AfterTokens: afterTokens, Folded: split})
	jsonOut(w, 200, map[string]any{"ok": true, "folded": split, "compact": summary, "compactedMessages": sess.CompactedMessages, "beforeTokens": beforeTokens, "afterTokens": afterTokens})
}

func sessionContextTokens(sess *Session) int {
	if sess == nil {
		return 0
	}
	total := 0
	if sess.Compact != "" {
		total += contextMessageTokens(Message{Role: "system", Content: "历史摘要（已压缩 " + fmt.Sprint(sess.CompactedMessages) + " 条消息）:\n" + sess.Compact})
	}
	for _, message := range sess.Messages {
		total += contextMessageTokens(message)
	}
	return total
}

const (
	compactSummaryInputBudget = 3000 // DSH estimate for history payload; prompt/output need separate headroom.
	compactSummaryMaxChars    = 1400
	compactSummaryOutput      = 1280
)

type compactSummaryRecord struct {
	Goal        string   `json:"goal"`
	Constraints []string `json:"constraints"`
	Decisions   []string `json:"decisions"`
	Files       []string `json:"files"`
	Facts       []string `json:"facts"`
	Evidence    []string `json:"evidence"`
	Pending     []string `json:"pending"`
}

func compactSourceText(m Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s", m.Role, m.Content)
	for _, call := range m.ToolCalls {
		fmt.Fprintf(&b, "\n[tool call %s id=%s] %s", call.Function.Name, call.ID, call.Function.Arguments)
	}
	if m.ToolCallID != "" {
		fmt.Fprintf(&b, "\n[tool result for %s]", m.ToolCallID)
	}
	if len(m.Images) > 0 {
		fmt.Fprintf(&b, "\n[%d image attachments: visual content not inspected by text summary]", len(m.Images))
	}
	return b.String()
}

// Split source records, never clip their middle or tool arguments before the
// summarizer can inspect them. Chunk labels preserve role/provenance; none are
// live protocol messages or authorization to execute a historical instruction.
func compactSourceChunks(m Message) []Message {
	runes := []rune(compactSourceText(m))
	count := (len(runes) + compactSummaryMaxChars - 1) / compactSummaryMaxChars
	var out []Message
	for i := 0; i < len(runes); i += compactSummaryMaxChars {
		end := i + compactSummaryMaxChars
		if end > len(runes) {
			end = len(runes)
		}
		out = append(out, Message{Role: m.Role, Content: fmt.Sprintf("[source record chunk %d/%d]\n%s", len(out)+1, count, string(runes[i:end]))})
	}
	return out
}

func compactSummaryBytes(messages []Message) int {
	total := 0
	for _, message := range messages {
		total += len(message.Content)
		for _, call := range message.ToolCalls {
			total += len(call.Function.Arguments)
		}
	}
	return total
}

func compactBatches(messages []Message, budget int) [][]Message {
	var batches [][]Message
	var batch []Message
	total := 0
	for _, message := range messages {
		tokens := contextMessageTokens(message)
		if len(batch) > 0 && total+tokens > budget {
			batches = append(batches, batch)
			batch, total = nil, 0
		}
		batch = append(batch, message)
		total += tokens
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
}
