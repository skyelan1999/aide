package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"
)

const terminalBenchAssistedShellDenialGuidance = "不要原样重复被拒绝的命令。若缺少工具解析路径，可先单独用字面 type -P 名称查询，例如 type -P python3；查询不执行被查询程序。随后按实际路径补充所需元数据，再提交独立审核。若拒绝原因列出缺失文件或函数，逐项读取尚未完整核验的精确路径及直接调用实现；复用已有完整读取回执，不要反复读取未变化的入口文件。例外：如果审核明确说某路径的源码或只读快照未提供，而该路径已在最近一次成功 run_shell 之前读过，旧读取会因可能过时而被省略；只对审核点名的精确路径在最近一次成功 run_shell 后 read_file 一次，再提交更窄的新命令。若拒绝原因涉及分段摘要不一致，rangeSHA256 只摘要已读片段；使用稳定的 snapshotID 判断是否为同一文件版本，不要重读已成功的同一范围。证据补齐后提出范围更窄且实质不同的新命令供独立复核；每条命令仍须单独审核。修改前核对任务授权的目标路径、文件类型和链接状态。已有文本先用 read_file 读取，再用 write_file 提交；任务授权范围内必要的替换或清理须限定范围并独立审核。仅在任务要求不覆盖时使用排他创建，保留未获授权的原始文件。禁止换工具绕过拒绝。只有审核要求人工确认、证据无法通过允许的读取方式取得或风险仍无法消除时才停止并说明阻塞。"

