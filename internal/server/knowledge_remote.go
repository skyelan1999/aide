package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ===== 远端区域缓存、追加与裁剪（自 knowledge_sources.go 拆出，内容与顺序不变）=====

func (a *App) knowledgeRemoteCached(ctx context.Context, ar knowledgeArea, code bool, fileLimit, dirLimit int) knowledgeRemoteResult {
	state := &a.knowledgeUpdates
	a.mu.Lock()
	policy, policyErr := a.loadKnowledgeIndexPolicy()
	a.mu.Unlock()
	if policyErr != nil {
		return knowledgeRemoteResult{state: "unavailable", message: "索引规则读取失败，保留上次星图", truncated: true}
	}
	policyID := knowledgeIndexRevision(policy)
	progressive := ar.kind == "ssh" || ar.kind == "workspace-sftp" || ar.kind == "sftp" || ar.kind == "ftp" || ar.kind == "ftps"
	key := ar.scope + "\x00" + ar.region() + "\x00" + fmt.Sprint(code)
	for {
		state.remoteMu.Lock()
		if state.remote == nil {
			state.remote = map[string]*knowledgeRemoteMemo{}
		}
		memo := state.remote[key]
		if memo != nil && memo.origin == ar.origin && memo.policy == policyID && memo.fileLimit == fileLimit && memo.dirLimit == dirLimit {
			if memo.pending != nil {
				pending := memo.pending
				state.remoteMu.Unlock()
				select {
				case <-pending:
					continue
				case <-ctx.Done():
					return knowledgeRemoteResult{state: "unavailable", message: "来源扫描等待超时，稍后自动重试", truncated: true}
				}
			}
			interval := knowledgeRemoteInterval
			if knowledgeFinishingCycle(ctx) && progressive && memo.result.coverage != nil && memo.result.coverage.Pending == 0 && memo.result.coverage.MaterialPending == 0 {
				result := memo.result
				state.remoteMu.Unlock()
				return result
			}
			if progressive && memo.result.state != "unavailable" && memo.result.coverage != nil && memo.result.coverage.Pending > 0 {
				interval = knowledgeProgressiveInterval
			}
			if time.Since(memo.checked) < interval {
				result := memo.result
				state.remoteMu.Unlock()
				return result
			}
		}
		var previous knowledgeRemoteResult
		var discovery *knowledgeRemoteDiscovery
		if memo != nil && memo.origin == ar.origin && memo.policy == policyID && memo.fileLimit == fileLimit && memo.dirLimit == dirLimit {
			previous = memo.result
			discovery = memo.discovery.clone()
		}
		memo = &knowledgeRemoteMemo{origin: ar.origin, policy: policyID, fileLimit: fileLimit, dirLimit: dirLimit, pending: make(chan struct{})}
		state.remote[key] = memo
		state.remoteMu.Unlock()
		var result knowledgeRemoteResult
		if progressive {
			checkpointWarning := ""
			if discovery == nil {
				var restoreErr error
				discovery, restoreErr = a.knowledgeCursorCheckpoint(ar, policyID, code, fileLimit, dirLimit, nil)
				if restoreErr != nil {
					checkpointWarning = "索引检查点不可恢复，重新扫描"
				}
				if discovery == nil {
					discovery = newKnowledgeRemoteDiscovery()
				}
			}
			candidate := discovery.clone()
			var err error
			result, err = candidate.step(ctx, ar, policy, code, fileLimit, dirLimit, func(p string) ([]map[string]any, error) { return a.knowledgeAreaList(ctx, ar, p) }, func(p string, limit int64) ([]byte, error) { return a.knowledgeAreaRead(ctx, ar, p, limit) })
			if err == nil && a.knowledgeAreaCurrent(ar) {
				discovery = candidate
				if _, saveErr := a.knowledgeCursorCheckpoint(ar, policyID, code, fileLimit, dirLimit, discovery); saveErr != nil {
					checkpointWarning = "索引检查点未保存；本次结果仅保留在内存"
				}
			} else {
				result = discovery.snapshot(ar, policy, fileLimit, dirLimit)
				result.state = "unavailable"
				result.message = "来源扫描未完成，保留已发布节点并稍后重试"
				result.truncated = true
				result.coverage.TotalKnown = false
				result.coverage.Reasons = append(result.coverage.Reasons, "source-unavailable")
			}
			if checkpointWarning != "" {
				result.message = strings.TrimSpace(result.message + "；" + checkpointWarning)
			}
		} else {
			result = a.knowledgeRemoteScan(ctx, ar, code, fileLimit, dirLimit)
		}
		if !a.knowledgeAreaCurrent(ar) {
			result = knowledgeRemoteResult{state: "unavailable", message: "来源配置已变化，等待重新同步", truncated: true}
		}
		if !progressive && (result.state == "unavailable" || result.state == "partial") && len(previous.nodes) != 0 {
			seen := map[string]bool{}
			for _, n := range result.nodes {
				seen[n.ID] = true
			}
			for _, n := range previous.nodes {
				if !seen[n.ID] {
					result.nodes = append(result.nodes, n)
				}
			}
			edges := map[string]bool{}
			for _, e := range result.edges {
				edges[knowledgeEdgeKey(e)] = true
			}
			for _, e := range previous.edges {
				if !edges[knowledgeEdgeKey(e)] {
					result.edges = append(result.edges, e)
				}
			}
			codeSeen := map[string]bool{}
			for _, f := range result.code {
				codeSeen[f.ID] = true
			}
			for _, f := range previous.code {
				if !codeSeen[f.ID] {
					result.code = append(result.code, f)
				}
			}
			result = knowledgeRemoteTrim(result, fileLimit, dirLimit)
			result.truncated = true
			result.message += "；保留未核实的上次节点，正文读取仍需重新核实"
		}
		state.remoteMu.Lock()
		memo.checked, memo.result, memo.discovery = time.Now(), result, discovery
		close(memo.pending)
		memo.pending = nil
		state.remoteMu.Unlock()
		return result
	}
}

