package server

// Execution environments are task-local runtimes, not additional user sessions
// and not VMs. Tools retain their ordinary sandbox/approval boundaries. In
// particular trusted Node plugins do not acquire an OS security boundary here.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type executionPoolKey struct{}
type executionApprovalHeldKey struct{}

type ExecutionEnvironmentResult struct {
	ID                string          `json:"id"`
	Assignment        string          `json:"assignment"`
	Key               string          `json:"key,omitempty"`
	DependsOn         []string        `json:"dependsOn,omitempty"`
	Status            string          `json:"status"`
	CreatedAt         string          `json:"createdAt,omitempty"`
	StartedAt         string          `json:"startedAt,omitempty"`
	FinishedAt        string          `json:"finishedAt,omitempty"`
	Output            string          `json:"output,omitempty"`
	Error             string          `json:"error,omitempty"`
	Changes           []Change        `json:"changes,omitempty"`
	Unsupported       []string        `json:"unsupported,omitempty"`
	Tools             []ToolUse       `json:"tools,omitempty"`
	Usage             TokenUsage      `json:"usage"`
	Context           *RequestContext `json:"context,omitempty"`
	Compaction        *streamEvent    `json:"compaction,omitempty"`
	ArtifactDirectory string          `json:"artifactDirectory,omitempty"`
	Released          bool            `json:"released"`
	Collected         bool            `json:"collected"`
	Merged            bool            `json:"merged"`
	MergedPaths       []string        `json:"mergedPaths,omitempty"`
}

type ExecutionEnvironmentProgress struct {
	Capacity       int                          `json:"capacity"`
	Active         int                          `json:"active"`
	Peak           int                          `json:"peak"`
	MainPaused     bool                         `json:"mainPaused,omitempty"`
	WorkerCapacity int                          `json:"workerCapacity,omitempty"`
	Results        []ExecutionEnvironmentResult `json:"results,omitempty"`
}

type executionExchangeEntry struct {
	Version int    `json:"version"`
	Author  string `json:"author"`
	Value   string `json:"value"`
	// Shared content is never promoted to a user instruction or verified fact.
	Verified bool `json:"verified"`
}

type executionJob struct {
	result       ExecutionEnvironmentResult
	done         chan struct{}
	dependencies []string
	base         map[string]string
	ctx          context.Context
	cancel       context.CancelFunc
}

type executionPool struct {
	mu          sync.Mutex
	closeOnce   sync.Once
	approval    chan struct{}
	mergeMu     sync.Mutex
	mergedCalls int
	toolBudget  int
	persistErr  error
	parent      *App
	task        *Task
	cfg         Settings
	params      ProfileParams
	ctx         context.Context
	cancel      context.CancelFunc
	jobs        map[string]*executionJob
	queue       []string
	changed     chan struct{}
	draining    bool
	randomReady bool
	exchange    map[string]executionExchangeEntry
	slots       chan struct{}
	wg          sync.WaitGroup
	root        string
	source      string
	workspaceID string
	revision    uint64
	closed      bool
}

type executionEnvironment struct {
	pool *executionPool
	id   string
	root string
	ctx  context.Context
}

func environmentTool(name, description string, properties map[string]any, required ...string) any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": description, "parameters": map[string]any{"type": "object", "properties": properties, "required": required}}}
}

