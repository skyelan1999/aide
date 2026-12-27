package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	sessionApprovalAssistedAuto   = "assisted_auto"
	sessionApprovalFullAuto       = "full_auto"
	sessionApprovalAssistedReject = "assisted_reject"
	sessionApprovalRejectAll      = "reject_all"
	sessionApprovalRiskPhrase     = "我熟知并已确认风险"
)

type sessionApprovalGrant struct {
	SessionID string
	Mode      string
	Method    string
	ExpiresAt time.Time
}

func sessionApprovalModeElevated(mode string) bool {
	return mode == sessionApprovalAssistedAuto || mode == sessionApprovalFullAuto
}

func sessionApprovalDenies(mode string) bool {
	return mode == sessionApprovalAssistedReject || mode == sessionApprovalRejectAll
}

func (a *App) sessionAutoReviewLocked(session *Session, assistantManaged bool) bool {
	if session != nil {
		switch session.ApprovalMode {
		case sessionApprovalAssistedAuto, sessionApprovalAssistedReject:
			return true
		case sessionApprovalFullAuto, sessionApprovalRejectAll:
			return false
		}
	}
	return a.approvalPolicy.Enabled || assistantManaged && a.settings.AssistantAutoReview
}

func (a *App) taskSessionApprovalModeLocked(task *Task) string {
	if session := a.approvalSessionLocked(task); session != nil {
		return session.ApprovalMode
	}
	return ""
}

func (a *App) masterAuthSuccess(w http.ResponseWriter, method, sessionID, mode string) {
	if (sessionID != "" || mode != "") && method != "password" && method != "webauthn" {
		fail(w, http.StatusForbidden, errors.New("高风险审批必须通过账户密码或指纹授权，请先在设置 → 账户中配置"))
		return
	}
	response := map[string]any{"ok": true, "scope": "master", "unlocked": a.vaultIsUnlocked()}
	if method == "password" {
		response["unlocked"] = true
	}
	if sessionID != "" || mode != "" {
		grant, err := a.issueSessionApprovalGrant(sessionID, mode, method)
		if err != nil {
			fail(w, http.StatusServiceUnavailable, err)
			return
		}
		response["approvalGrant"] = grant
	}
	jsonOut(w, http.StatusOK, response)
}

func (a *App) issueSessionApprovalGrant(sessionID, mode, method string) (string, error) {
	if method != "password" && method != "webauthn" {
		return "", errors.New("高风险审批只接受账户密码或指纹授权")
	}
	if !sessionApprovalModeElevated(mode) || strings.TrimSpace(sessionID) == "" {
		return "", errors.New("审批授权必须绑定会话和目标模式")
	}
	a.mu.Lock()
	session := a.sessionLocked(sessionID)
	a.mu.Unlock()
	if session == nil || session.Deleted {
		return "", errors.New("目标会话不存在")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	grant := base64.RawURLEncoding.EncodeToString(raw)
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(grant)))
	if err := a.approvalAudit.append(approvalAuditEntry{Action: "session_approval_auth_granted", SessionID: sessionID, Mode: mode, AuthMethod: method, Detail: "账户密码或指纹主身份校验通过；凭证两分钟有效且仅可使用一次"}); err != nil {
		return "", err
	}
	a.mu.Lock()
	if a.approvalGrants == nil {
		a.approvalGrants = map[string]sessionApprovalGrant{}
	}
	now := time.Now()
	for id, existing := range a.approvalGrants {
		if now.After(existing.ExpiresAt) {
			delete(a.approvalGrants, id)
		}
	}
	a.approvalGrants[key] = sessionApprovalGrant{SessionID: sessionID, Mode: mode, Method: method, ExpiresAt: now.Add(2 * time.Minute)}
	a.mu.Unlock()
	return grant, nil
}

// consumeSessionApprovalGrantLocked validates and consumes a grant atomically.
// The browser's risk dialog is only UX; this server-side grant is the actual
// authorization boundary and cannot be reused for another session or mode.
func (a *App) consumeSessionApprovalGrantLocked(sessionID, mode, token string) (string, error) {
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(token))))
	grant, ok := a.approvalGrants[key]
	delete(a.approvalGrants, key)
	if !ok || time.Now().After(grant.ExpiresAt) || grant.SessionID != sessionID || grant.Mode != mode {
		return "", errors.New("审批授权无效、已过期或已使用，请重新验证密码或指纹")
	}
	return grant.Method, nil
}

