package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const knowledgeUpdateInterval = 2 * time.Second
const knowledgeProgressiveInterval = 350 * time.Millisecond
const knowledgeBatchDuration = 350 * time.Millisecond

func knowledgeGraphScanning(g knowledgeGraph) bool {
	for _, source := range g.Sources {
		if source.State != "unavailable" && source.Coverage != nil && source.Coverage.Progressive && (source.Coverage.Pending > 0 && !source.Coverage.DiscoveryBlocked || source.Coverage.MaterialPending > 0) {
			return true
		}
	}
	return false
}

const knowledgeRevisionLimit = 8

// The zero value is ready to use. One cancellable gate serializes scans for an
// App; caches are confined to its current workspace and its two graph modes.
type knowledgeUpdateState struct {
	once        sync.Once
	gate        chan struct{}
	workspace   string
	epoch       uint64
	policy      string
	views       [2]*knowledgeUpdateView
	published   [2]atomic.Pointer[knowledgePublishedView]
	provisional [2]atomic.Pointer[knowledgePublishedView]
	continuing  [2]*knowledgeContinuation                // Protected by gate; at most one owner per mode.
	starting    [2]atomic.Pointer[knowledgeContinuation] // Deduplicate starters by exact catalogue identity.
	active      [2]atomic.Pointer[knowledgeContinuation] // Lock-free progress for display-only reads.
	remoteMu    sync.Mutex
	remote      map[string]*knowledgeRemoteMemo
	originOnce  sync.Once
	originSeed  []byte
}

// Published views are immutable. They let the lightweight updates endpoint
// answer from the last complete graph while a newer scan owns the gate.
type knowledgePublishedView struct {
	workspace string
	epoch     uint64
	policy    string
	view      knowledgeUpdateView
}

type knowledgeUpdateView struct {
	checked     time.Time
	failed      bool
	graph       knowledgeGraph
	cache       *knowledgeScanCache
	cacheScope  string
	revision    string
	history     []knowledgeRevision
	provisional bool
}

// Older revisions retain fingerprints, not copies of document/source text.
type knowledgeRevision struct {
	id    string
	nodes map[string]string
	edges map[string]knowledgeEdge
}

type knowledgeUpdateResponse struct {
	Scope        string                `json:"scope,omitempty"`
	CacheScope   string                `json:"cacheScope,omitempty"`
	Workspace    string                `json:"workspace"`
	Revision     string                `json:"revision"`
	Reset        bool                  `json:"reset"`
	Nodes        []knowledgeNode       `json:"nodes"`
	RemovedNodes []string              `json:"removedNodes"`
	Edges        []knowledgeEdge       `json:"edges"`
	RemovedEdges []knowledgeEdge       `json:"removedEdges"`
	Warnings     []string              `json:"warnings"`
	Truncated    bool                  `json:"truncated"`
	Code         *knowledgeCodeSummary `json:"code,omitempty"`
	Sources      []knowledgeSource     `json:"sources"`
	Stale        bool                  `json:"stale,omitempty"`
	Scanning     bool                  `json:"scanning,omitempty"`
	Provisional  bool                  `json:"provisional,omitempty"`
}

type knowledgeFileStamp struct {
	size int64
	date int64
	mode os.FileMode
}

func knowledgeStamp(info os.FileInfo) knowledgeFileStamp {
	return knowledgeFileStamp{info.Size(), info.ModTime().UnixNano(), info.Mode()}
}

type knowledgeFileMemo struct {
	outline   knowledgeOutline
	stamp     knowledgeFileStamp
	text      string
	code      string
	codeReady bool
}

type knowledgeMaterialFailure struct {
	stamp    knowledgeFileStamp
	err      error
	codeOnly bool
}

type knowledgeCodeMemo struct {
	key       string
	nodes     []knowledgeNode
	edges     []knowledgeEdge
	files     map[string]knowledgeNode
	warnings  []string
	summary   *knowledgeCodeSummary
	truncated bool
}

type knowledgeScanCache struct {
	outlineBytes     int
	finishCycle      bool            // Do not restart completed sources while finishing others.
	priorGraph       *knowledgeGraph // One immutable view, scoped to this candidate scan only.
	localCheckpoints []knowledgeLocalCheckpoint
	discovery        map[string]*knowledgeDiscoveryView
	previous         map[string]knowledgeFileMemo
	files            map[string]knowledgeFileMemo
	failedMaterial   map[string]knowledgeMaterialFailure    // Current candidate only; never persisted or copied to the next batch.
	readText         func(*os.Root, string) (string, error) // Optional per-candidate test reader.
	code             *knowledgeCodeMemo
	err              error
}

