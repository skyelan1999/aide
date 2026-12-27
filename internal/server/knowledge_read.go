package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ===== SFTP/Curl 读取与查看器（自 knowledge_sources.go 拆出，内容与顺序不变）=====

func (a *App) knowledgeSFTP(ctx context.Context, ar knowledgeArea, batch string, max int64) ([]byte, error) {
	sock, target, port := sshControlSocket, "", ar.ws.Workspace.Port
	if ar.kind == "sftp" {
		sock, target, port = sourceSocket(ar.source), a.sftpTargetOf(ar.src), ar.src.Config.Port
		if err := a.ensureSourceSession(ctx, ar.src); err != nil {
			return nil, fmt.Errorf("SFTP 来源连接不可用")
		}
	} else {
		u := ar.ws.Workspace.Username
		if u == "" {
			u = "root"
		}
		target = u + "@" + ar.ws.Workspace.Host
		if err := a.ensureSSHSession(ctx); err != nil {
			return nil, fmt.Errorf("SSH 工作区连接不可用")
		}
	}
	unlock, err := a.lockSSHSession(ctx, sock)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if ar.generation != a.sshSessionGeneration(sock) {
		return nil, fmt.Errorf("SSH 连接配置已变化")
	}
	if port == 0 {
		port = 22
	}
	args := []string{"-o", "ControlPath=" + sock, "-o", "BatchMode=yes", "-o", "LogLevel=ERROR", "-P", strconv.Itoa(port), "-b", "-", target}
	// Limit temporary downloads in the child process as well as captured output.
	// POSIX shells express -f in blocks; Linux dash uses 1KiB. On 512-byte
	// implementations the cap is stricter. No source data is a shell command.
	var cmd *exec.Cmd
	if max > 0 {
		blocks := (max + 1023) / 1024
		cmdArgs := append([]string{"-c", "ulimit -f " + strconv.FormatInt(blocks, 10) + " || exit 1; exec \"$@\"", "aide-knowledge-sftp", a.sftpBin}, args...)
		cmd = exec.CommandContext(ctx, "/bin/sh", cmdArgs...)
	} else {
		cmd = exec.CommandContext(ctx, a.sftpBin, args...)
	}
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	cmd.Stdin = strings.NewReader(batch)
	diagnostic := &knowledgeLimitWriter{max: 64 * 1024, stop: func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}}
	cmd.Stderr = diagnostic
	out, err := knowledgeRun(ctx, cmd, max)
	if err == nil && (diagnostic.overflow || sftpCommandDiagnosticFailed(string(out)+"\n"+diagnostic.buf.String())) {
		err = fmt.Errorf("SFTP 目录或文件不可读取")
	}
	return out, err
}

func (a *App) knowledgeCurl(ctx context.Context, ar knowledgeArea, p string, listing bool, max int64) ([]byte, error) {
	options := []string{}
	if max > 0 {
		options = []string{"--max-time", "15", "--max-filesize", strconv.FormatInt(max, 10)}
	}
	cmd, err := a.knowledgeCurlCommand(ctx, ar, p, listing, options)
	if err != nil {
		return nil, err
	}
	out, err := knowledgeRun(ctx, cmd, max)
	if err == nil && !a.knowledgeAreaCurrent(ar) {
		return nil, fmt.Errorf("引用来源已变化")
	}
	return out, err
}

func (a *App) knowledgeCurlCommand(ctx context.Context, ar knowledgeArea, p string, listing bool, transferOptions []string) (*exec.Cmd, error) {
	// Snapshot the credential together with the exact URL/configuration. Never
	// pair a newly saved password with an old endpoint from a stale graph.
	a.mu.Lock()
	current, exists := a.findSource(ar.source)
	currentJSON, _ := json.Marshal(current)
	pinnedJSON, _ := json.Marshal(ar.src)
	if !exists || !current.Enabled || !bytes.Equal(currentJSON, pinnedJSON) {
		a.mu.Unlock()
		return nil, fmt.Errorf("来源配置已变化")
	}
	password, _ := a.sourceCredentialLocked(ar.source)
	a.mu.Unlock()
	if !a.knowledgeAreaCurrent(ar) {
		return nil, fmt.Errorf("来源凭据已变化")
	}
	if isBrowserLink(ar.src) {
		return a.browserLinkCommand(ctx, ar.src, transferOptions)
	}
	target := ar.src.Config.URL
	if p != "" && p != "." && ar.kind != "link" && ar.kind != "smb" {
		u, parseErr := url.Parse(target)
		if parseErr != nil {
			return nil, fmt.Errorf("来源地址无效")
		}
		u.Path, u.RawPath = strings.TrimRight(u.Path, "/")+"/"+p, ""
		target = u.String()
	}
	args := []string{"-sS", "--fail", "-L", "--proto", "=http,https,ftp,ftps,smb,smbs", "--proto-redir", "=http,https,ftp,ftps,smb,smbs"}
	if ar.kind == "ftps" {
		// Curl's default 200ms connection pacing can also stall an FTPS data
		// connection, exhausting most of a progressive batch before one read.
		// Race the fallback sooner without disabling IPv6, TLS or verification.
		args = append(args, "--ssl-reqd", "--happy-eyeballs-timeout-ms", "50")
	}
	if ar.src.Config.Username != "" {
		args = append(args, "-u", ar.src.Config.Username+":"+password)
	}
	args = append(args, target)
	if listing {
		args[len(args)-1] = strings.TrimRight(args[len(args)-1], "/") + "/"
	}
	return exec.CommandContext(ctx, a.curlBin, append(transferOptions, args...)...), nil
}

