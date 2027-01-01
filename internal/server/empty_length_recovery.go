package server

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
)

const (
	volcengineDeepSeekFlashModel = "deepseek-v4-1-flash-261017"
	outputLimitRetrying          = "retrying"
	outputLimitPaused            = "paused"
	outputLimitResuming          = "resuming"
	outputLimitRetryNote         = "模型达到输出上限但未返回正文或工具调用，正在从已保存进度自动续接…"
	outputLimitPauseMessage      = "模型达到输出上限但未返回正文或可执行的工具调用。任务尚未完成，已保存进度，可从检查点继续。"
	outputLimitNudge             = "【运行时续接】上一轮达到输出上限，没有得到正文或新的工具调用。沿原任务和上方已经保存的工具结果继续，不要从头开始。优先只发出完成任务所需的下一项工具调用；仍有工作就继续调用工具，不要把计划或已有提案写成已交付。不要重复已执行的操作。若文件已变化才重新读取；没有获批的写入提案仍需按原规则审批。"
	qwenOutputLimitNudge         = "【运行时续接】上一轮达到输出上限，没有得到正文或新的工具调用。本次恢复只输出一段简短正文，概括当前进度和下一步；不要调用工具，不要输出工具调用标记，不要把计划或已有提案写成已交付。后续普通轮次会恢复原推理配置和工具能力，再继续未完成的工作。"
)

type outputLimitReadEvidence struct {
	Path string `json:"path"`
	Hash string `json:"sha256"`
}

// The provider and effect receipts remain pinned across workflow phases.
// Only OutputLimitRecovery indicates an outstanding request to recover.
func (task *Task) outputLimitBound() bool {
	return task.OutputLimitProvider != "" || task.OutputLimitRecovery != ""
}

func isEmptyOutputLimit(out string, calls []ToolCall, finish string, err error) bool {
	if strings.TrimSpace(out) != "" || len(calls) != 0 {
		return false
	}
	var empty *emptyCompletionError
	return finish == "length" || errors.As(err, &empty) && empty.finish == "length"
}

// Flash counts reasoning against max_tokens. Leave custom budgets untouched
// and avoid compacting history solely to increase a recovery request.
func supportsExpandedOutputRecovery(cfg Settings) bool {
	if tokenPlanDeepSeekFlash(cfg) || deepSeekChatFamily(cfg) == "flash" || arkDeepSeekFlash(cfg) {
		// Flash defaults to high thinking. Only expand a default
		// request on recovery, never an explicit low/off or custom budget.
		if modelCapabilityStatus(cfg, "reasoning") == "unsupported" {
			return false
		}
		switch adaptedReasoningEffort(cfg, cfg.ReasoningEffort) {
		case "high", "max", "auto":
			return true
		}
		return false
	}
	// Preserve the legacy high-effort budget for compatible Flash proxies.
	if cfg.Model == "deepseek-flash" && cfg.ReasoningEffort == "high" {
		return true
	}
	// 百炼/Token Plan 的 qwen4-max 默认输出上限是 32768（思考与正文共享），
	// Aide 的 8192 会让一次工具调用或总结就吃满预算；恢复时同样放大到默认上限。
	return qwenExpandedOutputModel(cfg)
}

func isVolcengineArkEndpoint(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u.Scheme == "https" && u.User == nil &&
		strings.EqualFold(u.Hostname(), "ark.cn-beijing.volces.com") &&
		(u.Port() == "" || u.Port() == "443") && u.RawQuery == "" && u.Fragment == "" &&
		strings.TrimRight(u.EscapedPath(), "/") == "/api/v3"
}

func qwenExpandedOutputModel(cfg Settings) bool {
	model := strings.ToLower(strings.TrimSpace(cfg.Model))
	if model != "qwen4-max" && model != "qwen4-max-preview" {
		return false
	}
	return isBailianEndpoint(cfg.BaseURL)
}

func recoveryMaxTokens(cfg Settings, profile string, budget, window int, messages []Message, tools []any) int {
	if !supportsExpandedOutputRecovery(cfg) || profile != "default" || budget != maxTokensDefault {
		return budget
	}
	// Eligibility follows the original profile, but estimate the actual retry.
	cfg, _ = outputLimitRecoveryRequest(cfg, 1)
	return expandedOutputBudget(cfg, budget, window, messages, tools)
}