func newKnowledgeScanCache(previous *knowledgeScanCache) *knowledgeScanCache {
	c := &knowledgeScanCache{files: make(map[string]knowledgeFileMemo), discovery: make(map[string]*knowledgeDiscoveryView)}
	if previous != nil {
		c.previous = make(map[string]knowledgeFileMemo, len(previous.previous)+len(previous.files))
		// Failed/cancelled attempts may only have materialized a prefix. Keep
		// the last published material for still-unvisited paths on retry.
		for k, v := range previous.previous {
			c.previous[k] = v
		}
		for k, v := range previous.files {
			c.previous[k] = v
		}
		c.code = previous.code
		for k, v := range previous.discovery {
			c.discovery[k] = v.clone()
		}
	}
	return c
}

// overlayKnowledgeRefreshProgress adds counters from an incomplete candidate
// scan to a private stale-view copy. Published graph nodes stay immutable while
// users can observe whether the new discovery cursor is advancing.
func overlayKnowledgeRefreshProgress(view *knowledgeUpdateView, cache *knowledgeScanCache) {
	if view == nil || cache == nil || len(cache.discovery) == 0 {
		return
	}
	type progress struct {
		files, directories, pending, cycle int
		refreshing                         bool
	}
	byRegion := make(map[string]progress)
	for key, discovery := range cache.discovery {
		if discovery == nil || discovery.Cursor == nil {
			continue
		}
		region := strings.SplitN(key, "\x00", 2)[0]
		p := byRegion[region]
		p.pending += len(discovery.Cursor.Queue)
		p.cycle = max(p.cycle, discovery.Cycle)
		p.refreshing = p.refreshing || !discovery.Cursor.Complete
		for _, entry := range discovery.Cursor.Entries {
			if entry.Info != nil && entry.Info.IsDir() {
				p.directories++
			} else {
				p.files++
			}
		}
		byRegion[region] = p
	}
	if len(byRegion) == 0 {
		return
	}
	view.graph.Sources = append([]knowledgeSource(nil), view.graph.Sources...)
	for i := range view.graph.Sources {
		source := &view.graph.Sources[i]
		p, ok := byRegion[source.Region]
		if !ok || source.Coverage == nil {
			continue
		}
		coverage := *source.Coverage
		coverage.RefreshProgress = p.refreshing
		coverage.RefreshFiles = p.files
		coverage.RefreshDirectories = p.directories
		coverage.Pending = p.pending
		coverage.Cycle = p.cycle
		source.Coverage = &coverage
	}
}

func (c *knowledgeScanCache) fail(cause ...error) {
	if c != nil && c.err == nil {
		c.err = fmt.Errorf("资料扫描期间发生读取变化；保留当前星图，稍后自动重试")
		if len(cause) > 0 && cause[0] != nil {
			c.err = fmt.Errorf("%v: %w", c.err, cause[0])
		}
	}
}

// Metadata traversal still occurs, so edits made outside Aide can be noticed.
// Content is reused only while size, nanosecond mtime and mode remain equal.
// An external writer preserving all three cannot be detected by this cache.
func (c *knowledgeScanCache) material(root *os.Root, location, p string, info os.FileInfo, wantCode bool) (string, string, error) {
	if c == nil {
		text := knowledgeText(root, p)
		if !wantCode {
			return text, "", nil
		}
		code, err := codeText(root, p)
		return text, code, err
	}
	key := location + "\x00" + p
	stamp := knowledgeStamp(info)
	current, err := root.Lstat(p)
	if err != nil || !current.Mode().IsRegular() || knowledgeStamp(current) != stamp {
		c.fail(err)
		return "", "", c.err
	}
	if failed, ok := c.failedMaterial[key]; ok && failed.stamp == stamp && (!failed.codeOnly || wantCode) {
		c.fail(failed.err)
		return "", "", failed.err
	}
	if fresh, ok := c.files[key]; ok && fresh.stamp == stamp && (!wantCode || fresh.codeReady) {
		if !wantCode {
			return fresh.text, "", nil
		}
		return fresh.text, fresh.code, nil
	}
	if old, ok := c.previous[key]; ok && old.stamp == stamp && (!wantCode || old.codeReady) {
		if !wantCode {
			old.code, old.codeReady = "", false
		}
		old = c.keepMaterial(key, old)
		return old.text, old.code, nil
	}
	memo := knowledgeFileMemo{stamp: stamp}
	// A later alias may need code after an earlier alias only needed text.
	// Reuse its verified text while adding the missing code material.
	if fresh, ok := c.files[key]; ok && fresh.stamp == stamp {
		memo.text = fresh.text
		memo.outline = fresh.outline
	} else if old, ok := c.previous[key]; ok && old.stamp == stamp {
		memo.text = old.text
		memo.outline = old.outline
	} else {
		reader := c.readText
		if reader == nil {
			reader = knowledgeReadText
		}
		memo.text, err = reader(root, p)
		if err == nil {
			memo.outline = knowledgeReadOutline(root, p)
		}
	}
	codeFailure := false
	if err == nil && wantCode {
		memo.code, err = codeText(root, p)
		memo.codeReady = err == nil
		codeFailure = err != nil
	}
	if err != nil {
		if c.failedMaterial == nil {
			c.failedMaterial = make(map[string]knowledgeMaterialFailure)
		}
		c.failedMaterial[key] = knowledgeMaterialFailure{stamp: stamp, err: err, codeOnly: codeFailure}
		c.fail(err)
		return "", "", err
	}
	current, err = root.Lstat(p)
	if err != nil || !current.Mode().IsRegular() || knowledgeStamp(current) != stamp {
		c.fail(err)
		return "", "", c.err
	}
	memo = c.keepMaterial(key, memo)
	return memo.text, memo.code, nil
}