func (a *App) setSessionApprovalMode(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Mode             string `json:"mode"`
		Grant            string `json:"grant"`
		RiskConfirmation string `json:"riskConfirmation"`
		ConfirmPending   bool   `json:"confirmPending"`
	}
	if err := decode(w, r, &input); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if input.Mode != "" && !sessionApprovalModeElevated(input.Mode) && !sessionApprovalDenies(input.Mode) {
		fail(w, http.StatusBadRequest, errors.New("未知会话审批模式"))
		return
	}
	if sessionApprovalModeElevated(input.Mode) && input.RiskConfirmation != sessionApprovalRiskPhrase {
		fail(w, http.StatusBadRequest, errors.New("必须明确确认风险"))
		return
	}
	a.mu.Lock()
	session := a.sessionLocked(r.PathValue("id"))
	if session == nil || session.Deleted {
		a.mu.Unlock()
		fail(w, http.StatusNotFound, errors.New("会话不存在"))
		return
	}
	method := ""
	var err error
	if sessionApprovalModeElevated(input.Mode) {
		method, err = a.consumeSessionApprovalGrantLocked(session.ID, input.Mode, input.Grant)
		if err != nil {
			a.mu.Unlock()
			fail(w, http.StatusForbidden, err)
			return
		}
	}
	previous := session.ApprovalMode
	if previous == input.Mode {
		a.mu.Unlock()
		jsonOut(w, http.StatusOK, map[string]any{"ok": true, "mode": input.Mode})
		return
	}
	if sessionApprovalDenies(input.Mode) && !input.ConfirmPending {
		for _, task := range session.Runs {
			if hasPendingApproval(task) || pendingExplicitApprovalKind(task) != "" {
				a.mu.Unlock()
				fail(w, http.StatusConflict, errors.New("启用该模式会自动拒绝当前仍待审批的操作，请明确确认后重试"))
				return
			}
		}
	}
	detail := "仅当前会话生效；切换已记录"
	if sessionApprovalModeElevated(input.Mode) {
		detail = "仅当前会话生效；高风险模式已核对风险确认和一次性主身份授权"
	}
	if err = a.approvalAudit.append(approvalAuditEntry{Action: "session_approval_mode_changed", SessionID: session.ID, AuthMethod: method, FromMode: previous, Mode: input.Mode, Detail: detail}); err != nil {
		a.mu.Unlock()
		fail(w, http.StatusServiceUnavailable, fmt.Errorf("审计日志不可写，审批模式未更改: %w", err))
		return
	}
	type savedMode struct {
		auto            bool
		state, deadline string
	}
	previousState := map[*Task]savedMode{}
	session.ApprovalMode = input.Mode
	var pending []*Task
	for _, task := range session.Runs {
		switch task.Status {
		case "running", "awaiting_approval", "awaiting_clarification", "queued", "paused":
			previousState[task] = savedMode{task.AutoReview, task.ApprovalState, task.ApprovalDeadline}
			task.AutoReview = a.sessionAutoReviewLocked(session, task.AssistantManaged) && (task.FileAppliedFrom == "" || session.ApprovalMode == sessionApprovalAssistedAuto || session.ApprovalMode == sessionApprovalAssistedReject)
			if preparePendingApproval(task, session) {
				pending = append(pending, task)
			}
		}
	}
	if err = a.save(session); err != nil {
		session.ApprovalMode = previous
		for task, prev := range previousState {
			task.AutoReview, task.ApprovalState, task.ApprovalDeadline = prev.auto, prev.state, prev.deadline
		}
		a.mu.Unlock()
		fail(w, http.StatusInternalServerError, err)
		return
	}
	for task, prev := range previousState {
		invalidateApprovalLocked(task)
		if prev.state == "reviewing" && task.ApprovalState == "manual" {
			a.publishManualQuestionLocked(task)
		}
	}
	a.mu.Unlock()
	for _, task := range pending {
		go a.dispatchPendingApproval(task)
	}
	a.broadcastSessionsChanged(session.ID)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "mode": input.Mode})
}

func (a *App) verifySessionApprovalAudit(w http.ResponseWriter, _ *http.Request) {
	entries, head, err := a.approvalAudit.verify()
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "entries": entries, "head": head})
}

