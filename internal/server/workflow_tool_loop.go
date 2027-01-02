package server

import (
	"aide/internal/modelcaps"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
)

const (
	terminalBenchPlanUpdateNudgeAfter = 3
	terminalBenchPlanUpdatePauseAfter = 5
	terminalBenchReadFileNudgeAfter   = 8
)

const terminalBenchToolRepeatWindow = 32

const toolRoundBudgetNoticePrefix = "【AIDE 轮次预算】"

func toolRoundBudgetLimit(rounds int) int {
	if rounds > 0 {
		return rounds
	}
	return 60
}

// toolRoundBudgetNotice reports the number of model requests still available
// in this execution segment, including the current request. Tool calls within
// one response do not each consume a model round.
func toolRoundBudgetNotice(round, maxRounds int) string {
	if maxRounds <= 0 || round < 0 || round >= maxRounds {
		return ""
	}
	remaining := maxRounds - round
	if round != 0 && remaining != 16 && remaining != 4 && remaining != 1 {
		return ""
	}
	notice := fmt.Sprintf("%s本次请求包含在剩余 %d 轮内。请按已有工具回执推进必要操作和核验，避免重复探测。", toolRoundBudgetNoticePrefix, remaining)
	if remaining == 1 {
		return notice + "这是最后一轮；如已完成，请直接给出有证据的最终答复；仍有未完成事项时请如实说明。"
	}
	return notice
}

// A notice describes one request only. Remove it before building the next
// request so an earlier remaining count cannot be mistaken for the current one.
func withoutToolRoundBudgetNotices(input []Message) []Message {
	for i, message := range input {
		if message.Role != "system" || !strings.HasPrefix(message.Content, toolRoundBudgetNoticePrefix) {
			continue
		}
		out := make([]Message, 0, len(input)-1)
		out = append(out, input[:i]...)
		for _, next := range input[i+1:] {
			if next.Role != "system" || !strings.HasPrefix(next.Content, toolRoundBudgetNoticePrefix) {
				out = append(out, next)
			}
		}
		return out
	}
	return input
}

func hasToolRoundBudgetNotice(input []Message, notice string) bool {
	for _, message := range input {
		if message.Role == "system" && strings.HasPrefix(message.Content, toolRoundBudgetNoticePrefix) {
			return message.Content == notice
		}
	}
	return false
}

// Keep only digests and paths, never file contents, in the bounded window.
type terminalBenchRecentCall struct {
	signature string
	path      string
	digest    string
}

// Track recent successful shell calls and suppressed reads separately from
// lifetime counts for other tool results.
type terminalBenchToolRepeats struct {
	counts          toolRepeatCounts
	recentCalls     []terminalBenchRecentCall
	imageCalls      []string
	lastFailedShell [32]byte
}

func successfulBenchShell(call ToolCall, result string, ok bool) bool {
	return ok && call.Function.Name == "run_shell" && strings.HasPrefix(result, "exit code: 0")
}

func suppressedBenchRead(call ToolCall, result string) bool {
	return call.Function.Name == "read_file" && strings.HasPrefix(result, terminalBenchSuppressedReadPrefix)
}

// The approval explanation describes the action without changing its execution.
// Ignore it when comparing successful shell receipts, while retaining every
// execution parameter and the exact command.
func terminalBenchShellRepeatArguments(args string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(args), &fields) != nil || fields == nil {
		return args
	}
	delete(fields, approvalPurposeField)
	encoded, err := json.Marshal(fields)
	if err != nil {
		return args
	}
	return string(encoded)
}

// Repeating a check against a new verified input is new work. Returning to
// the same content must still count, even after an intervening edit.
func (c *terminalBenchToolRepeats) shellInputs(args string) string {
	var request struct{ Command string }
	if json.Unmarshal([]byte(args), &request) != nil {
		return ""
	}
	var inputs strings.Builder
	for _, p := range terminalBenchReviewPaths(request.Command) {
		for i := len(c.recentCalls) - 1; i >= 0; i-- {
			if write := c.recentCalls[i]; write.path == p {
				inputs.WriteString(p)
				inputs.WriteByte(0)
				inputs.WriteString(write.digest)
				break
			}
		}
	}
	return inputs.String()
}

// Count only successive failures of the same command against the same
// verified inputs. A change of approval wording must not reset the hint.
func (c *terminalBenchToolRepeats) shellFailureStreak(call ToolCall, previous int) int {
	args := terminalBenchShellRepeatArguments(call.Function.Arguments)
	signature := sha256.Sum256([]byte(args + "\x00" + c.shellInputs(args)))
	if signature != c.lastFailedShell {
		c.lastFailedShell = signature
		return 1
	}
	return previous + 1
}

func (c *terminalBenchToolRepeats) observe(call ToolCall, result string, ok bool, lifetime int) int {
	if ok && (call.Function.Name == "run_shell" || call.Function.Name == "write_file") {
		c.imageCalls = nil
	}
	imageSignature := ""
	if ok && call.Function.Name == "view_image" {
		receipt, valid := terminalBenchParseImageReceipt(ToolUse{Tool: "view_image", Args: call.Function.Arguments, Result: result})
		if valid {
			encoded, _ := json.Marshal(receipt)
			digest := sha256.Sum256(encoded)
			imageSignature = string(digest[:])
		}
	}
	c.imageCalls = append(c.imageCalls, imageSignature)
	if len(c.imageCalls) > terminalBenchToolRepeatWindow {
		c.imageCalls = c.imageCalls[1:]
	}
	if imageSignature != "" {
		count := 0
		for _, previous := range c.imageCalls {
			if previous == imageSignature {
				count++
			}
		}
		return count
	}
	if ok && lifetime == 1 && ((call.Function.Name == "run_shell" && strings.HasPrefix(result, "exit code: 0")) ||
		(call.Function.Name == "write_file" && strings.HasPrefix(result, "Harbor file verified "))) {
		c.counts = toolRepeatCounts{bySignature: make(map[string]int)}
	}
	// Every tool call advances the window, including writes and reads. Hash
	// receipts so the bounded window does not retain full tool output.
	var current terminalBenchRecentCall
	if ok && call.Function.Name == "write_file" {
		var request struct{ Path string }
		if json.Unmarshal([]byte(call.Function.Arguments), &request) == nil {
			p, err := benchPath(request.Path)
			digest, verified := strings.CutPrefix(result, "Harbor file verified "+p+" SHA256 ")
			if err == nil && verified && validOutputLimitHash(digest) {
				current.path, current.digest = p, digest
			}
		}
	}
	if successfulBenchShell(call, result, ok) || suppressedBenchRead(call, result) {
		args := call.Function.Arguments
		inputs := ""
		if successfulBenchShell(call, result, ok) {
			args = terminalBenchShellRepeatArguments(args)
			inputs = c.shellInputs(args)
		}
		digest := sha256.Sum256([]byte(call.Function.Name + "\x00" + args + "\x00" + result + "\x00" + inputs))
		current.signature = string(digest[:])
	}
	c.recentCalls = append(c.recentCalls, current)
	if len(c.recentCalls) > terminalBenchToolRepeatWindow {
		c.recentCalls = c.recentCalls[1:]
	}
	if current.signature != "" {
		// A hard lifetime limit still catches persistent reads across progress.
		if suppressedBenchRead(call, result) && lifetime >= 24 {
			return lifetime
		}
		count := 0
		for _, recent := range c.recentCalls {
			if recent.signature == current.signature {
				count++
			}
		}
		return count
	}
	if !ok || call.Function.Name != "read_file" || !strings.HasPrefix(result, "Harbor file ") {
		return lifetime
	}
	// Intervening work must not permit an unbounded reread loop.
	if lifetime >= 24 {
		return lifetime
	}
	if c.counts.bySignature == nil {
		c.counts.bySignature = make(map[string]int)
	}
	return c.counts.observe(call, result)
}

func repeatedToolResultGuidance(toolName, result string, repeats int) string {
	if toolName == "view_image" && strings.Contains(result, `"sourceSHA256"`) && strings.Contains(result, `"renderedSHA256"`) {
		return fmt.Sprintf("[系统提示] 同一图像版本、裁剪和渲染已返回 %d 次。请复用已返回的视觉证据；如确需细节，只查看尚未覆盖的具体区域。回执仅覆盖所列裁剪，不能证明命令获得授权。", repeats)
	}
	if toolName == "read_file" {
		header := result
		if newline := strings.IndexByte(header, '\n'); newline >= 0 {
			header = header[:newline]
		}
		// A suppressed read includes an explanatory sentence with both more=true
		// and more=false. Only the embedded receipt describes the actual range.
		if embedded, ok := strings.CutPrefix(header, terminalBenchSuppressedReadPrefix); ok {
			var found bool
			header, _, found = strings.Cut(embedded, terminalBenchSuppressedReadSeparator)
			if !found {
				header = ""
			}
		}
		if strings.HasPrefix(header, "Harbor file ") && strings.Contains(header, " rangeSHA256=") && strings.HasSuffix(header, " more=true") {
			digestNote := ""
			if strings.Contains(header, "rangeSHA256=") {
				digestNote = " rangeSHA256 只摘要当前片段；相同 snapshotID 表示分段来自同一文件版本。"
			}
			return fmt.Sprintf("[系统提示] 相同 read_file 参数和结果已出现 %d 次。当前回执包含 more=true；下一次必须保持同一路径和范围模式，并把 offset 或 byteOffset 精确设为回执的 nextOffset 或 nextByteOffset，limit 保持不变且字节范围不超过 12 KiB。不要重读旧范围。%s", repeats, digestNote)
		}
		if strings.HasPrefix(header, "Harbor 文件读取不可用") && strings.Contains(header, "up to 32768 bytes") {
			return fmt.Sprintf("[系统提示] 相同 read_file 参数和结果已出现 %d 次；完整读取超过 32 KiB。改用 read_file 的 byteOffset=0、byteLimit=12288 开始分段，并且只在 more=true 时使用回执的 nextByteOffset 继续；若有界读取仍报告文件类型或链接限制，停止并说明阻碍，不要用 shell 或其他通道绕过文件桥接。", repeats)
		}
		return fmt.Sprintf("[系统提示] 相同 read_file 参数和结果已出现 %d 次；复用已有内容。若最新回执是未完成分段，只能按它返回的 nextOffset 或 nextByteOffset 继续；若 more=false，转入任务操作。", repeats)
	}
	return fmt.Sprintf("[系统提示] 相同工具、参数和结果已出现 %d 次；请停止原样重试，复用当前结果，换一种排查方法或说明具体阻碍。", repeats)
}

// terminalBenchPlanUpdateStreak returns the count of consecutive plan-only
// records at the end of the run. Callers must hold a.mu while reading ToolUses.
func terminalBenchPlanUpdateStreak(task *Task) int {
	if task == nil || !task.TerminalBenchBridgeRequired {
		return 0
	}
	count := 0
	for i := len(task.ToolUses) - 1; i >= 0; i-- {
		if task.ToolUses[i].Tool != "update_plan" {
			break
		}
		count++
	}
	return count
}

// terminalBenchReadFileStreak returns the number of distinct files in the
// consecutive read_file records at the end of the run. Bounded chunks of one
// file count once. Distinct inputs can legitimately require many reads.
// Callers must hold a.mu while reading ToolUses.
func terminalBenchReadFileStreak(task *Task) int {
	if task == nil || !task.TerminalBenchBridgeRequired {
		return 0
	}
	seen := make(map[string]struct{})
	count := 0
	for i := len(task.ToolUses) - 1; i >= 0; i-- {
		u := task.ToolUses[i]
		if u.Tool != "read_file" {
			break
		}
		var args struct{ Path string }
		if json.Unmarshal([]byte(u.Args), &args) == nil {
			if name, err := benchPath(args.Path); err == nil {
				if _, exists := seen[name]; !exists {
					seen[name] = struct{}{}
					count++
				}
				continue
			}
		}
		// Malformed or non-canonical evidence still consumes the guard budget.
		count++
	}
	return count
}

const maxProviderRequestRetries = 2
const maxPartialProviderStreamContinuations = 2

const codexNativeToolRetryPrompt = "【系统】上一次响应请求了 AIDE 不支持的 Codex 原生工具，桥接已拒绝该事件。本轮仅使用 AIDE 提供的工具，所有调用继续经过 AIDE 审批。上次未完成的工具调用没有执行，请根据已有回执重新提交完整调用。"

