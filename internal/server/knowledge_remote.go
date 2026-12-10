package server

import (
	"context"
	"fmt"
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
