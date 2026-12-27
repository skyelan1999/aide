package server

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path"
	"sort"
	"strings"
)

// ===== 来源目录、读取与写入（自 sources.go 拆出，内容与顺序不变）=====

func (a *App) listSourceDir(src Source, p string) ([]map[string]any, error) {
	switch src.Type {
	case "pp365":
		return pp365Files(src, p)
	case "local", "skill":
		root, err := a.localSourceRoot(src)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return a.listLocalDir(root, p)
	case "relay":
		return a.relayListSource(context.Background(), src, p)
	case "sftp":
		return a.sftpListSource(src, p)
	case "workspace-sftp":
		return a.sftpListWorkspaceSource(src.Config.Path, p)
	case "link", "ftp", "ftps", "smb":
		return a.curlListSource(src, p)
	case "mcp":
		return mcpVirtualFiles(src, p)
	}
	return nil, errors.New("未知来源类型")
}

func (a *App) readSourceText(src Source, p string) ([]byte, error) {
	switch src.Type {
	case "pp365":
		data, _, err := a.readPP365(context.Background(), src, p, maxExternalTextFile)
		if err != nil {
			return nil, err
		}
		return validateTextFileContent(p, data)
	case "local", "skill":
		root, err := a.localSourceRoot(src)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return readText(root, p)
	case "relay":
		b, err := a.relayReadSource(context.Background(), src, p, 0)
		if err != nil {
			return nil, err
		}
		return validateTextFileContent(p, b)
	case "sftp":
		// R03：路径校验先于 SFTP 传输；内容策略统一
		if err := safePath(p); err != nil {
			return nil, err
		}
		b, err := a.sftpReadSource(src, p)
		if err != nil {
			return nil, err
		}
		return validateTextFileContent(p, b)
	case "workspace-sftp":
		if err := safePath(p); err != nil {
			return nil, err
		}
		b, err := a.sftpRead(a.workspaceRemoteSourcePath(src.Config.Path, p))
		if err != nil {
			return nil, err
		}
		return validateTextFileContent(p, b)
	case "link", "ftp", "ftps", "smb":
		return a.curlReadSource(src, p)
	case "mcp":
		return mcpVirtualFile(src, p)
	}
	return nil, errors.New("未知来源类型")
}

// readSourceRaw 返回来源文件的原始字节（不做文本校验），供 /api/file/raw 查看器使用。
func (a *App) readSourceRaw(src Source, p string) ([]byte, error) {
	switch src.Type {
	case "pp365":
		data, _, err := a.readPP365(context.Background(), src, p, maxExternalTextFile)
		if err != nil {
			return nil, err
		}
		return data, nil
	case "local", "skill":
		root, err := a.localSourceRoot(src)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return readRawBytes(root, p)
	case "relay":
		return a.relayReadSource(context.Background(), src, p, 0)
	case "sftp":
		if err := safePath(p); err != nil {
			return nil, err
		}
		return a.sftpReadSource(src, p)
	case "workspace-sftp":
		if err := safePath(p); err != nil {
			return nil, err
		}
		return a.sftpRead(a.workspaceRemoteSourcePath(src.Config.Path, p))
	case "link", "ftp", "ftps", "smb":
		return a.knowledgeReadSource(context.Background(), src, p, 0)
	case "mcp":
		return nil, errors.New("MCP 引用工具没有原始文件内容")
	}
	return nil, errors.New("未知来源类型")
}

func (a *App) writeSourceTextRaw(src Source, p string, b []byte) error {
	if !src.RW {
		return errors.New("该来源为只读")
	}
	switch src.Type {
	case "local", "skill":
		root, err := a.localSourceRoot(src)
		if err != nil {
			return err
		}
		defer root.Close()
		return putText(root, p, b)
	case "relay":
		return a.relayWriteSource(src, p, b, false)
	case "sftp":
		return a.sftpWriteSource(src, p, b)
	case "workspace-sftp":
		if err := safePath(p); err != nil {
			return err
		}
		return a.sftpWrite(a.workspaceRemoteSourcePath(src.Config.Path, p), b)
	}
	return errors.New("该类型来源不支持写入")
}