// Cross-file name resolution is rebuilt whenever a source input changes. When
// all admitted source inputs and the base edge budget are identical, reuse the
// complete code expansion; unchanged polls do not launch parser subprocesses.
func (c *knowledgeScanCache) expandCode(ctx context.Context, g *knowledgeGraph, files []knowledgeCodeFile, service string) {
	if c == nil {
		expandKnowledgeCode(ctx, g, files)
		if service == "go-types" {
			enrichKnowledgeGoTypes(ctx, g, files)
		}
		return
	}
	inputs := []string{g.Workspace, service, fmt.Sprint(len(g.Edges))}
	for _, f := range files {
		inputs = append(inputs, f.ID, f.Node.Root, f.Node.Source, f.Node.Path, f.Node.Origin, f.Module, hash([]byte(f.Text)))
	}
	raw, _ := json.Marshal(inputs)
	key := hash(raw)
	if memo := c.code; memo != nil && memo.key == key {
		for i, n := range g.Nodes {
			if cached, ok := memo.files[n.ID]; ok {
				g.Nodes[i].Language, g.Nodes[i].ContentHash = cached.Language, cached.ContentHash
			}
		}
		g.Nodes = append(g.Nodes, memo.nodes...)
		g.Edges = append(g.Edges, memo.edges...)
		g.Warnings = append(g.Warnings, memo.warnings...)
		g.Code, g.Truncated = memo.summary, g.Truncated || memo.truncated
		return
	}
	nodeCount, edgeCount, warningCount := len(g.Nodes), len(g.Edges), len(g.Warnings)
	beforeTruncated := g.Truncated
	g.Truncated = false
	expandKnowledgeCode(ctx, g, files)
	if service == "go-types" {
		enrichKnowledgeGoTypes(ctx, g, files)
	}
	codeTruncated := g.Truncated
	g.Truncated = beforeTruncated || codeTruncated
	for i := nodeCount; i < len(g.Nodes); i++ {
		g.Nodes[i].Modified = "" // File touch alone is not a new AST declaration.
	}
	if ctx.Err() != nil {
		return
	}
	for _, diagnostic := range g.Code.Diagnostics {
		if strings.Contains(diagnostic, "Go类型服务失败") || strings.Contains(diagnostic, "Go类型服务超时") || strings.Contains(diagnostic, "解析器") || strings.Contains(diagnostic, "代码分析等待超时") || strings.Contains(diagnostic, "代码分析超时") {
			c.code = nil // Transient parser failures must be retried.
			return
		}
	}
	memo := &knowledgeCodeMemo{key: key, nodes: append([]knowledgeNode(nil), g.Nodes[nodeCount:]...), edges: append([]knowledgeEdge(nil), g.Edges[edgeCount:]...), files: map[string]knowledgeNode{}, warnings: append([]string(nil), g.Warnings[warningCount:]...), summary: g.Code, truncated: codeTruncated}
	for _, n := range g.Nodes[:nodeCount] {
		if n.ContentHash != "" {
			memo.files[n.ID] = n
		}
	}
	c.code = memo
}

func knowledgeEdgeKey(edge knowledgeEdge) string {
	raw, _ := json.Marshal(edge)
	return string(raw)
}

// Encode each edge once. Marshaling both sides of every sort comparison
// otherwise dominates publishing a dense map and recording its history.
func sortKnowledgeEdges(input []knowledgeEdge) ([]knowledgeEdge, map[string]knowledgeEdge) {
	keys := make([]string, 0, len(input))
	edges := make(map[string]knowledgeEdge, len(input))
	for _, edge := range input {
		key := knowledgeEdgeKey(edge)
		if _, ok := edges[key]; !ok {
			edges[key] = edge
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for i, key := range keys {
		input[i] = edges[key]
	}
	return input[:len(keys)], edges
}

func knowledgeGraphRevision(g *knowledgeGraph) knowledgeRevision {
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID })
	unique, edges := sortKnowledgeEdges(g.Edges)
	g.Edges = unique
	rev := knowledgeRevision{nodes: make(map[string]string, len(g.Nodes)), edges: edges}
	for _, node := range g.Nodes {
		raw, _ := json.Marshal(node)
		rev.nodes[node.ID] = hash(raw)
	}
	raw, _ := json.Marshal(g)
	rev.id = "K" + hash(raw)[:24]
	return rev
}