func readAllOptionalLimit(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes > 0 {
		return io.ReadAll(io.LimitReader(r, maxBytes+1))
	}
	return io.ReadAll(r)
}

func (a *App) knowledgeAreaRead(ctx context.Context, ar knowledgeArea, p string, maxBytes int64) ([]byte, error) {
	if ar.unavailableReason != "" {
		return nil, fmt.Errorf("%s", ar.unavailableReason)
	}
	if !knowledgeSafePath(p) || !a.knowledgeAreaCurrent(ar) {
		return nil, fmt.Errorf("引用来源已变化或路径无效")
	}
	var b []byte
	var err error
	switch ar.kind {
	case "local", "skill":
		root, openErr := a.openLocalSourceRoot(ctx, ar.location)
		if openErr != nil {
			return nil, openErr
		}
		defer root.Close()
		// Recheck every path component; os.Root also prevents symlink escape.
		parts := strings.Split(p, "/")
		for i := range parts {
			info, statErr := root.Lstat(strings.Join(parts[:i+1], "/"))
			if statErr != nil {
				return nil, statErr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("不索引符号链接")
			}
			if i == len(parts)-1 && (!info.Mode().IsRegular() || maxBytes > 0 && info.Size() > maxBytes) {
				return nil, fmt.Errorf("文件不是普通文件或超过读取上限")
			}
		}
		f, openErr := root.Open(p)
		if openErr != nil {
			return nil, openErr
		}
		defer f.Close()
		info, statErr := f.Stat()
		if statErr != nil || !info.Mode().IsRegular() || maxBytes > 0 && info.Size() > maxBytes {
			return nil, fmt.Errorf("文件状态已变化或超过读取上限")
		}
		b, err = readAllOptionalLimit(f, maxBytes)
	case "relay":
		b, err = a.relayReadSource(ctx, ar.src, p, maxBytes)
	case "mcp":
		b, err = mcpVirtualFile(ar.src, p)
	case "link", "smb", "ftp", "ftps":
		if (ar.kind == "link" || ar.kind == "smb") && p != "resource.txt" {
			return nil, fmt.Errorf("未知单资源路径")
		}
		b, err = a.knowledgeCurl(ctx, ar, p, false, maxBytes)
	case "ssh", "workspace-sftp", "sftp":
		if strings.ContainsAny(knowledgeRemoteBase(ar), "\x00\r\n\t\\") {
			return nil, fmt.Errorf("来源远端目录包含不支持的控制字符")
		}
		parts := strings.Split(p, "/")
		for i, part := range parts {
			parent := "."
			if i > 0 {
				parent = strings.Join(parts[:i], "/")
			}
			items, listErr := a.knowledgeAreaList(ctx, ar, parent)
			if listErr != nil {
				return nil, listErr
			}
			found := false
			for _, item := range items {
				if item["name"] != part {
					continue
				}
				if link, _ := item["symlink"].(bool); link {
					return nil, fmt.Errorf("不索引符号链接")
				}
				dir, _ := item["dir"].(bool)
				if dir != (i < len(parts)-1) {
					return nil, fmt.Errorf("来源文件路径类型已变化")
				}
				if !dir && maxBytes > 0 && knowledgeEntrySize(item) > maxBytes {
					return nil, fmt.Errorf("来源文件超过读取字节上限")
				}
				found = true
				break
			}
			if !found {
				return nil, os.ErrNotExist
			}
		}
		tmp, createErr := os.CreateTemp("", "aide-knowledge-read-*")
		if createErr != nil {
			return nil, createErr
		}
		tmpPath := tmp.Name()
		tmp.Close()
		defer os.Remove(tmpPath)
		_, err = a.knowledgeSFTP(ctx, ar, "get "+shellQuoteRemote(pathJoinRemote(knowledgeRemoteBase(ar), p))+" "+shellQuoteRemote(tmpPath)+"\n", maxBytes)
		if err == nil {
			f, readErr := os.Open(tmpPath)
			if readErr != nil {
				return nil, readErr
			}
			b, err = readAllOptionalLimit(f, maxBytes)
			f.Close()
		}
	default:
		err = fmt.Errorf("不支持的引用来源类型")
	}
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("来源文件超过读取字节上限")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !a.knowledgeAreaCurrent(ar) {
		return nil, fmt.Errorf("引用来源已变化，请重新检索")
	}
	return b, nil
}