func (a *App) knowledgeAppendRemote(ctx context.Context, g *knowledgeGraph, areas []knowledgeArea, includeCode bool, codeFiles *[]knowledgeCodeFile, codeBytes, codeSkipped *int) {
	remote := []knowledgeArea{}
	allowed := map[string]string{}
	for _, ar := range areas {
		if ar.enabled && !ar.local() {
			remote = append(remote, ar)
			allowed[ar.scope+"\x00"+ar.region()] = ar.origin
		}
	}
	// Stop/removal/reconfiguration drops its old private cache immediately.
	state := &a.knowledgeUpdates
	state.remoteMu.Lock()
	for key, memo := range state.remote {
		keep := false
		for prefix, origin := range allowed {
			if strings.HasPrefix(key, prefix+"\x00") && memo.origin == origin {
				keep = true
				break
			}
		}
		if !keep {
			delete(state.remote, key)
		}
	}
	state.remoteMu.Unlock()
	if len(remote) == 0 {
		return
	}
	budget, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	results := make([]knowledgeRemoteResult, len(remote))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	fileLimit, dirLimit := knowledgeAreaQuotas(areas)
	a.mu.Lock()
	policy, policyErr := a.loadKnowledgeIndexPolicy()
	a.mu.Unlock()
	if policyErr == nil {
		active := 0
		for _, ar := range areas {
			if ar.enabled {
				active++
			}
		}
		if active > 0 {
			fileLimit = max(1, policy.FileBudget/active)
			dirLimit = max(1, policy.DirectoryBudget/active)
		}
	}
	for i, ar := range remote {
		wg.Add(1)
		go func(i int, ar knowledgeArea) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-budget.Done():
				results[i] = knowledgeRemoteResult{state: "unavailable", message: "本轮远端扫描预算已用完，稍后自动重试", truncated: true}
				return
			}
			child, stop := context.WithTimeout(budget, knowledgeRemoteTimeout)
			defer stop()
			results[i] = a.knowledgeRemoteCached(child, ar, includeCode, fileLimit, dirLimit)
		}(i, ar)
	}
	wg.Wait()
	for i, result := range results {
		ar := remote[i]
		if !a.knowledgeAreaCurrent(ar) {
			result = knowledgeRemoteResult{state: "unavailable", message: "来源已改配或停用，等待重新同步", truncated: true}
		}
		g.Nodes, g.Edges = append(g.Nodes, result.nodes...), append(g.Edges, result.edges...)
		knowledgeSetSource(g, ar, result.state, result.message, len(result.nodes))
		for j := range g.Sources {
			if g.Sources[j].Region == ar.region() {
				g.Sources[j].Coverage = result.coverage
				break
			}
		}
		g.Truncated = g.Truncated || result.truncated
		if result.message != "" {
			g.Warnings = append(g.Warnings, ar.name+"："+result.message)
		}
		for _, f := range result.code {
			if len(*codeFiles) >= 80 || *codeBytes+len(f.Text) > 4*1024*1024 {
				*codeSkipped++
				g.Truncated = true
				continue
			}
			*codeBytes += len(f.Text)
			*codeFiles = append(*codeFiles, f)
		}
	}
}