func knowledgeDelta(view *knowledgeUpdateView, cursor string) knowledgeUpdateResponse {
	g := view.graph
	out := knowledgeUpdateResponse{Workspace: g.Workspace, Revision: view.revision, Nodes: []knowledgeNode{}, RemovedNodes: []string{}, Edges: []knowledgeEdge{}, RemovedEdges: []knowledgeEdge{}, Warnings: append([]string(nil), g.Warnings...), Truncated: g.Truncated, Code: g.Code, Sources: g.Sources}
	var baseline *knowledgeRevision
	for i := range view.history {
		if cursor != "" && view.history[i].id == cursor {
			baseline = &view.history[i]
			break
		}
	}
	if baseline == nil {
		out.Reset, out.Nodes, out.Edges = true, g.Nodes, g.Edges
		return out
	}
	latest := view.history[len(view.history)-1]
	for _, node := range g.Nodes {
		if latest.nodes[node.ID] != baseline.nodes[node.ID] {
			out.Nodes = append(out.Nodes, node)
		}
	}
	for id := range baseline.nodes {
		if _, ok := latest.nodes[id]; !ok {
			out.RemovedNodes = append(out.RemovedNodes, id)
		}
	}
	for _, edge := range g.Edges {
		if _, ok := baseline.edges[knowledgeEdgeKey(edge)]; !ok {
			out.Edges = append(out.Edges, edge)
		}
	}
	for key, edge := range baseline.edges {
		if _, ok := latest.edges[key]; !ok {
			out.RemovedEdges = append(out.RemovedEdges, edge)
		}
	}
	sort.Strings(out.RemovedNodes)
	sort.Slice(out.RemovedEdges, func(i, j int) bool {
		return knowledgeEdgeKey(out.RemovedEdges[i]) < knowledgeEdgeKey(out.RemovedEdges[j])
	})
	return out
}

func keepKnowledgeProvisional(state *knowledgeUpdateState, mode int, view *knowledgeUpdateView, graph knowledgeGraph, epoch uint64, workspace, policy string) {
	if view == nil || graph.Workspace == "" {
		return
	}
	prepareKnowledgeProvisional(view, graph, epoch)
	copy := *view
	copy.history = append([]knowledgeRevision(nil), view.history...)
	state.provisional[mode].Store(&knowledgePublishedView{workspace: workspace, epoch: epoch, policy: policy, view: copy})
}

func prepareKnowledgeProvisional(view *knowledgeUpdateView, graph knowledgeGraph, epoch uint64) {
	if view == nil || graph.Workspace == "" {
		return
	}
	graph.Truncated = true
	revision := knowledgeGraphRevision(&graph)
	revision.id = "K" + hash([]byte(fmt.Sprintf("%d:%s:%s", epoch, view.cacheScope, revision.id)))[:24]
	if view.revision != revision.id {
		view.history = append(view.history, revision)
		if len(view.history) > knowledgeRevisionLimit {
			view.history = append([]knowledgeRevision(nil), view.history[len(view.history)-knowledgeRevisionLimit:]...)
		}
	}
	view.graph, view.revision, view.provisional = graph, revision.id, true
}

func validKnowledgeView(p *knowledgePublishedView, workspace string, epoch uint64, policy string) bool {
	return p != nil && p.workspace == workspace && p.epoch == epoch && p.policy == policy
}

func (a *App) knowledgeUpdatesWorkspace() (string, uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return knowledgeID(a.wsID(), "scope", "", "."), a.wsRevision
}

func (a *App) knowledgeUpdatesIdentity() (string, uint64, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	workspace, epoch, _, binding := a.knowledgeUpdatesIdentityLocked()
	return workspace, epoch, binding
}