// The bridge rejects native Codex tools. An incomplete response may be
// requested once more with the AIDE tool boundary explicit. No buffered
// calls from the rejected response are dispatched.
func codexNativeToolStreamRejected(err error) bool {
	return errors.Is(err, errIncompleteProviderStream) &&
		strings.Contains(strings.ToLower(err.Error()), "native codex tools are disabled for aide requests")
}

const partialProviderStreamContinuationPrompt = "【系统】上一次模型流式响应因临时上游错误中断；它留下的正文可能不完整。失败响应中的工具调用片段没有执行，也没有对应工具回执。请以现有工具回执和当前文件状态为准，从最后一项已核实进度继续；不要盲目重放已成功的副作用，不要绕过 AIDE 审批。需要继续操作时，重新提交完整、可审查的工具调用；任务完成后再给出结果。"

func retryableProviderFailure(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if codexNativeToolStreamRejected(err) {
		return true
	}
	var providerErr *providerHTTPError
	if errors.As(err, &providerErr) {
		return providerErr.status == http.StatusRequestTimeout || providerErr.status == http.StatusTooManyRequests || providerErr.status >= http.StatusInternalServerError
	}
	_, _, retryable := incidentClass(err, 0)
	return retryable
}

const codexRoutingRecoveryWindow = 45 * time.Minute
const codexRoutingBackoffCap = 5 * time.Minute

// The first six delays precede the capped backoff. This upper bound lets
// the deadline govern recovery even when the upstream fails quickly.
const maxCodexRoutingRetries = 6 + int(codexRoutingRecoveryWindow/codexRoutingBackoffCap)

func codexRoutingFailure(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "codex: workspace routing discovery failed") ||
		strings.Contains(message, "codex: workspace routing discovery timed out")
}

// Routing discovery can fail for several minutes per request. Once observed,
// keep the bounded recovery policy for subsequent transient errors in this
// request chain. Other providers and permanent errors retain the short budget.
func providerRequestRetryDelay(err error, attempt int) (time.Duration, int) {
	return providerRequestRetryDelayWithRouting(err, attempt, codexRoutingFailure(err))
}

func providerRequestRetryDelayWithRouting(err error, attempt int, routing bool) (time.Duration, int) {
	if !retryableProviderFailure(err) {
		return 0, 0
	}
	delays := [...]time.Duration{
		time.Second, 2 * time.Second, 15 * time.Second, 45 * time.Second,
		90 * time.Second, 3 * time.Minute, codexRoutingBackoffCap,
	}
	limit := maxProviderRequestRetries
	if routing {
		limit = maxCodexRoutingRetries
	}
	if codexNativeToolStreamRejected(err) {
		limit = 1
	}
	if attempt < 1 || attempt > limit {
		return 0, limit
	}
	index := attempt - 1
	if index >= len(delays) {
		index = len(delays) - 1
	}
	return delays[index], limit
}

// Only isolated trials reserve prompt tokens up front. Model and budget
// selection are fixed on admission. Estimate outside App.mu for long histories.
func (task *Task) benchPromptReserve(cfg Settings, input []Message, tools []any) int {
	if !task.TerminalBenchBridgeRequired || task.TokenBudget <= 0 {
		return 0
	}
	return estimateProviderRequestPromptTokens(cfg, input, tools)
}

// Each new model call, including a retry, must use the current balance.
// Always charge the actual usage returned by the provider, not this estimate.
func (task *Task) outputBudgetLocked(requested, reserve int) (int, error) {
	if task.TokenBudget <= 0 {
		return requested, nil
	}
	remaining := task.TokenBudget - task.Usage.Total
	if remaining <= reserve {
		return 0, fmt.Errorf("token budget exhausted: used=%d budget=%d estimated_input=%d", task.Usage.Total, task.TokenBudget, reserve)
	}
	remaining -= reserve
	if requested <= 0 || requested > remaining {
		return remaining, nil
	}
	return requested, nil
}

