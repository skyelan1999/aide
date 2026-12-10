package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ===== 扫描、重校验与限额读取（自 knowledge_sources.go 拆出，内容与顺序不变）=====

func (a *App) knowledgeRemoteScan(ctx context.Context, ar knowledgeArea, includeCode bool, fileLimit, dirLimit int) knowledgeRemoteResult {
	r := knowledgeRemoteResult{state: "ready"}
	if ar.kind == "mcp" {
		r.state, r.message = "catalog", "仅索引已发现的工具说明，不连接或调用 MCP；不代表远端文档已索引"
	}
	dirs, files, bytesRead := 0, 0, 0
	var walk func(string, string, int) error
	walk = func(p, parent string, depth int) error {
		if dirs >= dirLimit || depth > 7 {
			r.truncated = true
			return nil
		}
		entries, err := a.knowledgeAreaList(ctx, ar, p)
		if err != nil {
			return err
		}
		dirs++
		id := knowledgeID(ar.scope, ar.root, ar.source, p)
		name := path.Base(p)
		if p == "." {
			name = ar.name
		}
		r.nodes = append(r.nodes, ar.node(knowledgeNode{ID: id, Name: name, Kind: "directory", Region: ar.region(), Root: ar.root, Source: ar.source, Path: p}))
		if parent != "" {
			r.edges = append(r.edges, knowledgeEdge{From: parent, To: id, Kind: "contains"})
		}
		sort.Slice(entries, func(i, j int) bool { return fmt.Sprint(entries[i]["name"]) < fmt.Sprint(entries[j]["name"]) })
		for _, entry := range entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			name, _ := entry["name"].(string)
			symlink, _ := entry["symlink"].(bool)
			if name == "" || knowledgeSkip(name) || symlink {
				continue
			}
			rel, _ := entry["path"].(string)
			if rel == "" {
				rel = path.Join(p, name)
			}
			if safePath(rel) != nil {
				continue
			}
			if dir, _ := entry["dir"].(bool); dir {
				if err := walk(rel, id, depth+1); err != nil {
					return err
				}
				continue
			}
			if files >= fileLimit {
				r.truncated = true
				break
			}
			files++
			n := ar.node(knowledgeNode{ID: knowledgeID(ar.scope, ar.root, ar.source, rel), Name: name, Kind: "file", Region: ar.region(), Root: ar.root, Source: ar.source, Path: rel})
			n.Size = knowledgeEntrySize(entry)
			if modified, ok := entry["modified"].(string); ok {
				n.Modified = modified
			}
			wantCode := includeCode && codeLanguage(rel) != "" && codeLanguage(rel) != "unsupported" && n.Size <= 256*1024 && len(r.code) < 16
			limit := int64(64 * 1024)
			if wantCode {
				limit = 256 * 1024
			}
			if remaining := int64(1024*1024 - bytesRead); remaining < limit {
				limit = remaining
			}
			if (knowledgeTextFormat(n.Format) || wantCode || rel == "go.mod") && n.Size <= limit && bytesRead < 1024*1024 {
				b, readErr := a.knowledgeAreaRead(ctx, ar, rel, limit)
				if readErr != nil {
					r.state, r.message = "partial", "部分正文因读取、大小或时间限制未取得"
				} else {
					bytesRead += len(b)
					n.Format = documentNodeBytesExtension(n, b)
					if knowledgeTextFormat(n.Format) || rel == "go.mod" {
						n.Text = knowledgeTextBytes(b)
					}
					if wantCode && utf8.Valid(b) && !bytes.ContainsRune(b, 0) {
						r.code = append(r.code, knowledgeCodeFile{ID: n.ID, Node: n, Text: string(b)})
					}
				}
			} else if knowledgeTextFormat(n.Format) {
				r.state, r.message = "partial", "部分正文超过星图读取预算，仅保留名称；可在文档检索中按预算读取"
			} else if ar.kind == "link" || ar.kind == "smb" {
				r.state, r.message = "partial", "已索引配置的资源名称，正文及连通性在文档检索时核实"
			}
			r.nodes = append(r.nodes, n)
			r.edges = append(r.edges, knowledgeEdge{From: id, To: n.ID, Kind: "contains"})
		}
		return nil
	}
	if err := walk(".", "", 0); err != nil {
		if len(r.nodes) == 0 {
			r.state = "unavailable"
		} else {
			r.state = "partial"
		}
		r.message, r.truncated = "来源不可访问或扫描超时，稍后自动重试", true
	}
	if r.truncated && r.message == "" {
		r.state, r.message = "partial", "达到目录、文件、深度或扫描时间上限"
	}
	module := ""
	for _, n := range r.nodes {
		if n.Path != "go.mod" {
			continue
		}
		for _, line := range strings.Split(n.Text, "\n") {
			parts := strings.Fields(line)
			if len(parts) == 2 && parts[0] == "module" {
				module = strings.Trim(parts[1], "\"")
				break
			}
		}
	}
	for i := range r.code {
		r.code[i].Module = module
	}
	return r
}