var executionEnvironmentTools = []any{
	environmentTool("environment_run_queue", "Run a work batch using at most X-1 temporary work slots. During this synchronous tool the main model pauses inference, and its slot remains reserved. Code dispatches ready assignments, refills slots and collects results without per-job model polling. order defaults to random among ready jobs; fifo is available. Optional jobs uses the same atomic batch validation and batch-local keys as environment_submit_batch; omitted jobs drains the existing queue. merge=true registers ordinary pending proposals only. Dependencies order execution, not copy predecessor edits. Cancellation cancels/joins the pool before returning to main inference. Returns a compact manifest; independently verify integration and inspect retained evidence as needed, without re-reading every original file solely to remember progress.", map[string]any{"jobs": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"key": map[string]any{"type": "string"}, "assignment": map[string]any{"type": "string"}, "dependsOn": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "required": []string{"assignment"}}}, "order": map[string]any{"type": "string", "enum": []string{"random", "fifo"}}, "merge": map[string]any{"type": "boolean"}}),
	environmentTool("environment_submit_batch", "Atomically enqueue small, independently verifiable assignments. jobs may outnumber slots; an idle slot automatically starts the next ready job without another model turn. Each optional key is unique within this batch; dependsOn may name batch keys (including later jobs) or existing job IDs. Rejects missing dependencies/cycles before any job starts. Dependencies order execution only: they do NOT apply or copy predecessor candidates. Keep integration of edits on main. Choose useful granularity, not a fixed job count; do not split trivial/sequential work. Returns stable IDs for every accepted job.", map[string]any{"jobs": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"key": map[string]any{"type": "string"}, "assignment": map[string]any{"type": "string"}, "dependsOn": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "required": []string{"assignment"}}}}, "jobs"),
	environmentTool("environment_queue", "Read task-local job states without loading source or worker history. limit controls presentation only (default 32); pass nextAfter as after to continue. Counts cover ALL jobs, including omitted rows. queued dependencies do not occupy worker slots. completed is not independently verified; mergedAsPending is not applied.", map[string]any{"after": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}}),
	environmentTool("environment_collect_ready", "Collect whichever jobs have finished, rather than waiting for a specific slow job. wait=true waits cancelably for ANY completion; limit defaults to 8 receipts. merge=true uses the same ordinary pending-proposal version/conflict checks, never applies files. Each result has its own error so one conflict cannot hide other results. Resolve conflicts with environment_collect paths/detail; do not blindly repeat a failed merge. Collect all jobs before final response.", map[string]any{"wait": map[string]any{"type": "boolean"}, "merge": map[string]any{"type": "boolean"}, "limit": map[string]any{"type": "integer"}}),
	environmentTool("environment_submit", "Schedule an independent assignment in an isolated scratch workspace. X includes this main runtime: at most X-1 workers. Create only useful assignments; never pad slots. Dependencies reference existing job IDs. Worker tools/plugins run normally; results must be collected and reconciled. No automatic publication or approval.", map[string]any{"assignment": map[string]any{"type": "string"}, "dependsOn": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "assignment"),
	environmentTool("environment_cancel", "Cancel one speculative environment and join it using environment_collect. Other environments and the main executor continue.", map[string]any{"id": map[string]any{"type": "string"}}, "id"),
	environmentTool("environment_collect", "Collect one environment result. Default returns a compact receipt with candidate hashes/paths and bounded tool evidence; detail=true returns full retained output, source and tool history when needed. wait=true waits cancelably. merge=true registers text changes as NORMAL pending proposals after conflict/version checks; never applies them. Optional paths selects EXACT candidate files to merge, useful when unrelated worker reports conflict; omitted paths selects all remaining files. Never label worker claims verified without inspecting evidence or independently testing. Binary artifacts and deletions require main handling.", map[string]any{"id": map[string]any{"type": "string"}, "wait": map[string]any{"type": "boolean"}, "merge": map[string]any{"type": "boolean"}, "detail": map[string]any{"type": "boolean"}, "paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "id"),
	environmentTool("environment_exchange", "Read task-local versioned exchange memory, or compare-and-set a key using expectedVersion (0 for absent). All values are unverified reference data. Only this task can see them; memory is released when the task ends.", map[string]any{"key": map[string]any{"type": "string"}, "value": map[string]any{"type": "string"}, "expectedVersion": map[string]any{"type": "integer"}}),
	environmentTool("environment_shared_tool", "Worker only: execute a shared host/device plugin tool through the main coordinator, normal approval and resource lease. Use schemas returned by environment_load_plugin. Arguments belong to that actual tool.", map[string]any{"tool": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object"}}, "tool", "arguments"),
	environmentTool("environment_load_plugin", "Worker only: copy an already enabled installed plugin into this environment and expose its tools. No installation or global configuration change. Shared external effects still require ordinary approval and a shared resource lease. Missing service dependencies must be loaded explicitly.", map[string]any{"id": map[string]any{"type": "string"}}, "id"),
}

func cloneExecutionValue[T any](v T) T {
	b, _ := json.Marshal(v)
	var c T
	_ = json.Unmarshal(b, &c)
	return c
}

func (a *App) newExecutionPool(ctx context.Context, task *Task, cfg Settings, params ProfileParams) (*executionPool, error) {
	if task.ID == "" || task.ID == "." || task.ID == ".." || filepath.Base(task.ID) != task.ID {
		return nil, errors.New("invalid task identity")
	}
	capacity := task.Parallelism
	if capacity == 0 {
		capacity = 1
	}
	if !validParallelism(capacity) {
		return nil, errors.New("invalid execution capacity")
	}
	a.mu.Lock()
	root := a.wsRoots[task.WorkspaceID]
	boundRoot := root != nil
	if root == nil {
		root = a.workspace
	}
	source := root.Name()
	remote := task.WorkspaceMode == "ssh" || a.workspaceMode() == "ssh"
	id, rev := a.wsID(), a.wsRevision
	a.mu.Unlock()
	if remote {
		capacity = 1
	} // Keep the ordinary SSH executor, never clone a local fallback.
	if task.WorkspaceID != "" && task.WorkspaceID != id {
		if !boundRoot {
			return nil, errors.New("task workspace root is unavailable")
		}
		// Existing runs retain ordinary tools on their captured project. A UI switch
		// must not retarget them or turn 1X development into a scheduling failure.
		capacity = 1
		id = task.WorkspaceID
		rev = task.WorkspaceRev
	} else if task.WorkspaceRev != 0 && task.WorkspaceRev != rev {
		capacity = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	slotCapacity := capacity
	if capacity == 1 {
		slotCapacity = 0 // Ordinary 1X never creates a child runtime.
	}
	p := &executionPool{parent: a, task: task, cfg: cfg, params: params, ctx: ctx, cancel: cancel, jobs: map[string]*executionJob{}, exchange: map[string]executionExchangeEntry{}, slots: make(chan struct{}, slotCapacity), approval: make(chan struct{}, 1), source: source, workspaceID: id, revision: rev}
	a.mu.Lock()
	if previous := task.Environments; previous != nil {
		for _, result := range previous.Results {
			if result.Status == "running" || result.Status == "queued" {
				result.Status = "interrupted"
				result.Error = "Prior runtime ended; inspect retained evidence before resubmitting. No automatic replay."
			}
			j := &executionJob{result: cloneExecutionValue(result), done: make(chan struct{}), ctx: ctx, cancel: func() {}}
			close(j.done)
			p.jobs[result.ID] = j
		}
	}
	task.Environments = &ExecutionEnvironmentProgress{Capacity: capacity}
	a.mu.Unlock()
	p.mu.Lock()
	p.publishLocked()
	p.mu.Unlock()
	return p, nil
}

func (p *executionPool) publishLocked() {
	p.parent.mu.Lock()
	progress := p.task.Environments
	progress.MainPaused = p.draining
	progress.WorkerCapacity = p.workerLimitLocked()
	progress.Results = nil
	for _, j := range p.jobs {
		progress.Results = append(progress.Results, cloneExecutionValue(j.result))
	}
	sort.Slice(progress.Results, func(i, j int) bool { return progress.Results[i].ID < progress.Results[j].ID })
	for _, s := range p.parent.sessions {
		for _, t := range s.Runs {
			if t == p.task {
				if err := p.parent.save(s); err != nil {
					p.persistErr = err
				}
			}
		}
	}
	p.parent.mu.Unlock()
	p.parent.publishStream(p.task.ID, streamEvent{Event: "parallel", Text: "environments"})
}

func (p *executionPool) publishCompaction(environmentID string, event streamEvent) {
	if p == nil || environmentID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	j := p.jobs[environmentID]
	if j == nil {
		return
	}
	if previous := j.result.Compaction; previous != nil && event.StartedAt == 0 {
		event.StartedAt = previous.StartedAt
	}
	if event.StartedAt == 0 && (event.Phase == "started" || event.Phase == "folding") {
		event.StartedAt = time.Now().UnixMilli()
	}
	if event.UpdatedAt == 0 {
		event.UpdatedAt = time.Now().UnixMilli()
	}
	event.Event = "compaction"
	event.EnvironmentID = environmentID
	j.result.Compaction = cloneExecutionValue(&event)
	p.publishLocked()
}

func (p *executionPool) close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		p.dispatchReadyLocked()
		p.mu.Unlock()
		p.wg.Wait()
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.root != "" {
			if err := os.RemoveAll(p.root); err != nil {
				p.persistErr = errors.Join(p.persistErr, err)
			}
		}
		p.exchange = nil
		p.publishLocked()
	})
}

// Snapshot regular files, including uncommitted and untracked source. Never
// follow a link into another project or recursively clone runtime/cache data.
func copyExecutionTree(ctx context.Context, source, destination string, skipRuntime bool) (map[string]string, []string, error) {
	root, err := os.OpenRoot(source)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	hashes := map[string]string{}
	omitted := []string{}
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if rel == "." {
			return os.MkdirAll(destination, 0700)
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if skipRuntime && d.IsDir() {
			switch d.Name() {
			case ".git", ".aide-data", ".cache", ".agent-state", "node_modules":
				omitted = append(omitted, rel+"/")
				return fs.SkipDir
			}
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if info.Mode()&os.ModeSymlink != 0 || (!d.IsDir() && !info.Mode().IsRegular()) {
			omitted = append(omitted, rel)
			return nil
		}
		out := filepath.Join(destination, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(out, 0700)
		}
		in, e := root.Open(rel)
		if e != nil {
			return e
		}
		f, e := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()&0777)
		if e != nil {
			in.Close()
			return e
		}
		digest := sha256.New()
		_, e = io.Copy(io.MultiWriter(f, digest), in)
		_ = in.Close()
		closeErr := f.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
		hashes[rel] = hex.EncodeToString(digest.Sum(nil))
		return nil
	})
	return hashes, omitted, err
}