func knowledgeTextBytes(b []byte) string {
	if len(b) > 8192 {
		b = b[:8192]
	}
	for trimmed := 0; trimmed < 3 && len(b) > 0 && !utf8.Valid(b); trimmed++ {
		b = b[:len(b)-1]
	}
	if !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return ""
	}
	return string(b)
}
func knowledgeTextFormat(ext string) bool {
	return strings.Contains("|.md|.txt|.go|.py|.js|.ts|.tsx|.jsx|.html|.css|.json|.csv|.yaml|.yml|.xml|.svg|.sh|.toml|.rst|", "|"+ext+"|")
}

func knowledgeAreaQuotas(areas []knowledgeArea) (int, int) {
	active := 0
	for _, ar := range areas {
		if ar.enabled {
			active++
		}
	}
	if active == 0 {
		return 0, 0
	}
	return 800 / active, 200 / active
}

func knowledgeRemoteTrim(r knowledgeRemoteResult, fileLimit, dirLimit int) knowledgeRemoteResult {
	kept := map[string]bool{}
	nodes := []knowledgeNode{}
	files, dirs := 0, 0
	for _, n := range r.nodes {
		if n.Kind == "directory" {
			if dirs >= dirLimit {
				continue
			}
			dirs++
		} else {
			if files >= fileLimit {
				continue
			}
			files++
		}
		kept[n.ID] = true
		nodes = append(nodes, n)
	}
	r.nodes = nodes
	// A partial scan may combine new directories with cached children. Remove
	// children whose ancestor was excluded by the directory budget.
	parents := map[string]string{}
	for _, e := range r.edges {
		if e.Kind == "contains" {
			parents[e.To] = e.From
		}
	}
	for changed := true; changed; {
		changed = false
		for id, parent := range parents {
			if kept[id] && !kept[parent] {
				delete(kept, id)
				changed = true
			}
		}
	}
	connected := []knowledgeNode{}
	for _, n := range r.nodes {
		if kept[n.ID] {
			connected = append(connected, n)
		}
	}
	r.nodes = connected
	edges := []knowledgeEdge{}
	for _, e := range r.edges {
		if kept[e.From] && kept[e.To] {
			edges = append(edges, e)
		}
	}
	r.edges = edges
	code := []knowledgeCodeFile{}
	for _, f := range r.code {
		if kept[f.ID] {
			code = append(code, f)
		}
	}
	r.code = code
	return r
}

// ── knowledge_remote_progressive.go ──
type knowledgeRemoteCursor struct {
	Path   string
	Offset int
	Stamp  string
	Depth  int
}
type knowledgeRemoteDiscovery struct {
	Queue       []knowledgeRemoteCursor
	Visited     map[string]bool
	Current     map[string]knowledgeNode
	Published   map[string]knowledgeNode
	Code        map[string]knowledgeCodeFile
	CurrentCode map[string]knowledgeCodeFile
	Reasons     map[string]bool
	Cycle       int
	Complete    bool
}

func newKnowledgeRemoteDiscovery() *knowledgeRemoteDiscovery {
	return &knowledgeRemoteDiscovery{Queue: []knowledgeRemoteCursor{{Path: "."}}, Visited: map[string]bool{}, Current: map[string]knowledgeNode{}, Published: map[string]knowledgeNode{}, Code: map[string]knowledgeCodeFile{}, CurrentCode: map[string]knowledgeCodeFile{}, Reasons: map[string]bool{}, Cycle: 1}
}
func (d *knowledgeRemoteDiscovery) clone() *knowledgeRemoteDiscovery {
	if d == nil {
		return nil
	}
	c := *d
	c.Queue = append([]knowledgeRemoteCursor(nil), d.Queue...)
	c.Visited = map[string]bool{}
	for k, v := range d.Visited {
		c.Visited[k] = v
	}
	c.Reasons = map[string]bool{}
	for k, v := range d.Reasons {
		c.Reasons[k] = v
	}
	c.Current = map[string]knowledgeNode{}
	for k, v := range d.Current {
		c.Current[k] = v
	}
	c.Published = map[string]knowledgeNode{}
	for k, v := range d.Published {
		c.Published[k] = v
	}
	c.Code = map[string]knowledgeCodeFile{}
	for k, v := range d.Code {
		c.Code[k] = v
	}
	c.CurrentCode = map[string]knowledgeCodeFile{}
	for k, v := range d.CurrentCode {
		c.CurrentCode[k] = v
	}
	return &c
}

