package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"time"
)

// NativeWorkflowRef is a workflow run started by another run. Keeping the
// receipt on the parent makes status queries scoped and auditable after reload.
type NativeWorkflowRef struct {
	SessionID string `json:"sessionId"`
	RunID     string `json:"runId"`
	Title     string `json:"title"`
	Phase     string `json:"phase"`
	Created   string `json:"created"`
}

// FeedbackItem is local, structured feedback. It is not transmitted to a
// training service and resolving it never marks a task or goal as accepted.
type FeedbackItem struct {
	ID         string `json:"id"`
	RunID      string `json:"runId,omitempty"`
	Category   string `json:"category"`
	Content    string `json:"content"`
	Context    string `json:"context,omitempty"`
	Status     string `json:"status"`
	Resolution string `json:"resolution,omitempty"`
	Created    string `json:"created"`
	ResolvedAt string `json:"resolvedAt,omitempty"`
}

func nativeCapabilityTool(name, description string, properties map[string]any, required ...string) any {
	return map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": description,
		"parameters": map[string]any{"type": "object", "additionalProperties": false, "properties": properties, "required": append([]string{}, required...)},
	}}
}

// These are the former preset names, now backed by native state and handlers.
// They remain as tool-name compatibility adapters; no plugin is consulted.
func nativeCapabilityToolSchemas() []any {
	str := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	return []any{
		nativeCapabilityTool("goal-create", "Create a persistent session goal in the native task panel. This does not execute it or mark it accepted; launch it separately and let the user review acceptance.", map[string]any{
			"title": str("Goal title"), "description": str("Goal detail"), "deliverables": map[string]any{"type": "array", "maxItems": 10, "items": str("Expected deliverable")},
			"criteria": map[string]any{"type": "array", "minItems": 1, "maxItems": 20, "items": str("Acceptance criterion")}, "dependsOn": map[string]any{"type": "array", "maxItems": 20, "items": str("Existing task id")},
		}, "title", "criteria"),
		nativeCapabilityTool("goal-status", "Read a native goal, its run-linked execution state and independent user acceptance. Never treats model completion as user acceptance.", map[string]any{"id": str("Goal id; omit for the current or latest goal"), "goalId": str("Compatibility alias for id")}),
		nativeCapabilityTool("todo-list", "List native session tasks and goals, including dependencies and run-linked status.", map[string]any{}),
		nativeCapabilityTool("todo-update", "Close or reopen a native session task. Executing or completing a task requires a real run; completed and in_progress are rejected here.", map[string]any{
			"id": str("Existing task id"), "status": map[string]any{"type": "string", "enum": []string{"pending", "closed"}},
		}, "id", "status"),
		nativeCapabilityTool("plan-make", "Replace the current run's native execution plan. Use short ordered steps; this is separate from persistent user tasks.", map[string]any{
			"explanation": str("Optional plan explanation"), "steps": map[string]any{"type": "array", "minItems": 1, "maxItems": 12, "items": str("Execution step")},
		}, "steps"),
		nativeCapabilityTool("plan-review", "Review the current run's native execution plan and its status validation without changing completion evidence.", map[string]any{}),
		nativeCapabilityTool("feedback-capture", "Capture or resolve local session feedback. Feedback is not sent externally and does not change task completion.", map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"capture", "resolve"}, "description": "Default capture"}, "id": str("Feedback id when resolving"),
			"category": map[string]any{"type": "string", "enum": []string{"issue", "suggestion", "praise", "note"}}, "content": str("Feedback text, or optional resolution note"), "context": str("Optional bounded context"),
		}),
		nativeCapabilityTool("feedback-summary", "Summarize native local session feedback by status and category, with bounded recent entries.", map[string]any{
			"status": map[string]any{"type": "string", "enum": []string{"all", "open", "resolved"}, "description": "Default all"}, "since": str("Optional RFC3339 time"), "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
		}),
		nativeCapabilityTool("subagent-spawn", "Native compatibility adapter for spawn_subagent. Creates a real child session with bounded collection and the existing permission snapshot.", map[string]any{
			"name": str("Optional configured agent name"), "task": str("Independent subtask instruction"), "background": map[string]any{"type": "boolean", "description": "Default false"},
		}, "task"),
		nativeCapabilityTool("subagent-report", "Native compatibility adapter for collect_subagent. Reads and optionally waits for a child result.", map[string]any{
			"sessionId": str("Child session id"), "wait": map[string]any{"type": "boolean"}, "timeoutSec": map[string]any{"type": "integer", "minimum": 1, "maximum": 300},
		}, "sessionId"),
		nativeCapabilityTool("workflow-start", "Start a real independent native workflow run and record its receipt on this run. This does not claim the workflow has completed.", map[string]any{
			"task": str("Workflow objective"), "phase": map[string]any{"type": "string", "enum": []string{"auto", "requirement", "design", "implementation", "verify", "problem-solving"}}, "title": str("Optional session title"),
		}, "task"),
		nativeCapabilityTool("workflow-status", "Read workflow runs started by this run, using persisted native receipts and actual run state.", map[string]any{"sessionId": str("Optional workflow session id")}),
	}
}