// Shared by raw search, RAG and citation insertion. Never reads through a new
// configuration using the old node's ID; origin is checked before and after I/O.
func (a *App) knowledgeReadNode(ctx context.Context, n knowledgeNode, workspace string, maxBytes int64) ([]byte, error) {
	if n.Kind != "file" || maxBytes <= 0 || maxBytes > 16*1024*1024 {
		return nil, fmt.Errorf("文件读取范围无效")
	}
	a.mu.Lock()
	scope := a.wsID()
	var work, ref string
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if a.reference != nil {
		ref = a.reference.Name()
	}
	areas := a.knowledgeAreasLocked(scope, work, ref)
	a.mu.Unlock()
	if workspace != knowledgeID(scope, "scope", "", ".") {
		return nil, fmt.Errorf("工作区已切换，请重新检索")
	}
	for _, ar := range areas {
		if ar.root != n.Root || ar.source != n.Source {
			continue
		}
		if !ar.enabled || (n.Origin != "" && n.Origin != ar.origin) {
			return nil, fmt.Errorf("引用来源已变化或停用，请重新检索")
		}
		bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return a.knowledgeAreaRead(bounded, ar, n.Path, maxBytes)
	}
	return nil, fmt.Errorf("引用来源已不存在")
}

// A star-map viewer carries the graph's source identity into all content reads.
// Ordinary SSH raw reads can omit it, but still pin the current connection.
func (a *App) knowledgeReadViewer(ctx context.Context, rootName, sourceID, p, origin, workspace string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 || rawViewerLimit(p) > 0 && maxBytes > rawViewerLimit(p) || origin != "" && workspace == "" {
		return nil, fmt.Errorf("查看范围或来源身份无效")
	}
	ar, err := a.knowledgeViewerArea(rootName, sourceID, origin, workspace)
	if err != nil {
		return nil, err
	}
	if maxBytes == 0 {
		return a.knowledgeAreaRead(ctx, ar, p, 0)
	}
	bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return a.knowledgeAreaRead(bounded, ar, p, maxBytes)
}

func (a *App) knowledgeViewerArea(rootName, sourceID, origin, workspace string) (knowledgeArea, error) {
	if origin != "" && workspace == "" {
		return knowledgeArea{}, fmt.Errorf("查看范围或来源身份无效")
	}

	if sourceID != "" {
		rootName = "source"
	} else if rootName == "" {
		rootName = "workspace"
	}
	a.mu.Lock()
	scope := a.wsID()
	var work, ref string
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if a.reference != nil {
		ref = a.reference.Name()
	}
	areas := a.knowledgeAreasLocked(scope, work, ref)
	a.mu.Unlock()
	if workspace != "" && workspace != knowledgeID(scope, "scope", "", ".") {
		return knowledgeArea{}, fmt.Errorf("工作区已变化，请从星图重新打开")
	}
	for _, ar := range areas {
		if ar.root != rootName || ar.source != sourceID {
			continue
		}
		if !ar.enabled || origin != "" && origin != ar.origin {
			return knowledgeArea{}, fmt.Errorf("引用来源已变化或停用，请从星图重新打开")
		}
		return ar, nil
	}
	return knowledgeArea{}, fmt.Errorf("引用来源已不存在")
}

// Raw viewer compatibility: read from the selected configured source without
// requiring membership of the bounded star-map catalogue. It is still pinned to
// the supplied source configuration and to the current workspace revision.
func (a *App) knowledgeReadSource(ctx context.Context, src Source, p string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 || rawViewerLimit(p) > 0 && maxBytes > rawViewerLimit(p) {
		return nil, fmt.Errorf("来源读取范围无效")
	}
	a.mu.Lock()
	var work, ref string
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if a.reference != nil {
		ref = a.reference.Name()
	}
	areas := a.knowledgeAreasLocked(a.wsID(), work, ref)
	a.mu.Unlock()
	wanted, _ := json.Marshal(src)
	for _, ar := range areas {
		if ar.root != "source" || ar.source != src.ID {
			continue
		}
		current, _ := json.Marshal(ar.src)
		if !ar.enabled || !bytes.Equal(wanted, current) {
			return nil, fmt.Errorf("引用来源已变化或停用")
		}
		if maxBytes == 0 {
			return a.knowledgeAreaRead(ctx, ar, p, 0)
		}
		bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return a.knowledgeAreaRead(bounded, ar, p, maxBytes)
	}
	return nil, fmt.Errorf("引用来源已不存在")
}

// ── knowledge_scan.go ──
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