func (a *App) knowledgeRevalidateGraph(g *knowledgeGraph) {
	a.mu.Lock()
	var work, ref string
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if a.reference != nil {
		ref = a.reference.Name()
	}
	scope := a.wsID()
	areas := a.knowledgeAreasLocked(scope, work, ref)
	a.mu.Unlock()
	if knowledgeID(scope, "scope", "", ".") != g.Workspace {
		g.Nodes, g.Edges, g.Sources = []knowledgeNode{}, []knowledgeEdge{}, []knowledgeSource{}
		g.Truncated = true
		g.Warnings = append(g.Warnings, "工作区已切换，本轮索引已丢弃")
		return
	}
	current := map[string]string{}
	for _, ar := range areas {
		if ar.enabled {
			current[ar.region()] = ar.origin
		}
	}
	kept := map[string]bool{}
	nodes := []knowledgeNode{}
	invalid := map[string]bool{}
	for _, n := range g.Nodes {
		if n.Kind != "session" && (n.Origin == "" || current[n.Region] != n.Origin) {
			invalid[n.Region] = true
			continue
		}
		kept[n.ID] = true
		nodes = append(nodes, n)
	}
	g.Nodes = nodes
	edges := []knowledgeEdge{}
	for _, e := range g.Edges {
		if kept[e.From] && kept[e.To] {
			edges = append(edges, e)
		}
	}
	g.Edges = edges
	counts := map[string]int{}
	for _, n := range g.Nodes {
		counts[n.Region]++
	}
	for i := range g.Sources {
		g.Sources[i].NodeCount = counts[g.Sources[i].Region]
		if invalid[g.Sources[i].Region] {
			g.Sources[i].State, g.Sources[i].Message, g.Sources[i].NodeCount = "unavailable", "来源配置已变化，等待下一轮同步", 0
			g.Truncated = true
		}
	}
}

func knowledgeEntrySize(entry map[string]any) int64 {
	switch v := entry["size"].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	}
	return 0
}

func knowledgeRemoteBase(ar knowledgeArea) string {
	base := ar.ws.Workspace.Path
	if strings.TrimSpace(base) == "" {
		base = "."
	}
	if ar.kind == "sftp" {
		return ar.src.Config.Path
	}
	if ar.kind == "workspace-sftp" {
		if path.IsAbs(ar.src.Config.Path) {
			return path.Clean(ar.src.Config.Path)
		}
		return pathJoinRemote(base, ar.src.Config.Path)
	}
	return base
}

func (a *App) knowledgeAreaList(ctx context.Context, ar knowledgeArea, p string) ([]map[string]any, error) {
	if ar.unavailableReason != "" {
		return nil, fmt.Errorf("%s", ar.unavailableReason)
	}
	if !knowledgeSafePath(p) || !a.knowledgeAreaCurrent(ar) {
		return nil, fmt.Errorf("来源路径或配置已变化")
	}
	switch ar.kind {
	case "relay":
		return a.relayListSource(ctx, ar.src, p)
	case "ssh", "workspace-sftp", "sftp":
		if strings.ContainsAny(knowledgeRemoteBase(ar), "\x00\r\n\t\\") {
			return nil, fmt.Errorf("来源远端目录包含不支持的控制字符")
		}
		out, err := a.knowledgeSFTP(ctx, ar, "cd "+shellQuoteRemote(pathJoinRemote(knowledgeRemoteBase(ar), p))+"\nls -l\n", 256*1024)
		if err != nil {
			return nil, err
		}
		return parseSFTPListLimit(string(out), p, 0), nil
	case "link", "smb":
		if p != "." {
			return nil, fmt.Errorf("单资源来源不支持目录浏览")
		}
		return []map[string]any{{"name": "resource.txt", "path": "resource.txt", "dir": false}}, nil
	case "mcp":
		return mcpVirtualFiles(ar.src, p)
	case "ftp", "ftps":
		out, err := a.knowledgeCurl(ctx, ar, p, true, 256*1024)
		if err != nil {
			return nil, err
		}
		return knowledgeFTPListing(string(out), p), nil
	}
	return nil, fmt.Errorf("不支持的引用来源类型")
}

// The subprocess already bounds listing bytes. Preserve all returned entries so
// a resumable catalogue cannot silently treat the first 2,000 as a full directory.
func knowledgeFTPListing(out, p string) []map[string]any {
	items := parseSFTPListLimit(out, p, 0)
	if len(items) > 0 {
		return items
	}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		fields := strings.Fields(name)
		if len(fields) >= 8 && len(fields[0]) >= 10 && strings.ContainsRune("-dlpsbc?", rune(fields[0][0])) {
			continue
		}
		dir := strings.HasSuffix(name, "/")
		name = strings.TrimSuffix(name, "/")
		if name == "" || strings.HasPrefix(name, "total ") || strings.Contains(name, "/") || !knowledgeSafePath(name) || name == "." || name == ".." {
			continue
		}
		items = append(items, map[string]any{"name": name, "path": path.Join(p, name), "dir": dir})
	}
	return items
}

// A cancellation-aware bounded writer closes the subprocess as soon as its
// output reaches the request limit. Errors never include URL/credential output.
type knowledgeLimitWriter struct {
	buf      bytes.Buffer
	max      int64
	stop     context.CancelFunc
	overflow bool
}

func (w *knowledgeLimitWriter) Write(p []byte) (int, error) {
	if w.max > 0 && int64(w.buf.Len()+len(p)) > w.max {
		w.overflow = true
		w.stop()
		return 0, fmt.Errorf("来源超过读取字节上限")
	}
	return w.buf.Write(p)
}
func knowledgeRun(ctx context.Context, cmd *exec.Cmd, max int64) ([]byte, error) {
	w := &knowledgeLimitWriter{max: max, stop: func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}}
	cmd.Stdout, cmd.WaitDelay = w, 2*time.Second
	if cmd.Stderr == nil {
		cmd.Stderr = io.Discard
	}
	err := cmd.Run()
	if w.overflow {
		return nil, fmt.Errorf("来源超过读取字节上限")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("来源读取失败")
	}
	return w.buf.Bytes(), nil
}
