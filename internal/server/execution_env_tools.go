package server

import (
	"aide/internal/execsandbox"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// ===== 环境工具入口、提案与共享执行（自 execution_environments.go 拆出，内容与顺序不变）=====

func (a *App) executeEnvironmentTool(ctx context.Context, call ToolCall, task *Task, versions map[string]Change) string {
	var args struct {
		Jobs            []executionAssignment `json:"jobs"`
		After           string                `json:"after"`
		Limit           int                   `json:"limit"`
		Order           string                `json:"order"`
		Assignment      string                `json:"assignment"`
		DependsOn       []string              `json:"dependsOn"`
		ID              string                `json:"id"`
		Wait            bool                  `json:"wait"`
		Merge           bool                  `json:"merge"`
		Detail          bool                  `json:"detail"`
		Paths           []string              `json:"paths"`
		Key             string                `json:"key"`
		Value           *string               `json:"value"`
		ExpectedVersion int                   `json:"expectedVersion"`
		Tool            string                `json:"tool"`
		Arguments       map[string]any        `json:"arguments"`
	}
	if e := json.Unmarshal([]byte(call.Function.Arguments), &args); e != nil {
		return recordToolDispatchFailure(ctx, e.Error())
	}
	p, _ := ctx.Value(executionPoolKey{}).(*executionPool)
	author := "main"
	if a.executionEnvironment != nil {
		p = a.executionEnvironment.pool
		author = a.executionEnvironment.id
	}
	if p == nil {
		return recordToolDispatchFailure(ctx, "environment runtime is unavailable in this phase")
	}
	var value any
	var err error
	switch call.Function.Name {
	case "environment_run_queue":
		if author != "main" {
			err = errors.New("only main can run the synchronous queue")
		} else if !executionBlockingQueueEnabled(task) {
			err = errors.New("blocking queue is not enabled for this task; use environment_submit_batch and continue useful main work, then environment_collect_ready")
		} else {
			value, err = p.runQueue(ctx, args.Jobs, args.Order, args.Merge, versions)
		}
	case "environment_submit_batch":
		if author != "main" {
			err = errors.New("only main scheduler can allocate environments")
		} else {
			value, err = p.submitBatch(args.Jobs)
		}
	case "environment_queue":
		if author != "main" {
			err = errors.New("only main scheduler reads the queue")
		} else {
			value, err = p.queueStatus(args.After, args.Limit)
		}
	case "environment_collect_ready":
		if author != "main" {
			err = errors.New("only main scheduler can collect environments")
		} else {
			value, err = p.collectReady(ctx, args.Wait, args.Merge, args.Limit, versions)
		}
	case "environment_submit":
		if author != "main" {
			err = errors.New("only main scheduler can allocate environments")
		} else {
			value, err = p.submit(args.Assignment, args.DependsOn)
		}
	case "environment_cancel":
		if author != "main" {
			err = errors.New("only main scheduler cancels environments")
		} else {
			err = p.cancelJob(args.ID)
			value = "cancellation requested"
		}
	case "environment_shared_tool":
		value, err = a.executeSharedEnvironmentTool(ctx, task, args.Tool, args.Arguments)
	case "environment_collect":
		if author != "main" {
			err = errors.New("only main scheduler can merge environments")
		} else {
			var result ExecutionEnvironmentResult
			result, err = p.collectPaths(ctx, args.ID, args.Wait, args.Merge, versions, args.Paths)
			if args.Detail {
				value = result
			} else {
				value = compactExecutionResult(result)
			}
		}
	case "environment_exchange":
		p.mu.Lock()
		if p.closed {
			err = errors.New("exchange closed")
		} else if args.Key == "" {
			value = cloneExecutionValue(p.exchange)
		} else {
			v := p.exchange[args.Key]
			if args.Value != nil {
				if v.Version != args.ExpectedVersion {
					err = errors.New("exchange version conflict")
				} else {
					v = executionExchangeEntry{Version: v.Version + 1, Author: author, Value: *args.Value}
					p.exchange[args.Key] = v
				}
			}
			value = v
		}
		p.mu.Unlock()
	case "environment_load_plugin":
		err = a.loadEnvironmentPlugin(ctx, task, args.ID)
		value = "plugin loaded; private tool schemas are available next round. For shared host/device capabilities read environment_exchange key shared-plugin:" + args.ID + " and use environment_shared_tool; normal main approval applies."
	}
	if err != nil {
		return recordToolDispatchFailure(ctx, err.Error())
	}
	b, _ := json.Marshal(value)
	return string(b)
}

func (a *App) loadEnvironmentPlugin(ctx context.Context, task *Task, id string) error {
	if a.executionEnvironment == nil {
		return errors.New("load plugins only inside an environment; main uses normal routing")
	}
	if !pluginIDPattern.MatchString(id) {
		return errors.New("invalid plugin ID")
	}
	p := a.executionEnvironment.pool
	p.parent.mu.Lock()
	var selected *PluginManifest
	for _, v := range p.parent.pluginRegistry.Plugins {
		if v.ID == id && v.Enabled {
			v := cloneExecutionValue(v)
			selected = &v
			break
		}
	}
	source := filepath.Join(p.parent.pluginsPath, id)
	p.parent.mu.Unlock()
	if selected == nil {
		return errors.New("plugin is not enabled in the parent project")
	}
	// Host/device adapters are singleton resources. Route them to main rather
	// than cloning bridge tokens, browser sessions or hardware handles.
	if id == "browser-control" || id == "computer-control" || id == "terminal" || selected.Workbench != nil && selected.Workbench.HostComponent != "" {
		p.parent.mu.Lock()
		schemas := cloneExecutionValue(p.parent.pluginToolSchemasForOwner(id))
		p.parent.mu.Unlock()
		raw, _ := json.Marshal(schemas)
		p.mu.Lock()
		old := p.exchange["shared-plugin:"+id]
		p.exchange["shared-plugin:"+id] = executionExchangeEntry{Version: old.Version + 1, Author: "runtime", Value: string(raw)}
		p.mu.Unlock()
		return nil
	}
	for _, v := range a.pluginRegistry.Plugins {
		if v.ID == id {
			return nil
		}
	}
	if _, _, err := copyExecutionTree(ctx, source, filepath.Join(a.pluginsPath, id), false); err != nil {
		return err
	}
	a.mu.Lock()
	a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins, *selected)
	a.mu.Unlock()
	a.runPluginHost(ctx)
	a.mu.Lock()
	loadError := a.pluginError(id)
	available := len(a.pluginSurface) > 0
	a.mu.Unlock()
	if !available {
		return errors.New("private plugin host did not publish a surface; kernel sandbox or runtime unavailable")
	}
	if loadError != "" {
		return errors.New(loadError)
	}
	if selected.Daemon {
		if err := a.daemons.Start(id); err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, schema := range a.pluginToolSchemas() {
		name := pluginSchemaName(schema)
		if !taskToolDenied(p.task, name) && !toolDeniedIn(a.settings.DisabledTools, name) {
			task.AgentTools = append(task.AgentTools, name)
		}
	}
	return nil
}

const environmentShellKind = "environment-shell"

type environmentShellReviewKey struct{}

// Kept in the live question context. A restored or user-generated question
// cannot construct a binding to a running private executor.
type environmentShellReview struct {
	env        *executionEnvironment
	sandbox    string
	assignment string
}

func (task *Task) environmentShellReview(kind string) environmentShellReview {
	if kind == environmentShellKind && task.approvalCtx != nil {
		scope, _ := task.approvalCtx.Value(environmentShellReviewKey{}).(environmentShellReview)
		return scope
	}
	return environmentShellReview{}
}

func (scope environmentShellReview) current(a *App, task *Task) bool {
	env := scope.env
	return env != nil && env.ctx.Err() == nil && env.pool.parent == a && env.pool.task == task &&
		env.pool.workspaceID == a.wsID() && env.pool.revision == a.wsRevision
}

// An approval remains a real main-task question, including the private CWD.
// Serialize child questions so late answers cannot approve another worker.
func (a *App) environmentQuestion(ctx context.Context, task *Task, q json.RawMessage) string {
	p := a.executionEnvironment.pool
	select {
	case <-ctx.Done():
		return "未批准：环境已取消"
	case p.approval <- struct{}{}:
	}
	defer func() { <-p.approval }()
	var v map[string]any
	_ = json.Unmarshal(q, &v)
	env := a.executionEnvironment
	v["environmentId"] = env.id
	kind := v["approvalKind"]
	v["approvalKind"] = "environment"
	if kind == "shell" && env.ctx != nil && env.id != "" && env.root != "" && env.root == a.containerAbs && env.root == task.AgentRoot.ContainerAbs {
		v["approvalKind"] = environmentShellKind
		ctx = context.WithValue(ctx, environmentShellReviewKey{}, environmentShellReview{env: env, sandbox: sandboxMode(a.settings.SandboxMode), assignment: task.Prompt})
	}
	q, _ = json.Marshal(v)
	return p.parent.awaitUserAnswer(context.WithValue(ctx, executionApprovalHeldKey{}, true), p.task, q)
}

func (p *executionPool) uncollected() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []string
	for id, j := range p.jobs {
		if !j.result.Collected {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (a *App) stageEnvironmentProposal(task *Task, p, content string) error {
	if a.executionEnvironment == nil {
		return nil
	}
	if sandboxMode(a.settings.SandboxMode) == "read-only" {
		return errors.New("read-only environment")
	}
	if err := safePath(p); err != nil {
		return err
	}
	if err := a.workspace.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	if err := a.workspace.WriteFile(p, []byte(content), 0600); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range task.Files {
		if task.Files[i].Path == p {
			task.Files[i].Applied = true
		}
	}
	return nil
}

func executionPrivatePath(p string) bool {
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		switch part {
		case ".git", ".aide-data", ".agent-state":
			return true
		}
	}
	return false
}

// Only private runtimes use this wrapper. Existing project/plugin processes
// keep their current behavior. Fail closed if kernel enforcement is unavailable.
func (e *executionEnvironment) command(ctx context.Context, args, environment []string) (*exec.Cmd, func(), error) {
	runtimeRoot := filepath.Dir(e.root)
	script := filepath.Join(runtimeRoot, "plugin-host.js")
	if err := os.WriteFile(script, []byte("process.argv.splice(1,1);\n"+pluginHostJS), 0600); err != nil {
		return nil, nil, err
	}
	var command strings.Builder
	for _, item := range environment {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "HOME" || key == "PATH" {
			continue
		}
		command.WriteString("export " + key + "=" + shellQuote(value) + "; ")
	}
	command.WriteString("cd " + shellQuote(e.root) + " && exec node " + shellQuote(script))
	for _, arg := range args {
		command.WriteString(" " + shellQuote(arg))
	}
	return execsandbox.Command(ctx, "workspace-write", runtimeRoot, command.String())
}

func (a *App) executeSharedEnvironmentTool(ctx context.Context, worker *Task, name string, args map[string]any) (any, error) {
	if a.executionEnvironment == nil {
		return nil, errors.New("shared proxy is worker-only")
	}
	p := a.executionEnvironment.pool
	owner := p.parent.pluginOwnerOf(name)
	if owner != "browser-control" && owner != "computer-control" && owner != "terminal" {
		return nil, errors.New("only shared host/device capabilities use the coordinator proxy")
	}
	if taskToolDenied(p.task, name) || p.parent.toolDenied(name) {
		return nil, errors.New("shared tool denied in main task")
	}
	p.parent.mu.Lock()
	stable := p.parent.wsID() == p.workspaceID && p.parent.wsRevision == p.revision
	p.parent.mu.Unlock()
	if !stable {
		return nil, errors.New("workspace changed before shared tool dispatch")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case p.approval <- struct{}{}:
	}
	defer func() { <-p.approval }()
	ctx = context.WithValue(ctx, executionApprovalHeldKey{}, true)
	raw, _ := json.Marshal(args)
	call := readCallForEnvironment(name, string(raw))
	p.parent.mu.Lock()
	chain := append([]Message(nil), p.task.CheckpointMessages...)
	p.parent.mu.Unlock()
	if err := p.parent.runHarnessHooks(ctx, p.task, "chat", chain, "before_tool", name); err != nil {
		return nil, err
	}
	if err := p.parent.checkpointExecution(p.task, "chat", chain, "tool_dispatch", &call, ""); err != nil {
		return nil, err
	}
	outcome := &toolDispatchOutcome{}
	result := p.parent.executeToolCall(context.WithValue(ctx, toolDispatchOutcomeKey{}, outcome), call, p.task, nil)
	p.parent.mu.Lock()
	p.task.ToolUses = append(p.task.ToolUses, ToolUse{Tool: name, Args: call.Function.Arguments, Result: result, Who: "environment:" + a.executionEnvironment.id})
	p.parent.mu.Unlock()
	if err := p.parent.checkpointExecution(p.task, "chat", chain, "tool_result", &call, result); err != nil {
		return nil, err
	}
	if err := p.parent.runHarnessHooks(ctx, p.task, "chat", chain, "after_tool", name); err != nil {
		return nil, err
	}
	return result, outcome.err
}
func readCallForEnvironment(name, args string) ToolCall {
	c := ToolCall{ID: newID()}
	c.Function.Name = name
	c.Function.Arguments = args
	return c
}

// Caller holds a.mu. Normal 1X projects pay no extra tool-schema cost.
func (a *App) executionToolsLocked(task *Task, tools []any) []any {
	if task != nil && task.TerminalBenchBridgeRequired {
		if !taskToolDenied(task, "trial_mcp") && !toolDeniedIn(a.settings.DisabledTools, "trial_mcp") {
			for _, tool := range tools {
				if pluginSchemaName(tool) == "trial_mcp" {
					return tools
				}
			}
			return append(append([]any(nil), tools...), terminalBenchMCPSchema())
		}
		return tools
	}
	if a.executionEnvironment == nil && (task == nil || task.Mode != "chat" || task.Parallelism <= 1 || task.Parallel != nil || task.WorkspaceMode == "ssh") {
		return tools
	}
	seen := map[string]bool{}
	for _, schema := range tools {
		seen[pluginSchemaName(schema)] = true
	}
	for _, schema := range executionEnvironmentTools {
		n := pluginSchemaName(schema)
		if a.executionEnvironment != nil {
			if n != "environment_exchange" && n != "environment_load_plugin" && n != "environment_shared_tool" {
				continue
			}
		} else if n == "environment_load_plugin" || n == "environment_shared_tool" || (n == "environment_run_queue" && !executionBlockingQueueEnabled(task)) {
			continue
		}
		if !seen[n] && !toolDeniedIn(a.settings.DisabledTools, n) {
			tools = append(tools, schema)
		}
	}
	return tools
}

// The blocking all-slot experiment remains available to explicitly scoped agents,
// but ordinary multi-X chats always expose asynchronous collaboration instead.
func executionBlockingQueueEnabled(task *Task) bool {
	if task == nil || !task.AgentToolsSet || taskToolDenied(task, "environment_run_queue") {
		return false
	}
	for _, name := range task.AgentTools {
		if name == "environment_run_queue" {
			return true
		}
	}
	return false
}

func executionSchedulerInstruction(task *Task) string {
	if task == nil || task.Mode != "chat" || task.Parallel != nil || task.Parallelism <= 1 || task.WorkspaceMode == "ssh" {
		return ""
	}
	instruction := fmt.Sprintf("[execution environment scheduler] Asynchronous collaboration. Capacity is %dX including this actively working main runtime and up to %d private worker environments. Default to environment_submit_batch for useful independent assignments, or environment_submit for one assignment; both return immediately. While workers run, use ordinary main tools to implement an independent part, prepare integration or run useful validation. Do not turn main into a polling-only manager or wait for the entire batch before doing main work. Use environment_collect_ready(wait=false, merge=true for code candidates) at useful boundaries to integrate whichever jobs finish first; wait=true only when no useful main work remains. The queue refills free worker slots automatically. Decomposition and occupancy are task-dependent, with no fixed engineering roles or requirement to fill slots. Performance sizing: start with roughly %d–%d substantial assignments for %dX capacity (about 1–2 per work slot), keeping useful main work outside the worker batch. Group tiny related items; create a larger backlog only when uneven task duration justifies refill. Do not split modules into microtasks merely to occupy slots: prior 5X/18-task and 10X all-slot samples were slower than their 1X comparisons, while separate async 5X samples were faster. These are noisy single-sample results, so treat the range as a starting heuristic, not a cap or speed guarantee. Avoid ceremonial planning and repeated full-project discovery inside scoped jobs. Assign concrete nonoverlapping outputs; workers inspect their own scopes. Dependencies only order execution, not copy predecessor edits; integrate dependent code explicitly. Queue and collection receipts are bounded and unverified; environment_queue pages retained IDs and environment_collect(detail=true, paths=...) inspects chosen evidence/candidates. Independently test integration, collect every job before the final response, and do not reconstruct already completed work by re-reading every original stub. All candidates use ordinary proposal/version/conflict/approval rules. Shared memory is task-local unverified reference data; external resources retain normal coordination. Simple/sequential and 1X work keep ordinary main tools.", task.Parallelism, task.Parallelism-1, task.Parallelism, task.Parallelism*2, task.Parallelism)
	if executionBlockingQueueEnabled(task) {
		instruction += " This scoped agent explicitly enables environment_run_queue as an optional blocking alternative: it pauses main inference while keeping the main slot reserved, so at most X-1 temporary environments run; asynchronous collaboration remains the default when main has useful work."
	}
	return instruction
}

// A resumed checkpoint may contain an older scheduling policy. Keep its history
// but append the current policy once; previews already include the exact text.
func withExecutionSchedulerInstruction(input []Message, instruction string) []Message {
	if instruction == "" {
		return input
	}
	for _, message := range input {
		if message.Role == "system" && strings.Contains(message.Content, instruction) {
			return input
		}
	}
	return append(append([]Message(nil), input...), Message{Role: "system", Content: instruction})
}