// curl 通道（ftp/ftps/smb/link）：只读；列目录用 curl 目录页解析，读文件直接取文本。
func (a *App) curlArgs(src Source, p string) []string {
	target := src.Config.URL
	if p != "" && p != "." && src.Type != "link" && src.Type != "smb" {
		u, err := url.Parse(target)
		if err == nil {
			u.Path = strings.TrimRight(u.Path, "/") + "/" + strings.TrimPrefix(p, "/")
			u.RawPath = ""
			target = u.String()
		}
	}
	args := []string{"-sS", "--fail", "--max-time", "30", "-L", "--proto", "=http,https,ftp,ftps,smb,smbs", "--proto-redir", "=http,https,ftp,ftps,smb,smbs"}
	if src.Type == "ftps" {
		args = append(args, "--ssl-reqd")
	}
	if src.Config.Username != "" {
		a.mu.Lock()
		secret, _ := a.sourceCredentialLocked(src.ID)
		a.mu.Unlock()
		args = append(args, "-u", src.Config.Username+":"+secret)
	}
	args = append(args, target)
	return args
}

func (a *App) curlListSource(src Source, p string) ([]map[string]any, error) {
	if err := safePath(p); err != nil {
		return nil, err
	}
	if src.Type == "link" || src.Type == "smb" {
		if p != "." {
			return nil, errors.New("该来源是单个资源，不支持目录浏览")
		}
		return []map[string]any{{"name": "resource.txt", "path": "resource.txt", "dir": false}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), curlTimeout)
	defer cancel()
	args := a.curlArgs(src, p)
	if len(args) > 0 {
		args[len(args)-1] = strings.TrimRight(args[len(args)-1], "/") + "/"
	}
	// Bound output during capture, not after buffering a remote response.
	// Stderr is discarded by knowledgeRun and never parsed as directory names.
	out, err := knowledgeRun(ctx, exec.CommandContext(ctx, a.curlBin, args...), 4<<20)
	if err != nil {
		return nil, fmt.Errorf("获取列表失败: %w", err)
	}
	items := []map[string]any{}
	for _, line := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(line)
		dir := strings.HasSuffix(name, "/")
		fields := strings.Fields(name)
		if len(fields) >= 9 && len(fields[0]) == 10 && (fields[0][0] == 'd' || fields[0][0] == '-') {
			dir = fields[0][0] == 'd'
			rest := name
			for n := 0; n < 8; n++ {
				rest = strings.TrimLeft(rest, " \t")
				i := strings.IndexAny(rest, " \t")
				if i < 0 {
					rest = ""
					break
				}
				rest = rest[i:]
			}
			name = strings.TrimSpace(rest)
		} else if strings.HasPrefix(name, "total ") || strings.HasPrefix(name, "l") && len(fields) >= 9 {
			continue
		}
		name = strings.TrimSuffix(name, "/")
		if name == "" || name == "." || strings.Contains(name, "/") || safePath(name) != nil {
			continue
		}
		items = append(items, map[string]any{"name": name, "path": path.Join(p, name), "dir": dir})
		if len(items) >= 2000 {
			break
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i]["dir"] != items[j]["dir"] {
			return items[i]["dir"].(bool)
		}
		return items[i]["name"].(string) < items[j]["name"].(string)
	})
	return items, nil
}

func (a *App) curlReadSource(src Source, p string) ([]byte, error) {
	if err := safePath(p); err != nil {
		return nil, err
	}
	if (src.Type == "link" || src.Type == "smb") && p != "resource.txt" {
		return nil, errors.New("未知资源路径")
	}
	ctx, cancel := context.WithTimeout(context.Background(), curlTimeout)
	defer cancel()
	var cmd *exec.Cmd
	if isBrowserLink(src) {
		var err error
		cmd, err = a.browserLinkCommand(ctx, src, nil)
		if err != nil {
			return nil, err
		}
	} else {
		cmd = exec.CommandContext(ctx, a.curlBin, a.curlArgs(src, p)...)
	}
	out, err := knowledgeRun(ctx, cmd, maxExternalTextFile)
	if err != nil {
		return nil, fmt.Errorf("读取失败: %v", err)
	}
	return validateTextFileContent(p, out)
}

// ── handlers ──