// The in-process epoch can repeat after restart. Bind both publications and
// client snapshots to the mounted roots and source grants as well. Use only
// in-memory configuration and sealed vault entries, without opening sources.
// The AI visibility policy remains separate from the manual catalogue.
func (a *App) knowledgeUpdatesIdentityLocked() (workspace string, epoch uint64, policy, binding string) {
	p, err := a.loadKnowledgeIndexPolicy()
	policy = knowledgeIndexRevision(p)
	if err != nil {
		policy += ":unreadable"
	}
	workspace, epoch = knowledgeID(a.wsID(), "scope", "", "."), a.wsRevision
	var work, ref string
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if a.reference != nil {
		ref = a.reference.Name()
	}
	mac := hmac.New(sha256.New, knowledgeTimeKey("starmap-cache-v1\x00"+a.token))
	write := func(fields ...any) {
		raw, _ := json.Marshal(fields)
		mac.Write(raw)
		zeroBytes(raw)
	}
	write(workspace, epoch, policy, work, ref, a.hostLocal, a.localMountConfig, a.wsConfig.Workspace, a.wsStartupUnavailableRoot.Load(), a.vault != nil && a.vault.Unlocked())
	sealed := func(id string) VaultEntry {
		if a.vault != nil {
			return a.vault.entries[id]
		}
		return VaultEntry{}
	}
	if a.wsConfig.Workspace.Mode == "ssh" {
		write(a.wsSecrets, sealed(VaultIDWSPassword), sealed(VaultIDWSKey), sealed(VaultIDWSPassphrase))
	}
	for _, source := range a.sourceRegistry.Sources {
		source.AIHiddenWorkspaces = nil
		write(source)
		if source.Enabled {
			write(a.sourceSecrets.Secrets[source.ID], sealed(sourceVaultID(source.ID)))
		}
	}
	return workspace, epoch, policy, fmt.Sprintf("%x", mac.Sum(nil))
}

func knowledgeManualCacheScope(binding string, code bool) string {
	return hash([]byte(fmt.Sprintf("manual:%t:%s", code, binding)))
}

// knowledgeBootstrapView builds a cheap session-only graph without walking
// workspace files or hydrating conversation histories. It gives the live map
// something useful to render while the first full catalogue scan is running.
func (a *App) knowledgeBootstrapView(code bool) *knowledgePublishedView {
	a.mu.Lock()
	scope := a.wsID()
	_, epoch, _, policy := a.knowledgeUpdatesIdentityLocked()
	nodes := make([]knowledgeNode, 0, min(len(a.sessions), 200))
	truncated := false
	keys := make([]string, 0, len(a.sessions))
	for id := range a.sessions {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		s := a.sessions[id]
		if s == nil || s.Deleted || s.Kind == "assistant" {
			continue
		}
		same := len(s.Runs) == 0
		for _, run := range s.Runs {
			if run != nil && run.WorkspaceID == scope {
				same = true
			}
		}
		if !same {
			continue
		}
		if len(nodes) >= 200 {
			truncated = true
			break
		}
		nodeID := fmt.Sprintf("S%d", s.Number)
		if s.Number == 0 {
			nodeID = "S" + knowledgeID(scope, "session", "", id)[1:]
		}
		name := strings.TrimSpace(s.Title)
		if name == "" {
			name = "未命名会话"
		}
		nodes = append(nodes, knowledgeNode{ID: nodeID, Name: name, Kind: "session", Region: "sessions", Session: id, Number: s.Number})
	}
	a.mu.Unlock()

	graph := knowledgeGraph{
		Workspace: knowledgeID(scope, "scope", "", "."),
		Nodes:     nodes,
		Edges:     []knowledgeEdge{},
		Warnings:  []string{"星图正在建立首次索引；当前先显示会话目录，工作区文件与引用来源仍在扫描。"},
		Truncated: true,
		Sources:   []knowledgeSource{{ID: "sessions", Name: "会话", Type: "session", Region: "sessions", State: "partial", Message: "快速目录已就绪；其余来源正在建立索引", NodeCount: len(nodes)}},
	}
	if truncated {
		graph.Sources[0].Message = "会话目录达到200条快速显示上限；其余来源正在建立索引"
	}
	currentWorkspace, currentEpoch, currentPolicy := a.knowledgeUpdatesIdentity()
	if currentWorkspace != graph.Workspace || currentEpoch != epoch || currentPolicy != policy {
		return nil
	}
	view := &knowledgeUpdateView{cacheScope: knowledgeManualCacheScope(policy, code)}
	prepareKnowledgeProvisional(view, graph, epoch)
	return &knowledgePublishedView{workspace: graph.Workspace, epoch: epoch, policy: policy, view: *view}
}

func (a *App) knowledgeEnsureBootstrapView(mode int) {
	state := &a.knowledgeUpdates
	workspace, epoch, policy := a.knowledgeUpdatesIdentity()
	if validKnowledgeView(state.published[mode].Load(), workspace, epoch, policy) || validKnowledgeView(state.provisional[mode].Load(), workspace, epoch, policy) {
		return
	}
	candidate := a.knowledgeBootstrapView(mode == 1)
	if candidate == nil || !validKnowledgeView(candidate, workspace, epoch, policy) {
		return
	}
	for {
		current := state.provisional[mode].Load()
		if validKnowledgeView(current, workspace, epoch, policy) {
			return
		}
		if state.provisional[mode].CompareAndSwap(current, candidate) {
			// A full scan may have completed while the cheap directory was being
			// copied. Do not leave a bootstrap view behind a newer complete one.
			if validKnowledgeView(state.published[mode].Load(), workspace, epoch, policy) {
				state.provisional[mode].CompareAndSwap(candidate, nil)
			}
			return
		}
	}
}