func approvalReceiptForTask(task *Task, question json.RawMessage, source, status, reason string) ApprovalReview {
	var current struct {
		Kind    string           `json:"approvalKind"`
		Command string           `json:"command"`
		Purpose *approvalPurpose `json:"approvalPurpose,omitempty"`
	}
	_ = json.Unmarshal(question, &current)
	effect := current.Command
	if surfaceApprovalKind(current.Kind) {
		effect = approvalSurfaceReceiptAction(question)
	}
	receipt := ApprovalReview{Command: effect, Status: status, Reason: reason, At: time.Now().UTC().Format(time.RFC3339Nano), Source: source, Kind: current.Kind, Workspace: task.WorkspaceID, Root: task.AgentRoot, Fingerprint: approvalFingerprint(effect), Purpose: cleanApprovalPurpose(current.Purpose)}
	if worker := task.environmentShellReview(current.Kind); worker.env != nil {
		env := worker.env
		receipt.Root = AgentRoot{ID: env.id, ContainerAbs: env.root, DisplayHost: env.root}
		receipt.Fingerprint = approvalFingerprint(strings.Join([]string{env.id, env.root, worker.sandbox, effect}, "\x00"))
	}
	return receipt
}

// autoAnswerFullApproval confirms only actual approval questions, never ordinary
// model clarifications. The receipt and its chained audit record are durable
// before the execution goroutine is released.
func (a *App) autoAnswerFullApproval(task *Task) {
	a.mu.Lock()
	defer a.mu.Unlock()
	session := a.approvalSessionLocked(task)
	// 系统续接 run 同样是本会话的执行：全部通过必须覆盖它，否则落盘后的
	// 每一步都会退回人工，等于把自动模式在续接里失效。文件提案本身仍走独立应用路径。
	if session == nil || session.ApprovalMode != sessionApprovalFullAuto || task.Status != "awaiting_clarification" || task.AnswerCh == nil || task.approvalAnswered {
		return
	}
	defer func() {
		if task.ApprovalState == "manual" {
			a.publishManualQuestionLocked(task)
			a.broadcastSessionsChanged(session.ID)
		}
	}()
	var question struct {
		Kind    string `json:"approvalKind"`
		Command string `json:"command"`
	}
	_ = json.Unmarshal(task.PendingQuestion, &question)
	// 文件提案走独立的应用路径（含原文件版本与路径校验），这里只处理执行类审批。
	// 其余所有显式审批种类都必须由本模式接住；未知种类不静默跳过，留在人工状态。
	kind := strings.TrimSpace(question.Kind)
	if kind == "" || kind == "files" {
		return
	}
	if !fullAutoConfirmableKind(kind) {
		task.ApprovalState = "manual"
		_ = a.save(session)
		return
	}
	if kind == "shell" || kind == environmentShellKind {
		if tier, _ := shellApprovalTier(question.Command); tier == ApprovalTierProtected {
			// 保护操作在任何模式都不自动执行：破坏性、联网或提权命令必须由人确认。
			task.ApprovalState = "manual"
			_ = a.save(session)
			return
		}
	}
	receipt := approvalReceiptForTask(task, task.PendingQuestion, "session_full_auto", "confirmed", "当前会话已启用全部通过审批；按会话模式自动确认种类 "+kind+"，仍受沙箱、路径、目标与版本约束")
	if err := a.approvalAudit.append(approvalAuditEntry{Action: "session_full_auto_confirmed", SessionID: session.ID, RunID: task.ID, Mode: sessionApprovalFullAuto, Kind: receipt.Kind, Fingerprint: receipt.Fingerprint}); err != nil {
		task.ApprovalState = "manual"
		task.Error = "全部通过审批的审计日志写入失败，操作未执行: " + err.Error()
		_ = a.save(session)
		return
	}
	if len(task.ApprovalReviews) >= 50 {
		task.ApprovalReviews = task.ApprovalReviews[len(task.ApprovalReviews)-49:]
	}
	task.ApprovalReviews = append(task.ApprovalReviews, receipt)
	task.ApprovalState = "approved"
	if err := a.save(session); err != nil {
		task.ApprovalState = "manual"
		return
	}
	select {
	case task.AnswerCh <- "确认":
		task.approvalAnswered = true
		if task.approvalCancel != nil {
			task.approvalCancel()
		}
	default:
	}
}