// toolLoop 与模型交互并执行工具调用（≤10 轮）；写操作只生成提案（P2/P3 原则保留）。
// 返回最终答复与该步骤的完整对话链（含工具调用与原始结果，R05 证据链跨步骤保留）。
// 每轮实际发出的请求体以快照记录（R08-04：预览与真实请求的可比证据）。
func (a *App) toolLoop(ctx context.Context, cfg Settings, input []Message, params ProfileParams, tools []any, task *Task, versions map[string]Change, stepIndex int, checkpoints ...func(string, []Message)) (string, []Message, error) {
	ctx = withIncidentTask(ctx, task)
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(task, a.approvalSessionLocked(task), versions)
	for _, message := range input {
		if message.ContextOpaqueReason != "" {
			taskEvidenceOpaque(task, message.ContextOpaqueReason)
		}
	}
	a.syncTaskEvidenceLocked(task)
	a.mu.Unlock()
	defer a.observeIncidentPanic(ctx, incident{Module: "workflow", Phase: "execute"})
	if err := a.prepareTaskDeliveryBaseline(ctx, task); err != nil {
		return "", input, err
	}
	// A later workflow phase can receive the original pre-route settings.
	// Bind it to the same provider that produced the empty output as well.
	a.mu.Lock()
	if task.OutputLimitProvider != "" && outputLimitProviderFingerprint(cfg) != task.OutputLimitProvider {
		choice := a.taskModelSelectionLocked(task)
		choice.Model, choice.ModelRouter = task.OutputLimitModel, ""
		resolved, err := a.selectionSettingsLocked(choice)
		if err != nil || outputLimitProviderFingerprint(resolved) != task.OutputLimitProvider {
			task.OutputLimitRecovery = outputLimitPaused
			a.mu.Unlock()
			return "", input, errors.Join(errDeliveryIncomplete, errors.New("检查点使用的模型或提供商配置已变化，请恢复原配置后再继续"))
		}
		cfg = resolved
	}
	a.mu.Unlock()
	if mediaTask(cfg) {
		cfg = a.routedModel(task, cfg, input, params, nil, "chat")
		if cfg.generationError != "" {
			return "", input, errors.New(cfg.generationError)
		}
		if modelcaps.QwenImage(cfg.Model) {
			out, chain, err := a.imageChat(ctx, cfg, input, task, stepIndex)
			if err == nil {
				err = a.checkTaskDelivery(task, out)
			}
			return out, chain, err
		}
		out, chain, err := a.mediaGenerationChat(ctx, cfg, input, task, stepIndex)
		if err == nil {
			err = a.checkTaskDelivery(task, out)
		}
		return out, chain, err
	}

	var environmentPool *executionPool
	if task.Mode == "chat" && task.Parallel == nil && a.executionEnvironment == nil && len(tools) > 0 {
		var err error
		environmentPool, err = a.newExecutionPool(ctx, task, cfg, params)
		if err != nil {
			return "", input, err
		}
		defer environmentPool.close()
		ctx = context.WithValue(ctx, executionPoolKey{}, environmentPool)
		instruction := executionSchedulerInstruction(task)
		if task.Environments.Capacity < task.Parallelism {
			input = append(input, Message{Role: "system", Content: "Execution runtime receipt: temporary environments are unavailable for this captured/remote workspace. Continue with ordinary main tools on the task-bound project; do not allocate workers."})
		}
		input = withExecutionSchedulerInstruction(input, instruction)
		a.mu.Lock()
		tools = a.executionToolsLocked(task, tools)
		a.mu.Unlock()
	}
	a.mu.Lock()
	var parallelSession *Session
	if task.Mode == "chat" && task.Parallelism > 1 && task.Parallel != nil {
		for _, session := range a.sessions {
			for _, run := range session.Runs {
				if run == task {
					parallelSession = session
				}
			}
		}
	}
	stepName := "step"
	if stepIndex >= 0 && stepIndex < len(task.Steps) {
		stepName = task.Steps[stepIndex].Name
	}
	a.mu.Unlock()
	// Older checkpoints may already contain an assistant response with unnamed
	// calls followed by empty-name tool errors. Replaying that malformed exchange
	// teaches the model to repeat it. Filter only the model-input copy and retain
	// the original ToolUses/approval records as the audit trail.
	input, malformedHistoryMessages := withoutMalformedToolCallExchanges(input)
	input = projectCheckpointBrowserReads(input)
	if malformedHistoryMessages > 0 {
		input = append(input, Message{Role: "user", Content: fmt.Sprintf("恢复运行说明：本次发送给模型的历史副本已移除 %d 条空工具名及其错误回执；原始工具审计记录未修改。不要模仿这些无效调用。请使用带名称、合法 JSON 参数的工具调用，或直接输出正常正文。", malformedHistoryMessages)})
	}
	saveCheckpoint := func() {
		if len(checkpoints) > 0 && checkpoints[0] != nil {
			checkpoints[0](stepName, input)
		}
	}
	saveCheckpoint()
	a.mu.Lock()
	avatarEnabled := task.AvatarFeedback && avatarCueFormatAllowed(params)
	avatarCuesUsed := task.AvatarCuesUsed
	a.mu.Unlock()
	tools = withAvatarCueTool(tools, avatarEnabled && avatarCuesUsed < avatarCueBudget)
	tools = filterTaskTools(task, tools)
	maxRounds := toolRoundBudgetLimit(taskExecutionPolicy(task).ToolMaxRounds)
	correctionLimit := taskExecutionPolicy(task).ResearchCorrections
	consecutiveFail := map[string]int{} // 工具名 → 连续失败次数
	toolCallsUsed := 0
	maxToolCalls := maxToolCallsForRounds(maxRounds)

	if environmentPool != nil {
		environmentPool.toolBudget = maxToolCalls
	}
	repeatCounts := toolRepeatCounts{bySignature: make(map[string]int)}
	projectReads := make(projectReadProgress)
	projectPrompt := task.Prompt
	if task.MediaPrompt != "" {
		projectPrompt = task.MediaPrompt
	}
	projectDelivery := (requestsProjectFile(projectPrompt) || attachedProjectEdit(task) || task.ProjectFollowup != nil) && (stepName == "chat" || stepName == "agent")
	projectDeliveryCorrections := 0
	projectWorkSteps := 0
	var projectProposal [sha256.Size]byte
	if projectDelivery {
		a.mu.Lock()
		files := append([]Change(nil), task.Files...)
		a.mu.Unlock()
		projectProposal, _ = projectProposalFingerprint(files)
		if task.ProjectFollowup == nil {
			input = append(input, Message{Role: "system", Content: "PP 文件任务：先确认目标文件和来源，复用已读取的需求。已有项目调用 pp_open 后用 pp_update 传原 path、fileSource、savePath 及 expectedHash（pp365.hash 或本地 contentSHA256）。任务排期使用 changes。新项目先创建再提交保存。文件提案需经审批。" + projectDesignHelp})
		}
	}
	benchToolRepeats := terminalBenchToolRepeats{}
	reflectionAvoidKey, reflectionDiverged := a.toolReflectionRecovery(task)
	var lastOut string
	emptyFallback := 0 // d 类空响应自动续接计数（成功一轮即重置）
	a.mu.Lock()
	progressReviewBaseline := len(task.ToolUses)
	lengthRetryUsed := task.outputLimitBound()
	recoveryPending := task.OutputLimitRecovery != ""
	lengthRecoveryAttempts := 0
	if recoveryPending {
		lengthRecoveryAttempts = 1
	}
	var checkpointEffects map[string]ToolUse
	if lengthRetryUsed {
		checkpointEffects = completedOutputLimitEffects(task.ToolUses)
	}
	a.mu.Unlock()
	toolNoticeCorrected := false
	unobservedToolCorrections := 0
	optimizationCorrections := 0 // One evidence-focused retry for an explicitly unverified objective.
	consecutiveUnobservedCorrections := 0
	lastUnobservedCorrectionToolUses := -1
	malformedToolCallCorrections := 0 // Never execute or repeatedly accept unnamed tool calls.
	webReadCorrections := 0           // At most one correction for a research answer without a real page attempt.
	clarificationCorrections := 0     // Bound prose-question repair to one extra model round.
	coverageCorrections := 0
	researchContinuations := 0 // Repair immediate read commitments at most twice.
	partialStreamContinuations := 0
	nativeToolCorrectionUsed := false
	planStagnationNudged := false
	readFileStagnationNudged := false
	benchReadRecoveryPending := false
	benchImageRecoveryPending := false
	var benchImageRecoveryReceipt terminalBenchImageReceipt
	partialResult := func(round int, out string, chain []Message, err error) (string, []Message, error) {
		if errors.Is(err, errIncompleteProviderStream) {
			err = errors.Join(errDeliveryIncomplete, err)
		}
		if saveErr := a.saveOutputSegment(task, stepIndex, round, out); saveErr != nil {
			err = errors.Join(err, saveErr)
		}
		return out, chain, err
	}
	stopHookContinues := 0
	if !task.HarnessSessionStarted {
		directives, err := a.runHarnessHooksWithInput(ctx, task, stepName, input, HookSessionStart, HarnessHookInput{})
		if err != nil {
			return "", input, err
		}
		input = appendHarnessHookContext(input, directives)
		a.mu.Lock()
		task.HarnessSessionStarted = true
		a.mu.Unlock()
	}
	if !task.HarnessPromptSubmitted {
		directives, err := a.runHarnessHooksWithInput(ctx, task, stepName, input, HookUserPromptSubmit, HarnessHookInput{Prompt: task.Prompt})
		if err != nil {
			return "", input, err
		}
		input = appendHarnessHookContext(input, directives)
		a.mu.Lock()
		task.HarnessPromptSubmitted = true
		a.mu.Unlock()
	}
	// The stop flag is persisted before cancellation reaches the provider.
	// Check both, including when a late response would trigger another round.
	stopErr := func() error {
		a.mu.Lock()
		stopped := task.StopRequested
		a.mu.Unlock()
		if stopped {
			return context.Canceled
		}
		return ctx.Err()
	}
	fitCtx := a.withBenchCompaction(ctx, task)
	budgetNoticeInInput := true // A resumed checkpoint may contain an old notice.
	for round := 0; round < maxRounds; round++ {
		if err := stopErr(); err != nil {
			return "", input, err
		}
		// 插话优先：从第二轮起先吸收已到达的插话，长工具链结束后也能立刻生效。
		// 首轮沿用原有语义，避免把任务开始前预置的输入并进第一次请求。
		if round > 0 {
			if steer, ok := takeSteer(task); ok {
				if strings.TrimSpace(lastOut) != "" {
					input = append(input, Message{Role: "assistant", Content: lastOut})
				}
				input = append(input, Message{Role: "user", Content: wrapSteer(steer)})
			}
		}
		notice := ""
		if len(tools) > 0 {
			notice = toolRoundBudgetNotice(round, maxRounds)
		}
		// Keep the first notice supplied by the shared preview builder intact.
		// Resumed checkpoints and later rounds may carry an obsolete count.
		if budgetNoticeInInput && (round != 0 || notice == "" || !hasToolRoundBudgetNotice(input, notice)) {
			input = withoutToolRoundBudgetNotices(input)
			budgetNoticeInInput = false
		}
		if notice != "" && !budgetNoticeInInput {
			input = append(input, Message{Role: "system", Content: notice})
			budgetNoticeInInput = true
		}
		roundCtx, _ := a.beginSteerRound(ctx, task)
		if environmentPool != nil {
			environmentPool.mergeMu.Lock()
			environmentPool.toolBudget = maxToolCalls - toolCallsUsed
			environmentPool.mergeMu.Unlock()
			input = environmentPool.withSchedulerReceipt(input)
		}
		a.mu.Lock()
		tools = a.routedPluginSchemasLocked(task, tools, task.Prompt)
		requestTools, _ := a.focusFileToolsLocked(task, tools, task.Prompt)
		requestTools, locating := focusPluginLocation(task, requestTools, task.Prompt, task.Mode)
		reviewLocation := stepName == "chat" && locating && len(requestTools) == 0 && pluginLocationReviewReady(task)
		if reviewLocation {
			task.beginAgentReview()
		}
		a.mu.Unlock()
		if reviewLocation {
			input = append(input, Message{Role: "user", Content: a.agentCompletionReview(task)})
		}
		// Omit read_file for one request after bounded read recovery. The
		// ordinary tool set is restored on the following round.
		readRecoveryThisRound := benchReadRecoveryPending && task.TerminalBenchBridgeRequired
		benchReadRecoveryPending = false
		if readRecoveryThisRound {
			requestTools, _ = withoutTerminalBenchReadTool(requestTools)
		}
		imageRecoveryThisRound := benchImageRecoveryPending && task.TerminalBenchBridgeRequired
		benchImageRecoveryPending = false
		if imageRecoveryThisRound {
			requestTools, _ = withoutTerminalBenchImageTool(requestTools)
		}
		if err := a.checkpointExecution(task, stepName, input, "model_request", nil, ""); err != nil {
			return "", input, err
		}
		if !lengthRetryUsed && stepName == "chat" && generationIntent(taskMediaPrompt(task)) != "" {
			native := a.routedModel(task, cfg, input, params, nil, "chat")
			if mediaTask(native) {
				return a.toolLoop(ctx, native, input, params, nil, task, versions, stepIndex, checkpoints...)
			}
		}
		requestCfg := cfg
		fallbackRequest := false
		if recoveryPending {
			requestCfg, fallbackRequest = outputLimitRecoveryRequest(cfg, lengthRecoveryAttempts)
		}
		var contextErr error
		input, contextErr = a.fitActiveContext(fitCtx, requestCfg, input, params, requestTools, task)
		if contextErr != nil {
			return partialResult(round, lastOut, input, activeContextFitError(ctx, contextErr))
		}
		saveCheckpoint()
		if parallelSession != nil && stepName == "chat" {
			var err error
			draftBudget := &parallelEditBudget{Remaining: maxToolCalls - toolCallsUsed}
			input, err = a.prepareParallel(context.WithValue(ctx, parallelEditBudgetKey{}, draftBudget), parallelSession, task, cfg, input, params)
			toolCallsUsed += draftBudget.Used
			if err != nil {
				return "", input, err
			}
			saveCheckpoint()
			a.mu.Lock()
			assembled := ""
			if task.Parallel != nil {
				assembled = task.Parallel.AssembledAnswer
			}
			a.mu.Unlock()
			if assembled != "" {
				if err := a.checkTaskDelivery(task, assembled); err != nil {
					return assembled, input, err
				}
				a.publishStream(task.ID, streamEvent{Event: "delta", Text: assembled, Round: round})
				a.publishLiveDelta(task.ID, assembled)
				input = append(input, Message{Role: "assistant", Content: assembled})
				saveCheckpoint()
				return assembled, input, nil
			}
		}
		if !lengthRetryUsed {
			cfg = a.routedModel(task, cfg, input, params, requestTools, stepName)
			requestCfg = cfg
		}
		input, contextErr = a.fitActiveContext(fitCtx, requestCfg, input, params, requestTools, task)
		if contextErr != nil {
			return partialResult(round, lastOut, input, activeContextFitError(ctx, contextErr))
		}
		saveCheckpoint()
		a.mu.Lock()
		if checkpointEffects == nil {
			for _, m := range input {
				if m.Role == "system" && m.Content == compactLocalRecoveryNotice {
					checkpointEffects = completedOutputLimitEffects(task.ToolUses)
					break
				}
			}
		}
		requestWindow := a.modelWindow(cfg.Model)
		a.mu.Unlock()
		// Apply the per-request cap after any retry expansion. The persisted
		// profile and subsequent rounds keep their configured maximum.
		requestParams := params
		// qwen4-max 在 Token Plan 上的默认输出上限是 32768；默认 profile 的 8192
		// 会让高思考每轮都撞 length。按默认值放宽一次，后续轮次沿用该预算。
		if qwenExpandedOutputModel(cfg) && task.Profile == "default" && requestParams.MaxTokens == maxTokensDefault {
			requestParams.MaxTokens = expandedOutputBudget(cfg, requestParams.MaxTokens, requestWindow, input, requestTools)
		}
		if recoveryPending {
			requestParams.MaxTokens = recoveryMaxTokens(cfg, task.Profile, requestParams.MaxTokens, requestWindow, input, requestTools)
			recoveryPending = false
		}
		requestParams = a.toolLoopBudget(requestCfg, input, requestParams, requestTools, task)
		checkRequestBudget := func() error {
			reserve := task.benchPromptReserve(requestCfg, input, requestTools)
			a.mu.Lock()
			defer a.mu.Unlock()
			var err error
			requestParams.MaxTokens, err = task.outputBudgetLocked(requestParams.MaxTokens, reserve)
			return err
		}
		if err := checkRequestBudget(); err != nil {
			a.endSteerRound(task)
			return partialResult(round, lastOut, input, err)
		}
		snapshotIndex := -1
		activeRequestTools := requestTools
		rec := func(body []byte) {
			sum := sha256.Sum256(body)
			a.mu.Lock()
			if task.BenchMetrics != nil {
				task.BenchMetrics.ConfiguredContextWindow = requestWindow
			}
			task.benchRequestProfile(body, cfg.Model, requestParams.MaxTokens)
			a.captureRequestEvidenceLocked(task, input, body, cfg.Model)
			if task.Parallel != nil && hasParallelBriefing(input) {
				task.Parallel.MainContext = requestContext(input, activeRequestTools, requestParams.MaxTokens, requestWindow)
			}
			if !task.SnapshotsTruncated && len(task.RequestSnapshots) < 12 {
				task.RequestSnapshots = append(task.RequestSnapshots, RequestSnapshot{
					Purpose:   stepName + "#" + fmt.Sprint(round),
					Model:     cfg.Model,
					MaxTokens: requestParams.MaxTokens,
					Messages:  append([]Message{}, input...),
					Tools:     activeRequestTools,
					Body:      append(json.RawMessage{}, body...),
					SHA256:    hex.EncodeToString(sum[:]),
					At:        time.Now().UTC().Format(time.RFC3339Nano),
				})
				snapshotIndex = len(task.RequestSnapshots) - 1
				task.RequestSnapshots[snapshotIndex].compactBody()
			} else {
				task.SnapshotsTruncated = true
			}
			a.mu.Unlock()
		}
		streamDeltas := newStreamDeltaCoalescer(a, task.ID, round, cfg)
		onDelta := streamDeltas.delta
		var reasoningBuffer strings.Builder
		a.mu.Lock()
		if stepIndex >= 0 && stepIndex < len(task.Steps) {
			reasoningBuffer.WriteString(task.Steps[stepIndex].Reasoning)
		}
		a.mu.Unlock()
		reasoningFlushed := reasoningBuffer.Len()
		lastReasoningFlush := time.Now()
		flushReasoning := func(force bool) {
			if reasoningBuffer.Len() == reasoningFlushed {
				return
			}
			now := time.Now()
			if !force && reasoningBuffer.Len()-reasoningFlushed < 4608 && now.Sub(lastReasoningFlush) < 100*time.Millisecond {
				return
			}
			snapshot := reasoningBuffer.String()
			a.mu.Lock()
			if stepIndex >= 0 && stepIndex < len(task.Steps) {
				task.Steps[stepIndex].Reasoning = snapshot
			}
			a.mu.Unlock()
			reasoningFlushed = reasoningBuffer.Len()
			lastReasoningFlush = now
		}
		onReasoning := func(rc string) {
			streamDeltas.reasoning(rc)
			reasoningBuffer.WriteString(rc)
			flushReasoning(false)
		}
		markSnapshotComplete := func(started, completed time.Time, usage TokenUsage, finish string, requestErr error, out string, calls []ToolCall) (string, bool) {
			emptyResponse := len(calls) == 0 && strings.TrimSpace(out) == ""
			prose, unissuedTools := toolResponseProse(task.Prompt, out, finish, requestTools, calls, requestErr)
			a.mu.Lock()
			outcome := "completed"
			if requestErr != nil {
				outcome = "failed"
			} else if unissuedTools {
				outcome = "missing_tool_call"
			} else if emptyResponse {
				outcome = "empty_response"
			}
			task.benchUsage("model", usage, completed.Sub(started))
			a.appendOrchestrationEventLocked(task, "model_request", stepName, started, completed, outcome)
			if snapshotIndex >= 0 && snapshotIndex < len(task.RequestSnapshots) {
				snapshot := &task.RequestSnapshots[snapshotIndex]
				snapshot.CompletedAt = completed.UTC().Format(time.RFC3339Nano)
				snapshot.ElapsedMillis = completed.Sub(started).Milliseconds()
				applyProviderRequestTiming(snapshot, started, usage)
				snapshot.Outcome = outcome
				switch finish {
				case "stop", "length", "tool_calls", "function_call", "content_filter":
					snapshot.FinishReason = finish
				}
				snapshot.FailureCode = ""
				if requestErr != nil {
					if isEmptyCompletionErr(requestErr) {
						snapshot.Outcome = "empty_response"
						snapshot.FailureCode = "EMPTY_RESPONSE"
					} else {
						snapshot.Outcome = "failed"
						snapshot.FailureCode, _, _ = incidentClass(requestErr, 0)
					}
				} else if unissuedTools {
					snapshot.FailureCode = "MISSING_TOOL_CALL"
				} else if emptyResponse {
					snapshot.Outcome = "empty_response"
					snapshot.FailureCode = "EMPTY_RESPONSE"
				}
			}
			a.mu.Unlock()
			return prose, unissuedTools
		}
		requestModel := func(requestCtx context.Context) (string, []ToolCall, TokenUsage, string, error) {
			activeRequestTools = requestTools
			out, calls, usage, finish, err := completeStream(requestCtx, requestCfg, input, requestParams, activeRequestTools, rec, onDelta, onReasoning)
			// SSE reports an entirely empty declared call as an empty completion.
			// Treat it like the equivalent JSON reply at the tool protocol boundary.
			var empty *emptyCompletionError
			if len(requestTools) > 0 && errors.As(err, &empty) && toolCallFinish(empty.finish) {
				return out, calls, usage, empty.finish, nil
			}
			return out, calls, usage, finish, err
		}
		// A provider may report more usage than requested in a single response.
		// Record it, but do not dispatch that response's tools after an overrun.
		recordUsage := func(usage TokenUsage, moreWork bool) error {
			a.mu.Lock()
			task.Usage = addUsage(task.Usage, usage)
			used, budget := task.Usage.Total, task.TokenBudget
			a.mu.Unlock()
			if budget > 0 && (used > budget || task.TerminalBenchBridgeRequired && moreWork && used == budget) {
				return fmt.Errorf("token budget exhausted: used=%d budget=%d", used, budget)
			}
			return nil
		}
		requestStarted := time.Now()
		out, calls, usage, finish, err := requestModel(roundCtx)
		streamDeltas.close()
		flushReasoning(true)
		prose, unissuedTools := markSnapshotComplete(requestStarted, time.Now(), usage, finish, err, out, calls)
		if err != nil {
			a.recordIncident(withIncidentTask(ctx, task), incident{Module: "provider", Phase: "stream"}, err, requestStarted)
		}
		usageErr := recordUsage(usage, len(calls) > 0 || err != nil)
		if stop := stopErr(); stop != nil {
			a.endSteerRound(task)
			return partialResult(round, out, input, stop)
		}
		if usageErr != nil {
			a.endSteerRound(task)
			return partialResult(round, out, input, usageErr)
		}
		recoverLength := func() (bool, error) {
			emptyLength := isEmptyOutputLimit(out, calls, finish, err)
			emptyWhileRecovering := lengthRecoveryAttempts > 0 && isEmptyCompletionErr(err) && len(calls) == 0 && strings.TrimSpace(out) == ""
			invalidRecoveryCall := fallbackRequest && (unnamedToolCallIndex(calls) >= 0 || len(calls) == 0 && strings.TrimSpace(out) == "" && toolCallFinish(finish))
			if ctx.Err() != nil || roundCtx.Err() != nil || (!emptyLength && !emptyWhileRecovering && !invalidRecoveryCall) {
				return false, nil
			}
			a.endSteerRound(task)
			input = outputLimitInstruction(input)
			limit := 1
			if qwenOutputLimitRecoveryNeedsNonThinking(cfg) {
				limit = 2
			}
			var empty *emptyCompletionError
			filtered := finish == "content_filter" || errors.As(err, &empty) && empty.finish == "content_filter"
			retry := !filtered && lengthRecoveryAttempts < limit && round+1 < maxRounds
			a.mu.Lock()
			task.OutputLimitReads = collectOutputLimitReadEvidence(task)
			task.OutputLimitModel, task.OutputLimitProvider = cfg.Model, outputLimitProviderFingerprint(cfg)
			if retry {
				task.OutputLimitRecovery = outputLimitRetrying
				checkpointEffects = completedOutputLimitEffects(task.ToolUses)
			} else {
				task.OutputLimitRecovery = outputLimitPaused
			}
			a.mu.Unlock()
			if e := a.checkpointExecution(task, stepName, input, "model_empty_output_limit", nil, ""); e != nil {
				return false, e
			}
			if !retry {
				if filtered {
					return false, errors.Join(errDeliveryIncomplete, errors.New("模型拒绝继续生成（content_filter），已保留原检查点"))
				}
				return false, errors.Join(errDeliveryIncomplete, errors.New(outputLimitPauseMessage))
			}
			lengthRetryUsed = true
			lengthRecoveryAttempts++
			recoveryPending = true
			a.publishStream(task.ID, streamEvent{Event: "note", Text: outputLimitRetryNote, Round: round})
			return true, nil
		}
		if retry, recoverErr := recoverLength(); recoverErr != nil {
			return partialResult(round, out, input, recoverErr)
		} else if retry {
			continue
		}
		if err != nil {
			if modelcaps.QwenRealtime(cfg.Model) {
				return partialResult(round, out, input, err)
			}
			// (a) 用户主动停止：保留已流式输出的部分内容与完整对话链
			if ctx.Err() != nil {
				return partialResult(round, out, input, ctx.Err())
			}
			// (b) 插话打断：本轮流式请求被插话取消。保留已生成的部分正文，
			// 立即把插话注入下一轮，任务本身继续执行而不是被判定中断。
			if roundCtx.Err() != nil {
				if steer, ok := takeSteer(task); ok {
					if strings.TrimSpace(out) != "" {
						if segmentErr := a.saveOutputSegmentAt(task, stepIndex, round, out, a.steerRoundStart(task)); segmentErr != nil {
							return partialResult(round, out, input, errors.Join(err, segmentErr))
						}
						input = append(input, Message{Role: "assistant", Content: out})
					}
					input = append(input, Message{Role: "user", Content: wrapSteer(steer)})
					a.endSteerRound(task)
					continue
				}
			}
			// (d) 空响应：上游正常结束但既无正文也无工具调用（长工具链后模型“直接闭嘴”）。
			// 盲重试只会原样重放空结果；改为注入明确提示后让模型再收尾，最多自动兜底 2 次。
			if isEmptyCompletionErr(err) {
				emptyFallback++
				if emptyFallback <= 2 && round+1 < maxRounds {
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "模型本轮没有返回正文，正在自动续接…", Round: round})
					input = append(input, Message{Role: "user", Content: emptyNudgePrompt(emptyFallback)})
					saveCheckpoint()
					continue
				}
				a.mu.Lock()
				files := len(task.Files)
				a.mu.Unlock()
				if files > 0 {
					return fmt.Sprintf("模型未返回最终说明，已生成 %d 项文件提案，可在审批区查看。", files), input, nil
				}
				return partialResult(round, out, input, fmt.Errorf("%w：连续 %d 次请求没有返回正文或工具调用。可从检查点继续。%w", errDeliveryIncomplete, emptyFallback, err))
			}
			if strings.TrimSpace(out) != "" {
				if codexNativeToolStreamRejected(err) && nativeToolCorrectionUsed {
					return partialResult(round, out, input, err)
				}
				if retryableProviderFailure(err) && partialStreamContinuations < maxPartialProviderStreamContinuations && round+1 < maxRounds {
					if saveErr := a.saveOutputSegment(task, stepIndex, round, out); saveErr != nil {
						return partialResult(round, out, input, errors.Join(err, saveErr))
					}
					partialStreamContinuations++
					a.endSteerRound(task)
					continuation := partialProviderStreamContinuationPrompt
					if codexNativeToolStreamRejected(err) {
						continuation += " " + codexNativeToolRetryPrompt
						nativeToolCorrectionUsed = true
					}
					input = append(input,
						Message{Role: "assistant", Content: out},
						Message{Role: "user", Content: continuation},
					)
					saveCheckpoint()
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "上游流式响应中断，已保留进度，正在从检查点安全续接…", Round: round})
					continue
				}
				return partialResult(round, out, input, err)
			}
			// Keep the provider and side-effect guards pinned after recovery.
			// Only an unresolved stall should suppress normal transport retries:
			// fresh, non-repeated tool progress resets the consecutive attempts.
			if lengthRetryUsed && lengthRecoveryAttempts > 0 {
				a.endSteerRound(task)
				input = outputLimitInstruction(input)
				a.mu.Lock()
				task.OutputLimitRecovery = outputLimitPaused
				task.OutputLimitReads = collectOutputLimitReadEvidence(task)
				a.mu.Unlock()
				if checkpointErr := a.checkpointExecution(task, stepName, input, "model_output_limit_recovery_error", nil, ""); checkpointErr != nil {
					return partialResult(round, out, input, errors.Join(err, checkpointErr))
				}
				return partialResult(round, out, input, errors.Join(errDeliveryIncomplete, err))
			}
			// (c) 上游/网络错误（HTTP 5xx、断连、超时）：有限重试应对网关抖动。
			// These requests have not dispatched tools. Retry only before any
			// visible output, preserving the checkpoint and cancellation paths.
			if !retryableProviderFailure(err) {
				return partialResult(round, out, input, err)
			}
			recoveredAfterRetry := false
			var routingDeadline time.Time
			for retryAttempt := 1; ; retryAttempt++ {
				if routingDeadline.IsZero() && codexRoutingFailure(err) {
					routingDeadline = time.Now().Add(codexRoutingRecoveryWindow)
				}
				routingRecovery := !routingDeadline.IsZero()
				delay, retryLimit := providerRequestRetryDelayWithRouting(err, retryAttempt, routingRecovery)
				if delay == 0 {
					// Only exhausted transient retries without visible output reach
					// here. Preserve completed work for an explicit continuation.
					a.mu.Lock()
					progress := task.CanResume && len(task.CheckpointMessages) > 0 && len(task.ToolUses) > 0
					a.mu.Unlock()
					if retryLimit > 0 && progress && !task.TerminalBenchBridgeRequired && ctx.Err() == nil && roundCtx.Err() == nil {
						err = fmt.Errorf("%w：上游模型重试后仍不可用，工具记录和检查点已保留。连接恢复后可继续。%w", errDeliveryIncomplete, err)
					}
					return partialResult(round, out, input, err)
				}
				if codexNativeToolStreamRejected(err) {
					if nativeToolCorrectionUsed {
						return partialResult(round, out, input, err)
					}
					input = append(input, Message{Role: "user", Content: codexNativeToolRetryPrompt})
					nativeToolCorrectionUsed = true
				}
				if checkpointErr := a.checkpointExecution(task, stepName, input, "model_retry", nil, ""); checkpointErr != nil {
					return "", input, checkpointErr
				}
				a.publishStream(task.ID, streamEvent{Event: "note", Text: fmt.Sprintf("上游模型请求失败，正在自动重试 %d/%d…", retryAttempt, retryLimit), Round: round})
				retryCtx := roundCtx
				cancelRetry := func() {}
				if routingRecovery {
					retryCtx, cancelRetry = context.WithDeadline(roundCtx, routingDeadline)
					// Spread concurrent sessions across the recovery interval.
					delay += time.Duration(rand.Int64N(int64(delay/4) + 1))
				}
				backoff := time.NewTimer(delay)
				select {
				case <-retryCtx.Done():
					backoff.Stop()
					retryErr := retryCtx.Err()
					cancelRetry()
					if routingRecovery && roundCtx.Err() == nil {
						return partialResult(round, out, input, errors.Join(errDeliveryIncomplete, err, retryErr))
					}
					return partialResult(round, out, input, retryErr)
				case <-backoff.C:
				}
				if stop := stopErr(); stop != nil {
					cancelRetry()
					a.endSteerRound(task)
					return partialResult(round, out, input, stop)
				}
				if budgetErr := checkRequestBudget(); budgetErr != nil {
					cancelRetry()
					a.endSteerRound(task)
					return partialResult(round, out, input, budgetErr)
				}
				requestStarted = time.Now()
				out, calls, usage, finish, err = requestModel(retryCtx)
				retryErr := retryCtx.Err()
				cancelRetry()
				flushReasoning(true)
				prose, unissuedTools = markSnapshotComplete(requestStarted, time.Now(), usage, finish, err, out, calls)
				if err != nil {
					a.recordIncident(withIncidentTask(ctx, task), incident{Module: "provider", Phase: "stream"}, err, requestStarted)
				}
				usageErr := recordUsage(usage, len(calls) > 0 || err != nil)
				if stop := stopErr(); stop != nil {
					a.endSteerRound(task)
					return partialResult(round, out, input, stop)
				}
				if usageErr != nil {
					a.endSteerRound(task)
					return partialResult(round, out, input, usageErr)
				}
				if routingRecovery && retryErr != nil && roundCtx.Err() == nil {
					return partialResult(round, out, input, errors.Join(errDeliveryIncomplete, err, retryErr))
				}
				if retry, recoverErr := recoverLength(); recoverErr != nil {
					return partialResult(round, out, input, recoverErr)
				} else if retry {
					recoveredAfterRetry = true
					break
				}
				if err == nil {
					break
				}
				if strings.TrimSpace(out) != "" {
					return partialResult(round, out, input, err)
				}
				if ctx.Err() != nil {
					return partialResult(round, out, input, ctx.Err())
				}
				if roundCtx.Err() != nil {
					return partialResult(round, out, input, roundCtx.Err())
				}
				if !retryableProviderFailure(err) {
					return partialResult(round, out, input, err)
				}
			}
			if recoveredAfterRetry {
				continue
			}
		}
		a.endSteerRound(task)
		emptyFallback = 0 // 成功拿到正文或工具调用，重置空响应计数
		promptEstimate := estimateProviderRequestPromptTokens(requestCfg, input, requestTools)
		prefixCount, prefixHash := 0, ""
		if len(requestTools) > 0 && !task.TerminalBenchBridgeRequired && !usage.Estimated && usage.Prompt > promptEstimate {
			stable := withoutToolRoundBudgetNotices(input)
			prefixCount, prefixHash = len(stable), toolPrefixHash(stable)
		}
		a.mu.Lock()
		system := ""
		if len(input) > 0 && input[0].Role == "system" {
			system = input[0].Content
		}
		scope := ""
		for _, m := range input {
			if m.Role == "system" && (strings.HasPrefix(m.Content, "运行上下文摘要（") || m.Content == compactLocalRecoveryNotice) {
				scope = "active_compact"
				break
			}
		}
		if hasParallelBriefing(input) {
			scope = "parallel_merge"
			if task.Parallel != nil && task.Parallel.MainContext != nil {
				task.Parallel.MainContext.Usage = usage
			}
		}
		compactedAt := ""
		if session := a.approvalSessionLocked(task); session != nil {
			compactedAt = session.CompactedAt
		}
		task.ContextAnchor = &ContextUsageAnchor{
			ContextWindow: requestWindow,
			Scope:         scope,
			Usage:         usage, PromptEstimate: promptEstimate,
			ToolPrefixCount: prefixCount, ToolPrefixHash: prefixHash,
			CompletionEstimate: contextMessageTokens(Message{Role: "assistant", Content: out, ToolCalls: calls}) + deepSeekReasoningTokens(usage.deepSeekReasoning),
			HeaderFingerprint:  contextHeaderFingerprint(requestCfg, system, requestTools),
			CompactedAt:        compactedAt,
			SummaryFingerprint: contextSummaryFingerprint(input),
		}
		out = prose
		lastOut = out
		a.mu.Unlock()
		// A provider response with an unnamed function is not an executable tool call,
		// even when finish_reason=tool_calls and its arguments happen to be valid JSON.
		// Drop the whole malformed response before it can contaminate checkpoint history
		// with blank assistant tool calls and synthetic "disabled tool" receipts.
		if unnamedToolCallIndex(calls) >= 0 {
			if malformedToolCallCorrections > 0 || round+1 >= maxRounds {
				return "", input, fmt.Errorf("%w：模型连续返回缺少工具名称的无效调用，已阻止执行并保留检查点", errDeliveryIncomplete)
			}
			malformedToolCallCorrections++
			a.publishStream(task.ID, streamEvent{Event: "note", Text: "模型返回了缺少工具名称的无效调用，未执行；正在请求重新生成…", Round: round})
			input = append(input, Message{Role: "user", Content: "【系统】上一次响应包含缺少工具名称的无效工具调用，Aide 未执行该调用，也没有产生对应工具结果。请忽略此前所有空工具名或残缺工具调用，不要重复它们；现在根据现有进度重新生成一个完整、有效且带明确工具名称的调用。若任务已完成，则直接返回正常正文。"})
			saveCheckpoint()
			continue
		}
		if err := a.saveOutputSegment(task, stepIndex, round, out); err != nil {
			return out, input, err
		}
		// ── finish_reason=length 续接（DXF 长脚本被单次输出上限截断的根因）──
		// 先判断最后一次 assistant 输出是否含“未闭合的 tool_call”（arguments JSON 不完整）：
		//   是 → 自动续写补全 arguments，闭合解析后再执行；绝不执行半成品工具调用。
		//   否（纯正文被截断）→ 保留已流式输出的正文，注入续写提示让模型接着写。
		// 这两种情况都不再误报“基于工具结果总结”（此时往往 0 次工具已执行）。
		if finish == "length" {
			if idx := incompleteToolCallIndex(calls); idx >= 0 {
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "工具调用参数被输出上限截断，正在自动续写补全…", Round: round})
				patched, perr := a.patchTruncatedCall(ctx, requestCfg, input, out, calls, idx, requestParams, rec, onReasoning, task, round)
				if perr != nil {
					a.mu.Lock()
					nTools := len(task.ToolUses)
					a.mu.Unlock()
					if nTools == 0 {
						return "⚠️ 连续多次触及输出上限仍未写完工具调用参数，已停止自动重试。请在「设置 → 模型参数 → 模型与参数 → 参数配置」中调大当前 Profile 的「最大 Tokens」，或让我把脚本拆成多段写入（先 cat > 第一段、再 cat >> 追加）后再执行。", input, nil
					}
					input = append(input, Message{Role: "user", Content: "【系统】刚才那次工具调用因输出上限被截断、参数 JSON 不完整而未执行。请重新发起一次完整的工具调用：参数 JSON 必须闭合；若内容很长，先把脚本分块写入文件再执行，不要一次性内联超长内容。"})
					continue
				}
				calls = patched
			} else if strings.TrimSpace(out) != "" {
				// 纯正文 length：保留已流式输出内容，让模型接着写（不回退既有流式保留修复）。
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "回答被输出上限截断，正在自动续写…", Round: round})
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
				input = append(input, Message{Role: "user", Content: "【系统】你上一段输出因达到单次输出上限被截断。请直接接着上面未完成的内容继续输出，不要重复已写过的部分、不要重新开头。"})
				saveCheckpoint()
				continue
			}
			// 正文和工具调用均为空的 length 已在前面保存检查点。
		}
		// Cosmetic feedback is carried by the existing completion, never another
		// background classifier. Keep ordinary tool calls paired with their results.
		if avatarEnabled && !unissuedTools {
			var cue *AvatarCue
			out, calls, cue = consumeAvatarCues(out, calls, true, &avatarCuesUsed)
			if cue != nil {
				a.mu.Lock()
				task.AvatarCue = cue
				task.AvatarCuesUsed = avatarCuesUsed
				a.mu.Unlock()
				a.publishStream(task.ID, streamEvent{Event: "avatar", AvatarCue: cue})
			}
			if avatarCuesUsed >= avatarCueBudget {
				tools = withoutAvatarCueTool(tools)
			}
			if strings.TrimSpace(out) == "" && len(calls) == 0 {
				// A malformed cue-only answer is not a successful task result.
				avatarEnabled = false
				tools = withoutAvatarCueTool(tools)
				input = append(input, Message{Role: "user", Content: "Please answer the user normally; avatar feedback is optional and no longer needed."})
				continue
			}
		}
		recheckFallback := fallbackRequest && len(requestTools) > 0 && len(calls) == 0 && finish != "length"
		if recheckFallback && arkDeepSeekFlash(cfg) && stepName == "chat" && !task.TerminalBenchBridgeRequired && !projectDelivery {
			// Chat advertises tools even for plain questions. With no interrupted
			// work, let a complete answer pass through the normal delivery checks.
			a.mu.Lock()
			recheckFallback = len(task.ToolUses) > 0 || len(task.Files) > 0 || requiredDeliveryKind(task.Prompt) != ""
			a.mu.Unlock()
		}
		if recheckFallback {
			// A short fallback response is not delivery for an interrupted
			// tool task. Return to the ordinary model/tool round without
			// resetting the consecutive no-progress allowance.
			if strings.TrimSpace(out) != "" {
				input = append(input, Message{Role: "assistant", Content: out})
			}
			input = outputLimitInstruction(input)
			if round+1 >= maxRounds {
				a.mu.Lock()
				task.OutputLimitRecovery = outputLimitPaused
				task.OutputLimitReads = collectOutputLimitReadEvidence(task)
				a.mu.Unlock()
				if err := a.checkpointExecution(task, stepName, input, "model_empty_output_limit", nil, ""); err != nil {
					return out, input, err
				}
				return out, input, errors.Join(errDeliveryIncomplete, errors.New(outputLimitPauseMessage))
			}
			saveCheckpoint()
			continue
		}
		if imageRecoveryThisRound && len(calls) == 0 && terminalBenchRequestsImageAfterRecovery(out) && round+1 < maxRounds {
			if strings.TrimSpace(out) != "" {
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
			}
			input = append(input, Message{Role: "user", Content: terminalBenchImageRestoration(out, benchImageRecoveryReceipt)})
			saveCheckpoint()
			continue
		}
		if readRecoveryThisRound && len(calls) == 0 && strings.HasPrefix(strings.TrimSpace(out), terminalBenchReadNeededPrefix) && round+1 < maxRounds {
			// A model may need a different file. Restore read_file before
			// accepting a final answer or asking for that new input.
			if strings.TrimSpace(out) != "" {
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
			}
			input = append(input, Message{Role: "user", Content: terminalBenchReadRestoredInstruction})
			saveCheckpoint()
			continue
		}
		if len(calls) == 0 {
			select {
			case steer := <-task.Steer:
				// out 为空时不追加空 assistant 消息，避免上下文里出现空白轮次
				if strings.TrimSpace(out) != "" {
					input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
				}
				a.mu.Lock()
				if (requiredDeliveryKind(steer) != "" || mediaStopInstruction(steer) || strings.HasPrefix(strings.TrimSpace(steer), "不要生成")) && task.MediaGeneration == nil {
					task.MediaPrompt = steer
				}
				a.mu.Unlock()
				input = append(input, Message{Role: "user", Content: wrapSteer(steer)})
				continue
			default:
			}
			a.mu.Lock()
			if len(task.Queue) > 0 {
				queued := task.Queue[0]
				task.Queue = task.Queue[1:]
				a.mu.Unlock()
				if strings.TrimSpace(out) != "" {
					input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
				}
				a.mu.Lock()
				if (requiredDeliveryKind(queued) != "" || mediaStopInstruction(queued) || strings.HasPrefix(strings.TrimSpace(queued), "不要生成")) && task.MediaGeneration == nil {
					task.MediaPrompt = queued
				}
				a.mu.Unlock()
				input = append(input, Message{Role: "user", Content: wrapSteer(queued)})
				continue
			}
			needsRead := needsWebReadAttempt(task.Prompt, task.Mode, tools, task.ToolUses)
			a.mu.Unlock()
			if unissuedTools {
				if toolNoticeCorrected || round+1 >= maxRounds {
					return out, input, fmt.Errorf("%w：模型没有发出结构化工具调用，预告中的工具未执行。已有进度已保留，可从检查点继续。", errDeliveryIncomplete)
				}
				toolNoticeCorrected = true
				if strings.TrimSpace(out) != "" {
					input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
				}
				input = append(input, Message{Role: "user", Content: unissuedToolCorrection})
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "尚未收到工具调用，正在请求模型使用工具协议…", Round: round})
				saveCheckpoint()
				continue
			}
			if task.TerminalBenchBridgeRequired {
				a.mu.Lock()
				imagePath := terminalBenchImageRecoveryPath(out, task.Prompt, tools, task.ToolUses)
				a.mu.Unlock()
				if imagePath != "" && round+1 < maxRounds {
					// The host initiated this read. Preserve the provider response
					// separately so the synthetic call is never attributed to it.
					args, _ := json.Marshal(map[string]string{"path": imagePath})
					call := ToolCall{ID: "aide-image-recovery-" + newID(), Type: "function"}
					call.Function.Name, call.Function.Arguments = "view_image", string(args)
					calls = []ToolCall{call}
					input = append(input, providerAssistantMessage(cfg, out, nil, usage),
						Message{Role: "user", Content: "【工具证据纠正】此前没有实际调用图像工具。运行时将通过正常工具权限和试次桥只读核验已发现的图像，请依据实际结果继续。"},
						Message{Role: "assistant", ToolCalls: calls})
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "正在通过只读工具核验已发现的图像…", Round: round})
					goto dispatchTools
				}
				a.mu.Lock()
				unobserved := unobservedBenchToolFailure(out, tools, task.ToolUses)
				imageContradiction := terminalBenchContradictedImageFailure(out, tools, task.ToolUses)
				if imageContradiction {
					unobserved = "view_image"
				}
				toolUses := len(task.ToolUses)
				a.mu.Unlock()
				if unobserved != "" {
					if toolUses > lastUnobservedCorrectionToolUses {
						consecutiveUnobservedCorrections = 0
					}
					if unobservedToolCorrections >= maxUnobservedBenchToolCorrections ||
						consecutiveUnobservedCorrections >= maxConsecutiveUnobservedBenchToolCorrections || round+1 >= maxRounds {
						return out, input, fmt.Errorf("%w：工具 %s 的失败声明与调用记录不符。已有进度已保留。", errDeliveryIncomplete, unobserved)
					}
					unobservedToolCorrections++
					consecutiveUnobservedCorrections++
					lastUnobservedCorrectionToolUses = toolUses
					correction := fmt.Sprintf("【工具证据纠正】本轮记录中没有 %s 的调用，不能声称它返回错误。若完成任务需要该工具，请使用提供的工具协议实际调用并依据结果继续。若无法调用，请如实说明未调用及已知原因。", unobserved)
					if imageContradiction {
						correction = "The latest view_image receipt succeeded. Use the returned metadata and any supplied pixel grid. Do not claim the tool failed or that an image attachment was seen. For more detail, request a source-pixel crop. Continue using the actual evidence."
					} else if unobserved == "view_image" {
						correction += " Harbor 试次的 view_image 通过试次桥读取图像，无需选择本地执行环境。请先确定真实图像路径。"
						if consecutiveUnobservedCorrections > 1 {
							correction += " 请在 tool_calls 中调用 view_image，并在 arguments 中提供 path 字段。文字中的调用示例不会执行。"
						}
					}
					input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning},
						Message{Role: "user", Content: correction})
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "正在核对工具失败声明的调用记录…", Round: round})
					saveCheckpoint()
					continue
				}
			}
			if needsRead {
				if webReadCorrections == 0 && round+1 < maxRounds {
					webReadCorrections++
					input = append(input, Message{Role: "user", Content: webReadCorrection})
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "尚未实际读取网页，正在纠正工具选择…", Round: round})
					saveCheckpoint()
					continue
				}
				return webReadNotCompleted, input, nil
			}
			a.mu.Lock()
			needsOptimizationReview := (stepName == "chat" || stepName == "agent") &&
				optimizationCorrections == 0 && round+1 < maxRounds && optimizationObjectiveNeedsReview(task, out, tools)
			a.mu.Unlock()
			if needsOptimizationReview {
				optimizationCorrections++
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning},
					Message{Role: "user", Content: optimizationObjectiveCorrection})
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "Checking the unverified optimization objective…", Round: round})
				saveCheckpoint()
				continue
			}
			a.mu.Lock()
			needsReview := (stepName == "chat" || stepName == "agent") && agentReviewNeededForOutput(task, out) && round+1 < maxRounds
			if needsReview {
				task.beginAgentReview()
			}
			a.mu.Unlock()
			if needsReview {
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: a.agentCompletionReview(task)})
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "正在检查目标、计划与执行证据…", Round: round})
				saveCheckpoint()
				continue
			}
			if clarificationCorrections == 0 && round+1 < maxRounds && needsClarificationCard(out, requestTools) {
				clarificationCorrections++
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: clarificationCardCorrection})
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "正在将必要问题转为询问卡片…", Round: round})
				saveCheckpoint()
				continue
			}
			if needsResearchContinuation(out, tools) {
				if researchContinuations >= correctionLimit || round+1 >= maxRounds {
					return researchContinuationNotCompleted, input, nil
				}
				researchContinuations++
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: researchContinuationCorrection})
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "正在执行已承诺的后续读取…", Round: round})
				saveCheckpoint()
				continue
			}
			a.mu.Lock()
			coverageWrong := sourceCoverageCorrection(out, task.ToolUses)
			a.mu.Unlock()
			if coverageWrong {
				if coverageCorrections >= correctionLimit || round+1 >= maxRounds {
					return "资料覆盖声明未通过工具证据检查；本轮不支持全篇已读或官方渠道已查尽的结论。实际范围：" + a.researchStatus(task), input, nil
				}
				coverageCorrections++
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: "【来源覆盖纠正】回复的全篇/查尽结论超出真实工具覆盖。根据以下真实账本补读相关缺页或缩小结论，不需为无关章节凑全篇：" + a.researchStatus(task)})
				saveCheckpoint()
				continue
			}

			if pending := a.pendingSubagents(task); len(pending) > 0 {
				ids := make([]string, 0, len(pending))
				for _, ref := range pending {
					ids = append(ids, ref.SessionID)
				}
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: fmt.Sprintf("Runtime receipt: foreground subagents have not been collected: %q. Call collect_subagent with wait=true for each, reconcile their actual outputs, then complete the parent task. Do not claim their work as completed before collection.", ids)})
				continue
			}
			if environmentPool != nil {
				if ids := environmentPool.uncollected(); len(ids) > 0 {
					input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: fmt.Sprintf("Runtime receipt: these environment jobs are not yet collected: %q. Call environment_collect with wait=true for each, reconcile results, then complete the user task. Do not claim they completed until collected.", ids)})
					continue
				}
			}
			if !projectDelivery && (stepName == "chat" || stepName == "agent") && deliveryPromisedOnly(task.Prompt, out) {
				return out, input, fmt.Errorf("%w：本轮尚未完成用户要求的产出，模型只返回执行承诺。已有阶段结果保留，可从检查点继续。", errDeliveryIncomplete)
			}
			if stepName == "chat" || stepName == "agent" {
				if err := a.checkTaskDelivery(task, out); err != nil {
					if projectDelivery && errors.Is(err, errDeliveryIncomplete) && projectDeliveryCorrections < 2 && round+1 < maxRounds {
						projectDeliveryCorrections++
						reminder := "【AIDE 交付检查】尚无有效的 PP 文件提案或本轮写入证据。请根据已读需求编写项目内容，使用项目插件的更新工具并指定 savePath 提交文件审批。检查路径和来源。若确实无法继续，请说明具体阻碍。"
						if task.ProjectFollowup != nil {
							if projectDeliveryCorrections > 1 || taskToolDenied(task, "pp_open") {
								return out, input, err
							}
							reminder = "【AIDE 交付检查】" + err.Error() + "。只核对 projectTarget 指定的原文件。已交付时不要重复写入。确有缺项且提供 pp_update 时，用回读的新版本和原 savePath 提交一次后续提案。没有工具或权限时直接说明阻碍，不要换路径或反复检索。"
						}
						input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: reminder})
						saveCheckpoint()
						a.publishStream(task.ID, streamEvent{Event: "note", Text: "正在补充 PP 文件交付步骤…", Round: round})
						continue
					}
					return out, input, err
				}
			}
			stopDirectives, stopErr := a.runHarnessHooksWithInput(ctx, task, stepName, input, HookStop, HarnessHookInput{Result: out})
			if stopErr != nil {
				var blocked *HarnessHookBlockError
				if !errors.As(stopErr, &blocked) {
					return out, input, stopErr
				}
				if stopHookContinues >= 2 || round+1 >= maxRounds {
					return out, input, fmt.Errorf("%w：Stop Hook 持续要求继续：%s", errDeliveryIncomplete, blocked.Error())
				}
				stopHookContinues++
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning}, Message{Role: "user", Content: "Stop Hook requires continued work: " + blocked.Error()})
				saveCheckpoint()
				continue
			}
			if len(stopDirectives.Context) > 0 {
				if stopHookContinues >= 2 || round+1 >= maxRounds {
					return out, input, fmt.Errorf("%w：Stop Hook 持续补充工作上下文", errDeliveryIncomplete)
				}
				stopHookContinues++
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
				input = appendHarnessHookContext(input, stopDirectives)
				saveCheckpoint()
				continue
			}
			if usage.deepSeekReasoning != nil {
				input = append(input, Message{Role: "assistant", Content: out, DeepSeekReasoning: usage.deepSeekReasoning})
			}
			return out, input, nil
		}
		input = append(input, providerAssistantMessage(cfg, out, calls, usage))
	dispatchTools:
		// Validate before hooks, checkpoints or parallel reads can dispatch any part of the batch.
		if reason, bad := invalidToolCallReason(calls, requestTools); bad {
			if readRecoveryThisRound || imageRecoveryThisRound {
				// Close the rejected tool exchange before the next provider
				// request. Without IDs the exchange cannot be represented.
				hasIDs := true
				for _, call := range calls {
					hasIDs = hasIDs && call.ID != ""
				}
				if !hasIDs {
					input = input[:len(input)-1]
				} else {
					for _, call := range calls {
						input = append(input, Message{Role: "tool", ToolCallID: call.ID, Content: "未执行：本轮未声明该工具；工具将在下一轮恢复。"})
					}
				}
			} else {
				// Reject the entire undispatched frame, including provider-specific
				// items. A call without a matching result pins all later history.
				input = input[:len(input)-1]
			}
			task.invalidToolCallStreak++
			if task.invalidToolCallStreak >= invalidToolCallStreakLimit {
				_ = a.checkpointExecution(task, stepName, input, "invalid_tool_call_breaker", nil, "")
				return "", input, fmt.Errorf("%w：模型连续 %d 轮返回无效工具调用（%s），已停止执行并保留检查点", errDeliveryIncomplete, task.invalidToolCallStreak, reason)
			}
			a.publishStream(task.ID, streamEvent{Event: "note", Text: "模型返回了无法执行的工具调用（" + reason + "），未执行；正在请求重新生成…", Round: round})
			input = append(input, Message{Role: "user", Content: "【系统】上一轮工具调用无法执行（" + reason + "）。整批调用均未执行，没有产生结果。请只用本次声明列表中的工具名，参数必须是完整合法的 JSON 对象；不要重复无效调用。若任务已完成，直接返回正常正文。"})
			saveCheckpoint()
			continue
		}
		task.invalidToolCallStreak = 0
		if stop := stopErr(); stop != nil {
			for _, call := range calls {
				input = append(input, Message{Role: "tool", ToolCallID: call.ID, Content: "因任务暂停，此调用尚未执行；恢复时请根据已有上下文判断是否需要重新调用。"})
			}
			saveCheckpoint()
			return "", input, stop
		}
		batchCost := 0
		for _, call := range calls {
			batchCost += pluginPlanDispatchCost(call)
		}
		nestedCost := 0
		if environmentPool != nil {
			environmentPool.mergeMu.Lock()
			nestedCost = environmentPool.mergedCalls
			environmentPool.mergeMu.Unlock()
		}
		if toolCallsUsed+batchCost+nestedCost > maxToolCalls {
			msg := fmt.Sprintf("本步骤工具调用预算已达 %d 次（依据工具调用最大轮次 %d 推导），后续调用未执行。%s", maxToolCalls, maxRounds, toolRoundLimitGuidance)
			for _, call := range calls {
				input = append(input, Message{Role: "tool", ToolCallID: call.ID, Content: "未执行：" + msg})
			}
			a.publishStream(task.ID, streamEvent{Event: "note", Text: msg, Round: round})
			saveCheckpoint()
			return "", input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
		}
		imageSink := &pluginImageSink{textOnly: modelExplicitlyTextOnly(cfg)}
		parallelReadBatch := !readRecoveryThisRound && !imageRecoveryThisRound && len(checkpointEffects) == 0 && reflectionAvoidKey == "" && parallelReadOnlyToolBatchEligible(task, calls)
		var readBatchResults []ToolResult
		beforeToolBlocks := make(map[string]*HarnessHookBlockError)
		heartbeatStops := make([]chan struct{}, len(calls))
		startHeartbeat := func(call ToolCall) chan struct{} {
			hbStop := make(chan struct{})
			go func(callID, toolName string) {
				tk := time.NewTicker(15 * time.Second)
				defer tk.Stop()
				for {
					select {
					case <-tk.C:
						a.publishStream(task.ID, streamEvent{Event: "heartbeat", Tool: toolName, CallID: callID})
					case <-hbStop:
						return
					}
				}
			}(call.ID, call.Function.Name)
			return hbStop
		}
		if parallelReadBatch {
			for _, call := range calls {
				if ctx.Err() != nil {
					for _, stop := range heartbeatStops {
						if stop != nil {
							close(stop)
						}
					}
					for _, pending := range calls {
						input = append(input, Message{Role: "tool", ToolCallID: pending.ID, Content: "因任务暂停，此调用尚未执行；恢复时请根据已有上下文判断是否需要重新调用。"})
					}
					saveCheckpoint()
					return "", input, ctx.Err()
				}
				var args map[string]any
				if json.Unmarshal([]byte(call.Function.Arguments), &args) == nil {
					if err := a.recoveryOperationError(task, call.Function.Name, args, nil); err != nil {
						return "", input, err
					}
				}
				hookDirectives, err := a.runHarnessHooksWithInput(ctx, task, stepName, input, HookBeforeTool, HarnessHookInput{CallID: call.ID, Tool: call.Function.Name, ToolArgs: json.RawMessage(call.Function.Arguments)})
				if err != nil {
					var blocked *HarnessHookBlockError
					if !errors.As(err, &blocked) {
						return "", input, err
					}
					beforeToolBlocks[call.ID] = blocked
				}
				input = appendHarnessHookContext(input, hookDirectives)
				if err := a.checkpointExecution(task, stepName, input, "tool_dispatch", &call, ""); err != nil {
					return "", input, err
				}
				a.publishStream(task.ID, streamEvent{Event: "intent", Tool: call.Function.Name, Args: summarizeToolArgs(call.Function.Arguments), CallID: call.ID, Round: round})
			}
			for i, call := range calls {
				heartbeatStops[i] = startHeartbeat(call)
			}
			batchCtx := context.WithValue(ctx, semanticSearchBatchCacheKey{}, &semanticSearchBatchCache{})
			var benchSlots chan struct{}
			if task.TerminalBenchBridgeRequired {
				benchSlots = make(chan struct{}, task.BenchReadParallelism)
				a.mu.Lock()
				if m := task.BenchMetrics; m != nil {
					m.ReadBatches++
					m.ParallelReads += len(calls)
				}
				a.mu.Unlock()
			}
			readBatchResults = executeIndexedToolResultBatch(batchCtx, calls, func(readCtx context.Context, call ToolCall) ToolResult {
				if benchSlots != nil {
					select {
					case benchSlots <- struct{}{}:
						defer func() { <-benchSlots }()
					case <-readCtx.Done():
						return ToolResult{CallID: call.ID, Content: "Harbor 只读批次已取消"}
					}
				}
				if blocked := beforeToolBlocks[call.ID]; blocked != nil {
					return hookBlockedToolResult(call, blocked)
				}
				return a.executeToolResult(context.WithValue(readCtx, pluginImageKey{}, &pluginImageSink{}), call, task, nil)
			})
			for _, stop := range heartbeatStops {
				if stop != nil {
					close(stop)
				}
			}
		}
		for callIndex, call := range calls {
			// A preceding approval in this batch can exhaust the trial
			// budget. Never run the following operation on a stale balance.
			if task.TerminalBenchBridgeRequired && !parallelReadBatch && callIndex > 0 {
				a.mu.Lock()
				_, err := task.outputBudgetLocked(1, 0)
				a.mu.Unlock()
				if err != nil {
					for _, skipped := range calls[callIndex:] {
						input = append(input, Message{Role: "tool", ToolCallID: skipped.ID, Content: "任务 token 预算已用尽，此调用未执行。"})
					}
					saveCheckpoint()
					return "", input, err
				}
			}
			toolCallsUsed += pluginPlanDispatchCost(call)
			if len(checkpointEffects) > 0 && !outputLimitAlwaysFreshRead(call.Function.Name, call.Function.Arguments) {
				if previous, ok := checkpointEffects[outputLimitCallKey(call.Function.Name, call.Function.Arguments)]; ok {
					result := outputLimitReuseResult(previous)
					input = append(input, Message{Role: "tool", ToolCallID: call.ID, Content: result})
					if err := a.checkpointExecution(task, stepName, input, "tool_receipt_reused", &call, result); err != nil {
						return "", input, err
					}
					continue
				}
			}
			var hbStop chan struct{}
			beforeToolBlock := beforeToolBlocks[call.ID]
			reflectionBlocked := !reflectionDiverged && reflectionAvoidKey != "" && toolReflectionCallKey(call.Function.Name, call.Function.Arguments) == reflectionAvoidKey
			if !reflectionDiverged && reflectionAvoidKey != "" && !reflectionBlocked {
				reflectionDiverged = true
				reflectionAvoidKey = ""
				a.markToolReflectionDiverged(task)
			}
			if !parallelReadBatch && !reflectionBlocked {
				if call.Function.Name != "run_plugin_plan" {
					var args map[string]any
					if json.Unmarshal([]byte(call.Function.Arguments), &args) == nil {
						if err := a.recoveryOperationError(task, call.Function.Name, args, nil); err != nil {
							return "", input, err
						}
					}
				}
				hookDirectives, err := a.runHarnessHooksWithInput(ctx, task, stepName, input, HookBeforeTool, HarnessHookInput{CallID: call.ID, Tool: call.Function.Name, ToolArgs: json.RawMessage(call.Function.Arguments)})
				if err != nil {
					if !errors.As(err, &beforeToolBlock) {
						return "", input, err
					}
				}
				input = appendHarnessHookContext(input, hookDirectives)
				if err := a.checkpointExecution(task, stepName, input, "tool_dispatch", &call, ""); err != nil {
					return "", input, err
				}
				// 行动意图透明：执行前先推送「准备调用什么工具 + 具体参数/命令」
				a.publishStream(task.ID, streamEvent{Event: "intent", Tool: call.Function.Name, Args: summarizeToolArgs(call.Function.Arguments), CallID: call.ID, Round: round})
				hbStop = startHeartbeat(call)
			}
			execution := ToolResult{}
			if reflectionBlocked {
				execution = ToolResult{OK: false, Content: "【反思约束】此调用与刚才重复 3 次的工具及参数完全相同，本次未执行。请按照刚生成的结构化反思选择不同的信息来源、执行动作或交付路径；不要仅改变措辞后重试。若没有新的可证伪假设，交付已有结果或报告具体阻塞。"}
			} else if beforeToolBlock != nil {
				execution = hookBlockedToolResult(call, beforeToolBlock)
				if hbStop != nil {
					close(hbStop)
				}
			} else if parallelReadBatch {
				execution = readBatchResults[callIndex]
			} else {
				toolCtx := context.WithValue(ctx, pluginImageKey{}, imageSink)
				if call.Function.Name == "submit_file_proposals" && len(calls) == 1 && stepName == "chat" {
					toolCtx = context.WithValue(toolCtx, proposalStageKey{}, true)
				}
				execution = a.executeToolResult(toolCtx, call, task, versions)
				close(hbStop)
			}
			result := execution.Content
			repeats := repeatCounts.observe(call, result)
			pauseRepeats := repeats
			if task.TerminalBenchBridgeRequired {
				pauseRepeats = benchToolRepeats.observe(call, result, execution.OK, repeats)
				if successfulBenchShell(call, result, execution.OK) || suppressedBenchRead(call, result) || call.Function.Name == "view_image" && execution.OK {
					repeats = pauseRepeats
				}
			}
			if repeats >= 3 && repeatCounts.emptyCollections > 0 {
				result += "\n\n[系统提示] 连续收取没有就绪的 worker。如果只需等待正在运行的任务，请用 environment_collect_ready(wait=true) 等待下一项结果；如果没有未完成的任务，请继续主任务。"
			} else if repeats >= 3 {
				result += "\n\n" + repeatedToolResultGuidance(call.Function.Name, result, repeats)
			}
			// 失败反馈只消费工具执行状态，不把普通输出中的错误词当成失败。
			isErr := !execution.OK
			if isErr {
				if task.TerminalBenchBridgeRequired && call.Function.Name == "run_shell" {
					consecutiveFail[call.Function.Name] = benchToolRepeats.shellFailureStreak(call, consecutiveFail[call.Function.Name])
				} else {
					consecutiveFail[call.Function.Name]++
				}
				a.mu.Lock()
				task.Failures++
				a.mu.Unlock()
				if consecutiveFail[call.Function.Name] >= 3 {
					result += "\n\n[系统提示] 该工具（" + call.Function.Name + "）已连续失败3次，建议换一种方式或请求用户协助。"
				}
			} else {
				consecutiveFail[call.Function.Name] = 0
			}
			// MM-05：插件工具调用结果沉淀为使用经验（此处不持锁；插件归属实时解析）
			pid := a.pluginOwnerOf(call.Function.Name)
			if pid != "" {
				a.recordPluginExperience(call.Function.Name, pid, !isErr, result)
			}
			display := result
			if len(display) > 2000 {
				display = display[:2000] + "…（结果已截断）"
			}
			a.mu.Lock()
			// Result 保留完整原始结果（计量/验收依据）；Preview 供界面展示
			// #45：子任务记录的工具调用归属到对应子 Agent（带会话编号/标题），
			// 主任务自身调用（含 spawn_subagent）归主 Agent。
			recordedResult := result
			if task.TerminalBenchBridgeRequired && (call.Function.Name == "read_file" || call.Function.Name == "write_file" || call.Function.Name == "view_image") && execution.OK {
				// Keep the verified file receipt separate from model-facing guidance.
				// Appending guidance to the receipt makes later snapshot checks
				// compare the guidance against the actual file content.
				recordedResult = execution.Content
			}
			tu := ToolUse{Tool: call.Function.Name, Args: call.Function.Arguments, Result: recordedResult, Preview: display, CallID: call.ID, CompletedAt: time.Now().UTC().Format(time.RFC3339Nano)}
			tu.NotDispatched = execution.ErrorCode == pluginLockSkippedCode
			if task.ParentSessionID != "" {
				tu.Who = "sub"
				tu.ChildSessionID = task.ChildSessionID
				tu.ChildNumber = task.ChildNumber
				tu.ChildTitle = task.ChildTitle
			} else {
				tu.Who = "main"
			}
			task.ToolUses = append(task.ToolUses, tu)
			recordID := len(task.ToolUses)
			planStreak := terminalBenchPlanUpdateStreak(task)
			readFileStreak := terminalBenchReadFileStreak(task)
			a.mu.Unlock()
			if checkpointEffects != nil && !tu.NotDispatched && !outputLimitAlwaysFreshRead(tu.Tool, tu.Args) {
				checkpointEffects[outputLimitCallKey(tu.Tool, tu.Args)] = tu
			}
			recoverRead := callIndex == len(calls)-1 && terminalBenchShouldRecoverRead(task, call, execution.Content, pauseRepeats)
			recoveryInstruction := terminalBenchReadRecoveryInstruction
			if recoverRead {
				if _, _, _, ranged := terminalBenchCompletedSuppressedRange(call, execution.Content); ranged {
					if original, ok := a.terminalBenchRecoverRange(ctx, task, call, execution.Content); ok {
						result += "\n\n[AIDE 已核验的原始片段，仅供本轮参考]\n" + original
						recoveryInstruction = terminalBenchRangeRecoveryInstruction
					} else {
						recoverRead = false
					}
				}
			}
			toolMessageIndex := len(input)
			input = append(input, Message{Role: "tool", ToolCallID: call.ID, Content: fmt.Sprintf("[工具记录%d]\n%s", recordID, toolResultForModel(call.Function.Name, result))})
			if execution.ErrorCode == pluginOutcomeUnknownCode {
				// Bind the unresolved operation to the original arguments for recovery review.
				input[toolMessageIndex].Content = "TOOL_OUTCOME_UNKNOWN\n" + input[toolMessageIndex].Content
			}
			input = append(input, execution.ContextMessages...)
			if callIndex == len(calls)-1 && execution.OK && call.Function.Name == "view_image" {
				receipt, recoverImage := terminalBenchImageForRecovery(task, call, execution.Content, pauseRepeats, modelExplicitlyTextOnly(cfg))
				if _, available := withoutTerminalBenchImageTool(tools); recoverImage && available {
					benchImageRecoveryReceipt = receipt
					benchImageRecoveryPending = true
					input = append(input, Message{Role: "user", Content: terminalBenchImageRecoveryInstruction})
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "已提示模型复用图像回执，下一轮恢复图像工具", Round: round})
				}
			}
			if recoverRead {
				if _, available := withoutTerminalBenchReadTool(tools); available {
					benchReadRecoveryPending = true
					input = append(input, Message{Role: "user", Content: recoveryInstruction})
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "已提醒模型使用已读内容，下一轮恢复读取工具", Round: round})
				}
			}
			if err := a.checkpointExecution(task, stepName, input, "tool_result", &call, result); err != nil {
				return "", input, err
			}
			if beforeToolBlock == nil && !reflectionBlocked {
				afterDirectives, err := a.runHarnessHooksWithInput(ctx, task, stepName, input, HookAfterTool, HarnessHookInput{CallID: call.ID, Tool: call.Function.Name, ToolArgs: json.RawMessage(call.Function.Arguments), Result: result, OK: &execution.OK})
				if err != nil {
					return "", input, err
				}
				input = appendHarnessHookContext(input, afterDirectives)
			}
			saveCheckpoint()
			a.publishStream(task.ID, streamEvent{Event: "tool", Tool: call.Function.Name, Preview: display, CallID: call.ID, OK: !isErr})
			// Plugin calls and plans are serial here. Stop only on a host
			// signal, never on arbitrary text returned by a plugin.
			if (execution.ErrorCode == pluginLockedCode || tu.NotDispatched || execution.ErrorCode == pluginOutcomeUnknownCode) && !parallelReadBatch {
				msg := "Aide 锁屏状态发生变化，插件任务已暂停。解锁后请从检查点继续，先核对已发出的操作，勿重复写入。"
				if execution.ErrorCode == pluginOutcomeUnknownCode {
					msg = "插件调用期间锁屏状态或文件来源发生变化，执行结果不确定。请先核验实际状态并查看恢复预览，勿重复写入。"
				}
				for _, skipped := range calls[callIndex+1:] {
					input = append(input, Message{Role: "tool", ToolCallID: skipped.ID, Content: "未执行：" + msg})
				}
				saveCheckpoint()
				a.publishStream(task.ID, streamEvent{Event: "note", Text: msg, Round: round})
				return "", input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
			}
			if projectDelivery && pid != "" {
				if !isErr && !strings.HasPrefix(strings.TrimSpace(execution.Content), "错误：") &&
					(strings.HasSuffix(call.Function.Name, "_update") || strings.HasSuffix(call.Function.Name, "_save")) {
					clear(projectReads)
				}
				if reads, observed := projectReads.observe(call, execution.Content, execution.OK); observed {
					updateTool := strings.TrimSuffix(call.Function.Name, "_open") + "_update"
					instruction := "请使用项目插件的更新工具完成内容，并指定保存路径提交 PP 文件审批。"
					if a.pluginOwnerOf(updateTool) == pid {
						instruction = "请调用 " + updateTool + "，按需求传入 changes 并指定 savePath 提交 PP 文件审批。"
					}
					if reads == projectReadNudgeAfter {
						input[toolMessageIndex].Content += "\n\n【AIDE 执行提示】同一 PP 项目已重复打开或读取同一范围。复用已有结果。" + instruction + " 若路径不可用，请选用已确认的来源。"
						saveCheckpoint()
					}
					if reads >= projectReadPauseAfter {
						msg := "同一 PP 项目已重复读取 8 次，任务已暂停并保留检查点。" + instruction + " 若来源不可用，请核查文件路径或来源权限。"
						input[toolMessageIndex].Content += "\n\n【AIDE 执行控制】" + msg
						for _, skipped := range calls[callIndex+1:] {
							input = append(input, Message{Role: "tool", ToolCallID: skipped.ID, Content: "未执行：" + msg})
						}
						saveCheckpoint()
						a.publishStream(task.ID, streamEvent{Event: "note", Text: msg, Round: round})
						return "", input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
					}
				}
			}
			if projectDelivery {
				projectWorkSteps++
				name := call.Function.Name
				if !isErr && (name == "write_file" || name == "submit_file_proposals" || strings.HasSuffix(name, "_update") || strings.HasSuffix(name, "_save")) {
					a.mu.Lock()
					files := append([]Change(nil), task.Files...)
					a.mu.Unlock()
					digest, found := projectProposalFingerprint(files)
					if found && digest != projectProposal {
						projectProposal, projectWorkSteps = digest, 0
					}
				}
				if projectWorkSteps == projectWorkNudgeAfter {
					input[toolMessageIndex].Content += "\n\n【AIDE 执行提示】已进行多次工具调用，尚未形成新的 PP 文件提案。请使用已读取的需求，调用项目更新工具并指定 savePath；如果来源不可写，请说明具体阻碍和可用路径。"
					saveCheckpoint()
				}
				if projectWorkSteps >= projectWorkPauseAfter {
					msg := "连续 32 次工具调用未形成新的 PP 文件提案，任务已暂停并保留检查点。请核查来源权限和保存路径，继续时直接处理已有需求。"
					input[toolMessageIndex].Content += "\n\n【AIDE 执行控制】" + msg
					for _, skipped := range calls[callIndex+1:] {
						input = append(input, Message{Role: "tool", ToolCallID: skipped.ID, Content: "未执行：" + msg})
					}
					saveCheckpoint()
					a.publishStream(task.ID, streamEvent{Event: "note", Text: msg, Round: round})
					return "", input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
				}
			}
			if task.TerminalBenchBridgeRequired && call.Function.Name == "update_plan" {
				if planStreak >= terminalBenchPlanUpdateNudgeAfter && !planStagnationNudged {
					msg := "【AIDE 执行控制】连续多次只更新计划，没有调用任务工具。计划已保存；请停止重复更新计划，立即执行一项与题目相关的读取、计算、验证或交付操作；若已完成或确有阻碍，直接给出带证据的结果。不要为重置此提醒而调用无关工具。"
					input = append(input, Message{Role: "user", Content: msg})
					planStagnationNudged = true
					saveCheckpoint()
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "已提示模型停止重复更新计划并推进题目", Round: round})
				}
				if planStreak >= terminalBenchPlanUpdatePauseAfter && callIndex == len(calls)-1 {
					msg := "Terminal-Bench 运行已暂停：连续 5 次只更新计划，没有推进题目。计划和工具记录已保留；恢复时请先执行一项相关任务操作或报告具体阻碍。"
					for _, skipped := range calls[callIndex+1:] {
						input = append(input, Message{Role: "tool", ToolCallID: skipped.ID, Content: "未执行：" + msg})
					}
					saveCheckpoint()
					a.publishStream(task.ID, streamEvent{Event: "note", Text: msg, Round: round})
					return msg, input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
				}
			} else if task.TerminalBenchBridgeRequired {
				planStagnationNudged = false
			}
			if task.TerminalBenchBridgeRequired && call.Function.Name == "read_file" {
				if readFileStreak >= terminalBenchReadFileNudgeAfter && !readFileStagnationNudged {
					msg := "【AIDE 执行提示】已连续读取多个不同文件。复用已有内容，继续读取完成任务所需的输入，避免重复读取。输入齐备后尽快执行计算、生成产物并验证结果。"
					input = append(input, Message{Role: "user", Content: msg})
					readFileStagnationNudged = true
					saveCheckpoint()
					a.publishStream(task.ID, streamEvent{Event: "note", Text: "已提示模型复用已读内容并及时执行任务", Round: round})
				}
			} else if task.TerminalBenchBridgeRequired {
				readFileStagnationNudged = false
			}
			freshToolProgress := !isErr && !(task.TerminalBenchBridgeRequired && suppressedBenchRead(call, execution.Content))
			if freshToolProgress && repeats == 1 && repeatCounts.emptyCollections == 0 && call.Function.Name != "update_plan" {
				// Planning alone cannot re-arm a stalled request.
				if lengthRecoveryAttempts > 0 {
					lengthRecoveryAttempts = 0
					a.mu.Lock()
					task.OutputLimitRecovery = ""
					a.mu.Unlock()
				}
				// Partial-stream retries are bounded until a new tool result
				// is recorded. Later interruptions are independent of that
				// recovered request chain.
				partialStreamContinuations = 0
				nativeToolCorrectionUsed = false
			}
			if ctx.Err() != nil && !parallelReadBatch {
				for _, skipped := range calls[callIndex+1:] {
					input = append(input, Message{Role: "tool", ToolCallID: skipped.ID, Content: "因任务暂停，此调用尚未执行；恢复时请根据已有上下文判断是否需要重新调用。"})
				}
				saveCheckpoint()
				return "", input, ctx.Err()
			}
			if call.Function.Name == "submit_file_proposals" && result == proposalStageReceipt && len(task.Steer) == 0 {
				if err := a.checkTaskDelivery(task, result); err != nil {
					return result, input, err
				}
				return result, input, nil
			}
			if !benchReadRecoveryPending && !benchImageRecoveryPending && a.shouldReflectRepeatedTool(task, call, repeats, callIndex == len(calls)-1, repeatCounts.emptyCollections) {
				reflection, _ := a.reflectRepeatedTool(ctx, cfg, params, task, call, repeats)
				reflectionAvoidKey = toolReflectionCallKey(call.Function.Name, call.Function.Arguments)
				reflectionDiverged = false
				input = append(input, Message{Role: "user", Content: reflection.instruction()})
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "已生成结构化反思并锁定原样重试；下一假设：" + reflection.RevisedHypothesis + "；下一步：" + reflection.NextAction, Round: round})
				progressReviewBaseline = len(task.ToolUses)
				saveCheckpoint()
				if ctx.Err() != nil {
					return "", input, ctx.Err()
				}
			} else if !benchReadRecoveryPending && !benchImageRecoveryPending && a.shouldReflectToolProgress(task, len(task.ToolUses)-progressReviewBaseline, callIndex == len(calls)-1) {
				reflection, _ := a.reflectRepeatedTool(ctx, cfg, params, task, call, 0)
				progressReviewBaseline = len(task.ToolUses)
				input = append(input, Message{Role: "user", Content: reflection.instruction()})
				a.publishStream(task.ID, streamEvent{Event: "note", Text: "已生成可继续当前策略的进度提醒；建议：" + reflection.NextAction, Round: round})
				saveCheckpoint()
				if ctx.Err() != nil {
					return "", input, ctx.Err()
				}
			}
			if pauseRepeats >= 8 && !parallelReadBatch {
				msg := "同一工具调用的参数与结果已重复 8 次，本步骤已暂停重复探测；请点击「继续」换一种方法，或核查远端路径与命令。"
				if task.TerminalBenchBridgeRequired {
					msg = "Terminal-Bench 隔离试次因同一工具调用重复 8 次而暂停；此试次不可继续，runner 会将其记为失败。请用新试次重跑，并按已验证回执改变参数或方法；不得重放相同调用或绕过文件桥接。"
				}
				if repeatCounts.emptyCollections > 0 {
					msg = "连续 8 次收取均无就绪的工作环境，本步骤已暂停空轮询。继续后请检查队列；有未结束任务时，用 environment_collect_ready(wait=true) 等待。"
				}
				for _, skipped := range calls[callIndex+1:] {
					input = append(input, Message{Role: "tool", ToolCallID: skipped.ID, Content: "未执行：" + msg})
				}
				a.publishStream(task.ID, streamEvent{Event: "note", Text: msg, Round: round})
				return msg, input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
			}
		}
		if parallelReadBatch && ctx.Err() != nil {
			return "", input, ctx.Err()
		}
		input = appendPluginImagesForModel(input, imageSink, cfg)
		a.mu.Lock()
		task.Steps[stepIndex].Content = toolNoticePrefix + strings.Join(toolCallNames(calls), ", ")
		a.mu.Unlock()
	}
	saveCheckpoint()
	if strings.TrimSpace(lastOut) == "" {
		a.mu.Lock()
		nTools := len(task.ToolUses)
		a.mu.Unlock()
		msg := fmt.Sprintf("工具调用轮次已达上限（%d 轮），模型在最后一轮没有生成正文。已记录 %d 次工具调用。%s", maxRounds, nTools, toolRoundLimitGuidance)
		return "", input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
	}
	msg := fmt.Sprintf("工具调用轮次达到上限（%d 轮），回答未完成。%s", maxRounds, toolRoundLimitGuidance)
	return lastOut, input, fmt.Errorf("%w：%s", errDeliveryIncomplete, msg)
}
