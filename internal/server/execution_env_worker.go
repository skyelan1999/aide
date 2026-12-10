package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ===== 私有环境作业执行与结果回收（自 execution_environments.go 拆出，内容与顺序不变）=====

func (p *executionPool) submit(assignment string, dependencies []string) (string, error) {
	jobs, err := p.submitBatch([]executionAssignment{{Assignment: assignment, DependsOn: dependencies}})
	if err != nil {
		return "", err
	}
	return jobs[0].ID, nil
}

func (p *executionPool) run(j *executionJob) {
	var err error
	workerStarted := time.Now()
	defer func() {
		outcome := "completed"
		if err != nil {
			outcome = "failed"
		}
		p.parent.recordOrchestrationEvent(p.task, "worker_run", "environment", workerStarted, outcome)
	}()
	defer j.cancel()
	result := cloneExecutionValue(j.result)
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err != nil {
			result.Status = "failed"
			result.Error = err.Error()
			if errors.Is(err, context.Canceled) {
				result.Status = "cancelled"
			}
		}
		result.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
		// Compaction events arrive through the child callback while this local
		// execution result is being assembled; preserve the latest independent state.
		result.Compaction = cloneExecutionValue(j.result.Compaction)
		j.result = result
		b, _ := json.Marshal(map[string]any{"status": result.Status, "output": result.Output, "artifactDirectory": result.ArtifactDirectory, "verified": false})
		old := p.exchange["result:"+result.ID]
		p.exchange["result:"+result.ID] = executionExchangeEntry{Version: old.Version + 1, Author: result.ID, Value: string(b)}
		p.parent.mu.Lock()
		p.task.Usage = addUsage(p.task.Usage, result.Usage)
		p.parent.mu.Unlock()
		if result.ArtifactDirectory != "" {
			if e := atomicJSON(filepath.Join(result.ArtifactDirectory, "result.json"), result); e != nil {
				j.result.Status = "failed"
				j.result.Error = e.Error()
			}
		}
		close(j.done)
		<-p.slots
		p.parent.mu.Lock()
		p.task.Environments.Active--
		p.parent.mu.Unlock()
		p.notifyQueueLocked()
		p.dispatchReadyLocked()
		p.publishLocked()
	}()
	if err = j.ctx.Err(); err != nil {
		return
	}
	dir := filepath.Join(p.root, result.ID)
	work := filepath.Join(dir, "work")
	var omitted []string
	result.Released = false
	defer func() {
		if e := os.RemoveAll(dir); e != nil {
			err = errors.Join(err, e)
		} else {
			result.Released = true
		}
	}()
	copyStarted := time.Now()
	j.base, omitted, err = copyExecutionTree(j.ctx, p.source, work, true)
	copyOutcome := "completed"
	if err != nil {
		copyOutcome = "failed"
	}
	p.parent.recordOrchestrationEvent(p.task, "snapshot_copy", "environment", copyStarted, copyOutcome)
	if err != nil {
		return
	}
	child, task, session, e := p.newRuntime(dir, work, j)
	if e != nil {
		err = e
		return
	}
	defer child.Close()
	input := []Message{{Role: "system", Content: "You are an independent task environment. Only execute your assigned task. The overall goal and project README/contracts may describe other modules or global deliverables; they do not expand your assignment. Produce a project-wide report or other global deliverable only if this assignment explicitly requests it; otherwise report your scoped evidence in the response. Workspace is a scratch copy; changes here are candidates, never changes to the main project. Use ordinary tools and read existing files before editing. write_file edits scratch immediately; main merge remains pending approval. Plugins are loaded on demand with environment_load_plugin. environment_exchange is unverified task-shared memory. Do not claim tests ran without tool results. Do not publish, deploy or change external state without approval. No recursive environment creation. Snapshot omissions: " + strings.Join(omitted, ", ")}, {Role: "user", Content: "Overall user goal (scope, not a new assignment):\n" + p.task.Prompt + "\nYour assignment:\n" + result.Assignment}}
	child.mu.Lock()
	tools := child.executionToolsLocked(task, child.contextTools())
	child.mu.Unlock()
	output, _, e := child.toolLoop(j.ctx, p.cfg, input, p.params, tools, task, nil, 0)
	result.Output = output
	result.Tools = cloneExecutionValue(task.ToolUses)
	result.Usage = task.Usage
	result.Context = executionEnvironmentRequestContext(task, p.parent.modelWindow(p.cfg.Model))

	if e != nil {
		err = e
	}
	// Retain all artifacts before releasing the private runtime, even on failure.
	result.ArtifactDirectory = filepath.Join(p.parent.dataPath, "execution-results", p.task.ID, result.ID)
	if e := os.MkdirAll(result.ArtifactDirectory, 0700); e != nil {
		err = errors.Join(err, e)
		return
	}
	archiveCtx, archiveCancel := context.WithTimeout(context.WithoutCancel(j.ctx), 30*time.Second)
	defer archiveCancel()
	changes, unsupported, e := executionDiff(archiveCtx, work, j.base, filepath.Join(result.ArtifactDirectory, "files"))
	if e != nil {
		err = errors.Join(err, e)
	}
	result.Changes = changes
	result.Unsupported = unsupported
	if err == nil {
		result.Status = "completed"
	}
	_ = session
	if e := atomicJSON(filepath.Join(result.ArtifactDirectory, "result.json"), result); e != nil {
		err = errors.Join(err, e)
	}
}