type knowledgeSyncFailure struct {
	status  int
	message string
}

func (e knowledgeSyncFailure) Error() string { return e.message }
func knowledgeSyncFail(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable
	if e, ok := err.(knowledgeSyncFailure); ok {
		status = e.status
	}
	fail(w, status, err)
}

func (a *App) knowledgeContextErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.bgCtx != nil {
		return a.bgCtx.Err()
	}
	return nil
}

// All public snapshots and searches share the update catalogue and scan gate.
// A returned view remains protected until release; published graphs are immutable.
func (a *App) knowledgeAcquireView(ctx context.Context, includeCode, force bool) (*knowledgeUpdateView, func(), error) {
	if a.bgCtx != nil && a.bgCtx.Err() != nil {
		return nil, nil, knowledgeSyncFailure{503, "工作台正在关闭，请稍后重新打开星图"}
	}
	state := &a.knowledgeUpdates
	state.once.Do(func() { state.gate = make(chan struct{}, 1) })
	select {
	case state.gate <- struct{}{}:

	case <-ctx.Done():
		return nil, nil, knowledgeSyncFailure{503, "资料更新扫描繁忙；保留当前星图，稍后重试"}
	}
	release := func() { <-state.gate }
	view, err := a.knowledgeAcquireViewLocked(ctx, includeCode, force)
	if err != nil {
		release()
		return nil, nil, err
	}
	return view, release, nil
}

// knowledgeAcquireViewLocked runs after the caller has acquired state.gate.
func (a *App) knowledgeAcquireViewLocked(ctx context.Context, includeCode, force bool) (*knowledgeUpdateView, error) {
	state := &a.knowledgeUpdates
	workspace, epoch, policy := a.knowledgeUpdatesIdentity()
	if state.workspace != workspace || state.epoch != epoch || state.policy != policy {
		state.workspace, state.epoch, state.policy, state.views = workspace, epoch, policy, [2]*knowledgeUpdateView{}
		for i := range state.published {
			state.published[i].Store(nil)
			if provisional := state.provisional[i].Load(); !validKnowledgeView(provisional, workspace, epoch, policy) {
				state.provisional[i].Store(nil)
			}
		}
	}
	mode := 0
	if includeCode {
		mode = 1
	}
	view := state.views[mode]
	if view == nil {
		view = &knowledgeUpdateView{cacheScope: knowledgeManualCacheScope(policy, includeCode)}
		state.views[mode] = view
	}
	interval := knowledgeUpdateInterval
	if knowledgeGraphScanning(view.graph) {
		interval = knowledgeProgressiveInterval
	}
	if force || view.checked.IsZero() || time.Since(view.checked) >= interval {
		cache := newKnowledgeScanCache(view.cache)
		cache.finishCycle = state.continuing[mode] != nil
		prior := view.graph
		cache.priorGraph = &prior
		scanCtx := ctx
		if cache.finishCycle {
			scanCtx = context.WithValue(ctx, knowledgeContinuationContext{}, true)
		}
		g := a.knowledgeSnapshotModeCached(scanCtx, mode == 1, cache)
		view.checked = time.Now() // Also throttle failed/cancelled attempts.
		if a.knowledgeContextErr(ctx) != nil || cache.err != nil {
			// Keep the discovery cursor/cache produced before cancellation. A
			// subsequent request resumes from this batch instead of repeatedly
			// rescanning the same prefix of a large workspace.
			view.cache = cache
			view.failed = true
			if view.revision == "" || view.provisional {
				keepKnowledgeProvisional(state, mode, view, g, epoch, workspace, policy)
			}
			return nil, knowledgeSyncFailure{503, "资料更新扫描未完成；保留当前星图，稍后自动重试"}
		}
		currentWorkspace, currentEpoch, currentPolicy := a.knowledgeUpdatesIdentity()
		if workspace != g.Workspace || currentWorkspace != workspace || currentEpoch != epoch || currentPolicy != policy {
			state.workspace, state.views = "", [2]*knowledgeUpdateView{}
			for i := range state.published {
				state.published[i].Store(nil)
				if provisional := state.provisional[i].Load(); !validKnowledgeView(provisional, currentWorkspace, currentEpoch, currentPolicy) {
					state.provisional[i].Store(nil)
				}
			}
			return nil, knowledgeSyncFailure{409, "工作区已切换，请重新同步星图"}
		}
		if err := a.knowledgeLocalCommit(ctx, cache, epoch); err != nil {
			g.Warnings = append(g.Warnings, "本地索引检查点未保存："+err.Error())
		}
		if err := a.recordKnowledgeTime(g, mode == 1, epoch); err != nil {
			g.Warnings = append(g.Warnings, "知识历史未保存："+err.Error())
		}
		revision := knowledgeGraphRevision(&g)
		revision.id = "K" + hash([]byte(fmt.Sprintf("%d:%s:%s", epoch, view.cacheScope, revision.id)))[:24]
		if view.revision != revision.id {
			view.history = append(view.history, revision)
			if len(view.history) > knowledgeRevisionLimit {
				view.history = append([]knowledgeRevision(nil), view.history[len(view.history)-knowledgeRevisionLimit:]...)
			}
		}
		cache.previous = nil // Retained material is merged into files below for failed sources.
		cache.priorGraph = nil
		view.graph, view.revision, view.cache, view.failed, view.provisional = g, revision.id, cache, false, false
		state.provisional[mode].Store(nil)
	}
	if view.failed || view.revision == "" {
		return nil, knowledgeSyncFailure{503, "资料更新扫描未完成；保留当前星图，稍后自动重试"}
	}
	currentWorkspace, currentEpoch, currentPolicy := a.knowledgeUpdatesIdentity()
	if a.knowledgeContextErr(ctx) != nil || currentWorkspace != workspace || currentEpoch != epoch || currentPolicy != policy {
		return nil, knowledgeSyncFailure{409, "工作区已切换或请求已取消，请重新同步星图"}
	}
	publishedView := *view
	publishedView.history = append([]knowledgeRevision(nil), view.history...)
	state.published[mode].Store(&knowledgePublishedView{workspace: workspace, epoch: epoch, policy: policy, view: publishedView})
	return view, nil
}

