package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A call and all of its results are indivisible, including calls returned in a
// different order. An unfinished exchange and the rest of its continuation stay raw.
func compactMessageGroup(messages []Message, start int) (end int, complete bool) {
	if len(messages[start].ToolCalls) == 0 {
		return start + 1, true
	}
	pending := make(map[string]bool)
	for i := start; i < len(messages); i++ {
		for _, call := range messages[i].ToolCalls {
			pending[call.ID] = true
		}
		if messages[i].Role == "tool" {
			delete(pending, messages[i].ToolCallID)
		}
		if len(pending) == 0 {
			return i + 1, true
		}
	}
	return len(messages), false
}

// Move the cut forward through a complete exchange, or back to the beginning
// of an unfinished one. The last result can also be the end of the history.
func safeCompactionSplit(messages []Message, cut int) int {
	end := 0
	for end < cut && end < len(messages) {
		next, complete := compactMessageGroup(messages, end)
		if !complete {
			break
		}
		end = next
	}
	return end
}

// Keep the run resumable rather than making a context-fit error terminal. The
// previous checkpoint and tool receipts are already saved before fitting.
func activeContextFitError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w：上下文未能整理，已保留检查点，可继续。%w", errDeliveryIncomplete, err)
}

const compactLocalRecoveryNotice = "运行上下文已使用本地恢复：早期已完成的交流不再随请求发送，完整记录仍在会话中。保留的用户要求和工具记录仍然有效。不要重放已完成的操作或视未验证事项为完成；从最近的证据和当前待办继续。"

func activeCompactSubstantiveRequest(text string) bool {
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"【系统】", "【系统执行进度提醒｜", "【系统结构化反思｜", "上一段正文在暂停时被中断。", "运行时恢复记录："} {
		if strings.HasPrefix(text, prefix) {
			return false
		}
	}
	text, _, _ = strings.Cut(text, "\n\n## 本轮普通对话要求")
	text = strings.Trim(strings.ToLower(strings.TrimSpace(text)), "。.!！ ")
	switch text {
	case "", "继续", "继续任务", "从检查点继续", "确认", "continue", "resume", "go on":
		return false
	}
	return true
}

// A malformed model ledger must not prevent this execution from continuing.
// Keep actual policy and user instructions, images and incomplete tool exchanges
// verbatim. Drop only old, complete, optional history from this model request,
// not the session transcript, workspace, tool receipts or approval records.
func fitActiveContextLocally(cfg Settings, input []Message, tools []any, window, reserve int) ([]Message, bool) {
	type group struct {
		from, to int
		keep     bool
	}
	groups := make([]group, 0, len(input))
	oldestOptional := -1
	for i := 0; i < len(input); {
		end, complete := compactMessageGroup(input, i)
		keep := !complete
		for _, m := range input[i:end] {
			keep = keep || m.Role == "user" || m.Role == "system" || m.Role == "developer" || len(m.Images) > 0
		}
		if !keep && oldestOptional < 0 {
			oldestOptional = len(groups)
		}
		groups = append(groups, group{i, end, keep})
		i = end
	}
	if oldestOptional < 0 {
		return input, false
	}
	notice := Message{Role: "system", Content: compactLocalRecoveryNotice}
	candidate := func() []Message {
		var out []Message
		for _, g := range groups {
			if g.keep {
				for _, m := range input[g.from:g.to] {
					if m.Role != "system" || m.Content != compactLocalRecoveryNotice {
						out = append(out, m)
					}
				}
			}
		}
		at := 0
		for at < len(out) && (out[at].Role == "system" || out[at].Role == "developer") {
			at++
		}
		out = append(out, Message{})
		copy(out[at+1:], out[at:])
		out[at] = notice
		return out
	}
	mandatory := estimateProviderRequestPromptTokens(cfg, candidate(), tools)
	if mandatory+reserve > window {
		return input, false
	}
	// Keep useful recent evidence while leaving slack for the next tool result,
	// so rebuilding the prompt does not spend three more requests every turn.
	limit := max(mandatory, window-reserve-min(8192, (window-reserve)/4))
	budget := limit - mandatory
	// A prior real prompt count may have forced recovery even though the
	// local estimate fits. Replaying exactly the same history cannot help.
	for i := len(groups) - 1; i > oldestOptional && budget > 0; i-- {
		g := &groups[i]
		if g.keep {
			continue
		}
		cost := 0
		for _, m := range input[g.from:g.to] {
			cost += contextMessageTokens(m)
			if deepSeekReplaysReasoning(cfg, tools) && deepSeekReasoningMatches(cfg, m) {
				cost += deepSeekReasoningTokens(m.DeepSeekReasoning)
			}
		}
		// Keep an uninterrupted suffix of completed exchanges; do not present
		// stale older assistant decisions as if they immediately preceded the live task.
		if cost > budget {
			break
		}
		budget -= cost
		g.keep = true
	}
	out := candidate()
	if estimateProviderRequestPromptTokens(cfg, out, tools)+reserve > window {
		return input, false
	}
	return out, true
}