func (p *executionPool) newRuntime(dir, work string, j *executionJob) (*App, *Task, *Session, error) {
	if j.ctx == nil {
		j.ctx = p.ctx
	}
	data, ref := filepath.Join(dir, "data"), filepath.Join(dir, "ref")
	if e := EnsureDirs(data); e != nil {
		return nil, nil, nil, e
	}
	if e := os.MkdirAll(ref, 0700); e != nil {
		return nil, nil, nil, e
	}
	w, e := os.OpenRoot(work)
	if e != nil {
		return nil, nil, nil, e
	}
	r, e := os.OpenRoot(ref)
	if e != nil {
		w.Close()
		return nil, nil, nil, e
	}
	p.parent.mu.Lock()
	settings := cloneExecutionValue(p.parent.settings)
	profiles := cloneExecutionValue(p.parent.profileState)
	window := p.parent.modelWindow(p.cfg.Model)
	p.parent.mu.Unlock()
	// No startup workers, external mounts, real history, sources, credentials on
	// disk, or user workspace selection. Only the selected provider key is used.
	a := &App{workspace: w, reference: r, workPath: work, refPath: ref, dataPath: data, containerAbs: work, settings: settings, profileState: profiles, sessions: map[string]*Session{}, cancels: map[string]context.CancelFunc{}, commands: make(chan struct{}, 4), wsRoots: map[string]*os.Root{defaultWorkspaceID: w}, eventSubs: map[string]map[chan streamEvent]struct{}{}, globalSubs: map[chan string]struct{}{}, liveBroker: NewStreamBroker(), liveTaskSess: map[string]string{}, compactingSessions: map[string]bool{}, contextCompactionProgress: map[string]contextCompactionProgress{}, tokenStats: map[string]TokenDay{}, pluginsPath: filepath.Join(dir, "plugins"), executionEnvironment: &executionEnvironment{pool: p, id: j.result.ID, root: work, ctx: j.ctx}}
	a.settings.BaseURL = p.cfg.BaseURL
	a.settings.APIKey = p.cfg.APIKey
	a.settings.Model = p.cfg.Model
	a.settings.ActiveModel = p.cfg.Model
	// Worker routing cannot fetch another credential or silently change providers.
	if sandboxMode(a.settings.SandboxMode) != "read-only" {
		a.settings.SandboxMode = "workspace-write"
	}
	a.settings.Models = []ModelRef{{ID: p.cfg.Model, ContextWindow: window}}
	a.settings.ModelProviders = nil
	a.wsConfig = defaultWorkspaceConfig()
	a.bgCtx, a.bgCancel = context.WithCancel(p.ctx)
	a.pluginRegistry = pluginRegistry{Version: 1}
	a.daemons = newDaemonManager(a)
	t := &Task{ID: newID(), Mode: "chat", Prompt: j.result.Assignment, Model: p.cfg.Model, Status: "running", Parallelism: 1, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: "local", AgentRoot: AgentRoot{ContainerAbs: work, DisplayHost: work, ID: a.wsID()}, ExecutionPolicy: cloneExecutionValue(p.task.ExecutionPolicy), HarnessConfig: cloneExecutionValue(p.task.HarnessConfig), AutoReview: p.task.AutoReview, Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	// Restrict only worker capabilities; never narrow the user's main executor.
	t.AgentToolsSet = true
	for _, schema := range append(append([]any{}, builtinTools...), executionEnvironmentTools...) {
		name := pluginSchemaName(schema)
		if environmentLocalTool(name) && !taskToolDenied(p.task, name) && !toolDeniedIn(settings.DisabledTools, name) {
			t.AgentTools = append(t.AgentTools, name)
		}
	}
	t.inheritProjectSpec(p.task)
	t.Spec = freezeTaskSpec(t)
	s := &Session{ID: newID(), Runs: []*Task{t}, Messages: inputForEnvironment(t.Prompt)}
	a.sessions[s.ID] = s
	return a, t, s, nil
}

func inputForEnvironment(prompt string) []Message { return []Message{{Role: "user", Content: prompt}} }

func executionEnvironmentRequestContext(task *Task, window int) *RequestContext {
	if task == nil || task.ContextAnchor == nil {
		return nil
	}
	anchor := task.ContextAnchor
	if anchor.ContextWindow > 0 {
		window = anchor.ContextWindow
	}
	return &RequestContext{
		InputEstimate: anchor.PromptEstimate,
		OutputReserve: anchor.CompletionEstimate,
		ContextWindow: window,
		Usage:         anchor.Usage,
	}
}
func environmentLocalTool(name string) bool {
	switch name {
	case "list_files", "read_file", "write_file", "run_shell", "semantic_search", "document_search", "office_document_search", "docx_structure", "docx_list_comments", "research_status", "record_research_finding", "update_plan", "environment_exchange", "environment_load_plugin", "environment_shared_tool":
		return true
	}
	return false
}

func executionDiff(ctx context.Context, work string, base map[string]string, artifact string) ([]Change, []string, error) {
	root, err := os.OpenRoot(work)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	seen := map[string]bool{}
	changes := []Change{}
	unsupported := []string{}
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if rel == "." {
			return nil
		}
		if executionPrivatePath(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() {
			unsupported = append(unsupported, rel+": link/special artifact omitted")
			return nil
		}
		f, e := root.Open(rel)
		if e != nil {
			return e
		}
		defer f.Close()
		digest := sha256.New()
		if _, e = io.Copy(digest, executionContextReader{ctx, f}); e != nil {
			return e
		}
		seen[rel] = true
		if base[rel] == hex.EncodeToString(digest.Sum(nil)) {
			return nil
		}
		dest := filepath.Join(artifact, filepath.FromSlash(rel))
		if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
			return e
		}
		if _, e = f.Seek(0, io.SeekStart); e != nil {
			return e
		}
		out, e := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
		if e != nil {
			return e
		}
		_, copyErr := io.Copy(out, executionContextReader{ctx, f})
		if e = errors.Join(copyErr, out.Close()); e != nil {
			return e
		}
		// Binary artifacts stay on disk. Only changed, validated text needs to
		// enter the in-memory proposal contract; unchanged files are hash-only.
		text, e := executionTextArtifact(ctx, dest)
		if e != nil {
			return e
		}
		if !text {
			unsupported = append(unsupported, rel+": binary artifact retained")
			return nil
		}
		b, e := os.ReadFile(dest)
		if e != nil {
			return e
		}
		changes = append(changes, Change{Path: rel, Content: string(b), BaseHash: base[rel], NoSymlinks: true})
		return nil
	})
	for rel := range base {
		if !seen[rel] {
			unsupported = append(unsupported, rel+": deletion requires main handling")
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	sort.Strings(unsupported)
	return changes, unsupported, err
}

func (p *executionPool) collect(ctx context.Context, id string, wait, merge bool, versions map[string]Change) (ExecutionEnvironmentResult, error) {
	return p.collectPaths(ctx, id, wait, merge, versions, nil)
}

func (p *executionPool) collectPaths(ctx context.Context, id string, wait, merge bool, versions map[string]Change, paths []string) (collected ExecutionEnvironmentResult, collectErr error) {
	if wait || merge {
		started := time.Now()
		defer func() {
			outcome := "completed"
			if collectErr != nil {
				outcome = "failed"
			}
			p.parent.recordOrchestrationEvent(p.task, "collect", "environment", started, outcome)
		}()
	}
	p.mu.Lock()
	j := p.jobs[id]
	p.mu.Unlock()
	if j == nil {
		return ExecutionEnvironmentResult{}, errors.New("unknown environment")
	}
	if wait {
		select {
		case <-ctx.Done():
			return ExecutionEnvironmentResult{}, ctx.Err()
		case <-j.done:
		}
	}
	select {
	case <-j.done:
	default:
		p.mu.Lock()
		defer p.mu.Unlock()
		return cloneExecutionValue(j.result), nil
	}
	p.mergeMu.Lock()
	defer p.mergeMu.Unlock()
	p.mu.Lock()
	resultCopy := cloneExecutionValue(j.result)
	p.mu.Unlock()
	result := &resultCopy
	wanted := map[string]bool{}
	for _, path := range paths {
		found := false
		for _, f := range result.Changes {
			found = found || f.Path == path
		}
		if !found {
			return *result, fmt.Errorf("unknown candidate path: %s", path)
		}
		wanted[path] = true
	}
	merged := map[string]bool{}
	for _, path := range result.MergedPaths {
		merged[path] = true
	}
	var candidates []Change
	for _, f := range result.Changes {
		if !merged[f.Path] && (len(paths) == 0 || wanted[f.Path]) {
			candidates = append(candidates, f)
		}
	}
	if merge && !result.Merged {
		if result.Status != "completed" {
			return *result, errors.New("failed or cancelled result cannot merge")
		}
		p.parent.mu.Lock()
		stable := p.parent.wsID() == p.workspaceID && p.parent.wsRevision == p.revision
		pending := cloneExecutionValue(p.task.Files)
		p.parent.mu.Unlock()
		if !stable {
			return *result, errors.New("main workspace changed; result retained without merge")
		}
		if taskToolDenied(p.task, "write_file") || p.parent.toolDenied("write_file") {
			return *result, errors.New("main write_file denied")
		}
		// Validate the entire batch before registering any candidate. Two workers
		// changing the same path never silently overwrite each other's proposal.
		root, e := os.OpenRoot(p.source)
		if e != nil {
			return *result, e
		}
		defer root.Close()
		for _, f := range candidates {
			if safePath(f.Path) != nil || executionPrivatePath(f.Path) {
				return *result, errors.New("unsafe candidate path")
			}
			for _, v := range pending {
				if v.Path == f.Path && !v.Applied {
					return *result, fmt.Errorf("proposal conflict: %s", f.Path)
				}
			}
			b, e := root.ReadFile(f.Path)
			if e != nil && !os.IsNotExist(e) {
				return *result, e
			}
			if (e == nil && f.BaseHash == "") || (e == nil && hash(b) != f.BaseHash) || (os.IsNotExist(e) && f.BaseHash != "") {
				return *result, fmt.Errorf("version conflict: %s", f.Path)
			}
		}
		if p.toolBudget > 0 && p.mergedCalls+len(candidates) > p.toolBudget {
			return *result, errors.New("main tool budget insufficient for candidate batch")
		}
		for _, f := range candidates {
			b, _ := root.ReadFile(f.Path)
			p.parent.mu.Lock()
			if p.task.readSnapshots == nil {
				p.task.readSnapshots = map[string]Change{}
			}
			if f.BaseHash != "" {
				p.task.readSnapshots[f.Path] = Change{Path: f.Path, Before: string(b), BaseHash: f.BaseHash}
			}
			p.parent.mu.Unlock()
			args, _ := json.Marshal(map[string]string{"path": f.Path, "content": f.Content})
			call := ToolCall{ID: newID()}
			call.Function.Name = "write_file"
			call.Function.Arguments = string(args)
			// Reuse the main policy/recovery/proposal path. No disk apply here.
			if err := ctx.Err(); err != nil {
				return *result, err
			}
			p.parent.mu.Lock()
			chain := append([]Message(nil), p.task.CheckpointMessages...)
			p.parent.mu.Unlock()
			if err := p.parent.runHarnessHooks(ctx, p.task, "chat", chain, "before_tool", "write_file"); err != nil {
				return *result, err
			}
			if err := p.parent.checkpointExecution(p.task, "chat", chain, "tool_dispatch", &call, ""); err != nil {
				return *result, err
			}
			if p.toolBudget > 0 && p.mergedCalls >= p.toolBudget {
				return *result, errors.New("main tool budget exhausted before merge")
			}
			p.mergedCalls++
			outcome := &toolDispatchOutcome{}
			receipt := p.parent.executeToolCall(context.WithValue(ctx, toolDispatchOutcomeKey{}, outcome), call, p.task, versions)
			p.parent.mu.Lock()
			p.task.ToolUses = append(p.task.ToolUses, ToolUse{Tool: "write_file", Args: call.Function.Arguments, Result: receipt, Preview: "environment merge proposal", Who: "main"})
			p.parent.mu.Unlock()
			if outcome.err == nil {
				// Registration already happened. Publish its exact successful subset
				// before any fallible result checkpoint/hook, so retries skip it even
				// when the rest of this batch is cancelled or fails. No disk apply.
				merged[f.Path] = true
				result.MergedPaths = nil
				for path := range merged {
					result.MergedPaths = append(result.MergedPaths, path)
				}
				sort.Strings(result.MergedPaths)
				result.Merged = len(merged) == len(result.Changes)
				if err := p.persistCollection(j, *result); err != nil {
					return *result, err
				}
			}
			if err := p.parent.checkpointExecution(p.task, "chat", chain, "tool_result", &call, receipt); err != nil {
				return resultCopy, err
			}
			if err := p.parent.runHarnessHooks(ctx, p.task, "chat", chain, "after_tool", "write_file"); err != nil {
				return resultCopy, err
			}
			if outcome.err != nil {
				return *result, fmt.Errorf("merge proposal rejected: %s", receipt)
			}
		}
		result.Merged = len(merged) == len(result.Changes)
	}
	result.Collected = true
	if err := p.persistCollection(j, *result); err != nil {
		return *result, err
	}
	return cloneExecutionValue(*result), nil
}

func (p *executionPool) persistCollection(j *executionJob, result ExecutionEnvironmentResult) error {
	p.mu.Lock()
	j.result = cloneExecutionValue(result)
	p.publishLocked()
	persistErr := p.persistErr
	p.mu.Unlock()
	if persistErr != nil {
		return persistErr
	}

	if result.ArtifactDirectory != "" {
		if e := atomicJSON(filepath.Join(result.ArtifactDirectory, "result.json"), result); e != nil {
			return e
		}
	}
	return nil
}