func expandedOutputBudget(cfg Settings, budget, window int, messages []Message, tools []any) int {
	// Count the same provider-specific history that will go on the wire.
	available := window - estimateProviderRequestPromptTokens(cfg, messages, tools)
	return max(budget, min(4*maxTokensDefault, available))
}

func qwenOutputLimitRecoveryNeedsNonThinking(cfg Settings) bool {
	if !isBailianEndpoint(cfg.BaseURL) {
		return false
	}
	model := strings.ToLower(strings.TrimSpace(cfg.Model))
	if model != "qwen4-max" && model != "qwen4-max-preview" {
		return false
	}
	// Auto defaults to high on Bailian and can consume the entire output budget
	// with reasoning. An explicit off selection already has the desired behavior.
	return cfg.ReasoningEffort != "off" && modelCapabilityStatus(cfg, "reasoning") != "unsupported"
}

// Keep the original tool surface. The first recovery spends no budget on
// thinking; a second, bounded attempt uses low reasoning if the provider
// again returns no usable advance. Neither changes the session selection.
func qwenOutputLimitRequest(cfg Settings, attempt int) Settings {
	cfg.ReasoningEffort = "off"
	if attempt > 1 {
		cfg.ReasoningEffort = "low"
	}
	return cfg
}

// Select a request-local fallback before fitting the context. Ark Flash bills
// thinking against the output cap and replays prior reasoning with tools.
// Keeping the checkpoint intact lets ordinary rounds resume the original mode.
func outputLimitRecoveryRequest(cfg Settings, attempt int) (Settings, bool) {
	if qwenOutputLimitRecoveryNeedsNonThinking(cfg) {
		return qwenOutputLimitRequest(cfg, attempt), true
	}
	if arkDeepSeekFlash(cfg) && deepSeekThinking(cfg) {
		cfg.ReasoningEffort = "off"
		return cfg, true
	}
	return cfg, false
}

func outputLimitInstruction(input []Message) []Message {
	nudge := outputLimitNudge
	if len(input) > 0 {
		last := input[len(input)-1]
		if last.Role == "user" && (last.Content == outputLimitNudge || last.Content == qwenOutputLimitNudge) {
			if last.Content == nudge {
				return input
			}
			out := append([]Message(nil), input...)
			out[len(out)-1].Content = nudge
			return out
		}
	}
	return append(input, Message{Role: "user", Content: nudge})
}