// The caller runs this on a clone and commits only a successful, still-current
// source observation. No open handles or credentials are retained by the cursor.
func (d *knowledgeRemoteDiscovery) step(ctx context.Context, ar knowledgeArea, policy knowledgeIndexPolicy, includeCode bool, fileQuota, dirQuota int, list func(string) ([]map[string]any, error), read func(string, int64) ([]byte, error)) (knowledgeRemoteResult, error) {
	if d.Complete {
		n := newKnowledgeRemoteDiscovery()
		n.Published = d.Published
		n.Code = d.Code
		n.Cycle = d.Cycle + 1
		*d = *n
	}
	// SFTP text reads are sequential. Keep each batch short enough for the
	// existing four-second source deadline even with large configured budgets.
	fileQuota = min(32, max(1, fileQuota))
	dirQuota = max(1, dirQuota)
	capEntries := min(50000, max(1000, 4*(policy.FileBudget+policy.DirectoryBudget)))
	files, dirs, bytesRead := 0, 0, 0
	started := time.Now()
	// Yield between remote operations, preserving the cursor and publishing this batch.
	// The first operation still observes the existing source deadline.
	budgetAvailable := func() bool { return files == 0 && dirs == 0 || time.Since(started) < knowledgeBatchDuration }
	codeBytes := 0
	for _, f := range d.CurrentCode {
		codeBytes += len(f.Text)
	}
	scopes, priorities := policy.ScopePaths[ar.id()], policy.PriorityPaths[ar.id()]
	priority := func(p string) int {
		for i, v := range priorities {
			if p == v || strings.HasPrefix(v, p+"/") || strings.HasPrefix(p, v+"/") {
				return i
			}
		}
		return len(priorities)
	}
	for len(d.Queue) > 0 && files < fileQuota && dirs < dirQuota && budgetAvailable() {
		if err := ctx.Err(); err != nil {
			return knowledgeRemoteResult{}, err
		}
		cursor := d.Queue[0]
		if cursor.Depth > policy.DepthBudget {
			d.Reasons["depth-budget"] = true
			d.Queue = d.Queue[1:]
			continue
		}
		entries, err := list(cursor.Path)
		if err != nil {
			return knowledgeRemoteResult{}, err
		}
		dirs++
		// Sort before fingerprinting; changing remote enumeration order alone must
		// not restart a directory. Priority ordering is stable under this policy.
		sort.Slice(entries, func(i, j int) bool {
			pi, pj := path.Join(cursor.Path, fmt.Sprint(entries[i]["name"])), path.Join(cursor.Path, fmt.Sprint(entries[j]["name"]))
			if priority(pi) != priority(pj) {
				return priority(pi) < priority(pj)
			}
			return pi < pj
		})
		raw, _ := json.Marshal(entries)
		stamp := hash(raw)
		if cursor.Stamp != "" && cursor.Stamp != stamp {
			// Restart the candidate cycle when a resumed directory changes. Otherwise
			// removed entries already admitted in this cycle could survive completion.
			n := newKnowledgeRemoteDiscovery()
			n.Published = d.Published
			n.Code = d.Code
			n.Cycle = d.Cycle + 1
			*d = *n
			break
		}
		cursor.Stamp = stamp
		id := knowledgeID(ar.scope, ar.root, ar.source, cursor.Path)
		name := path.Base(cursor.Path)
		if cursor.Path == "." {
			name = ar.name
		}
		d.Current[cursor.Path] = ar.node(knowledgeNode{ID: id, Name: name, Path: cursor.Path, Kind: "directory", Region: ar.region(), Root: ar.root, Source: ar.source})
		d.Visited[cursor.Path] = true
		for cursor.Offset < len(entries) && files < fileQuota && (files == 0 || budgetAvailable()) {
			if err := ctx.Err(); err != nil {
				return knowledgeRemoteResult{}, err
			}
			e := entries[cursor.Offset]
			cursor.Offset++
			name, _ := e["name"].(string)
			rel := path.Join(cursor.Path, name)
			isDir, _ := e["dir"].(bool)
			symlink, _ := e["symlink"].(bool)
			if name == "" || path.Base(name) != name || knowledgeSkip(name) || symlink || !knowledgeSafePath(rel) || !knowledgeInScope(rel, scopes, isDir) {
				continue
			}
			if len(d.Current)+len(d.Queue) >= capEntries {
				d.Reasons["catalog-limit"] = true
				d.Queue = nil
				break
			}
			if isDir {
				if !d.Visited[rel] {
					d.Visited[rel] = true
					d.Queue = append(d.Queue, knowledgeRemoteCursor{Path: rel, Depth: cursor.Depth + 1})
				}
				continue
			}
			files++
			n := ar.node(knowledgeNode{ID: knowledgeID(ar.scope, ar.root, ar.source, rel), Name: name, Path: rel, Kind: "file", Region: ar.region(), Root: ar.root, Source: ar.source, Size: knowledgeEntrySize(e)})
			if v, ok := e["modified"].(string); ok {
				n.Modified = v
			}
			codeCandidate := includeCode && codeLanguage(rel) != "" && codeLanguage(rel) != "unsupported"
			wantCode := codeCandidate && n.Size <= 256*1024 && len(d.CurrentCode) < 80 && int64(codeBytes)+n.Size <= 4<<20
			if codeCandidate && !wantCode {
				d.Reasons["code-budget"] = true
			}
			limit := int64(64 * 1024)
			if wantCode {
				limit = 256 * 1024
			}
			limit = min(limit, int64(1024*1024-bytesRead))
			if knowledgeTextFormat(n.Format) || wantCode || rel == "go.mod" {
				if n.Size <= limit && limit > 0 {
					b, err := read(rel, limit)
					if err != nil {
						return knowledgeRemoteResult{}, err
					}
					bytesRead += len(b)
					n.Format = documentNodeBytesExtension(n, b)
					n.Text = knowledgeTextBytes(b)
					if wantCode && utf8.Valid(b) && !bytes.ContainsRune(b, 0) {
						if codeBytes+len(b) <= 4<<20 && len(b) <= 256*1024 {
							d.CurrentCode[rel] = knowledgeCodeFile{ID: n.ID, Node: n, Text: string(b)}
							codeBytes += len(b)
						} else {
							d.Reasons["code-budget"] = true
						}
					}
				} else {
					d.Reasons["text-budget"] = true
				}
			}
			d.Current[rel] = n
		}
		if len(d.Queue) == 0 {
			break
		}
		if cursor.Offset < len(entries) {
			d.Queue[0] = cursor
			break
		}
		d.Queue = d.Queue[1:]
	}
	d.Complete = len(d.Queue) == 0
	// Text/code limits do not hide directory entries. A complete enumeration
	// can remove missing metadata even when content coverage remains partial.
	catalogueComplete := d.Complete
	for reason := range d.Reasons {
		if reason != "text-budget" && reason != "code-budget" {
			catalogueComplete = false
		}
	}
	if catalogueComplete {
		d.Published = map[string]knowledgeNode{}
		d.Code = map[string]knowledgeCodeFile{}
	}
	for p, n := range d.Current {
		d.Published[p] = n
		delete(d.Code, p)
	}
	for p, f := range d.CurrentCode {
		d.Code[p] = f
	}
	// Old generations share the same budget. Keep current-cycle observations
	// first, then deterministically retain old snippets within the remaining space.
	codePaths := make([]string, 0, len(d.Code))
	for p := range d.Code {
		codePaths = append(codePaths, p)
	}
	sort.Slice(codePaths, func(i, j int) bool {
		_, currentI := d.CurrentCode[codePaths[i]]
		_, currentJ := d.CurrentCode[codePaths[j]]
		if currentI != currentJ {
			return currentI
		}
		return codePaths[i] < codePaths[j]
	})
	kept, retainedBytes := 0, 0
	for _, p := range codePaths {
		f := d.Code[p]
		if kept >= 80 || retainedBytes+len(f.Text) > 4<<20 {
			delete(d.Code, p)
			d.Reasons["code-budget"] = true
			continue
		}
		kept++
		retainedBytes += len(f.Text)
	}
	// Bound retained generations as well as this cycle's catalogue. Retain the
	// current cycle first; old observations remain only in the remaining capacity.
	if len(d.Published) > capEntries {
		old := []string{}
		for p := range d.Published {
			if _, ok := d.Current[p]; !ok {
				old = append(old, p)
			}
		}
		sort.Strings(old)
		for _, p := range old {
			if len(d.Published) <= capEntries {
				break
			}
			delete(d.Published, p)
			delete(d.Code, p)
		}
		d.Reasons["catalog-limit"] = true
	}
	return d.snapshot(ar, policy, fileQuota, dirQuota), nil
}