func taskHarnessConfig(task *Task) HarnessConfig {
	if task.HarnessConfig != nil {
		return *task.HarnessConfig
	}
	return defaultHarnessConfig()
}
func taskToolDenied(task *Task, name string) bool {
	if name == "trial_mcp" && (task == nil || !task.TerminalBenchBridgeRequired || task.MCPServers == "" || task.NetworkAccess != "enabled") {
		return true
	}
	if task != nil && task.TerminalBenchBridgeRequired {
		switch name {
		case "trial_mcp", "search_text":
			if !task.AgentToolsSet {
				return true
			}
		case "run_shell", "read_file", "write_file", "view_image":
		case "update_plan":
			allowed := false
			if task.AgentToolsSet {
				for _, tool := range task.AgentTools {
					if tool == name {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				return true
			}
		default:
			return true
		}
	}
	for _, tool := range taskHarnessConfig(task).DenyTools {
		if tool == name {
			return true
		}
	}
	if task.AgentToolsSet {
		for _, tool := range task.AgentTools {
			if tool == name || (name == "collect_subagent" && tool == "spawn_subagent") {
				return false
			}
		}
		return true
	}
	return false
}

const terminalBenchFilePathGuidance = "Use a canonical task file under /app, /output, /workspace, or /results. Relative paths start in /app. Do not use hidden components (names beginning with a dot), symlinks, parent traversal or credential files."

func filterTaskTools(task *Task, tools []any) []any {
	filtered := make([]any, 0, len(tools))
	for _, tool := range tools {
		m, ok := tool.(map[string]any)
		if !ok {
			continue
		}
		fn, ok := m["function"].(map[string]any)
		if !ok {
			continue
		}
		name, _ := fn["name"].(string)
		if !taskToolDenied(task, name) {
			if task != nil && task.TerminalBenchBridgeRequired {
				if name == "trial_mcp" {
					filtered = append(filtered, terminalBenchMCPSchema())
					continue
				}
				if name == "search_text" {
					filtered = append(filtered, terminalBenchSearchSchema())
					continue
				}
				toolCopy := make(map[string]any, len(m))
				for key, value := range m {
					toolCopy[key] = value
				}
				functionCopy := make(map[string]any, len(fn))
				for key, value := range fn {
					functionCopy[key] = value
				}
				pathDescription := terminalBenchFilePathGuidance
				if name == "read_file" || name == "view_image" {
					pathDescription += " Task inputs under /shared are read-only."
				}
				props := map[string]any{"path": map[string]any{"type": "string", "description": pathDescription}}
				required := []string{"path"}
				switch name {
				case "view_image":
					functionCopy["description"] = "Inspect a trial PNG/JPEG (up to 4 MiB), optionally cropped in source pixels. Use this instead of printing encoded image data."
				case "read_file":
					functionCopy["description"] = "Read UTF-8 text from this Harbor trial only. Default reads return up to 32 KiB; large files can be read in line ranges (offset+limit) or UTF-8 byte ranges (byteOffset+byteLimit), up to 12 KiB per range. Continue with returned nextOffset/nextByteOffset until more=false. A repeated byte range may return the next verified chunk, marked with requestedByteOffset and servedByteOffset. A partial read permits only a reviewed unique oldText replacement in the returned range, using its short snapshotRef as snapshotID."
					props["offset"] = map[string]any{"type": "integer", "minimum": 0, "description": "Optional 0-based line offset; pair with limit"}
					props["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 512, "description": "Optional line count; pair with offset; response is capped at 12 KiB"}
					props["byteOffset"] = map[string]any{"type": "integer", "minimum": 0, "description": "Optional 0-based UTF-8 byte offset for a long line; pair with byteLimit"}
					props["byteLimit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 12288, "description": "Optional UTF-8 byte count; pair with byteOffset; maximum 12 KiB"}
				case "write_file":
					functionCopy["description"] = "Read an existing file first. Supply complete UTF-8 content (up to 32 KiB) for creation or full replacement. For an exact local edit of a file up to 4 MiB, use a bounded read_file range, then pass both oldText and snapshotID. Only the unique literal oldText is replaced by content. Read again before another edit. In assisted-auto mode, independent review is the approval; if it passes, AIDE immediately writes with a version check and verifies by readback. No second manual approval is needed. If refused, the file is unchanged: address the review reason and submit a revised write_file proposal. Never use run_shell or another writer to bypass a refusal."
					props["content"] = map[string]any{"type": "string", "description": "Complete text, or replacement text when oldText is supplied (empty deletes the anchor)."}
					props["oldText"] = map[string]any{"type": "string", "description": "Exact nonempty UTF-8 text from one read_file range, unique in the file (up to 12 KiB). Pair with snapshotID."}
					props["snapshotID"] = map[string]any{"type": "string", "description": "Copy the short snapshotRef from the same read_file range into snapshotID, or use its full snapshotID. Do not use rangeSHA256. Pair with oldText."}
					required = append(required, "content")
				case "run_shell":
					functionCopy["description"] = "Run one command in this Harbor trial for inspection, tests, builds, or computation. Use only paths named by the task; don't probe alternate output roots. Before running a task-provided script, read its exact entry point and relevant direct side effects with read_file. If read_file cannot read a prebuilt binary, do not dump it or retry the same read; use bounded static metadata inspection (for example stat or readelf) without executing it. Only when the original task explicitly requires black-box testing of that exact binary may you propose a narrowly scoped invocation using the task-provided path and minimum necessary arguments; each command remains subject to independent review, and a manual-confirmation requirement or denial means stop without another execution route. Prefer a narrow help/version/test mode only when it is in scope and reviewed. Keep stdout/stderr to concise summaries (about 12 KiB maximum); don't print long sequences or binary data. Estimate work before running it; avoid quadratic full comparisons on large inputs and prefer bounded, linear, indexed, or chunked methods. Harbor commands are capped at 300 seconds; normally use 120 seconds. After a timeout, inspect partial outputs and optimize or split the computation; never extend the limit or repeat the same command unchanged. If Harbor returns HTTP 5xx with no result, do not replay the command: one short read-only probe through this same bridge is allowed only while the session remains active; stop if it fails. If bridge credentials, session binding, or connectivity are lost, stop immediately. For text edits, read existing files with read_file and use write_file for complete content or a version-bound exact replacement. Do not use shell commands or scripts to bypass a write_file refusal. Other changes and network access remain subject to independent review; never fall back to the AIDE workspace."
					description, _ := functionCopy["description"].(string)
					reviewLimit := fmt.Sprintf(
						"The command text must fit within %d UTF-8 bytes for independent review. "+
							"For a longer script, inspect the target with read_file, submit the complete script with write_file for independent review, "+
							"verify the write receipt, then use a short invocation. Never split or encode a command to evade review. ",
						approvalIntentLimit,
					)
					functionCopy["description"] = reviewLimit + description + " Before creating task outputs, inspect each exact task-specified target and its type/link status. Create new outputs exclusively (O_CREAT|O_EXCL or equivalent); never overwrite, truncate, replace, delete, or redirect over an existing path. If a target exists or exclusive creation cannot be guaranteed, preserve it and report the blocker."
					required = []string{"command"}
					props = map[string]any{"command": map[string]any{"type": "string"}, "timeoutSec": map[string]any{"type": "integer", "minimum": 1, "maximum": maxTerminalBenchCommandTimeoutSec}}
				}
				if schema, ok := fn["parameters"].(map[string]any); ok {
					if original, ok := schema["properties"].(map[string]any); ok && original[approvalPurposeField] != nil {
						props[approvalPurposeField] = original[approvalPurposeField]
					}
				}
				functionCopy["parameters"] = map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
				if name == "view_image" {
					// Keep the image schema's crop and hash options local to this trial.
					parameters := maps.Clone(fn["parameters"].(map[string]any))
					imageProps := maps.Clone(parameters["properties"].(map[string]any))
					imageProps["path"] = props["path"]
					parameters["properties"] = imageProps
					functionCopy["parameters"] = parameters
				}
				toolCopy["function"] = functionCopy
				filtered = append(filtered, toolCopy)
			} else {
				filtered = append(filtered, tool)
			}
		}
	}
	return filtered
}
func harnessInstruction(c HarnessConfig) string {
	var b strings.Builder
	if len(c.Skills) > 0 {
		b.WriteString("\n## 已配置 Skills\n按任务需要调用 read_skill 获取说明；说明不授予工具权限。\n")
		for _, s := range c.Skills {
			fmt.Fprintf(&b, "- %s: %s\n", s.Name, s.Description)
		}
	}
	if len(c.Agents) > 0 {
		b.WriteString("\n## 已配置子代理\nspawn_subagent 的 agent 参数选择已定义的角色。\n")
		for _, a := range c.Agents {
			fmt.Fprintf(&b, "- %s: %s\n", a.Name, a.Description)
		}
	}
	return b.String()
}
func (a *App) readHarnessSkill(task *Task, name string) string {
	for _, skill := range taskHarnessConfig(task).Skills {
		if skill.Name != name {
			continue
		}
		if skill.Instruction != "" {
			return skill.Instruction
		}
		a.mu.Lock()
		if err := a.taskSSHBindingLocked(task); err != nil {
			a.mu.Unlock()
			return "错误：" + err.Error()
		}
		root := a.wsRoots[task.WorkspaceID]
		if root == nil && task.WorkspaceID == a.wsID() {
			root = a.workspace
		}
		mode := task.WorkspaceMode
		remote := task.WorkspaceRemotePath
		generation := a.sshSessionGeneration(sshControlSocket)
		a.mu.Unlock()
		var b []byte
		var err error
		if err = safePath(skill.Path); err != nil {
			return "错误：无效 Skill 路径"
		}
		if mode != "ssh" && root == nil {
			return "错误：Skill 所属工作区不可用"
		}
		if mode == "ssh" {
			b, err = a.sftpReadAtGeneration(pathJoinRemote(remote, skill.Path), generation)
			a.mu.Lock()
			bindingErr := a.taskSSHBindingLocked(task)
			a.mu.Unlock()
			if bindingErr != nil {
				return "错误：" + bindingErr.Error()
			}
		} else {
			b, err = readText(root, skill.Path)
		}
		if err != nil {
			return "错误：读取 Skill 失败: " + err.Error()
		}
		if err := validateTextContent(b); err != nil {
			return "错误：Skill 必须是有效文本: " + err.Error()
		}
		if len(b) > 64*1024 {
			return "错误：Skill 超过64KiB，请拆分说明"
		}
		return string(b)
	}
	return "错误：Skill 未配置"
}

// Same approval and shell executor as run_shell; Hooks cannot bypass either.
func (a *App) approvedShell(ctx context.Context, task *Task, command string, timeout time.Duration) (string, bool) {
	if command == "" {
		return "缺少 command 参数", false
	}
	if a.toolDenied("run_shell") || taskToolDenied(task, "run_shell") {
		return "工具 run_shell 已禁用", false
	}
	benchBridge, terminalBench := a.terminalBenchBridgeForTask(task)
	if terminalBench && (benchBridge.URL == "" || benchBridge.Token == "" || benchBridge.SessionID == "") {
		return "本次 Terminal-Bench 会话的 Harbor trial 桥接未激活；命令未运行。", false
	}
	a.mu.Lock()
	if err := a.taskSSHBindingLocked(task); err != nil {
		a.mu.Unlock()
		return err.Error(), false
	}
	mode := a.settings.SandboxMode
	workspaceMode := a.workspaceMode()
	remote := workspaceMode == "ssh"
	cwd := task.AgentRoot.ContainerAbs
	if cwd == "" {
		cwd = a.containerAbs
	}
	if terminalBench {
		// Harbor's per-trial Docker environment is the command sandbox. Preserve
		// AIDE's approval, protected-zone, permission-rule and audit checks while
		// applying the trial's declared network and mount boundaries.
		workspaceMode, remote = "terminal-bench-container", false
		cwd = "Harbor Terminal-Bench isolated task container"
	}
	a.mu.Unlock()
	if err := shellSandboxPolicy(mode, pythonDependencyPolicyCommand(ctx, command), remote, false); err != nil {
		return err.Error(), false
	}
	declarativeRule, declarativeErr := a.evaluateDeclarativePermission(task, "shell", "run_shell", map[string]any{"command": command})
	if declarativeErr != nil {
		return declarativeErr.Error(), false
	}
	if declarativeRule.Decision == "deny" {
		return fmt.Sprintf("声明式权限规则 %s（%s）拒绝了 run_shell；命令没有运行。", declarativeRule.ID, declarativeRule.Source), false
	}
	pinned, _ := ctx.Value(pinnedPythonRuntimeKey{}).(bool)
	if pinned && (terminalBench || !strings.HasPrefix(command, "python3 -I -B ") || remote || mode == "danger-full-access") {
		return "pinned Python requires a direct python3 -I -B script invocation in a restricted local sandbox", false
	}
	tier, tierReason := shellApprovalTier(command)
	provenReadOnly := tier == ApprovalTierReadOnly
	if provenReadOnly {
		// Git reads run through a hardened profile so repository configuration
		// cannot turn a read into code execution.
		if hardened, hardenedOK := gitReadOnlyCommand(command); hardenedOK {
			command = hardened
		}
	}
	remembered := false
	if !terminalBench && !pinned && !provenReadOnly && task.FileAppliedFrom == "" {
		var err error
		remembered, err = a.approveRememberedShell(task, command, approvalPurposeFromContext(ctx))
		if err != nil {
			return "审批记录保存失败，命令未运行: " + err.Error(), false
		}
	}
	if !terminalBench && !pinned && !remembered && declarativeRule.Decision == "allow" {
		var err error
		remembered, err = a.approveDeclarativeShell(task, declarativeRule, command, approvalPurposeFromContext(ctx))
		if err != nil {
			return "声明式权限审批记录保存失败，命令未运行: " + err.Error(), false
		}
	}
	if pinned || !provenReadOnly && !remembered {
		var script *reviewedPythonScript
		checkedCommand := command
		if !terminalBench {
			a.mu.Lock()
			script, checkedCommand = a.followupScriptLocked(task, command)
			a.mu.Unlock()
		}
		if pinned {
			if script == nil || !script.IsolatedImports {
				return "pinned Python requires an unchanged, previously applied entry in this assisted-auto session", false
			}
			rt, err := readPinnedPythonRuntime(pythonRuntimeDir)
			if err != nil {
				return "pinned Python runtime unavailable: " + err.Error(), false
			}
			script.Runtime = rt
			checkedCommand = pinnedPythonCommand(command, script, pythonRuntimeDir)
		}
		reviewCtx := ctx
		if script != nil {
			reviewCtx = context.WithValue(ctx, reviewedPythonContextKey{}, script)
		}
		intent := shellApprovalExecutionIntentForCommand(command, cwd, sandboxMode(mode), workspaceMode)
		if terminalBench {
			intent.SandboxMode = "Harbor per-trial Docker container"
			intent.WorkspaceMode = "terminal-bench-container"
			intent.ContainerIsolationNote = "This command is forwarded only to the current official Harbor task container through an authenticated localhost bridge; AIDE exposes no host Docker socket."
			intent.WorkingDirectory = "Harbor task container default working directory"
			intent.TargetScopeWarning = "Review the full command and its arguments. Its target is confined to the current Harbor task container."
		}
		question := map[string]any{"question": "即将执行可能修改文件、改变外部状态或访问网络的命令。请检查完整命令后决定是否继续：\n\n" + command, "type": "confirm", "approvalKind": "shell", "tool": "run_shell", "command": command, "approvalTier": tier.String(), "approvalTierReason": tierReason, "executionIntent": intent}
		if purpose := approvalPurposeFromContext(ctx); purpose != nil {
			question["approvalPurpose"] = purpose
		}
		if terminalBench {
			question["timeoutSec"] = a.benchTimeout(ctx)
		} else if timeout > 0 {
			question["timeoutSec"] = int((timeout + time.Second - 1) / time.Second)
		}
		if dependency, ok := ctx.Value(pythonDependencyApprovalKey{}).(*pythonDependencyApproval); ok && dependency != nil {
			question["question"] = "install_python_dependencies 已在参数校验后生成以下内部命令；这不是模型直接调用 run_shell。请审查原始命令及依赖参数后决定是否继续：\n\n" + command
			question["tool"] = "install_python_dependencies"
			question["actionArgs"] = dependency
		}
		if script != nil {
			question["reviewedEntrySHA256"] = script.SHA256
			if script.Runtime != nil {
				question["pinnedPythonRuntime"] = script.Runtime
			}
		}
		if reviewCtx.Value(permissionRequestHookExecutionKey{}) != nil {
			return "PermissionRequest Hook 自身不能发起新的权限请求；请使用只读 Hook 命令", false
		}
		hookArgs, _ := json.Marshal(map[string]any{"command": command, "approvalKind": "shell"})
		if _, hookErr := a.runHarnessHooksWithInput(reviewCtx, task, "approval", nil, HookPermissionRequest, HarnessHookInput{Tool: "run_shell", ToolArgs: hookArgs, Status: "awaiting_approval"}); hookErr != nil {
			return "权限请求被 Hook 阻止，命令没有运行: " + hookErr.Error(), false
		}
		q, _ := json.Marshal(question)
		answer := a.awaitUserAnswer(reviewCtx, task, q)
		switch answer {
		case "确认":
			if script != nil {
				if !terminalBench {
					if reason, bad := shellPathGuard(command, cwd); bad {
						return reason, false
					}
				}
				originalCommand := command
				command = checkedCommand
				// The approved user command remains the security boundary. The
				// internal digest-checked Python loader is not a new shell command
				// and must not trip the shell's own exec-keyword guard.
				ctx = withShellPolicyTranslation(ctx, originalCommand, checkedCommand)
			}
		case exportScriptDenied:
			return exportScriptDenied, false
		default:
			if strings.HasPrefix(answer, assistedShellDenied) {
				if terminalBench {
					answer += "。" + terminalBenchAssistedShellDenialGuidance + "任务需要文本编辑时，请先 read_file 再用 write_file 提交完整提案供独立复核。"
				}
				return answer, false
			}
			return "用户未批准执行该命令；命令没有运行。", false
		}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var out string
	var code int
	var err error
	if terminalBench {
		out, code, err = a.executeTerminalBenchCommand(ctx, task, benchBridge, command)
	} else {
		out, code, err = a.execShellCommand(ctx, task, command)
	}
	if err != nil || code != 0 {
		fb := analyzeShellFailure(command, out, code, err)
		if terminalBench {
			fb = analyzeTerminalBenchShellFailure(command, out, code, err)
		}
		if strings.TrimSpace(out) != "" {
			fb += "\n\n--- 原始输出 ---\n" + out
		}
		return fb, false
	}
	res := "exit code: " + fmt.Sprint(code)
	if strings.TrimSpace(out) != "" {
		res += "\n" + out
	}
	return res, true
}
func (a *App) runHarnessHooks(ctx context.Context, task *Task, step string, chain []Message, event, tool string) error {
	_, err := a.runHarnessHooksWithInput(ctx, task, step, chain, event, HarnessHookInput{Tool: tool})
	return err
}

func (a *App) runHarnessHooksWithInput(ctx context.Context, task *Task, step string, chain []Message, event string, input HarnessHookInput) (HarnessHookDirectives, error) {
	var directives HarnessHookDirectives
	normalizedEvent, validEvent := normalizeHarnessHookEvent(event)
	if !validEvent {
		return directives, fmt.Errorf("未知 Hook 事件 %s", event)
	}
	if input.Tool != "" && (a.toolDenied(input.Tool) || taskToolDenied(task, input.Tool)) {
		return directives, nil
	}
	for _, hook := range taskHarnessConfig(task).Hooks {
		hookEvent, ok := normalizeHarnessHookEvent(hook.Event)
		if !hook.Enabled || !ok || hookEvent != normalizedEvent || (hook.Tool != "*" && hook.Tool != input.Tool) {
			continue
		}
		if task.HookRecoveryRequired {
			return directives, fmt.Errorf("Hook 结果未知：请先检查外部状态，确认后重试任务；续跑不会重复执行 Hook")
		}
		if ctx.Err() != nil {
			return directives, ctx.Err()
		}
		input.Version = 1
		input.Event = normalizedEvent
		input.TaskID = task.ID
		input.Step = step
		input.WorkspaceID = task.WorkspaceID
		input.AgentDepth = task.AgentDepth
		if normalizedEvent == HookUserPromptSubmit {
			input.Prompt = task.Prompt
		}
		a.mu.Lock()
		if input.SessionID == "" {
			input.SessionID = task.ChildSessionID
			if input.SessionID == "" {
				if session := a.approvalSessionLocked(task); session != nil {
					input.SessionID = session.ID
				}
			}
		}
		a.mu.Unlock()
		payload, err := json.Marshal(input)
		if err != nil {
			return directives, fmt.Errorf("Hook 输入编码失败: %w", err)
		}
		args, _ := json.Marshal(map[string]string{"command": hook.Command})
		call := ToolCall{ID: "hook-" + newID()}
		call.Function.Name = "run_shell"
		call.Function.Arguments = string(args)
		if err := a.checkpointExecution(task, step, chain, "tool_dispatch", &call, ""); err != nil {
			return directives, err
		}
		a.publishStream(task.ID, streamEvent{Event: "note", Text: "执行 Hook: " + hook.Name})
		hookCtx := context.WithValue(ctx, shellCommandInputKey{}, string(payload))
		if normalizedEvent == HookPermissionRequest {
			hookCtx = context.WithValue(hookCtx, permissionRequestHookExecutionKey{}, true)
		}
		result, ok := a.approvedShell(hookCtx, task, hook.Command, time.Duration(hook.TimeoutSec)*time.Second)
		if err := a.checkpointExecution(task, step, chain, "tool_result", &call, result); err != nil {
			return directives, err
		}
		if !ok {
			return directives, fmt.Errorf("Hook %s 未完成：%s", hook.Name, result)
		}
		output := strings.TrimSpace(result)
		if strings.HasPrefix(output, "exit code:") {
			if newline := strings.IndexByte(output, '\n'); newline >= 0 {
				output = strings.TrimSpace(output[newline+1:])
			} else {
				output = ""
			}
		}
		if output == "" || !strings.HasPrefix(output, "{") {
			continue // Legacy hooks may write ordinary human-readable output.
		}
		var decision HarnessHookOutput
		if err := json.Unmarshal([]byte(output), &decision); err != nil {
			return directives, fmt.Errorf("Hook %s 返回了无效 JSON: %w", hook.Name, err)
		}
		switch decision.Decision {
		case "", "continue":
		case "block":
			return directives, &HarnessHookBlockError{Hook: hook.Name, Reason: strings.TrimSpace(decision.Reason)}
		default:
			return directives, fmt.Errorf("Hook %s 返回了不支持的 decision %q", hook.Name, decision.Decision)
		}
		if text := strings.TrimSpace(decision.Context); text != "" {
			directives.Context = append(directives.Context, clip(text, 8000))
		}
	}
	return directives, nil
}