func (a *App) autoApplySessionFiles(task *Task) {
	a.mu.Lock()
	session := a.approvalSessionLocked(task)
	if session == nil || task.FileAudit != nil || session.ApprovalMode != sessionApprovalFullAuto || task.Status != "awaiting_approval" || len(task.Files) == 0 {
		a.mu.Unlock()
		return
	}
	generation := task.approvalGeneration
	fingerprint := approvalFingerprint(approvalFilesFingerprint(task.Files))
	a.mu.Unlock()
	r, _ := http.NewRequest(http.MethodPost, "/", nil)
	r.SetPathValue("id", session.ID)
	r.SetPathValue("run", task.ID)
	w := &approvalApplyResult{header: make(http.Header)}
	a.applyTaskGuarded(w, r, func(current *Task) error {
		if current != task || current.approvalGeneration != generation || current.Status != "awaiting_approval" || session.ApprovalMode != sessionApprovalFullAuto {
			return errors.New("全部通过审批状态或文件提案已变化")
		}
		record := ApprovalReview{Command: "write_file: session full auto proposal", Status: "confirmed", Reason: "当前会话已启用全部通过审批；未经辅助审核自动应用，仍执行路径、原文件版本与工作区校验", At: time.Now().UTC().Format(time.RFC3339Nano), Source: "session_full_auto", Kind: "files", Workspace: current.WorkspaceID, Root: current.AgentRoot, Fingerprint: fingerprint, FilePurposes: proposedFilePurposes(current.Files)}
		if err := a.approvalAudit.append(approvalAuditEntry{Action: "session_full_auto_files_confirmed", SessionID: session.ID, RunID: current.ID, Mode: sessionApprovalFullAuto, Kind: "files", Fingerprint: fingerprint}); err != nil {
			return fmt.Errorf("全部通过审批的审计日志写入失败: %w", err)
		}
		return a.persistApprovalReceiptLocked(current, record)
	})
	if w.status != http.StatusOK {
		a.mu.Lock()
		if task.approvalGeneration == generation && task.Status == "awaiting_approval" {
			task.Status = "failed"
			task.CanResume = false
			task.ApprovalState = "declined"
			task.Error = "全部通过审批未能安全应用文件，未转人工: " + w.body.String()
			_ = a.save(session)
		}
		a.mu.Unlock()
	}
	a.broadcastSessionsChanged(session.ID)
}

// rejectAssistedAutoApproval implements the no-human branch of assisted_auto:
// an absent, negative, timed-out or uncertain review declines the operation.
func (a *App) rejectAssistedAutoApproval(task *Task, round int64, generation uint64, exportHandoff bool, shellDenial string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rejectAssistedAutoApprovalLocked(task, round, generation, exportHandoff, shellDenial)
}

func (a *App) rejectAssistedAutoApprovalLocked(task *Task, round int64, generation uint64, exportHandoff bool, shellDenial string) {
	session := a.approvalSessionLocked(task)
	if session == nil || session.ApprovalMode != sessionApprovalAssistedAuto || task.answerRound != round || task.approvalGeneration != generation || task.Status != "awaiting_clarification" || task.AnswerCh == nil || task.approvalAnswered {
		return
	}
	if err := a.approvalAudit.append(approvalAuditEntry{Action: "session_assisted_auto_declined", SessionID: session.ID, RunID: task.ID, Mode: sessionApprovalAssistedAuto, Detail: "辅助审核未明确批准，按会话模式自动拒绝且不转人工"}); err != nil {
		task.Error = "辅助通过审批的拒绝审计写入失败: " + err.Error()
	}
	task.ApprovalState = "declined"
	answer := "拒绝"
	if shellDenial != "" {
		answer = assistedShellDenied + truncateRunes(shellDenial, 600)
	}
	if len(task.ApprovalReviews) > 0 {
		receipt := &task.ApprovalReviews[len(task.ApprovalReviews)-1]
		receipt.Status = "declined"
		receipt.Reason = strings.TrimSpace(receipt.Reason + "；会话辅助通过模式已自动拒绝，未转人工")
		if exportHandoff && receipt.Kind == "shell" {
			receipt.Reason += "。" + exportScriptHint
			answer = exportScriptDenied
		}
	}
	if err := a.save(session); err != nil {
		task.Error = "拒绝回执保存失败，操作未执行"
		answer = "拒绝"
	}
	select {
	case task.AnswerCh <- answer:
		task.approvalAnswered = true
	default:
	}
}

// sessionApprovalAutoReview decides whether an approval question belongs to
// assisted review. The mode is authoritative so continuation runs, which may
// carry a stale AutoReview flag, still behave like their session mode.
func sessionApprovalAutoReview(task *Task, session *Session) bool {
	if session != nil {
		switch session.ApprovalMode {
		case sessionApprovalAssistedAuto, sessionApprovalAssistedReject:
			return true
		case sessionApprovalFullAuto, sessionApprovalRejectAll:
			return false
		}
	}
	return task != nil && task.AutoReview
}