// knowledgeAcquireUpdatesView avoids making the UI wait behind a potentially
// expensive scan. Only this delta endpoint may use the last complete graph.
func (a *App) knowledgeAcquireUpdatesView(ctx context.Context, includeCode bool) (*knowledgeUpdateView, func(), bool, error) {
	return a.knowledgeAcquireLiveView(ctx, includeCode, false)
}

func (a *App) knowledgeAcquireLiveView(ctx context.Context, includeCode, preview bool) (*knowledgeUpdateView, func(), bool, error) {
	if a.bgCtx != nil && a.bgCtx.Err() != nil {
		return nil, nil, false, knowledgeSyncFailure{503, "工作台正在关闭，请稍后重新打开星图"}
	}
	state := &a.knowledgeUpdates
	state.once.Do(func() { state.gate = make(chan struct{}, 1) })
	mode := 0
	if includeCode {
		mode = 1
	}
	a.knowledgeEnsureBootstrapView(mode)
	// An interactive map opts in to a fast first paint. Returning stale here
	// queues the same finite background worker as an occupied scan gate.
	if preview && a.bgCtx != nil {
		workspace, epoch, policy := a.knowledgeUpdatesIdentity()
		if !validKnowledgeView(state.published[mode].Load(), workspace, epoch, policy) {
			if p := state.provisional[mode].Load(); validKnowledgeView(p, workspace, epoch, policy) {
				view := p.view
				return &view, func() {}, true, nil
			}
		}
	}
	select {
	case state.gate <- struct{}{}:
		view, err := a.knowledgeAcquireViewLocked(ctx, includeCode, false)
		if err != nil {
			workspace, epoch, policy := a.knowledgeUpdatesIdentity()
			published := state.published[mode].Load()
			var refresh *knowledgeScanCache
			if candidate := state.views[mode]; candidate != nil && state.workspace == workspace && state.epoch == epoch && state.policy == policy {
				refresh = candidate.cache
			}
			if validKnowledgeView(published, workspace, epoch, policy) {
				fallback := published.view
				overlayKnowledgeRefreshProgress(&fallback, refresh)
				<-state.gate
				return &fallback, func() {}, true, nil
			}
			provisional := state.provisional[mode].Load()
			if validKnowledgeView(provisional, workspace, epoch, policy) {
				fallback := provisional.view
				overlayKnowledgeRefreshProgress(&fallback, refresh)
				<-state.gate
				return &fallback, func() {}, true, nil
			}
			<-state.gate
			return nil, nil, false, err
		}
		return view, func() { <-state.gate }, false, nil
	default:
		workspace, epoch, policy := a.knowledgeUpdatesIdentity()
		published := state.published[mode].Load()
		if validKnowledgeView(published, workspace, epoch, policy) {
			view := published.view
			return &view, func() {}, true, nil
		}
		provisional := state.provisional[mode].Load()
		if validKnowledgeView(provisional, workspace, epoch, policy) {
			view := provisional.view
			return &view, func() {}, true, nil
		}
		return nil, nil, false, knowledgeSyncFailure{503, "资料更新扫描繁忙；尚无可用的完整快照，请稍后重试"}
	}
}
func (a *App) knowledgeCurrentGraph(ctx context.Context, includeCode bool) (knowledgeGraph, error) {
	view, release, err := a.knowledgeAcquireView(ctx, includeCode, true)
	if err != nil {
		return knowledgeGraph{}, err
	}
	defer release()
	return view.graph, nil
}
func (a *App) knowledgeMapUpdates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cursor := r.URL.Query().Get("cursor")
	if len(cursor) > 128 {
		fail(w, http.StatusBadRequest, fmt.Errorf("星图版本编号无效"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	q := r.URL.Query()
	code, aiScope := q.Get("code") == "1", q.Get("scope") == "ai"
	publishedOnly := aiScope && q.Get("published") == "1"
	var view *knowledgeUpdateView
	var scanning, stale bool
	var publication *knowledgePublishedView
	unlock := func() {}
	if publishedOnly {
		var err error
		publication, scanning, err = a.knowledgeBackdropView(q.Get("workspace"), code, q.Get("warm") == "1", q.Get("refresh") == "1")
		if err != nil {
			knowledgeSyncFail(w, err)
			return
		}
		if publication == nil {
			jsonOut(w, http.StatusAccepted, map[string]any{"workspace": q.Get("workspace"), "scope": "ai", "scanning": true})
			return
		}
		view = &publication.view
	} else {
		var release func()
		var err error
		preview := !aiScope && q.Get("background") == "1" && q.Get("preview") == "1"
		view, release, stale, err = a.knowledgeAcquireLiveView(ctx, code, preview)
		if err != nil {
			if q.Get("background") == "1" {
				a.knowledgeContinueFailed(code)
			}
			knowledgeSyncFail(w, err)
			return
		}
		var released sync.Once
		unlock = func() { released.Do(release) }
		defer unlock()
		if q.Get("background") == "1" && stale {
			a.knowledgeContinueFailed(code)
		}
		// Existing live-map clients can finish the current catalogue in
		// the server. Snapshot/search callers keep their request lifecycle.
		if q.Get("background") == "1" && !stale && knowledgeGraphScanning(view.graph) {
			a.knowledgeContinueLocked(code)
		}
	}
	var aiView knowledgeUpdateView
	if aiScope {
		aiView = *view
		policyBefore := a.knowledgeAIVisibilityRevision()
		aiView.graph = a.knowledgeForAI(view.graph)
		if policyBefore != a.knowledgeAIVisibilityRevision() {
			fail(w, 409, fmt.Errorf("来源可见性已变化，请重新读取"))
			return
		}
		revision := knowledgeGraphRevision(&aiView.graph)
		revision.id = "A" + hash([]byte(view.revision + policyBefore + revision.id))[:24]
		aiView.revision = revision.id
		// A changed AI policy forces a full reset. Never delta against a human
		// history containing revoked nodes, and never mutate the shared view.
		aiView.history = []knowledgeRevision{revision}
		view = &aiView
	}
	if publication != nil {
		workspace, epoch, policy := a.knowledgeUpdatesIdentity()
		if publication.workspace != workspace || publication.epoch != epoch || publication.policy != policy {
			fail(w, 409, fmt.Errorf("工作区已切换，请重新同步星图"))
			return
		}
	}
	response := knowledgeDelta(view, cursor)
	response.Scanning = scanning || view.provisional
	response.Provisional = view.provisional
	if aiScope {
		response.Scope = "ai"
	} else {
		response.CacheScope = view.cacheScope
	}
	// Published graph data is immutable. A slow/frozen client must not hold
	// the scan gate while JSON encoding or socket writes wait for its reader.
	unlock()
	response.Stale = stale
	if stale {
		if response.Provisional {
			response.Warnings = append(response.Warnings, "首次索引尚未完成，当前展示已发现内容；后台继续扫描")
		} else {
			response.Warnings = append(response.Warnings, "当前展示上次完整索引；新扫描进行中，完成后会自动追平")
		}
	}
	jsonOut(w, http.StatusOK, response)
}

// knowledgeMapIdentity lets a client select a workspace- and policy-specific
// local snapshot before requesting the (potentially expensive) graph scan.
// It intentionally does not acquire a view or start a scan.
func (a *App) knowledgeMapIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a.mu.Lock()
	workspace, epoch, policy, binding := a.knowledgeUpdatesIdentityLocked()
	a.mu.Unlock()
	code, aiScope := r.URL.Query().Get("code") == "1", r.URL.Query().Get("scope") == "ai"
	response := map[string]any{
		"workspace": workspace,
		"epoch":     fmt.Sprint(epoch),
		"policy":    policy,
		"code":      code,
		"scope":     map[bool]string{true: "ai", false: "manual"}[aiScope],
	}
	if aiScope {
		response["policy"] = policy + ":" + a.knowledgeAIVisibilityRevision()
	} else {
		response["cacheScope"] = knowledgeManualCacheScope(binding, code)
	}
	jsonOut(w, http.StatusOK, response)
}