// Project committed observations without source I/O. Used after a restored
// cursor's speculative scan fails; never publish the failed candidate's data.
func (d *knowledgeRemoteDiscovery) snapshot(ar knowledgeArea, policy knowledgeIndexPolicy, fileQuota, dirQuota int) knowledgeRemoteResult {
	fileQuota = min(32, max(1, fileQuota))
	dirQuota = max(1, dirQuota)
	capEntries := min(50000, max(1000, 4*(policy.FileBudget+policy.DirectoryBudget)))
	scopes := policy.ScopePaths[ar.id()]
	r := knowledgeRemoteResult{state: "ready"}
	c := &knowledgeCoverage{Progressive: true, Cycle: d.Cycle, Pending: len(d.Queue), CatalogLimit: capEntries, FileBudget: fileQuota, DirectoryBudget: dirQuota, DepthBudget: policy.DepthBudget, TextBytesPerFile: 8192, ScopePaths: append([]string(nil), scopes...), Reasons: []string{}, TotalKnown: d.Complete && len(d.Reasons) == 0}
	for reason := range d.Reasons {
		c.Reasons = append(c.Reasons, reason)
	}
	sort.Strings(c.Reasons)
	if !d.Complete || len(d.Reasons) > 0 {
		r.state = "partial"
		r.message = "远端分批索引中，未核实区域保留上一周期快照"
		r.truncated = true
	}
	paths := make([]string, 0, len(d.Published))
	for p := range d.Published {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	module := ""
	if n, ok := d.Published["go.mod"]; ok {
		for _, line := range strings.Split(n.Text, "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && f[0] == "module" {
				module = strings.Trim(f[1], "\"")
				break
			}
		}
	}
	for _, p := range paths {
		n := d.Published[p]
		r.nodes = append(r.nodes, n)
		if n.Kind == "file" {
			c.Files++
		} else {
			c.Directories++
		}
		if p != "." {
			if parent, ok := d.Published[path.Dir(p)]; ok {
				r.edges = append(r.edges, knowledgeEdge{From: parent.ID, To: n.ID, Kind: "contains"})
			}
		}
		if f, ok := d.Code[p]; ok {
			f.Module = module
			r.code = append(r.code, f)
		}
	}
	r.coverage = c
	return r
}

