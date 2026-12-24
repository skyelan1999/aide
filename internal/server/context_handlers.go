package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
)

// ===== 上下文与请求查询接口（自 context.go 拆出，内容与顺序不变）=====

// contextPreviewHandler POST /api/context-preview：按草稿构造预览（不产生副作用）。
func (a *App) contextPreviewHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ModelSelection *SessionModelSelection `json:"modelSelection,omitempty"`
		SessionID      string                 `json:"sessionId"`
		Parallelism    int                    `json:"parallelism,omitempty"`
		Prompt         string                 `json:"prompt"`
		Mode           string                 `json:"mode"`
		Strategy       string                 `json:"strategy,omitempty"`
		Profile        string                 `json:"profile,omitempty"`
		WorkflowPhase  string                 `json:"workflowPhase,omitempty"`
		Baseline       bool                   `json:"baseline,omitempty"`
		AvatarFeedback bool                   `json:"avatarFeedback,omitempty"`
		Attachments    []Attachment           `json:"attachments"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	if in.Mode == "pw" {
		jsonOut(w, 200, map[string]any{"contextWindow": 0, "inputEstimate": 0, "outputReserve": 0, "totalEstimate": 0, "overLimit": false, "messages": []any{}, "pw": true})
		return
	}
	in.Prompt = strings.TrimSpace(in.Prompt)
	if (in.Prompt == "" && len(in.Attachments) == 0 && !in.Baseline) || len(in.Prompt) > 20000 {
		fail(w, 400, errors.New("请输入 1–20000 字节的任务或添加附件"))
		return
	}
	if !in.Baseline && in.Prompt == "" && len(in.Attachments) > 0 {
		in.Prompt = defaultAttachmentPrompt
	}
	if in.Mode != "chat" && in.Mode != "workflow" {
		fail(w, 400, errors.New("未知工作模式"))
		return
	}
	if in.Mode == "workflow" && !validWorkflowPhase(in.WorkflowPhase) {
		fail(w, 400, errors.New("未知工作流阶段"))
		return
	}
	if len(in.Attachments) > 8 || (in.Baseline && len(in.Attachments) != 0) {
		fail(w, 400, errors.New("最多附加 8 个文件"))
		return
	}
	contextText, images, _, err := a.attachmentContext(in.Attachments)
	if err != nil {
		fail(w, 400, err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var s *Session
	if in.SessionID != "" {
		s = a.sessionLocked(in.SessionID)
		if s == nil {
			fail(w, 404, errors.New("会话不存在"))
			return
		}
		if s.Kind == assistantSessionKind && !a.isAssistantUnlocked(s.ID) {
			fail(w, 403, errors.New("请先解锁小秘会话"))
			return
		}
	}
	choice := a.sessionModelSelectionLocked(s)
	if in.ModelSelection != nil {
		choice = *in.ModelSelection
	}
	if in.Strategy != "" {
		choice.Strategy = in.Strategy
	}
	if in.Profile != "" {
		choice.Profile = in.Profile
	}
	cfg, selectionErr := a.selectionSettingsLocked(choice)
	if selectionErr != nil {
		fail(w, 400, selectionErr)
		return
	}
	if cfg.Model == "" {
		fail(w, 400, errors.New("请先配置会话模型"))
		return
	}
	if err := visionGateForConfig(cfg, images); err != nil {
		fail(w, 400, err)
		return
	}
	strategy := choice.Strategy
	if strategy == "" {
		strategy = "manual"
	}
	if strategy != "manual" && strategy != "auto" {
		fail(w, 400, errors.New("策略只支持 manual 或 auto"))
		return
	}
	profileID, params, err := a.resolveProfile(strategy, choice.Profile, in.Prompt, in.Mode)
	if err != nil {
		fail(w, 400, err)
		return
	}
	_ = profileID
	if in.Parallelism == 0 {
		in.Parallelism = 1
	}
	if !validParallelism(in.Parallelism) {
		fail(w, 400, errors.New("invalid parallelism"))
		return
	}
	harness, _ := a.loadHarnessConfig()
	previewTask := &Task{Mode: in.Mode, Attachments: in.Attachments, Parallelism: in.Parallelism, WorkspaceMode: a.workspaceMode(), HarnessConfig: &harness}
	policy := a.currentExecutionPolicy()
	preview := a.buildContextPreviewWithTask(s, in.Prompt, in.Mode, contextText, images, cfg, params, !in.Baseline, policy, harness, previewTask, in.AvatarFeedback)
	a.applyWorkflowContextWithPolicy(preview, in.Mode, in.WorkflowPhase, policy)
	if preview.OverLimit {
		// Bound the reserve against current input, not against history that may be
		// compacted. Otherwise a long-but-recoverable history would consume the
		// entire reserve before compaction even starts.
		current := preview
		if s != nil && preview.Breakdown.HistoryMessages > 0 {
			empty := &Session{ID: s.ID, Kind: s.Kind}
			current = a.buildContextPreviewWithTask(empty, in.Prompt, in.Mode, contextText, images, cfg, params, false, policy, harness, previewTask, in.AvatarFeedback)
			a.applyWorkflowContextWithPolicy(current, in.Mode, in.WorkflowPhase, policy)
		}
		adjusted := fitContextOutputReserve(current, &params)
		setContextOutputReserve(preview, params.MaxTokens)
		if adjusted && current != preview {
			preview.EstimationNote += " 输出预留已按当前模型窗口和本次输入自动收敛；已保存的策略配置未修改。"
		}
		if preview.OverLimit && s != nil && preview.Breakdown.HistoryMessages > 0 {
			preview.CanCompactHistory = !current.OverLimit
		}
	}
	jsonOut(w, 200, preview)
}

// runRequestsHandler GET /api/sessions/{id}/runs/{rid}/requests：实际请求快照（证据）。
func (a *App) runRequestsHandler(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessionLocked(r.PathValue("id"))
	if s == nil {
		fail(w, 404, errors.New("会话不存在"))
		return
	}
	for _, t := range s.Runs {
		if t.ID == r.PathValue("run") {
			jsonOut(w, 200, map[string]any{
				"run":       t.ID,
				"snapshots": t.RequestSnapshots,
				"truncated": t.SnapshotsTruncated,
				"model":     t.Model,
			})
			return
		}
	}
	fail(w, 404, errors.New("任务不存在"))
}

// Bind usage calibration to the actual summary sent, including its folded count.
// A concurrent compaction must not label an old in-flight request as new history.
func contextSummaryFingerprint(messages []Message) string {
	for _, message := range messages {
		if message.Role == "system" && strings.HasPrefix(message.Content, "历史摘要（已压缩 ") {
			sum := sha256.Sum256([]byte(message.Content))
			return hex.EncodeToString(sum[:])
		}
	}
	return ""
}
