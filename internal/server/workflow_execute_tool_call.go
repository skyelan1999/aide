package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"time"
)

// executeToolCall 执行一次工具调用并返回给模型的结果文本（FR-33 工具闭环）。
// R02：工具绑定任务创建时的工作区——先解析任务身份对应的根/模式/远程路径；
// 找不到对应根时回退当前工作区（重启后旧任务降级，不越界到其他工作区根）。
func (a *App) executeToolCall(ctx context.Context, call ToolCall, task *Task, versions map[string]Change) (toolResult string) {
	started := time.Now()
	defer func() {
		outcome := "returned"
		if ctx.Err() != nil {
			outcome = "interrupted"
		}
		a.recordOrchestrationEvent(task, "tool_call", call.Function.Name, started, outcome)
	}()
	ctx = withIncidentTask(ctx, task)
	defer a.observeIncidentPanic(ctx, incident{Module: "tools", Phase: "execute", Tool: call.Function.Name})
	failure := func(message string) string {
		recordToolResultFailure(ctx, call, message)
		a.recordIncident(ctx, incident{Module: "tools", Phase: "execute", Tool: call.Function.Name}, errors.New(message), started)
		return recordToolDispatchFailure(ctx, message)
	}
	if err := a.flowToolError(task, call.Function.Name); err != nil {
		return failure(err.Error())
	}
	ctx, editorRelease := a.nativeEditorEnter(ctx)
	defer editorRelease()
	if !nativeEditorReadTool(call.Function.Name) {
		if err := a.nativeEditorWriteError(); err != nil {
			return failure(err.Error())
		}
	}
	a.mu.Lock()
	confirmation := task.shellConfirmation
	task.shellConfirmation = nil
	// A missing per-run marker must never route a trial to the host.
	if a.unmarkedTrialLocked(task) {
		a.mu.Unlock()
		return failure("Harbor 任务隔离标记缺失，未执行工具")
	}
	mode := task.WorkspaceMode
	if mode == "" {
		mode = a.workspaceMode()
	}
	wsRoot := a.wsRoots[task.WorkspaceID]
	if wsRoot == nil {
		wsRoot = a.workspace
	}
	remotePath := task.WorkspaceRemotePath
	if remotePath == "" {
		remotePath = a.wsConfig.Workspace.Path
	}
	a.mu.Unlock()
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
	if args == nil {
		args = map[string]any{}
	}
	a.executionOpaqueTool(task, call.Function.Name, args)
	// Approval copy belongs to this call only. It is not part of the
	// operation's arguments, signatures, permission checks or plugin payload.
	var purpose *approvalPurpose
	if toolAcceptsApprovalPurpose(call.Function.Name) ||
		(browserApprovalTool(call.Function.Name) && a.pluginOwnerOf(call.Function.Name) == "browser-control") {
		purpose = parseApprovalPurpose(args[approvalPurposeField])
		if purpose != nil && (call.Function.Name == "computer_type" || call.Function.Name == "browser_fill") {
			// Do not persist typed input if a caller copied it into the explanation.
			text, _ := args["text"].(string)
			if normalized := approvalPurposeText(text); len(normalized) >= 4 &&
				(strings.Contains(purpose.Goal, normalized) || strings.Contains(purpose.Reason, normalized)) {
				purpose = nil
			}
		}
		delete(args, approvalPurposeField)
	}
	ctx = context.WithValue(ctx, approvalPurposeKey{}, purpose)
	if task.TerminalBenchBridgeRequired && (args["source"] != nil || args["binding"] != nil || taskToolDenied(task, call.Function.Name)) {
		return failure("Harbor 专用会话禁止本地工具与外部文件绑定")
	}
	bound, err := a.pwBindingAccess(task, call.Function.Name, args)
	if err != nil {
		return failure(err.Error())
	}
	str := func(k string) string { v, _ := args[k].(string); return strings.TrimSpace(v) }
	rawStr := func(k string) string { v, _ := args[k].(string); return v } // 正文等字段按原字节保留（R06）
	toolInt := func(k string) int {
		switch v := args[k].(type) {
		case float64:
			if v < 0 {
				return 0
			}
			return int(v)
		}
		return 0
	}
	toolInt64 := func(k string) int64 {
		switch v := args[k].(type) {
		case float64:
			if v <= 0 {
				return 0
			}
			if v >= float64(math.MaxInt64) {
				return math.MaxInt64
			}
			return int64(v)
		}
		return 0
	}
	// The schema filter is only a hint to the model. Enforce deny again here
	// because callers can submit tool calls that were not advertised.
	if err := a.sandboxToolError(call.Function.Name); err != nil {
		return failure(err.Error())
	}
	if task.FileAppliedFrom != "" && taskToolDenied(task, call.Function.Name) {
		return failure("工具 " + call.Function.Name + " 超出本次落盘续接的工具范围，重复检索不会开放权限")
	}
	if a.toolDenied(call.Function.Name) || taskToolDenied(task, call.Function.Name) {
		return failure("工具 " + call.Function.Name + " 已被管理员禁用，请在「设置 → 权限管理 → 工具权限」中启用后使用")
	}
	if err := a.checkProjectFollowupCall(task, call.Function.Name, args); err != nil {
		return failure("错误：" + err.Error())
	}
	if call.Function.Name != "run_plugin_plan" {
		if err := a.recoveryOperationError(task, call.Function.Name, args, nil); err != nil {
			return failure("错误：" + err.Error())
		}
	}
	var allowed bool
	var permissionMessage string
	ctx, allowed, permissionMessage = a.checkDeclarativeToolPermission(ctx, task, call, args)
	if !allowed {
		recordToolResultFailureCode(ctx, call, permissionMessage, "PERMISSION_DENIED", "none")
		return failure(permissionMessage)
	}
	if task.TerminalBenchBridgeRequired {
		a.mu.Lock()
		repeated := benchRetryWithoutEvidence(task, call.Function.Name, args)
		a.mu.Unlock()
		if repeated {
			if call.Function.Name == "read_file" {
				if len(task.ToolUses) > 0 && strings.Contains(task.ToolUses[len(task.ToolUses)-1].Result, terminalBenchImageReadDirective) {
					return failure("已停止对该 PNG/JPEG 的重复 read_file；请调用 view_image 查看图像。")
				}
				return failure("Harbor read_file 对该路径刚报告了文件读取失败，已停止重复调用。可先用 run_shell 做只读检查；若任务必须修改而文件桥不可用，请停止并报告，不得绕过 write_file 审核。")
			}
			if call.Function.Name == "write_file" && len(task.ToolUses) > 0 && strings.HasPrefix(task.ToolUses[len(task.ToolUses)-1].Result, "Harbor 文件读取不可用") {
				return failure("Harbor 无法安全读取 write_file 的目标，因此该提案没有执行；已停止对该路径重复提交。可用 run_shell 做只读核对；不得绕过 write_file 审核。")
			}
			return failure("Harbor 已拒绝相同操作，未再次送审。先取得缺失的只读证据或修正提案，若无法补足请报告阻碍。")
		}
	}
	if task.TerminalBenchBridgeRequired && call.Function.Name != "run_shell" && call.Function.Name != "update_plan" {
		var result string
		var err error
		switch call.Function.Name {
		case "trial_mcp":
			result, err = a.reviewedTerminalBenchMCP(ctx, task, args)
		case "search_text":
			result, err = a.searchTerminalBench(ctx, task, args)
		default:
			result, err = a.terminalBenchFile(ctx, task, call.Function.Name, args)
		}
		if err != nil {
			var suppressed *terminalBenchReadSuppressedError
			if errors.As(err, &suppressed) && call.Function.Name == "read_file" {
				return suppressed.Error()
			}
			return failure(err.Error())
		}
		return result
	}
	if call.Function.Name == "manage_plugins" || call.Function.Name == "manage_references" {
		return a.executeManagementTool(ctx, call, task, "")
	}
	if call.Function.Name == "skill_library" {
		return a.executeSkillLibrary(ctx, call, task, "")
	}
	if call.Function.Name == "submit_file_proposals" {
		result, err := a.proposalStage(ctx, task, args)
		if err != nil {
			return failure(err.Error())
		}
		return result
	}
	if call.Function.Name == "read_proposal" {
		result, err := a.readProposal(task, args)
		if err != nil {
			return failure(err.Error())
		}
		return result
	}
	if call.Function.Name == "manage_messages" {
		return a.executeMessageAssistant(ctx, call)
	}
	if strings.HasPrefix(call.Function.Name, "reminder_") {
		return a.executeReminderTool(a.reminderActorForTask(task.ID), call)
	}
	listDir := func(p string) ([]map[string]any, error) {
		if mode == "ssh" {
			if err := safePath(p); err != nil {
				return nil, err
			}
			// remotePath is already the task root; sftpList would add the current root again.
			return a.sftpListRemote(pathJoinRemote(remotePath, p), p)
		}
		if bound {
			return a.listBoundLocalDir(wsRoot, p)
		}
		return a.listLocalDir(wsRoot, p)
	}
	readTextFile := func(p string) ([]byte, error) {
		if mode == "ssh" {
			// R03：工具读取同样先校验路径、再校验内容（与本地一致）
			if err := safePath(p); err != nil {
				return nil, err
			}
			b, err := a.sftpRead(pathJoinRemote(remotePath, p))
			if err != nil {
				return nil, err
			}
			if err := validateTextContent(b); err != nil {
				return nil, err
			}
			return b, nil
		}
		if bound {
			return readBoundText(wsRoot, p)
		}
		return readText(wsRoot, p)
	}
	sourceID := str("source")
	var source Source
	if sourceID != "" {
		if call.Function.Name != "write_file" && call.Function.Name != "list_files" && call.Function.Name != "read_file" && call.Function.Name != "mcp_call" && call.Function.Name != "semantic_search" && call.Function.Name != "document_search" && call.Function.Name != "office_document_search" && call.Function.Name != "office_document_read" && call.Function.Name != "office_document_edit" {
			return failure("Reference sources are read-only for AI tools")
		}
		a.mu.Lock()
		src, ok := a.findSource(sourceID)
		allowed := ok && sourceAIVisible(src, a.wsID())
		a.mu.Unlock()
		if !allowed {
			return failure("Reference source does not exist or is disabled")
		}
		source = src
		if call.Function.Name == "mcp_call" {
			if src.Type != "mcp" {
				return failure("mcp_call requires an MCP reference source")
			}
		} else if src.Type == "mcp" {
			return failure("MCP reference tools must be called with mcp_call")
		} else {
			listDir = func(p string) ([]map[string]any, error) {
				if err := safePath(p); err != nil {
					return nil, err
				}
				return a.listSourceDir(src, p)
			}
			readTextFile = func(p string) ([]byte, error) {
				if err := safePath(p); err != nil {
					return nil, err
				}
				return a.readSourceText(src, p)
			}
		}
	}
	switch call.Function.Name {
	case "environment_submit", "environment_submit_batch", "environment_run_queue", "environment_queue", "environment_collect_ready", "environment_cancel", "environment_collect", "environment_exchange", "environment_load_plugin", "environment_shared_tool":
		return a.executeEnvironmentTool(ctx, call, task, versions)
	case "browse_plugin_market":
		return a.browsePluginMarket(ctx, call.Function.Arguments)
	case "route_plugins":
		installedOnly, ok := args["installedOnly"].(bool)
		if !ok && args["installedOnly"] != nil {
			return failure("installedOnly 必须为布尔值")
		}
		a.mu.Lock()
		if installedOnly || pluginLocationQuestion(task, task.Prompt, task.Mode) {
			defer a.mu.Unlock()
			return a.locateInstalledPluginLocked(task, str("query"), str("installId"))
		}
		a.mu.Unlock()
		return a.executePluginRouting(ctx, task, str("query"), str("installId"))
	case "run_plugin_plan":
		return a.executePluginPlan(ctx, call, task, versions)
	case "research_status":
		if _, withID := args["evidence"]; withID || args["linkOffset"] != nil {
			page, ok := a.researchLinkPage(task, call.Function.Arguments)
			if !ok {
				return failure(page)
			}
			return page
		}
		return a.researchStatus(task)
	case "record_research_finding":
		result, ok := a.recordResearchFinding(task, call.Function.Arguments)
		if !ok {
			return failure(result)
		}
		return result
	case "update_plan":
		result := a.updateAgentPlan(task, call.Function.Arguments)
		if task.TerminalBenchBridgeRequired && strings.HasPrefix(result, "计划已更新") {
			return "计划已更新。计划已保存；状态只表示模型评估，不代表执行。请按下一项实际任务操作推进。"
		}
		return result
	case "goal-create", "goal-status", "todo-list", "todo-update", "plan-make", "plan-review", "feedback-capture", "feedback-summary", "subagent-spawn", "subagent-report", "workflow-start", "workflow-status":
		result, err := a.executeNativeCapability(ctx, call, task)
		if err != nil {
			return failure("原生能力执行失败: " + err.Error())
		}
		return result
	case "list_sources":
		a.mu.Lock()
		defer a.mu.Unlock()
		rows := []map[string]any{}
		for _, src := range a.sourceRegistry.Sources {
			if sourceAIVisible(src, a.wsID()) {
				row := map[string]any{"id": src.ID, "name": guideLabel(src.Name), "type": src.Type, "readable": src.Type != "mcp", "builtin": src.Builtin, "aiAccess": "read-only"}
				row["rw"] = src.RW
				if src.ID == systemDocsSource && strings.TrimSpace(a.wsConfig.Docs.Path) != "" {
					row["aiAccess"] = "read; write via workflow document tools and office_create"
				}
				if src.Type == "mcp" {
					row["readable"] = false
					row["aiAccess"] = "read-only MCP tools"
					row["mcpTools"] = src.Config.MCPTools
				}
				rows = append(rows, row)
			}
		}
		raw, _ := json.Marshal(rows)
		return string(raw)
	case "list_files":
		if _, lookup := args["glob"]; lookup {
			lookupRoot := wsRoot
			if sourceID != "" {
				if source.Type != "local" && source.Type != "skill" {
					return failure("Filename glob lookup supports local references only; ordinary list_files remains available for this source")
				}
				var openErr error
				lookupRoot, openErr = a.localSourceRoot(source)
				if openErr != nil {
					return failure(openErr.Error())
				}
				defer lookupRoot.Close()
			} else if mode == "ssh" {
				return failure("Filename glob lookup supports local workspaces only; ordinary list_files remains available for SSH")
			}
			result, err := lookupFilenames(ctx, lookupRoot, args)
			if err != nil {
				return failure("Filename lookup failed: " + err.Error())
			}
			return result
		}
		p := str("path")
		if p == "" {
			p = "."
		}
		items, err := listDir(p)
		if err != nil {
			return failure("列出目录失败: " + err.Error())
		}
		var b strings.Builder
		count := 0
		for _, item := range items {
			if count >= 100 || b.Len() > 4<<10 {
				b.WriteString("…（已截断）\n")
				break
			}
			name, _ := item["name"].(string)
			if dir, _ := item["dir"].(bool); dir {
				b.WriteString(name + "/\n")
			} else {
				b.WriteString(name + "\n")
			}
			count++
		}
		return b.String()
	case "view_image":
		result, err := a.viewWorkspaceImage(ctx, task, args, wsRoot, mode)
		if err != nil {
			return failure(err.Error())
		}
		return result
	case "prepare_artifacts":
		result, err := a.prepareArtifacts(ctx, task, args)
		if err != nil {
			return failure(err.Error())
		}
		return result
	case "read_file":
		p := str("path")
		if p == "" {
			return failure("缺少 path 参数")
		}
		if pending := a.pendingNewFileRead(task, p, sourceID); pending != "" {
			a.markExecutionEvidenceOpaque(task, "proposal_source_unsupported")
			return pending
		}
		// Office 文件经当前任务绑定的工作区或引用读取原始字节，再在隔离临时文件中提取文本。
		ext := strings.ToLower(path.Ext(p))
		if ext == ".docx" || ext == ".xlsx" || ext == ".pptx" || ext == ".pdf" {
			if err := safePath(p); err != nil {
				return failure("路径无效: " + err.Error())
			}
			var raw []byte
			var err error
			if sourceID != "" {
				raw, err = a.readSourceRaw(source, p)
			} else if mode == "ssh" {
				raw, err = a.sftpRead(pathJoinRemote(remotePath, p))
			} else {
				read := readRawBytes
				if bound {
					read = readBoundRawBytes
				}
				raw, err = read(wsRoot, p)
			}
			if err != nil {
				if sourceID == "" && mode != "ssh" && errors.Is(err, os.ErrNotExist) {
					a.rememberExecutionRead(task, p, "", false)
				} else {
					a.markExecutionEvidenceOpaque(task, "read_error_source_unsupported")
				}
				return failure("读取失败: " + err.Error())
			}
			if sourceID == "" && mode != "ssh" {
				a.rememberExecutionRead(task, p, hash(raw), true)
			}
			out, err := officeExtractText(raw, ext)
			if err != nil {
				return failure("文档解析失败: " + err.Error())
			}
			return out
		}
		// Workspace files are streamed once for the complete-file fingerprint;
		// only the requested line/byte window is retained in memory.
		if sourceID == "" {
			_, hasOffset := args["offset"]
			_, hasLimit := args["limit"]
			_, hasByteOffset := args["byteOffset"]
			_, hasByteLimit := args["byteLimit"]
			byteMode := hasByteOffset || hasByteLimit
			segmented := byteMode || hasOffset || hasLimit
			off, lim := toolInt("offset"), toolInt("limit")
			byteOff, byteLim := toolInt64("byteOffset"), toolInt64("byteLimit")
			var window streamedTextWindow
			var readErr error
			if mode == "ssh" {
				window, readErr = a.readSFTPTextWindow(p, off, lim, byteMode || !segmented, byteOff, byteLim)
			} else {
				opener := wsRoot.Open
				if bound {
					opener = boundFileOpener(wsRoot)
				}
				window, readErr = readTextWindowWithOpener(p, opener, off, lim, byteMode || !segmented, byteOff, byteLim)
			}
			if readErr != nil {
				if mode != "ssh" && errors.Is(readErr, os.ErrNotExist) {
					a.rememberExecutionRead(task, p, "", false)
				} else {
					a.markExecutionEvidenceOpaque(task, "read_error_source_unsupported")
				}
				return failure("读取失败: " + readErr.Error())
			}
			if mode != "ssh" {
				a.rememberExecutionRead(task, p, window.Hash, true)
			}
			if window.TooLarge {
				return failure(fmt.Sprintf("该行或字节段超过约 48 KiB，未计入完整读取基线；请使用 byteOffset=%d 和 byteLimit=%d 按 UTF-8 字节分段，后续从返回的 byteEnd 继续", window.LineStart, maxReadToolWindow))
			}
			if byteMode || !segmented {
				a.rememberWorkspaceByteRange(task, p, window)
				if window.Size > int64(len(window.Content)) {
					return fmt.Sprintf("（%s：完整文件 %d 字节，当前 UTF-8 字节范围 [%d,%d)，SHA-256 %s；继续时传 byteOffset=%d，单段最多 48 KiB）\n%s", p, window.Size, window.ByteStart, window.ByteEnd, window.Hash, window.ByteEnd, string(window.Content))
				}
				return string(window.Content)
			}
			returnedLines := window.TotalLines - min(off, window.TotalLines)
			if lim > 0 && returnedLines > lim {
				returnedLines = lim
			}
			a.rememberWorkspaceReadRange(task, p, window.Hash, window.Preview, window.TotalLines, off, returnedLines, window.Size)
			return fmt.Sprintf("（%s 共 %d 行，SHA-256 %s，以下从第 %d 行起）\n%s", p, window.TotalLines, window.Hash, off+1, string(window.Content))
		}
		if markdownAttachmentPath(p) {
			offset, limit := toolInt64("byteOffset"), toolInt64("byteLimit")
			byteMode := args["byteOffset"] != nil || args["byteLimit"] != nil
			window, binding, err := a.readMarkdownProposalWindow(task, sourceID, p, offset, limit)
			if err != nil {
				return failure("读取失败: " + err.Error())
			}
			if binding != "" {
				a.rememberReadByteRange(task, sourceVersionKey(binding, p), path.Clean(p), window)
			} else if byteMode {
				window, err = a.sourceMarkdownWindow(source, p, offset, limit)
				if err != nil {
					return failure("读取失败: " + err.Error())
				}
			}
			if binding != "" || byteMode {
				if !byteMode && window.Size == int64(len(window.Content)) {
					return string(window.Content)
				}
				next := "本段已到文件末尾"
				if window.ByteEnd < window.Size {
					next = fmt.Sprintf("继续时传 byteOffset=%d，单段最多 48 KiB", window.ByteEnd)
				}
				return fmt.Sprintf("（%s：完整文件 %d 字节，当前 UTF-8 字节范围 [%d,%d)，SHA-256 %s；%s）\n%s", p, window.Size, window.ByteStart, window.ByteEnd, window.Hash, next, string(window.Content))
			}
		}
		b, err := readTextFile(p)
		if err != nil {
			return failure("读取失败: " + err.Error())
		}
		if len(b) > 60<<10 {
			b = b[:60<<10]
		}
		return string(b)
	case "mcp_call":
		tool := str("tool")
		if sourceID == "" || tool == "" {
			return failure("缺少 source 或 tool 参数")
		}
		arguments, _ := args["arguments"].(map[string]any)
		if arguments == nil {
			arguments = map[string]any{}
		}
		result, err := a.callMCPReadOnlyTool(ctx, source, tool, arguments)
		if err != nil {
			return failure("MCP 调用失败: " + err.Error())
		}
		return result
	case "docx_structure":
		return a.docxToolSourceBound(ctx, wsRoot, mode, task.WorkspaceID, remotePath, str("source"), str("path"), "docx_structure.py")
	case "docx_list_comments":
		return a.officeCommentToolSourceBound(ctx, wsRoot, mode, task.WorkspaceID, remotePath, str("source"), str("path"), "list", map[string]any{})
	case "docx_add_comment":
		return a.officeCommentToolSourceBound(ctx, wsRoot, mode, task.WorkspaceID, remotePath, str("source"), str("path"), "add", map[string]any{"quote": str("quote"), "text": str("text"), "author": str("author"), "anchorIndex": toolInt("anchorIndex")})
	case "docx_resolve_comment":
		return a.docxToolSourceBound(ctx, wsRoot, mode, task.WorkspaceID, remotePath, str("source"), str("path"), "docx_resolve_comment.py", str("id"))
	case "tts_voices":
		if a.pluginOwnerOf("tts_voices") != "tts-tools" {
			return "TTS Tools 插件未启用"
		}
		return ttsSystemVoices()
	case "tts_generate":
		out, err := a.ttsGenerationTool(ctx, task, args)
		if err != nil {
			return failure(err.Error())
		}
		return out
	case "office_create":
		if src, bound := a.generatedDocumentSource(); bound && !a.sourceAIAllowed(src.ID) {
			return "自动系统文档对当前工作区 AI 不可见"
		}
		return a.officeCreateTool(wsRoot, mode, remotePath, str("path"), str("format"), args["content"])
	case "office_document_read", "office_document_edit":
		return a.officeDocumentTool(ctx, task, args, call.Function.Name == "office_document_edit")
	case "archive_compress", "archive_extract":
		if a.pluginOwnerOf(call.Function.Name) != "archive-tools" {
			return "压缩工具插件未启用"
		}
		if task.WorkspaceID != "" && task.WorkspaceID != a.wsID() {
			return "工作区已切换，归档操作未执行"
		}
		body := map[string]string{"root": "workspace", "path": str("path")}
		if call.Function.Name == "archive_compress" {
			body["format"] = str("format")
		}
		payload, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/file/archive", bytes.NewReader(payload))
		w := httptest.NewRecorder()
		if call.Function.Name == "archive_compress" {
			a.createWorkspaceArchive(w, req)
		} else {
			a.extractArchive(w, req)
		}
		if w.Code < 200 || w.Code >= 300 {
			return strings.TrimSpace(w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	case "office_comments":
		return a.officeCommentToolSourceBound(ctx, wsRoot, mode, task.WorkspaceID, remotePath, str("source"), str("path"), "list", map[string]any{})
	case "office_comment_edit":
		return a.officeCommentToolSourceBound(ctx, wsRoot, mode, task.WorkspaceID, remotePath, str("source"), str("path"), "edit", map[string]any{"id": args["id"], "expectedText": str("expectedText"), "newText": str("newText")})
	case "markdown_history":
		if a.pluginOwnerOf("markdown_history") != "markdown-history" {
			return "Markdown 历史版本插件未启用"
		}
		a.filesMu.Lock()
		if task.WorkspaceID != "" && task.WorkspaceID != a.wsID() {
			a.filesMu.Unlock()
			return "工作区已切换，无法读取本任务的历史"
		}
		result, err := a.markdownHistoryData(str("source"), str("path"), str("revision"), str("asset"))
		a.filesMu.Unlock()
		if err != nil {
			return err.Error()
		}
		raw, _ := json.Marshal(result)
		return string(raw)
	case "write_file":
		content, validContent := args["content"].(string)
		if _, copyDraft := args["contentFromRead"]; copyDraft {
			var err error
			content, err = a.proposalContentFromRead(task, versions, args, wsRoot, mode)
			if err != nil {
				return failure(err.Error())
			}
			validContent = true
		}
		if _, withdraw := args["proposalWithdraw"]; withdraw {
			result, err := a.withdrawPendingProposal(task, args)
			if err != nil {
				return failure("提案撤回被拒绝: " + err.Error())
			}
			return result
		}
		if _, patch := args["proposalPatch"]; patch {
			result, err := a.patchPendingProposal(task, args, purpose, bound)
			if err != nil {
				return failure("提案局部修改被拒绝: " + err.Error())
			}
			return result
		}
		if !validContent {
			return failure("write_file requires complete string content, contentFromRead, proposalPatch or proposalWithdraw")
		}
		pathStr := str("path")
		var bindingRoot *os.Root
		if bound {
			bindingRoot = wsRoot
		}
		msg, err := a.recordToolProposal(task, versions, map[string]any{"type": "file", "source": sourceID, "path": pathStr, "content": content, approvalPurposeField: purpose}, bindingRoot)
		if err != nil {
			return failure("写入提案被拒绝: " + err.Error())
		}

		if a.executionEnvironment != nil {
			if err := a.stageEnvironmentProposal(task, pathStr, content); err != nil {
				return failure(err.Error())
			}
			return "已写入临时环境（主项目尚未修改）: " + pathStr
		}
		return msg
	case "read_skill":
		return a.readHarnessSkill(task, str("name"))
	case "run_shell":
		resourceCtx, err := shellMemoryBudgetContext(ctx, args["memoryMiB"])
		if err != nil {
			return failure(err.Error())
		}
		resourceCtx, err = shellTimeoutContext(resourceCtx, args["timeoutSec"])
		if err != nil {
			return failure(err.Error())
		}
		if task != nil && task.TerminalBenchBridgeRequired {
			if err := terminalBenchShellTimeoutError(resourceCtx); err != nil {
				return failure(err.Error())
			}
		}
		if value, exists := args["pythonRuntime"]; exists {
			if value != "pinned" {
				return failure("unsupported Python runtime")
			}
			resourceCtx = context.WithValue(resourceCtx, pinnedPythonRuntimeKey{}, true)
		}
		if confirmation != nil && confirmation.command == rawStr("command") && args["pythonRuntime"] == nil {
			resourceCtx = context.WithValue(resourceCtx, shellConfirmationKey{}, confirmation)
		}
		result, ok := a.approvedShell(resourceCtx, task, str("command"), 0)
		if !ok {
			return failure(result)
		}
		return result
	case "install_python_dependencies":
		packages, err := pythonDependencyArgs(args, "packages")
		if err != nil {
			return failure(err.Error())
		}
		localPaths, err := pythonDependencyArgs(args, "localPaths")
		if err != nil {
			return failure(err.Error())
		}
		timeoutSec := 0
		if rawTimeout, exists := args["timeoutSec"]; exists {
			value, ok := rawTimeout.(float64)
			if !ok {
				return failure("timeoutSec 必须是整数秒数")
			}
			timeoutSec = int(value)
			if float64(timeoutSec) != value {
				return failure("timeoutSec 必须是整数秒数")
			}
		}
		result, err := a.installPythonDependencies(ctx, task, wsRoot, mode, packages, localPaths, str("targetDir"), str("venvDir"), str("pythonVersion"), timeoutSec)
		if err != nil {
			return failure(err.Error())
		}
		return result
	case "spawn_subagent":
		subTask := str("task")
		if subTask == "" {
			return failure("缺少 task 参数")
		}
		background, _ := args["background"].(bool)
		subID, subTitle, err := a.spawnSubagentWithMode(task, subTask, str("profile"), background, str("agent"))
		if err != nil {
			return failure("子会话创建失败: " + err.Error())
		}
		return fmt.Sprintf("子会话已创建: %s (标题: %s, 参数配置: %s, background=%t)。请使用 collect_subagent(sessionId=%q, wait=true) 获取结果；后台任务只有在明确不需要结果时才能跳过回收。", subID, subTitle, str("profile"), background, subID)
	case "collect_subagent":
		wait, _ := args["wait"].(bool)
		report, err := a.collectSubagent(ctx, task, str("sessionId"), wait, toolInt("timeoutSec"))
		if err != nil {
			return failure(err.Error())
		}
		encoded, err := json.Marshal(report)
		if err != nil {
			return failure("子 Agent 结果编码失败: " + err.Error())
		}
		return string(encoded)

	// ── #62：小秘跨会话工具（仅 Kind=assistant 会话注入 schema；普通会话不会触发）──
	case "search_sessions":
		incArchived := true
		if v, ok := args["includeArchived"].(bool); ok {
			incArchived = v
		}
		a.mu.Lock()
		res := a.searchSessionsTool(str("keyword"), incArchived)
		a.mu.Unlock()
		b, _ := json.Marshal(res)
		return string(b)
	case "get_session":
		a.mu.Lock()
		gs, gerr := a.getSessionTool(str("ref"))
		a.mu.Unlock()
		if gerr != nil {
			return gerr.Error()
		}
		// 只回摘要+最近消息，避免把整段历史灌进上下文
		recent := gs.Messages
		if len(recent) > 10 {
			recent = recent[len(recent)-10:]
		}
		rb, _ := json.Marshal(map[string]any{
			"number": gs.Number, "id": gs.ID, "title": gs.Title,
			"pinned": gs.Pinned, "archived": gs.Archived, "kind": gs.Kind,
			"followed": gs.FollowedByAssistant, "followNote": gs.FollowNote,
			"updated":        gs.Updated,
			"recentMessages": recent,
		})
		return string(rb)
	case "follow_session":
		a.mu.Lock()
		fs, ferr := a.followSessionTool(str("ref"), str("note"))
		a.mu.Unlock()
		if ferr != nil {
			return ferr.Error()
		}
		return fmt.Sprintf("已标记跟进会话 #%d %s（备注：%s）。", fs.Number, fs.Title, fs.FollowNote)
	case "push_to_session":
		msg := strings.TrimSpace(rawStr("message"))
		if msg == "" {
			return "缺少 message 参数"
		}
		ref := str("ref")
		a.mu.Lock()
		var target *Session
		var created bool
		if ref == "" || ref == "new" {
			// 新建一个普通会话承接小秘转交的任务
			now := time.Now().UTC().Format(time.RFC3339Nano)
			titleRunes := []rune(msg)
			if len(titleRunes) > 24 {
				titleRunes = titleRunes[:24]
			}
			target = &Session{
				ID: newID(), Title: string(titleRunes), Created: now, Updated: now,
				Runs: []*Task{}, PendingPrompt: msg,
			}
			a.assignSessionNumber(target)
			a.sessions[target.ID] = target
			created = true
			_ = a.save(target)
			a.broadcastSessionsChanged(target.ID)
		} else {
			target = a.resolveSessionRef(ref)
			if target == nil {
				a.mu.Unlock()
				return "会话不存在: " + ref
			}
			// 保留可恢复草稿；成功启动时 startTask 会消费它，启动校验失败时也可继续。
			target.PendingPrompt = msg
			target.Updated = time.Now().UTC().Format(time.RFC3339Nano)
			_ = a.save(target)
		}
		dispatch := map[string]any{"sessionId": target.ID, "number": target.Number, "title": target.Title}
		a.mu.Unlock()
		a.startDispatchedAssistantTask(dispatch, msg, false)
		if dispatch["started"] != true {
			return fmt.Sprintf("aide 会话 #%d（%s）的任务暂未启动：%v，内容已保留为草稿。", target.Number, target.Title, dispatch["startError"])
		}
		if created {
			return fmt.Sprintf("已新建并启动 aide 会话 #%d（%s），任务正在处理：%s。", target.Number, target.Title, msg)
		}
		return fmt.Sprintf("已向会话 #%d（%s）推送并启动任务：%s", target.Number, target.Title, msg)
	case "ask_user":
		question := str("question")
		qtype := str("type")
		if question == "" {
			return "缺少 question 参数"
		}
		if qtype == "" {
			qtype = "single"
		}
		opts := []string{}
		if arr, ok := args["options"].([]any); ok {
			for _, o := range arr {
				if s, ok := o.(string); ok {
					opts = append(opts, s)
				}
			}
		}
		qtype, opts = normalizeClarificationOptions(qtype, opts)
		if correction := a.researchQuestionPreflight(task, question, qtype); correction != "" {
			return correction
		}
		var binding *shellConfirmation
		if qtype == "confirm" {
			question, binding = a.shellConfirmationQuestion(task, question)
		}
		pc, _ := args["progressCurrent"].(float64)
		pt, _ := args["progressTotal"].(float64)
		qb, _ := json.Marshal(map[string]any{
			"question": question, "type": qtype, "options": opts,
			"progressCurrent": int(pc), "progressTotal": int(pt),
		})
		answer := a.awaitUserAnswer(ctx, task, qb)
		if binding != nil && answer == "确认" && ctx.Err() == nil {
			a.mu.Lock()
			if task.approvalAnswered && task.answerRound == binding.round {
				task.shellConfirmation = binding
			}
			a.mu.Unlock()
		}
		return "用户回答：" + strings.TrimSpace(answer)
	case "change_impact":
		return a.taskChangeImpact(task, args)
	case "workflow_inputs":
		return a.workflowInputs(task, args)
	case "task_acceptance":
		return a.taskAcceptance(task, str("criterionId"))
	case "project_knowledge":
		return a.taskProjectKnowledge(task, args)
	case "read_memory":
		return a.readTaskMemory(task)
	case "write_memory":
		content := str("content")
		if content == "" {
			return "缺少 content 参数"
		}
		return a.writeTaskMemory(task, content)
	case "search_text":
		return a.searchText(wsRoot, str("query"), str("path"))
	case "document_search", "office_document_search":
		result := a.documentSearchTool(ctx, wsRoot, task, documentRequest{Query: rawStr("query"), Mode: str("mode"), Source: sourceID, Path: str("path"), Cursor: rawStr("cursor")})
		if strings.HasPrefix(result, "错误：") {
			return failure(result)
		}
		return result
	case "semantic_search":
		if sourceID == "" {
			if cache, ok := ctx.Value(semanticSearchBatchCacheKey{}).(*semanticSearchBatchCache); ok {
				if strings.TrimSpace(str("query")) == "" {
					return "缺少 query"
				}
				return cache.search(a, str("query"), wsRoot)
			}
		}
		return a.semanticSearch(str("query"), sourceID, wsRoot)
	case "web_search":
		result := a.webSearch(str("query"))
		if evidenceFailure(result) || str("query") == "" {
			return failure(result)
		}
		return result
	case "create_diagram":
		return a.createDiagram(str("path"), str("xml"))
	case "create_requirement":
		return a.createRequirement(str("title"), rawStr("content"), str("related"))
	case "create_design":
		return a.createDesign(str("title"), rawStr("content"), str("reqId"), str("related"))
	case "record_implementation":
		return a.recordImplementation(str("title"), rawStr("content"), str("reqId"), str("designId"))
	case "record_verification":
		return a.recordVerification(str("title"), rawStr("content"), str("reqId"), str("designId"), str("implId"))
	case "record_problem_report":
		return a.recordProblemReport(str("title"), rawStr("content"), str("diagramPath"))
	case "computer_status", "computer_open_browser", "computer_inspect", "computer_snapshot", "computer_click", "computer_type", "computer_key", "computer_drag", "computer_scroll":
		ctx = a.computerControlContext(ctx, task)
		var target computerControlTarget
		approvedRule := ""
		if call.Function.Name != "computer_status" && call.Function.Name != "computer_open_browser" {
			a.mu.Lock()
			enabled := a.settings.ComputerControlEnabled
			apps := append([]string(nil), a.settings.ComputerControlAllowedApps...)
			a.mu.Unlock()
			if !enabled {
				return failure("电脑控制未在 Aide 设置中启用")
			}
			var discoverErr error
			target, discoverErr = discoverComputerControlTargetForApp(ctx, args)
			if discoverErr != nil && (args["app"] != nil || len(apps) == 0 || !computerControlDiscoveryUnsupported(discoverErr)) {
				return failure("发现目标应用失败：" + discoverErr.Error() + "。请通过 app 参数指定用户要求操作的应用名称或 bundle ID；目标应用应已启动。电脑控制不会读取 Aide 自身窗口")
			}
			if discoverErr == nil && !computerAppAllowed(apps, target) {
				question, _ := json.Marshal(map[string]any{
					"question": "Aide 发现目标应用「" + target.Name + "」（" + target.Rule + "）。允许读取它的界面并按后续逐次确认执行操作吗？",
					"type":     "confirm", "approvalKind": "computer-app", "app": target.Name, "appRule": target.Rule,
				})
				answer := a.awaitUserAnswer(ctx, task, question)
				switch answer {
				case "确认":
					approvedRule = target.Rule
				case "记住并允许":
					approvedRule = target.Rule
				default:
					return "用户未授权 Aide 访问应用「" + target.Name + "」；未读取或操作该应用。"
				}
			}
		}
		if computerControlNeedsConfirmation(call.Function.Name) {
			var err error
			ctx, args, err = a.resolveComputerCoordinates(ctx, task, call.Function.Name, args, target)
			if err != nil {
				return failure(err.Error())
			}
		}
		var surfaceInput *surfaceApprovalInput
		if computerControlNeedsConfirmation(call.Function.Name) {
			surfaceInput = a.computerSurfaceInput(ctx, task, call.Function.Name, args, target, approvedRule)
			confirmationArgs := make(map[string]any, len(args)+1)
			for key, value := range args {
				confirmationArgs[key] = value
			}
			if target.Name != "" {
				confirmationArgs["app"] = target.Name
			}
			approvalArgs := confirmationArgs
			if call.Function.Name == "computer_type" {
				approvalArgs = map[string]any{"app": target.Name, "characterCount": len([]rune(rawStr("text"))), "contentHash": approvalFingerprint(rawStr("text"))}
			}
			question, _ := json.Marshal(map[string]any{"question": computerControlConfirmationText(call.Function.Name, confirmationArgs), "type": "confirm", "approvalKind": "computer-action", "tool": call.Function.Name, "actionArgs": approvalArgs})
			approvalCtx := context.WithValue(ctx, surfaceApprovalInputKey{}, surfaceInput)
			if answer := a.awaitUserAnswer(approvalCtx, task, question); answer != "确认" {
				return "用户未批准电脑操作；操作未执行。"
			}
			if !a.computerSurfaceUnchanged(ctx, surfaceInput, approvedRule) {
				return failure("目标控件在审核期间已变化；操作未执行，请重新检查界面后再试")
			}
			ctx = context.WithValue(ctx, computerControlExpectationKey{}, surfaceInput)
			args["approved"] = true
		}
		raw, err := a.callComputerControlTool(ctx, call.Function.Name, args, target, approvedRule)
		if err != nil {
			return failure("电脑控制工具失败：" + err.Error())
		}
		if call.Function.Name == "computer_snapshot" {
			a.rememberComputerSnapshot(task, target, raw)
		}
		if err := capturePluginImages(ctx, raw); err != nil {
			return failure(err.Error())
		}
		text, _ := normalizePluginResult(raw)
		return text
	default:
		// 插件工具（协议 v1.1）
		pluginID := a.pluginOwnerOf(call.Function.Name)
		if pluginID == "" {
			return "未知工具: " + call.Function.Name
		}
		// Browser actions operate the user's real Safari session. Require a
		// fresh, visible confirmation for every navigation or page interaction;
		// the plugin must not be able to self-assert approval.
		if (pluginID == "browser-control" && browserToolRequiresConfirmation(call.Function.Name)) || (pluginID == "computer-control" && computerToolRequiresConfirmation(call.Function.Name)) {
			approvalArgs := args
			if call.Function.Name == "browser_fill" {
				approvalArgs = map[string]any{}
			}
			approvalKind := "browser-action"
			if pluginID == "computer-control" {
				approvalKind = "computer-action"
			}
			question, _ := json.Marshal(map[string]any{
				"question":     pluginActionConfirmationText(pluginID, call.Function.Name, args),
				"type":         "confirm",
				"approvalKind": approvalKind, "tool": call.Function.Name, "actionArgs": approvalArgs,
			})
			if answer := a.awaitUserAnswer(ctx, task, question); answer != "确认" {
				return "用户未批准控制操作；操作未执行。"
			}
			args["approved"] = true
		}
		if err := a.recoveryOperationError(task, call.Function.Name, args, nil); err != nil {
			return "错误：" + err.Error()
		}
		if pluginID == "browser-control" && call.Function.Name == "browser_read" {
			var denial string
			ctx, denial = a.browserReadApproval(ctx, task, args)
			if denial != "" {
				recordToolResultFailure(ctx, call, denial)
				return recordToolDispatchFailure(ctx, denial)
			}
		}
		stageReads := &pluginStageReceipts{}
		pluginCtx := context.WithValue(ctx, pluginStageReceiptKey{}, stageReads)
		raw, err := a.callPluginToolContext(pluginCtx, pluginID, call.Function.Name, args)
		if err != nil {
			message := projectDesignErrorHint(pluginID, call.Function.Name, args, "错误：插件工具失败: "+err.Error())
			switch {
			case errors.Is(err, errPluginSourceOutcomeUnknown):
				recordToolResultFailureCode(ctx, call, message, pluginOutcomeUnknownCode, "unknown")
			case pluginLockInterrupted(err):
				recordToolResultFailureCode(ctx, call, message, pluginLockSkippedCode, toolResultSideEffect(call.Function.Name))
			default:
				recordToolResultFailure(ctx, call, message)
			}
			return recordToolDispatchFailure(ctx, message)
		}
		if err := capturePluginImages(ctx, raw); err != nil {
			return "错误：" + err.Error()
		}
		text, proposals := normalizePluginResult(raw)
		proposalVersions := stageReads.withVersions(versions)
		for _, prop := range proposals {
			if receipt, err := a.recordToolProposal(task, proposalVersions, prop); err != nil {
				if _, isProject := prop["projectStream"]; isProject && len(proposals) == 1 {
					// Discard the plugin's optimistic pending_approval receipt.
					message := "错误：PP 提案未提交。" + err.Error()
					recordToolResultFailure(ctx, call, message)
					return recordToolDispatchFailure(ctx, message)
				}
				text += "\n（一条提案被拒绝: " + err.Error() + "）"
			} else {
				text += "\n" + receipt
			}
		}
		return text
	}
}