// ── knowledge_progressive.go ──
type knowledgeDiscoveryView struct {
	Cursor    *knowledgeDiscovery
	Published map[string]knowledgeDiscoveryEntry
	Cycle     int
	Material  knowledgeMaterialProgress
}

func (v *knowledgeDiscoveryView) clone() *knowledgeDiscoveryView {
	c := &knowledgeDiscoveryView{Cursor: v.Cursor.Clone(), Published: make(map[string]knowledgeDiscoveryEntry, len(v.Published)), Cycle: v.Cycle}
	c.Material = v.Material.clone()
	for p, e := range v.Published {
		c.Published[p] = e
	}
	return c
}

// Called under the existing scan gate. The new cache owns this candidate; a
// failed/cancelled scan never modifies the previously published generation.
func (c *knowledgeScanCache) discover(ctx context.Context, root *os.Root, ar knowledgeArea, p knowledgeIndexPolicy, files, dirs int) (*knowledgeDiscoveryView, knowledgeDiscoveryBatch, error) {
	if files < 1 {
		files = 1
	}
	if dirs < 1 {
		dirs = 1
	}
	key := knowledgeDiscoveryKey(ar)
	v := c.discovery[key]
	if v == nil {
		v = &knowledgeDiscoveryView{Cursor: newKnowledgeDiscovery(4 * (files + dirs)), Published: map[string]knowledgeDiscoveryEntry{}, Cycle: 1}
		c.discovery[key] = v
	}
	// A directory that outgrows its first catalogue should keep indexing on
	// subsequent snapshots. Grow the retained catalogue geometrically, bounded
	// by the same hard limit enforced by the durable local checkpoint format.
	// This keeps the first view responsive without making the first batch's
	// capacity look like a permanent source-size limit.
	if v.Cursor.Reasons["catalog_limit"] && v.Cursor.MaxEntries < knowledgeDiscoveryMaxEntries {
		next := max(v.Cursor.MaxEntries*2, v.Cursor.MaxEntries+4*(files+dirs))
		v.Cursor.MaxEntries = min(knowledgeDiscoveryMaxEntries, next)
	}
	// A budget increase should extend the catalog in place. Replacing the
	// cursor here would discard its directory offsets and rescan from the root.
	if limit := 4 * (files + dirs); limit > v.Cursor.MaxEntries {
		v.Cursor.MaxEntries = limit
	}
	v.prepareMaterial()
	if v.Cursor.Complete && v.materialPending() == 0 && !c.finishCycle {
		v.Cursor = newKnowledgeDiscovery(v.Cursor.MaxEntries)
		v.Cycle++
		v.prepareMaterial()
	}
	v.Cursor.ScopePaths = append([]string(nil), p.ScopePaths[ar.id()]...)
	b, err := v.Cursor.Step(ctx, root, files, dirs, p.DepthBudget, 4*(files+dirs), p.PriorityPaths[ar.id()])
	if err != nil {
		return v, b, err
	}
	if v.Cursor.Complete {
		v.Published = make(map[string]knowledgeDiscoveryEntry, len(v.Cursor.Entries))
	}
	for k, e := range v.Cursor.Entries {
		v.Published[k] = e
	}
	v.pruneMaterial()
	return v, b, nil
}
func (a *App) knowledgeProgressiveArea(ctx context.Context, g *knowledgeGraph, cache *knowledgeScanCache, root *os.Root, ar knowledgeArea, scope, module string, p knowledgeIndexPolicy, fileQuota, dirQuota int, includeCode bool, codeFiles *[]knowledgeCodeFile, codeBytes, codeSkipped *int) {
	originalError := cache.err
	readFailureMessage := ""
	var coverage *knowledgeCoverage
	defer func() {
		if originalError == nil && cache.err != nil && a.knowledgeContextErr(ctx) == nil {
			cause := cache.err
			cache.err = nil
			cache.localSourceFailure(g, ar, localReadUnavailableMessage(cause), coverage)
		}
	}()
	if err := a.knowledgeLocalResume(cache, ar, p, includeCode, fileQuota, dirQuota); err != nil {
		g.Warnings = append(g.Warnings, ar.name+"：本地索引检查点未恢复，重新扫描")
	}
	v, b, err := cache.discover(ctx, root, ar, p, fileQuota, dirQuota)
	if err != nil {
		cache.fail(err)
		return
	}
	coverage = &knowledgeCoverage{FileBudget: fileQuota, DirectoryBudget: dirQuota, DepthBudget: p.DepthBudget, TextBytesPerFile: 8192, Reasons: b.Reasons, ScopePaths: append([]string(nil), p.ScopePaths[ar.id()]...), Progressive: true, Pending: b.Pending, Cycle: v.Cycle, CatalogLimit: v.Cursor.MaxEntries}
	paths := make([]string, 0, len(v.Published))
	for k := range v.Published {
		paths = append(paths, k)
	}
	sort.Strings(paths)
	if err := a.knowledgeMaterialStep(ctx, cache, root, ar, v, fileQuota, dirQuota, includeCode, len(*codeFiles), *codeBytes); err != nil {
		cache.fail(err)
		if a.knowledgeContextErr(ctx) != nil {
			return
		}
	}
	first := len(g.Nodes)
	for _, rel := range paths {
		if ctx.Err() != nil {
			cache.fail()
			return
		}
		e, exists := v.Published[rel]
		if !exists {
			continue
		}
		info := e.Info
		nid := knowledgeID(scope, ar.root, ar.source, rel)
		node := knowledgeNode{ID: nid, Name: path.Base(rel), Kind: "file", Region: ar.region(), Root: ar.root, Source: ar.source, Path: rel, Size: info.Size(), Modified: info.ModTime().UTC().Format(time.RFC3339Nano)}
		if info.IsDir() {
			node.Kind = "directory"
			node.Size = 0
			coverage.Directories++
			if rel == "." {
				node.Name = ar.name
			}
		} else {
			coverage.Files++
			key := ar.location + "\x00" + rel
			memo, ready := cache.files[key]
			if !ready || memo.stamp != knowledgeStamp(info) {
				memo, ready = cache.previous[key]
			}
			ready = ready && memo.stamp == knowledgeStamp(info)
			wantCode := includeProgressiveCode(rel, info, len(*codeFiles), *codeBytes, includeCode) && ready && memo.codeReady
			if gap, failed := v.Material.Unavailable[rel]; failed && gap.Stamp == knowledgeStamp(info) {
				node.ReadState = "unavailable"
				coverage.ReadErrors++
				ready = false
				wantCode = false
				if readFailureMessage == "" {
					readFailureMessage = localReadFailureMessage(gap.Kind)
				}
			} else if !ready {
				node.ReadState = "pending"
				coverage.ReadPending++
				delete(v.Material.Validated, rel)
			}
			if ready {
				memo = cache.keepMaterial(key, memo)
				node.Text = memo.text
				node.Outline = memo.outline
				node.ContentHash = memo.outline.ContentHash
				if !wantCode {
					memo.code = ""
					memo.codeReady = false
				}
				cache.files[key] = memo
			}
			if wantCode {
				*codeBytes += len(memo.code)
				*codeFiles = append(*codeFiles, knowledgeCodeFile{ID: nid, Text: memo.code, Node: ar.node(node), Module: module})
			} else if includeCode && codeLanguage(rel) != "" {
				(*codeSkipped)++
				g.Truncated = true
			}
		}
		g.Nodes = append(g.Nodes, ar.node(node))
		if rel != "." {
			parent := path.Dir(rel)
			if _, ok := v.Published[parent]; ok {
				g.Edges = append(g.Edges, knowledgeEdge{From: knowledgeID(scope, ar.root, ar.source, parent), To: nid, Kind: "contains"})
			}
		}
	}
	coverage.MaterialPending = v.materialPending()
	coverage.DiscoveryBlocked = b.Pending > 0 && v.Cursor.MaxEntries >= knowledgeDiscoveryMaxEntries && v.Cursor.Reasons["catalog_limit"]
	cache.localCheckpoints = append(cache.localCheckpoints, knowledgeLocalCheckpoint{ar, knowledgeLocalDiscoveryRevision(p), includeCode, 0, 0, v})
	state, message := "ready", ""
	if !b.Complete || len(b.Reasons) > 0 || coverage.MaterialPending > 0 {
		state, message = "partial", "分批索引中，未扫描区域保持上一周期快照"
		g.Truncated = true
	}
	if coverage.ReadErrors > 0 {
		state = "partial"
		message = fmt.Sprintf("%d 个文件正文暂不可读取，已继续索引其他文件；%s", coverage.ReadErrors, readFailureMessage)
		coverage.Reasons = append(coverage.Reasons, "file-read-error")
		g.Truncated = true
		g.Warnings = append(g.Warnings, ar.name+"："+message)
	}
	if coverage.MaterialPending > 0 {
		coverage.Reasons = append(coverage.Reasons, "material_pending")
		message += fmt.Sprintf("；%d 个条目等待分批复核，未复核区域保留上次观察", coverage.MaterialPending)
	}
	if coverage.DiscoveryBlocked && coverage.MaterialPending == 0 {
		message = "索引目录已达容量上限；仍有未覆盖目录，可缩小索引范围或拆分引用来源"
	}
	knowledgeSetSource(g, ar, state, message, len(g.Nodes)-first)
	for i := range g.Sources {
		if g.Sources[i].Region == ar.region() {
			g.Sources[i].Coverage = coverage
			break
		}
	}
}
func includeProgressiveCode(p string, info os.FileInfo, count, size int, enabled bool) bool {
	lang := codeLanguage(p)
	return enabled && lang != "" && lang != "unsupported" && count < 80 && info.Size() <= 256*1024 && size+int(info.Size()) <= 4*1024*1024
}