func goalCriteria(texts []string) []GoalCriterion {
	criteria := make([]GoalCriterion, 0, len(texts))
	for _, text := range texts {
		criteria = append(criteria, GoalCriterion{Text: text})
	}
	return criteria
}

func decodeNativeCapabilityArgs(raw string, target any) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("工具参数后存在额外 JSON")
	}
	return nil
}

func nativeCapabilityJSON(value any) (string, error) {
	body, err := json.Marshal(value)
	return string(body), err
}

func (a *App) executeNativeCapability(ctx context.Context, call ToolCall, task *Task) (string, error) {
	name := call.Function.Name
	switch name {
	case "subagent-spawn":
		var in struct {
			Name, Task string
			Background bool
		}
		if err := decodeNativeCapabilityArgs(call.Function.Arguments, &in); err != nil {
			return "", err
		}
		if strings.TrimSpace(in.Task) == "" {
			return "", errors.New("缺少 task 参数")
		}
		sessionID, title, err := a.spawnSubagentWithMode(task, in.Task, "", in.Background, in.Name)
		if err != nil {
			return "", err
		}
		return nativeCapabilityJSON(map[string]any{"sessionId": sessionID, "title": title, "background": in.Background, "collectTool": "subagent-report"})
	case "subagent-report":
		var in struct {
			SessionID  string `json:"sessionId"`
			Wait       bool   `json:"wait"`
			TimeoutSec int    `json:"timeoutSec"`
		}
		if err := decodeNativeCapabilityArgs(call.Function.Arguments, &in); err != nil {
			return "", err
		}
		report, err := a.collectSubagent(ctx, task, in.SessionID, in.Wait, in.TimeoutSec)
		if err != nil {
			return "", err
		}
		return nativeCapabilityJSON(report)
	case "plan-make":
		var in struct {
			Explanation string   `json:"explanation"`
			Steps       []string `json:"steps"`
		}
		if err := decodeNativeCapabilityArgs(call.Function.Arguments, &in); err != nil {
			return "", err
		}
		plan := struct {
			Explanation string          `json:"explanation,omitempty"`
			Plan        []AgentPlanItem `json:"plan"`
		}{Explanation: strings.TrimSpace(in.Explanation), Plan: make([]AgentPlanItem, 0, len(in.Steps))}
		for index, step := range in.Steps {
			step = strings.TrimSpace(step)
			if step == "" || len([]rune(step)) > 300 {
				return "", fmt.Errorf("第 %d 个计划步骤为空或超过 300 字符", index+1)
			}
			status := "pending"
			if index == 0 {
				status = "in_progress"
			}
			plan.Plan = append(plan.Plan, AgentPlanItem{Step: step, Status: status})
		}
		body, _ := json.Marshal(plan)
		return a.updateAgentPlan(task, string(body)), nil
	case "plan-review":
		if task.AgentPlan == nil {
			return nativeCapabilityJSON(map[string]any{"plan": nil, "status": "not_started"})
		}
		counts := map[string]int{}
		issues := []string{}
		active := 0
		for index, step := range task.AgentPlan.Items {
			counts[step.Status]++
			if step.Status == "in_progress" {
				active++
			}
			if step.Status == "completed" && len(step.Evidence) == 0 {
				issues = append(issues, fmt.Sprintf("第 %d 步标记完成但没有工具证据", index+1))
			}
			for _, evidence := range step.Evidence {
				if evidence < 1 || evidence > len(task.ToolUses) {
					issues = append(issues, fmt.Sprintf("第 %d 步包含不存在的工具证据 %d", index+1, evidence))
				}
			}
		}
		if active > 1 {
			issues = append(issues, "同时进行中的计划步骤超过一个")
		}
		return nativeCapabilityJSON(map[string]any{"plan": task.AgentPlan, "counts": counts, "valid": len(issues) == 0, "issues": issues, "statusProof": false})
	case "workflow-start":
		return a.startNativeWorkflow(ctx, call.Function.Arguments, task)
	case "workflow-status":
		return a.nativeWorkflowStatus(call.Function.Arguments, task)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	s := sessionForTaskLocked(a, task)
	if s == nil {
		return "", errors.New("当前工具需要会话任务上下文")
	}
	switch name {
	case "goal-create":
		var in struct {
			Title        string   `json:"title"`
			Description  string   `json:"description"`
			Deliverables []string `json:"deliverables"`
			Criteria     []string `json:"criteria"`
			DependsOn    []string `json:"dependsOn"`
		}
		if err := decodeNativeCapabilityArgs(call.Function.Arguments, &in); err != nil {
			return "", err
		}
		title := strings.TrimSpace(in.Title)
		if title == "" || len([]rune(title)) > 200 || len([]rune(in.Description)) > 4000 || len(in.DependsOn) > 20 {
			return "", errors.New("目标标题需为 1–200 字符，描述最多 4000 字符，依赖最多 20 项")
		}
		contract, err := freshGoalContract(&GoalContract{Deliverables: in.Deliverables, Criteria: goalCriteria(in.Criteria)})
		if err != nil {
			return "", err
		}
		if len(s.Plan) >= planItemLimit {
			return "", fmt.Errorf("规划项最多 %d 条", planItemLimit)
		}
		for _, dependency := range in.DependsOn {
			if a.findPlanItemLocked(s, dependency) == nil {
				return "", errors.New("依赖的任务不存在：" + dependency)
			}
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		item := PlanItem{ID: "plan-" + newID(), Source: "user", Status: "pending", Title: title, Detail: strings.TrimSpace(in.Description), Contract: contract, RunID: task.ID, WorkspaceID: a.wsID(), DependsOn: append([]string(nil), in.DependsOn...), Created: now, Updated: now}
		s.Plan = append(s.Plan, item)
		s.Updated = now
		if err := a.save(s); err != nil {
			s.Plan = s.Plan[:len(s.Plan)-1]
			return "", err
		}
		a.broadcastSessionsChanged(s.ID)
		return nativeCapabilityJSON(map[string]any{"created": true, "goal": item, "execution": "not_started", "acceptance": "user_review_required"})
	case "goal-status":
		var in struct {
			ID     string `json:"id"`
			GoalID string `json:"goalId"`
		}
		if err := decodeNativeCapabilityArgs(call.Function.Arguments, &in); err != nil {
			return "", err
		}
		id := strings.TrimSpace(in.ID)
		if id == "" {
			id = strings.TrimSpace(in.GoalID)
		}
		if id == "" {
			id = task.PlanTaskID
		}
		if id == "" {
			for index := len(s.Plan) - 1; index >= 0; index-- {
				if s.Plan[index].Source == "user" && s.Plan[index].Contract != nil {
					id = s.Plan[index].ID
					break
				}
			}
		}
		if id == "" {
			return nativeCapabilityJSON(map[string]any{"goal": nil})
		}
		for index := range s.Plan {
			if s.Plan[index].ID == id && s.Plan[index].Contract != nil {
				item := s.Plan[index]
				return nativeCapabilityJSON(map[string]any{"goal": item, "projection": goalProjection(&item, planRun(s, &item), a.wsID())})
			}
		}
		return "", errors.New("目标不存在")
	case "todo-list":
		items := explicitPlanItemsLocked(s)
		if len(items) > 64 {
			items = items[:64]
		}
		return nativeCapabilityJSON(map[string]any{"updated": s.Updated, "tasks": items})
	case "todo-update":
		var in struct{ ID, Status string }
		if err := decodeNativeCapabilityArgs(call.Function.Arguments, &in); err != nil {
			return "", err
		}
		if in.Status != "closed" && in.Status != "pending" {
			return "", errors.New("todo-update 仅支持 closed 或 pending；完成状态必须来自真实 run 和用户验收")
		}
		for index := range s.Plan {
			item := &s.Plan[index]
			if item.ID != strings.TrimSpace(in.ID) || item.Source != "user" {
				continue
			}
			now := time.Now().UTC().Format(time.RFC3339Nano)
			oldStatus, oldClosed, oldUpdated := item.Status, item.ClosedAt, item.Updated
			undoFlow := flowInvalidationRollback(s)
			if in.Status == "closed" {
				item.Status, item.ClosedAt = "closed", now
			} else {
				item.Status, item.ClosedAt = "pending", ""
			}
			item.Updated = now
			s.Updated = now
			a.reconcileFlowInputsLocked(s)
			if err := a.save(s); err != nil {
				undoFlow()
				item.Status, item.ClosedAt, item.Updated = oldStatus, oldClosed, oldUpdated
				return "", err
			}
			a.broadcastSessionsChanged(s.ID)
			return nativeCapabilityJSON(map[string]any{"updated": true, "task": *item})
		}
		return "", errors.New("任务不存在")
	case "feedback-capture":
		return a.captureNativeFeedbackLocked(s, task, call.Function.Arguments)
	case "feedback-summary":
		return nativeFeedbackSummary(s, call.Function.Arguments)
	default:
		return "", fmt.Errorf("未知原生能力工具：%s", name)
	}
}

func validFeedbackCategory(category string) bool {
	switch category {
	case "issue", "suggestion", "praise", "note":
		return true
	}
	return false
}

func appendSessionFeedbackLocked(s *Session, item FeedbackItem) error {
	if len(s.Feedback) >= 500 {
		return errors.New("本会话反馈已达到 500 条上限，请先汇总或在新会话继续")
	}
	s.Feedback = append(s.Feedback, item)
	return nil
}

func (a *App) captureNativeFeedbackLocked(s *Session, task *Task, raw string) (string, error) {
	var in struct {
		Action, ID, Category, Content, Context string
	}
	if err := decodeNativeCapabilityArgs(raw, &in); err != nil {
		return "", err
	}
	if in.Action == "" {
		in.Action = "capture"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if in.Action == "resolve" {
		for index := range s.Feedback {
			item := &s.Feedback[index]
			if item.ID != strings.TrimSpace(in.ID) {
				continue
			}
			if item.Status == "resolved" {
				return nativeCapabilityJSON(map[string]any{"resolved": true, "unchanged": true, "feedback": *item})
			}
			if len([]rune(in.Content)) > 2000 {
				return "", errors.New("解决说明不能超过 2000 字符")
			}
			oldStatus, oldResolution, oldResolvedAt := item.Status, item.Resolution, item.ResolvedAt
			item.Status = "resolved"
			item.Resolution = strings.TrimSpace(in.Content)
			item.ResolvedAt = now
			if err := a.save(s); err != nil {
				item.Status, item.Resolution, item.ResolvedAt = oldStatus, oldResolution, oldResolvedAt
				return "", err
			}
			a.broadcastSessionsChanged(s.ID)
			return nativeCapabilityJSON(map[string]any{"resolved": true, "feedback": *item})
		}
		return "", errors.New("反馈不存在")
	}
	if in.Action != "capture" {
		return "", errors.New("未知反馈操作")
	}
	if in.Category == "" {
		in.Category = "note"
	}
	content := strings.TrimSpace(in.Content)
	if !validFeedbackCategory(in.Category) || content == "" || len([]rune(content)) > 4000 || len([]rune(in.Context)) > 2000 {
		return "", errors.New("反馈需包含有效 category、1–4000 字符 content，context 最多 2000 字符")
	}
	item := FeedbackItem{ID: "fb-" + newID()[:12], RunID: task.ID, Category: in.Category, Content: content, Context: strings.TrimSpace(in.Context), Status: "open", Created: now}
	if err := appendSessionFeedbackLocked(s, item); err != nil {
		return "", err
	}
	if err := a.save(s); err != nil {
		s.Feedback = s.Feedback[:len(s.Feedback)-1]
		return "", err
	}
	a.broadcastSessionsChanged(s.ID)
	return nativeCapabilityJSON(map[string]any{"captured": true, "stored": "local_session", "feedback": item})
}

func nativePreview(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return value
}

func nativeFeedbackSummary(s *Session, raw string) (string, error) {
	var in struct {
		Status string `json:"status"`
		Since  string `json:"since"`
		Limit  int    `json:"limit"`
	}
	if err := decodeNativeCapabilityArgs(raw, &in); err != nil {
		return "", err
	}
	if in.Status == "" {
		in.Status = "all"
	}
	if in.Status != "all" && in.Status != "open" && in.Status != "resolved" {
		return "", errors.New("无效反馈状态")
	}
	if in.Limit == 0 {
		in.Limit = 10
	}
	if in.Limit < 1 || in.Limit > 20 {
		return "", errors.New("反馈汇总 limit 必须为 1–20")
	}
	var since time.Time
	if strings.TrimSpace(in.Since) != "" {
		parsed, err := time.Parse(time.RFC3339, in.Since)
		if err != nil {
			return "", errors.New("since 必须为 RFC3339 时间")
		}
		since = parsed
	}
	counts := map[string]int{"open": 0, "resolved": 0}
	categories := map[string]int{}
	entries := make([]FeedbackItem, 0, len(s.Feedback))
	for _, item := range s.Feedback {
		counts[item.Status]++
		categories[item.Category]++
		created, _ := time.Parse(time.RFC3339Nano, item.Created)
		if (in.Status == "all" || item.Status == in.Status) && (since.IsZero() || !created.Before(since)) {
			entries = append(entries, item)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Created > entries[j].Created })
	if len(entries) > in.Limit {
		entries = entries[:in.Limit]
	}
	previews := make([]map[string]any, 0, len(entries))
	for _, item := range entries {
		previews = append(previews, map[string]any{"id": item.ID, "runId": item.RunID, "category": item.Category, "status": item.Status, "content": nativePreview(item.Content, 500), "created": item.Created, "resolution": nativePreview(item.Resolution, 300)})
	}
	return nativeCapabilityJSON(map[string]any{"total": len(s.Feedback), "matched": len(entries), "counts": counts, "categories": categories, "feedback": previews, "externalTransmission": false})
}

func feedbackContextLocked(s *Session) string {
	if len(s.Feedback) == 0 {
		return ""
	}
	var b strings.Builder
	count := 0
	for index := len(s.Feedback) - 1; index >= 0 && count < 5; index-- {
		item := s.Feedback[index]
		if item.Status != "open" {
			continue
		}
		if count == 0 {
			b.WriteString("\n会话反馈（本地记录，未解决；不是执行证明）：\n")
		}
		fmt.Fprintf(&b, "- [%s] %s\n", item.Category, nativePreview(item.Content, 240))
		count++
	}
	return b.String()
}

func (a *App) startNativeWorkflow(ctx context.Context, raw string, parent *Task) (string, error) {
	var in struct{ Task, Phase, Title string }
	if err := decodeNativeCapabilityArgs(raw, &in); err != nil {
		return "", err
	}
	in.Task = strings.TrimSpace(in.Task)
	if in.Task == "" || len([]rune(in.Task)) > 20000 {
		return "", errors.New("工作流目标必须为 1–20000 字符")
	}
	if in.Phase == "" {
		in.Phase = "auto"
	}
	if !validWorkflowPhase(in.Phase) {
		return "", errors.New("无效工作流阶段")
	}
	a.mu.Lock()
	parentSession := sessionForTaskLocked(a, parent)
	if parentSession == nil {
		a.mu.Unlock()
		return "", errors.New("工作流启动需要父会话上下文")
	}
	if len(parent.Workflows) >= 20 {
		a.mu.Unlock()
		return "", errors.New("单个 run 最多登记 20 个工作流")
	}
	if parent.WorkspaceID != a.wsID() {
		a.mu.Unlock()
		return "", errors.New("工作区已切换，请在原工作区重新启动工作流")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "工作流 · " + nativePreview(in.Task, 48)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	child := &Session{ID: "workflow-" + newID()[:16], ParentID: parentSession.ID, Title: title, Created: now, Updated: now, Messages: []Message{}, Runs: []*Task{}}
	a.assignSessionNumber(child)
	a.sessions[child.ID] = child
	if err := a.save(child); err != nil {
		delete(a.sessions, child.ID)
		a.mu.Unlock()
		return "", err
	}
	a.mu.Unlock()
	a.broadcastSessionsChanged(child.ID)

	body := map[string]any{"prompt": in.Task, "mode": "workflow", "workflowPhase": in.Phase, "strategy": "auto", "queued": false}
	if parent.ModelSelection != nil {
		body["modelSelection"] = cloneModelSelection(parent.ModelSelection)
	}
	encoded, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+child.ID+"/tasks", bytes.NewReader(encoded)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", child.ID)
	recorder := httptest.NewRecorder()
	a.startTask(recorder, req)
	if recorder.Code != http.StatusAccepted {
		a.mu.Lock()
		child.Deleted = true
		_ = a.save(child)
		a.mu.Unlock()
		a.broadcastSessionsChanged(child.ID)
		return "", fmt.Errorf("工作流启动失败（%d）：%s", recorder.Code, nativePreview(recorder.Body.String(), 500))
	}
	var accepted struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		return "", errors.New("工作流启动回执无效")
	}
	ref := NativeWorkflowRef{SessionID: child.ID, RunID: accepted.ID, Title: title, Phase: in.Phase, Created: now}
	a.mu.Lock()
	if current := sessionForTaskLocked(a, parent); current != nil {
		parent.Workflows = append(parent.Workflows, ref)
		if err := a.save(current); err != nil {
			a.mu.Unlock()
			return "", err
		}
	}
	a.mu.Unlock()
	a.broadcastSessionsChanged(parentSession.ID)
	return nativeCapabilityJSON(map[string]any{"started": true, "workflow": ref, "status": accepted.Status, "completed": false})
}

func (a *App) nativeWorkflowStatus(raw string, parent *Task) (string, error) {
	var in struct {
		SessionID string `json:"sessionId"`
	}
	if err := decodeNativeCapabilityArgs(raw, &in); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if sessionForTaskLocked(a, parent) == nil {
		return "", errors.New("工作流查询需要父会话上下文")
	}
	results := make([]map[string]any, 0, len(parent.Workflows))
	for _, ref := range parent.Workflows {
		if in.SessionID != "" && ref.SessionID != in.SessionID {
			continue
		}
		result := map[string]any{"sessionId": ref.SessionID, "runId": ref.RunID, "title": ref.Title, "phase": ref.Phase, "created": ref.Created, "status": "unknown"}
		if child := a.sessionLocked(ref.SessionID); child != nil {
			for _, run := range child.Runs {
				if run.ID == ref.RunID {
					result["status"] = run.Status
					result["actualPhase"] = run.WorkflowPhase
					switch run.Status {
					case "completed", "failed", "stopped", "cancelled":
						result["finished"] = true
					default:
						result["finished"] = false
					}
					result["error"] = nativePreview(run.Error, 500)
					if run.Status == "completed" && len(run.Steps) > 0 {
						result["result"] = nativePreview(run.Steps[len(run.Steps)-1].Content, 2000)
					}
					break
				}
			}
		}
		results = append(results, result)
	}
	if in.SessionID != "" && len(results) == 0 {
		return "", errors.New("该工作流不属于当前 run")
	}
	return nativeCapabilityJSON(map[string]any{"workflows": results})
}
