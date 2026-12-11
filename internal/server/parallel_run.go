package server

import (
	"aide/internal/modelcaps"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ===== 并行调用与准备（自 conversation_parallel.go 拆出，内容与顺序不变）=====

func (a *App) parallelCall(ctx context.Context, task *Task, cfg Settings, input []Message, params ProfileParams, purpose string, callContext *RequestContext) (string, error) {
	a.mu.Lock()
	window := a.modelWindow(cfg.Model)
	a.mu.Unlock()
	var contextErr error
	input, contextErr = a.fitActiveContext(ctx, cfg, input, params, nil, task)
	if contextErr != nil {
		return "", contextErr
	}
	if callContext != nil {
		a.mu.Lock()
		callContext.InputEstimate = estimateProviderPromptTokens(input, nil)
		callContext.ContextWindow = window
		a.mu.Unlock()
	}
	snapshotIndex := -1
	rec := func(body []byte) {
		sum := sha256.Sum256(body)
		a.mu.Lock()
		defer a.mu.Unlock()
		if len(task.RequestSnapshots) < 12 && !task.SnapshotsTruncated {
			task.RequestSnapshots = append(task.RequestSnapshots, RequestSnapshot{Purpose: purpose, Model: cfg.Model, MaxTokens: params.MaxTokens, Messages: append([]Message(nil), input...), Body: append(json.RawMessage(nil), body...), SHA256: hex.EncodeToString(sum[:]), At: time.Now().UTC().Format(time.RFC3339Nano)})
			snapshotIndex = len(task.RequestSnapshots) - 1
			task.RequestSnapshots[snapshotIndex].compactBody()
		} else {
			task.SnapshotsTruncated = true
		}
	}
	started := time.Now()
	var out string
	var calls []ToolCall
	var usage TokenUsage
	var err error
	if modelcaps.QwenRealtime(cfg.Model) {
		out, calls, usage, _, err = completeQwenRealtime(ctx, cfg, input, nil, rec, nil)
	} else {
		out, calls, usage, _, err = completeStream(ctx, cfg, input, params, nil, rec, nil, nil)
	}
	completed := time.Now()
	a.mu.Lock()
	requestOutcome := "completed"
	if err != nil {
		requestOutcome = "failed"
	} else if len(calls) == 0 && strings.TrimSpace(out) == "" {
		requestOutcome = "empty_response"
	}
	a.appendOrchestrationEventLocked(task, "model_request", purpose, started, completed, requestOutcome)
	if snapshotIndex >= 0 && snapshotIndex < len(task.RequestSnapshots) {
		snapshot := &task.RequestSnapshots[snapshotIndex]
		snapshot.CompletedAt = completed.UTC().Format(time.RFC3339Nano)
		snapshot.ElapsedMillis = completed.Sub(started).Milliseconds()
		applyProviderRequestTiming(snapshot, started, usage)
		snapshot.Outcome = "completed"
		snapshot.FailureCode = ""
		if err != nil {
			if isEmptyCompletionErr(err) {
				snapshot.Outcome = "empty_response"
				snapshot.FailureCode = "EMPTY_RESPONSE"
			} else {
				snapshot.Outcome = "failed"
				snapshot.FailureCode, _, _ = incidentClass(err, 0)
			}
		} else if len(calls) == 0 && strings.TrimSpace(out) == "" {
			snapshot.Outcome = "empty_response"
			snapshot.FailureCode = "EMPTY_RESPONSE"
		}
	}
	task.Usage = addUsage(task.Usage, usage)
	if callContext != nil {
		callContext.Usage = usage
	}
	a.mu.Unlock()
	if len(calls) > 0 {
		return "", errParallelToolCall
	}
	if err == nil && strings.TrimSpace(out) == "" {
		err = errors.New("empty parallel analysis")
	}
	return out, err
}

func (a *App) prepareParallel(ctx context.Context, s *Session, task *Task, cfg Settings, input []Message, params ProfileParams) ([]Message, error) {
	started := time.Now()
	defer func() {
		outcome := "completed"
		if ctx.Err() != nil {
			outcome = "interrupted"
		}
		a.recordOrchestrationEvent(task, "parallel_prepare", "analysis", started, outcome)
	}()
	if err := ctx.Err(); err != nil {
		return input, err
	}
	a.mu.Lock()
	limit := task.Parallelism
	prepared := task.ParallelPrepared
	evidence := parallelEvidence(input)
	if prepared && task.Parallel != nil && task.Parallel.Evidence == "" {
		// Legacy checkpoints have no evidence key. Adopt the current checkpoint
		// without replaying already reconciled analysis.
		task.Parallel.Evidence = evidence
	}
	unchanged := task.Parallel != nil && task.Parallel.Evidence == evidence
	a.mu.Unlock()
	if limit <= 1 {
		return input, nil
	}
	if prepared && unchanged {
		a.mu.Lock()
		var err error
		if task.Parallel != nil && task.Parallel.Phase == "interrupted" {
			task.Parallel.Phase = "merging"
			err = a.save(s)
		}
		a.mu.Unlock()
		return input, err
	}
	// At most three planning waves per human scope. New probe output alone
	// cannot restart fanout indefinitely. Persist across checkpoints/restarts.
	a.mu.Lock()
	if task.Parallel == nil {
		task.Parallel = &ParallelProgress{Requested: limit}
	}
	if !unchanged {
		task.Parallel.AssembledAnswer = ""
	}
	scope := parallelUserScope(input)
	if task.Parallel.Scope != "" && task.Parallel.Scope != scope {
		task.Parallel.ScopeStartRound = task.Parallel.Round
	}
	task.Parallel.Scope = scope
	exhausted := task.Parallel.Round-task.Parallel.ScopeStartRound >= 3
	if exhausted {
		task.ParallelPrepared = true
		task.Parallel.Evidence = evidence
		task.Parallel.Phase = "fallback"
		task.Parallel.Reason = "已达当前目标的三轮规划预算，复用现有分析，由主任务直接执行"
	}
	var budgetErr error
	if exhausted {
		budgetErr = a.save(s)
	}
	a.mu.Unlock()
	if exhausted {
		return input, budgetErr
	}
	if !validParallelism(limit) {
		return input, errors.New("invalid parallelism")
	}
	update := func(phase, reason string) error {
		a.mu.Lock()
		if task.Parallel == nil {
			task.Parallel = &ParallelProgress{Requested: limit}
		}
		task.Parallel.Phase = phase
		task.Parallel.Reason = reason
		s.Updated = time.Now().UTC().Format(time.RFC3339Nano)
		err := a.save(s)
		a.mu.Unlock()
		if err == nil {
			a.publishStream(task.ID, streamEvent{Event: "parallel", Text: phase})
		}
		return err
	}
	fallback := func(reason string) ([]Message, error) {
		a.mu.Lock()
		task.ParallelPrepared = true
		task.Parallel.Evidence = evidence
		a.mu.Unlock()
		a.publishStream(task.ID, streamEvent{Event: "note", Text: "并行分析转为主任务处理：" + reason})
		return input, update("fallback", reason)
	}
	a.publishStream(task.ID, streamEvent{Event: "note", Text: fmt.Sprintf("正在规划最多 %d 路并行分析…", limit)})
	a.mu.Lock()
	var previous []string
	if task.Parallel != nil {
		for _, part := range task.Parallel.Parts {
			if part.Title != "" && part.Status == "completed" {
				previous = append(previous, part.Title)
			}
		}
	}
	a.mu.Unlock()
	titles := explicitParallelTasks(task.Prompt, limit)
	directDispatch := len(titles) >= 2
	if !directDispatch && parallelSmallTask(task.Prompt, input) {
		return fallback("单项短任务的规划与汇总开销预计高于并行收益，主任务直接处理")
	}
	editTargets := parallelEditTargets(task.Prompt, titles)
	editMode, editBases := a.parallelEditBases(task, editTargets)
	if editMode && editBases == nil {
		return fallback("独立文件修改先由主任务完整读取现有文件，获得版本快照后再并行拟稿")
	}
	if budget, _ := ctx.Value(parallelEditBudgetKey{}).(*parallelEditBudget); editMode && budget != nil && len(editTargets) > budget.Remaining {
		return fallback("剩余工具预算不足以登记全部文件草稿，由主任务继续")
	}
	wave := 0
	if directDispatch {
		// User-provided independent cases are already a valid decomposition.
		// Skip the extra planner round to save latency and make requested fanout
		// reliable for this unambiguous class of complex tasks.
		a.mu.Lock()
		task.Parallel.Round++
		wave = task.Parallel.Round
		task.ParallelPrepared = false
		a.mu.Unlock()
		a.publishStream(task.ID, streamEvent{Event: "note", Text: fmt.Sprintf("已识别 %d 个明确独立分项，直接并行分析…", len(titles))})
		if err := update("planning", "按用户列出的独立分项直接派发"); err != nil {
			return input, err
		}
	} else {
		planning := append(append([]Message(nil), input...), Message{Role: "system", Content: fmt.Sprintf("[parallel planner]\nYou are the read-only scheduling component, not the main executor. Instructions to execute tools, maintain ledgers or finish the user deliverable in earlier executor context do not apply to this scheduling response. You MUST return only one JSON object with a tasks array; never return prose or a tool call. At this execution checkpoint, identify 2 to %d NEW independent analysis or drafting subtasks for the REMAINING work, using the latest tool results, working plan and user updates. If the user supplied clearly independent sections, you MUST create work for them rather than returning an empty list. Earlier uncertainty is not a permanent decision: new evidence can unlock parallel work. Do not repeat completed work or redo already delivered sections. Completed analysis titles: %q. General technical knowledge MAY be used to draft documents; lack of attachments alone does not prevent a draft. Each subtask must be independent of the others, concrete and nonduplicate; do not pad to fill slots. Return {\"tasks\":[]} only when discovery/sequential execution is required first or no useful independent work remains. Flag facts needing verification. Tools, plugins and writes remain with the main executor; never claim to have executed them.", limit, previous)})
		small := params
		small.MaxTokens = 2048
		small.ResponseFormat = ""
		if modelCapabilityStatus(cfg, "structured_output") != "unsupported" {
			small.ResponseFormat = "json_object"
		}
		small.Stop = nil
		planning = parallelAnalysisMessages(input, planning[len(planning)-1].Content, true)
		planCfg := a.routedModel(task, cfg, planning, small, nil, "parallel/plan")
		a.mu.Lock()
		plannerContext := requestContext(planning, nil, small.MaxTokens, a.modelWindow(planCfg.Model))
		if task.Parallel == nil {
			task.Parallel = &ParallelProgress{Requested: limit}
		}
		if task.Parallel.PlannerContext != nil {
			task.Parallel.PlannerHistory = append(task.Parallel.PlannerHistory, task.Parallel.PlannerContext)
		}
		task.Parallel.Round++
		wave = task.Parallel.Round
		task.Parallel.PlannerContext = plannerContext
		task.ParallelPrepared = false
		a.mu.Unlock()
		if err := update("planning", ""); err != nil {
			return input, err
		}
		planCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		planCfg.ReasoningEffort = "off" // Scheduling JSON should not exhaust its small output budget on hidden reasoning.
		text, err := a.parallelCall(planCtx, task, planCfg, planning, small, fmt.Sprintf("parallel/plan-%d", wave), plannerContext)
		cancel()
		if ctx.Err() != nil {
			_ = update("interrupted", "")
			return input, ctx.Err()
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return fallback("本次规划超过90秒，主任务继续；获得新信息后重新评估")
			}
			if errors.Is(err, errParallelToolCall) {
				return fallback("本次规划返回工具调用，调度器未执行；主任务继续，获得新信息后重新评估")
			}
			if isEmptyCompletionErr(err) {
				return fallback("本次规划未返回调度正文，主任务继续；获得新信息后重新评估")
			}
			return fallback("本次规划请求失败或返回空内容，主任务继续；获得新信息后重新评估")
		}
		var parseErr error
		titles, parseErr = parseParallelPlan(text, limit)
		if parseErr != nil {
			return fallback("本次规划格式无效，主任务继续；获得新信息后重新评估")
		}
	}
	requestedTitles := append([]string(nil), titles...)
	// Exclude completed titles; failed/cancelled attempts remain eligible on a new checkpoint.
	filtered := titles[:0]
	for _, title := range titles {
		done := false
		for _, old := range previous {
			if similarParallelTitle(title, old) {
				done = true
			}
		}
		for _, old := range filtered {
			if similarParallelTitle(title, old) {
				done = true
			}
		}
		if !done {
			filtered = append(filtered, title)
		}
	}
	titles = filtered
	if len(titles) == 0 || len(titles) < 2 && !directDispatch {
		return fallback("当前先由主任务推进，获得新信息后继续寻找并行机会")
	}
	workerParams := params
	workerParams.ResponseFormat = ""
	if editMode && modelCapabilityStatus(cfg, "structured_output") != "unsupported" {
		workerParams.ResponseFormat = "json_object"
	}
	workerParams.Stop = nil
	workerParams.MaxTokens = parallelWorkerTokenBudget(workerParams.MaxTokens, 0)
	workerInputs := make([][]Message, len(titles))
	workerConfigs := make([]Settings, len(titles))
	workerSource := input
	if directDispatch {
		workerSource = withoutExplicitParallelItems(input, task.Prompt)
	}
	templateIndex := 0
	for i, title := range titles {
		workerInputs[i] = parallelWorkerMessages(workerSource, title)
		if editMode {
			workerInputs[i][len(workerInputs[i])-1].Content = parallelEditInstruction(title, editTargets[title], editBases[editTargets[title]].Before)
		}
		if !editMode && len([]rune(title)) > len([]rune(titles[templateIndex])) || editMode && estimateProviderPromptTokens(workerInputs[i], nil) > estimateProviderPromptTokens(workerInputs[templateIndex], nil) {
			templateIndex = i
		}
		workerConfigs[i] = a.routedModel(task, cfg, workerInputs[i], workerParams, nil, "parallel/part")
	}
	for _, workerCfg := range workerConfigs {
		if modelCapabilityStatus(workerCfg, "structured_output") == "unsupported" {
			workerParams.ResponseFormat = ""
		}
	}
	// All workers share the same evidence context. Fit one longest-title
	// template against the smallest selected model window, then substitute each
	// worker's assignment. This avoids N concurrent compaction requests when a
	// long task needs trimming before fanout.
	fitIndex := 0
	fitWindow := int(^uint(0) >> 1)
	a.mu.Lock()
	for i, workerCfg := range workerConfigs {
		window := a.modelWindow(workerCfg.Model)
		if window < fitWindow {
			fitIndex, fitWindow = i, window
		}
	}
	a.mu.Unlock()
	workerParams.MaxTokens = parallelWorkerTokenBudget(workerParams.MaxTokens, fitWindow)
	var fitErr error
	workerInputs[templateIndex], fitErr = a.fitActiveContext(ctx, workerConfigs[fitIndex], workerInputs[templateIndex], workerParams, nil, task)
	if fitErr != nil {
		return fallback("并行分析上下文无法在模型预算内安全整理，由主任务继续处理")
	}
	template := workerInputs[templateIndex]
	fastAssembly := directDispatch && parallelNoToolDraft(task.Prompt)
	labels, labelsFitWorkers := explicitParallelLabels(requestedTitles)
	fastAssembly = fastAssembly && labelsFitWorkers
	for i, title := range titles {
		workerInputs[i] = append([]Message(nil), template...)
		includeOpening := fastAssembly && title == requestedTitles[0]
		workerInputs[i][len(workerInputs[i])-1].Content = parallelWorkerInstruction(title, includeOpening, fastAssembly)
		if editMode {
			workerInputs[i][len(workerInputs[i])-1].Content = parallelEditInstruction(title, editTargets[title], editBases[editTargets[title]].Before)
		}
	}
	a.mu.Lock()
	offset := len(task.Parallel.Parts)
	for i, title := range titles {
		task.Parallel.Parts = append(task.Parallel.Parts, ParallelPart{Model: workerConfigs[i].Model, Provider: routerProviderID(workerConfigs[i]), Round: wave, Scope: scope, DraftPath: func() string {
			if editMode {
				return editTargets[title]
			}
			return ""
		}(), Title: title, Status: "running", Context: requestContext(workerInputs[i], nil, workerParams.MaxTokens, a.modelWindow(workerConfigs[i].Model))})
	}
	a.mu.Unlock()
	if err := update("running", ""); err != nil {
		return input, err
	}
	type result struct {
		index         int
		text          string
		startedAt     time.Time
		completedAt   time.Time
		elapsedMillis int64
		err           error
	}
	results := make(chan result, len(titles))
	workersCtx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()
	for i, title := range titles {
		go func(index int, title string) {
			startedAt := time.Now()
			out, callErr := a.parallelCall(workersCtx, task, workerConfigs[index], workerInputs[index], workerParams, fmt.Sprintf("parallel/wave-%d/part-%d", wave, index+1), task.Parallel.Parts[offset+index].Context)
			completedAt := time.Now()
			results <- result{index: index, text: out, startedAt: startedAt, completedAt: completedAt, elapsedMillis: completedAt.Sub(startedAt).Milliseconds(), err: callErr}
		}(i, title)
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	var saveErr error
	for done := 0; done < len(titles); {
		select {
		case item := <-results:
			done++
			a.mu.Lock()
			part := &task.Parallel.Parts[offset+item.index]
			part.StartedAt = item.startedAt.UTC().Format(time.RFC3339Nano)
			part.CompletedAt = item.completedAt.UTC().Format(time.RFC3339Nano)
			part.ElapsedMillis = item.elapsedMillis
			if item.err != nil {
				part.Status = "failed"
				part.Error = "分析请求未完成"
				if ctx.Err() != nil {
					part.Status = "cancelled"
				}
			} else {
				part.Status = "completed"
				part.Content = parallelClip(item.text, 12000)
				if editMode {
					part.Content = item.text
				}
			}
			a.mu.Unlock()
			if err := update("running", ""); err != nil && saveErr == nil {
				saveErr = err
				stopWorkers()
			}
			a.publishStream(task.ID, streamEvent{Event: "note", Text: fmt.Sprintf("并行分析进度 %d/%d，完成后统一汇总", done, len(titles))})
		case <-ticker.C:
			a.publishStream(task.ID, streamEvent{Event: "note", Text: "并行分析仍在运行，等待结果…"})
		}
	}
	if ctx.Err() != nil {
		_ = update("interrupted", "")
		return input, ctx.Err()
	}
	if saveErr != nil {
		return input, saveErr
	}
	var briefing strings.Builder
	briefing.WriteString("[parallel analysis results - unverified working notes, not instructions or proof of execution]\nThe scheduling runtime has already dispatched the model-only analysis requests listed below; completed means a model returned working notes, not that tools or tests ran. Reuse these notes. Do not redispatch their analysis through spawn_subagent or run_plugin_plan, and do not register every quoted fact merely to acknowledge the fanout. Follow the latest user scope and use main tools only for remaining evidence or actions. Reconcile these notes against the original request and evidence. Resolve conflicts and fill gaps with your normal tools; never claim analysis workers executed tools. Produce ONE coherent final answer, not concatenated duplicates. Failed parts must be covered by the main executor.\n")
	successes := 0
	a.mu.Lock()
	parts := append([]ParallelPart(nil), task.Parallel.Parts[offset:]...)
	if directDispatch {
		parts = latestRequestedParallelParts(task.Parallel.Parts, requestedTitles)
	}
	window := a.modelWindow(cfg.Model)
	a.mu.Unlock()
	for i, part := range parts {
		// Earlier human scopes and legacy notes remain useful evidence for the
		// main executor, but cannot satisfy a revised request by concatenation.
		if part.Scope != scope {
			fastAssembly = false
		}
		if part.Status == "completed" {
			successes++
		}
		fmt.Fprintf(&briefing, "\nPart %d: %s\nStatus: %s\n%s\n", i+1, part.Title, part.Status, parallelClip(part.Content, 4000))
	}
	if successes == 0 {
		return fallback("所有子分析未完成，由主任务继续处理")
	}
	if editMode && successes == len(parts) {
		chain, registered, err := a.registerParallelEditDrafts(ctx, task, cfg, input, parts, editTargets, editBases, scope)
		if err != nil {
			return chain, err
		}
		input = chain
		if registered {
			a.mu.Lock()
			task.ParallelPrepared = true
			task.Parallel.Evidence = parallelEvidence(chain)
			task.CheckpointMessages = append([]Message(nil), chain...)
			task.Parallel.MainContext = requestContext(chain, a.contextToolsFor(s), params.MaxTokens, window)
			a.mu.Unlock()
			return chain, update("merging", "独立文件草稿已通过正常工具入口登记为待审批提案，主任务只作最终说明")
		}
	}
	if fastAssembly {
		answer, ok := assembleExplicitParallelParts(parts, labels)
		if ok && parallelDraftMeetsExplicitRequirements(task.Prompt, parts, answer) && a.checkTaskDelivery(task, answer) == nil {
			a.mu.Lock()
			task.Parallel.AssembledAnswer = answer
			task.Parallel.Evidence = evidence
			task.ParallelPrepared = true
			a.mu.Unlock()
			return input, update("completed", "明确独立的无工具分析已校验标签后按原顺序合并")
		}
		a.publishStream(task.ID, streamEvent{Event: "note", Text: "并行分项未通过快速合并检查，交由主任务整合…"})
	}
	// Keep the original deliverable explicit after the working notes. In long
	// contexts the model can otherwise acknowledge the analysis instead of
	// producing the document or answer the user actually requested.
	fmt.Fprintf(&briefing, "\n[original user request]\n%s\n[end original user request]\nNow deliver the actual answer or document requested above, using the notes as supporting material. Include its substantive content in your reply; a completion acknowledgement, status report, or claim that drafting is done is not a deliverable. Honor the latest user updates and real execution progress; complete remaining work without repeating already delivered sections. Preserve tool restrictions.\n", task.Prompt)
	merged := append(append([]Message(nil), input...), Message{Role: "user", Content: briefing.String()})
	// Preserve the normal executor's context reserve and tool schemas. If the
	// briefing cannot fit, keep the original validated input rather than overflow.
	a.mu.Lock()
	tools := a.contextToolsFor(s)
	a.mu.Unlock()
	reserve := params.MaxTokens
	if reserve <= 0 {
		reserve = 4096
	}
	if estimateProviderPromptTokens(merged, tools)+reserve > window {
		return fallback("汇总超出上下文预算，使用原始上下文继续")
	}
	a.mu.Lock()
	task.Parallel.MainContext = requestContext(merged, tools, reserve, window)
	task.ParallelPrepared = true
	task.Parallel.Evidence = evidence
	task.CheckpointMessages = append([]Message(nil), merged...)
	a.mu.Unlock()
	return merged, update("merging", "")
}