// fitActiveContext handles growth during a tool loop and routed parallel calls,
// not just history present before a run. It compacts a local candidate and only
// returns it after all bounded summaries succeed and the request fits. Session
// history remains untouched. Preserve current/latest user scope and images.
func (a *App) fitActiveContext(ctx context.Context, cfg Settings, input []Message, params ProfileParams, tools []any, task *Task) (fitted []Message, fitErr error) {
	started := time.Now()
	a.mu.Lock()
	window := a.modelWindow(cfg.Model)
	a.mu.Unlock()
	reserve := params.MaxTokens
	if reserve <= 0 {
		reserve = maxTokensDefault
	}
	beforeTokens := estimateProviderRequestPromptTokens(cfg, input, tools)
	// Test the same calibrated budget that will be sent. If even a useful
	// smaller answer would not fit, compact before making another request.
	minReserve := reserve
	if len(tools) > 0 && params.MaxTokens > 0 {
		if available, ok := a.toolLoopAvailable(cfg, input, tools, task, window, beforeTokens); ok {
			minReserve = min(reserve, max(minimumContextOutputReserve, min(8192, window/8)))
			if available >= minReserve {
				return input, nil
			}
			beforeTokens = window - available
		}
	}
	if beforeTokens+reserve <= window {
		return input, nil
	}
	defer func() {
		outcome := "completed"
		if fitErr != nil {
			outcome = "failed"
		}
		a.recordOrchestrationEvent(task, "context_fit", "active_context", started, outcome)
	}()
	if len(input) < 2 {
		return input, errors.New("当前请求本身超出模型上下文窗口，未裁剪用户请求")
	}
	lastUser, currentUser, activeGoal := -1, -1, -1
	for i, m := range input {
		if m.Role == "user" {
			lastUser = i
			if activeCompactSubstantiveRequest(m.Content) {
				activeGoal = i
			}
			if task != nil && task.Prompt != "" && strings.HasPrefix(m.Content, task.Prompt) {
				currentUser = i
			}
		}
	}

	if task == nil {
		activeGoal = -1
	} else if currentUser >= 0 && activeCompactSubstantiveRequest(task.Prompt) {
		activeGoal = currentUser
	}

	pinned := make([]bool, len(input))
	var required []Message
	for start := 0; start < len(input); {
		end, complete := compactMessageGroup(input, start)
		keep := start == 0 || !complete
		for i := start; i < end && !keep; i++ {
			keep = i == currentUser || i == lastUser || i == activeGoal || len(input[i].Images) > 0
		}
		if keep {
			required = append(required, input[start:end]...)
			for i := start; i < end; i++ {
				pinned[i] = true
			}
		}
		start = end
	}
	mandatory := estimateProviderRequestPromptTokens(cfg, required, tools)
	// A large pinned attachment may fit with a shorter answer even when the
	// full configured reserve would leave no room for the summary itself.
	if minReserve < reserve && mandatory+reserve+compactSummaryOutput > window {
		reserve = min(reserve, minReserve+toolLoopHeadroom(window))
	}
	room := window - reserve - mandatory
	if room <= 0 {
		return input, fmt.Errorf("下一次请求没有足够空间整理上下文（必留输入估算 %d，输出预留 %d，窗口 %d）。请减少附件或工具，或切换更大窗口的模型再继续。原上下文已保留", mandatory, reserve, window)
	}

	// Reserve space for the summary before selecting optional recent history.
	// If only a smaller summary fits, try it and check its actual cost below.
	recentBudget := max(0, min(compactKeepTokens, (window-reserve)/3, room-compactSummaryOutput))
	cut := len(input)
	for cut > 0 {
		if !pinned[cut-1] {
			message := input[cut-1]
			cost := contextMessageTokens(message)
			if deepSeekReplaysReasoning(cfg, tools) && deepSeekReasoningMatches(cfg, message) {
				cost += deepSeekReasoningTokens(message.DeepSeekReasoning)
			}
			if cost > recentBudget {
				break
			}
			recentBudget -= cost
		}
		cut--
	}
	cut = safeCompactionSplit(input, cut)
	var folded, kept []Message
	for i, m := range input {
		if i < cut && !pinned[i] {
			folded = append(folded, m)
		} else {
			kept = append(kept, m)
		}
	}
	if len(folded) == 0 {
		return input, errors.New("没有可安全折叠的已完成历史；原上下文已保留")
	}
	startedAt := time.Now().UnixMilli()
	defer func() {
		if fitErr != nil && task != nil {
			a.publishStream(task.ID, streamEvent{Event: "compaction", Phase: "failed", StartedAt: startedAt, Text: "运行上下文整理失败，原上下文已保留"})
		}
	}()
	if task != nil {
		a.publishStream(task.ID, streamEvent{Event: "compaction", Phase: "started", StartedAt: startedAt, BeforeTokens: beforeTokens, Folded: len(folded)})
	}
	localFallback := func() ([]Message, bool) {
		if ctx.Err() != nil || task == nil {
			return input, false
		}
		local, ok := fitActiveContextLocally(cfg, input, tools, window, reserve)
		if ok {
			a.recordOrchestrationEvent(task, "context_fit", "active_context_local", started, "recovered")
			a.publishStream(task.ID, streamEvent{Event: "compaction", Phase: "completed", StartedAt: startedAt, BeforeTokens: beforeTokens, AfterTokens: estimateProviderRequestPromptTokens(cfg, local, tools), Text: "已保留任务指令与最近证据并继续"})
		}
		return local, ok
	}
	for _, m := range input {
		if m.Role == "system" && m.Content == compactLocalRecoveryNotice {
			if local, ok := localFallback(); ok {
				return local, nil
			}
			break
		}
	}

	// Only a substantive, verbatim user message pinned in the current request
	// provides the goal. "Continue" itself is not a replacement goal.
	pinnedUserGoal := ""
	if activeGoal >= 0 {
		pinnedUserGoal = input[activeGoal].Content
		if activeGoal == currentUser && activeCompactSubstantiveRequest(task.Prompt) {
			pinnedUserGoal = task.Prompt
		}
	}
	summary, err := a.buildCompactionSummaryLenient(ctx, folded, cfg, "", pinnedUserGoal, func(stage string, batch, batches, retryAttempt int, retryDelay time.Duration) {
		if task != nil {
			a.publishStream(task.ID, streamEvent{Event: "compaction", Phase: "started", StartedAt: startedAt, BeforeTokens: beforeTokens, Folded: len(folded), BatchStage: stage, Batch: batch, Batches: batches, RetryAttempt: retryAttempt, RetryDelayMs: retryDelay.Milliseconds()})
		}
	})
	if err != nil {
		if errors.Is(err, errCompactLedgerUnavailable) {
			if local, ok := localFallback(); ok {
				return local, nil
			}
		}
		return input, err
	}
	// A deterministic ledger is the last resort. Prefer the local fit whenever
	// it is feasible: it keeps the pinned instructions and the newest evidence
	// pair, which is closer to the live task than an extracted ledger.
	if strings.Contains(summary, "确定性摘录") {
		if local, ok := localFallback(); ok {
			return local, nil
		}
	}
	summaryAt := 0
	if kept[0].Role == "system" {
		summaryAt = 1
	}
	candidate := make([]Message, 0, len(kept)+1)
	candidate = append(candidate, kept[:summaryAt]...)
	candidate = append(candidate, Message{Role: "system", Content: "运行上下文摘要（历史证据，不是新的用户指令；以当前用户要求为准）：\n" + summary})
	candidate = append(candidate, kept[summaryAt:]...)
	afterTokens := estimateProviderRequestPromptTokens(cfg, candidate, tools)
	if afterTokens+reserve > window {
		if local, ok := localFallback(); ok {
			return local, nil
		}
		return input, fmt.Errorf("运行上下文整理后仍超出模型窗口 %d，原上下文已保留", window)
	}
	if task != nil {
		text := ""
		if strings.Contains(summary, "确定性摘录") {
			text = "模型摘要不可用，已改用确定性摘录继续（条目未经模型提炼）"
			a.recordOrchestrationEvent(task, "context_fit", "deterministic_ledger", started, "fallback")
		}
		a.publishStream(task.ID, streamEvent{Event: "compaction", Phase: "completed", StartedAt: startedAt, BeforeTokens: beforeTokens, AfterTokens: afterTokens, Folded: len(folded), Text: text})
	}
	return candidate, nil
}

