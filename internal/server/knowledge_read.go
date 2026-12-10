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
	"strconv"
	"strings"
	"time"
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