// Capture only server-produced full-read hashes, not model-provided strings or
// copied file contents. Initial task identity (workspace ID/rev/root) is carried
// over by the ordinary resume endpoint. Revalidation never updates this hash.
func collectOutputLimitReadEvidence(task *Task) map[string]outputLimitReadEvidence {
	keys := make([]string, 0, len(task.readSnapshots))
	for k := range task.readSnapshots {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	evidence := map[string]outputLimitReadEvidence{}
	for _, k := range keys {
		v := task.readSnapshots[k]
		if len(evidence) >= 256 {
			break
		}
		if len(k) <= 4096 && safePath(v.Path) == nil && validOutputLimitHash(v.BaseHash) {
			evidence[k] = outputLimitReadEvidence{v.Path, v.BaseHash}
		}
	}
	return evidence
}

func validOutputLimitHash(v string) bool {
	raw, err := hex.DecodeString(v)
	return err == nil && len(raw) == 32
}

// Caller holds the app lock. Old snapshots remain usable only inside the same
// workspace instance and root. A later real read will supersede this evidence.
func (a *App) restoreOutputLimitReadsLocked(task *Task) {
	if task.WorkspaceID == "" || task.WorkspaceID != a.wsID() || task.AgentRoot.ID != "" && task.AgentRoot.ID != task.WorkspaceID {
		return
	}
	for k, v := range task.OutputLimitReads {
		if len(k) > 4096 || safePath(v.Path) != nil || path.Clean(v.Path) != v.Path || !validOutputLimitHash(v.Hash) ||
			(k != v.Path && !strings.HasSuffix(k, "\x00"+v.Path)) {
			continue
		}
		if task.readSnapshots == nil {
			task.readSnapshots = map[string]Change{}
		}
		if task.restoredOutputLimitReads == nil {
			task.restoredOutputLimitReads = map[string]bool{}
		}
		task.readSnapshots[k] = Change{Path: v.Path, BaseHash: v.Hash}
		task.restoredOutputLimitReads[k] = true
	}
}

// Only a safe fresh hash check can confirm that a persisted complete-read
// baseline still matches. It cannot admit a different version. Remote writes
// need a real re-read rather than comparing against an unrelated local root.
func (a *App) currentOutputLimitWorkspaceRead(task *Task, p, expected string, root *os.Root) (Change, bool) {
	a.mu.Lock()
	valid := task.WorkspaceID != "" && task.WorkspaceID == a.wsID() && task.WorkspaceRev == a.wsRevision && a.workspaceMode() != "ssh" &&
		(task.AgentRoot.ContainerAbs == "" || task.AgentRoot.ContainerAbs == a.containerAbs) &&
		(task.AgentRoot.DisplayHost == "" || task.AgentRoot.DisplayHost == a.workspaceDisplay)
	pinnedRoot := a.wsRoots[task.WorkspaceID]
	if pinnedRoot == nil {
		pinnedRoot = a.workspace
	}
	workPath := a.workPath
	a.mu.Unlock()
	if !valid || task.WorkspaceMode == "ssh" || root != nil && root != pinnedRoot {
		return Change{}, false
	}
	var err error
	root = pinnedRoot
	if root == nil {
		root, err = os.OpenRoot(workPath)
		if err != nil {
			return Change{}, false
		}
		defer root.Close()
	}
	window, err := readTextWindowWithOpener(p, boundFileOpener(root), 0, 0, true, 0, 1)
	if err != nil || window.Hash != expected {
		return Change{}, false
	}
	a.mu.Lock()
	valid = task.WorkspaceID == a.wsID() && task.WorkspaceRev == a.wsRevision
	a.mu.Unlock()
	if !valid {
		return Change{}, false
	}
	return Change{Path: p, BaseHash: expected, Before: workspaceReadPreview(window.Preview, window.Size)}, true
}

func outputLimitCallKey(name, args string) string {
	// Normalize object keys and whitespace without converting JSON numbers to
	// floating point. Deliberately do not infer equivalence of different actions.
	if json.Valid([]byte(args)) {
		dec := json.NewDecoder(strings.NewReader(args))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) == nil {
			if compact, err := json.Marshal(v); err == nil {
				args = string(compact)
			}
		}
	}
	return name + "\x00" + args
}

func outputLimitAlwaysFreshRead(name, args string) bool {
	switch name {
	case "read_file", "read_proposal", "list_files", "semantic_search", "docx_structure", "docx_list_comments", "document_search", "office_document_search", "office_document_read":
		return true
	case "run_shell":
		var a struct {
			Command string `json:"command"`
		}
		return json.Unmarshal([]byte(args), &a) == nil && readOnlyAllowed(a.Command)
	default:
		return false
	}
}

func completedOutputLimitEffects(uses []ToolUse) map[string]ToolUse {
	receipts := map[string]ToolUse{}
	for _, u := range uses {
		if !u.NotDispatched && u.CompletedAt != "" && u.CallID != "" && !outputLimitAlwaysFreshRead(u.Tool, u.Args) {
			receipts[outputLimitCallKey(u.Tool, u.Args)] = u
		}
	}
	return receipts
}

func outputLimitReuseResult(use ToolUse) string {
	// Only quote a bounded prior receipt. Do not call the tool, fire hooks, or
	// write another ToolUse. A failed/uncertain prior call is not safe to replay.
	const cap = 8192
	text := use.Result
	if len(text) > cap {
		text = strings.ToValidUTF8(text[:cap], "") + "\n…（原记录保留于工具记录）"
	}
	if text == "" {
		text = "（没有已记录正文）"
	}
	return "RECOVERY_ALREADY_RECORDED：同一任务已记录相同工具和参数。本次未重新执行，也不代表原操作已成功、提案获批或产物不变。请根据之前结果和当前状态继续，不要把此回执当作新效果。\n" + text
}

// Non-secret binding to the provider, model and protocol that actually failed;
// credentials are always reloaded through the usual vault.
func outputLimitProviderFingerprint(cfg Settings) string {
	return hash([]byte(cfg.Model + "\x00" + routerProviderID(cfg) + "\x00" + strings.TrimRight(cfg.BaseURL, "/") + "\x00" + cfg.Protocol))
}