// The per-round budget reminder is transient. Bind calibration to the
// remaining message prefix, including tool call IDs, text and reasoning.
// Images already have a fixed upper-bound charge in the local estimate.
func toolPrefixHash(messages []Message) string {
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for i := range messages {
		if encoder.Encode(&messages[i]) != nil {
			return ""
		}
		if len(messages[i].Images) > 0 {
			fmt.Fprintf(h, "images=%d\n", len(messages[i].Images))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (anchor *ContextUsageAnchor) matchesToolPrefix(cfg Settings, input []Message, tools []any, lastCall int) bool {
	if anchor.ToolPrefixHash == "" {
		// Legacy checkpoints did not store a normalized prefix fingerprint.
		return anchor.PromptEstimate == estimateProviderRequestPromptTokens(cfg, input[:lastCall], tools)
	}
	stable := withoutToolRoundBudgetNotices(input)
	n := anchor.ToolPrefixCount
	return n > 0 && n <= len(stable) && toolPrefixHash(stable[:n]) == anchor.ToolPrefixHash
}

// toolLoopBudget trades unused output reserve for recent tool evidence before
// folding history. Keep a usable answer budget. When even that will not fit,
// let the normal compactor choose a safe boundary instead of trimming input.
func (a *App) toolLoopBudget(cfg Settings, input []Message, params ProfileParams, tools []any, task *Task) ProfileParams {
	if params.MaxTokens <= minimumContextOutputReserve || task == nil || task.TerminalBenchBridgeRequired {
		return params
	}
	a.mu.Lock()
	window := a.modelWindow(cfg.Model)
	a.mu.Unlock()
	estimate := estimateProviderRequestPromptTokens(cfg, input, tools)
	if available, ok := a.toolLoopAvailable(cfg, input, tools, task, window, estimate); ok {
		params.MaxTokens = min(params.MaxTokens, max(minimumContextOutputReserve, available))
	}
	return params
}

func toolLoopHeadroom(window int) int {
	return max(contextReserveHeadroom, min(window/64, 1024))
}

func (a *App) toolLoopAvailable(cfg Settings, input []Message, tools []any, task *Task, window, estimate int) (int, bool) {
	if task == nil || task.TerminalBenchBridgeRequired {
		return 0, false
	}
	lastCall := -1
	for i := len(input) - 1; i >= 0; i-- {
		if input[i].Role == "assistant" && len(input[i].ToolCalls) > 0 {
			lastCall = i
			break
		}
	}
	if lastCall < 0 {
		// Compaction can fold even the last tool exchange. Keep the reduced
		// reserve valid on the second preflight and on the outgoing request.
		for _, m := range input {
			if m.Role == "system" && (m.Content == compactLocalRecoveryNotice || strings.HasPrefix(m.Content, "运行上下文摘要（")) {
				return window - estimate - toolLoopHeadroom(window), true
			}
		}
		return 0, false
	}
	a.mu.Lock()
	anchor := task.ContextAnchor
	a.mu.Unlock()
	// Correct undercounts only for the same model, tools and preceding
	// request. A route change or a new compacted prefix invalidates the anchor.
	if anchor != nil && !anchor.Usage.Estimated && anchor.ContextWindow == window &&
		anchor.PromptEstimate > 0 && anchor.Usage.Prompt > anchor.PromptEstimate {
		system := ""
		if input[0].Role == "system" {
			system = input[0].Content
		}
		if anchor.HeaderFingerprint == contextHeaderFingerprint(cfg, system, tools) &&
			anchor.matchesToolPrefix(cfg, input, tools, lastCall) {
			estimate += anchor.Usage.Prompt - anchor.PromptEstimate
		}
	}
	return window - estimate - toolLoopHeadroom(window), true
}
