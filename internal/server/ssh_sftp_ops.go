package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ===== SFTP 读写、列目录与来源会话（自 ssh_session.go 拆出，内容与顺序不变）=====

// sftpListWorkspaceSource 通过当前工作区已验证的 SSH 会话列出自动系统文档目录。
// base 可为独立配置的绝对目录，p 仅为来源内的相对路径；返回 path 仍相对来源。
func (a *App) sftpListWorkspaceSource(base, p string) ([]map[string]any, error) {
	remoteDir := a.workspaceRemoteSourcePath(base, p)
	return a.sftpListRemote(remoteDir, p)
}

func (a *App) sftpListRemote(remoteDir, relativePath string) ([]map[string]any, error) {
	out, err := a.sftpBatch("cd " + shellQuoteRemote(remoteDir) + "\nls -l\n")
	if err != nil {
		return nil, err
	}
	return parseSFTPList(out, relativePath), nil
}

// OpenSSH sftp 在非交互 ls -l 中将非 ASCII UTF-8 字节打印为反斜杠八进制。
// 必须按字节还原后再做路径校验，否则中文文件被 safePath 的反斜杠检查误丢弃。
func decodeSFTPName(raw string) string {
	var decoded []byte
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+3 < len(raw) && raw[i+1] >= '0' && raw[i+1] <= '7' && raw[i+2] >= '0' && raw[i+2] <= '7' && raw[i+3] >= '0' && raw[i+3] <= '7' {
			n, _ := strconv.ParseUint(raw[i+1:i+4], 8, 8)
			decoded = append(decoded, byte(n))
			i += 3
			continue
		}
		decoded = append(decoded, raw[i])
	}
	if !utf8.Valid(decoded) {
		return ""
	}
	return string(decoded)
}

func parseSFTPList(out, relativePath string) []map[string]any {
	return parseSFTPListLimit(out, relativePath, 2000)
}

func parseSFTPListLimit(out, relativePath string, limit int) []map[string]any {
	items := []map[string]any{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "sftp>") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 || (fields[0] != "-rw" && !strings.HasPrefix(fields[0], "drw") && fields[0][0] != 'd' && fields[0][0] != '-' && fields[0][0] != 'l') {
			continue
		}
		dir := fields[0][0] == 'd'
		symlink := fields[0][0] == 'l'
		rawName := strings.Join(fields[8:], " ")
		if symlink {
			if arrow := strings.Index(rawName, " -> "); arrow >= 0 {
				rawName = rawName[:arrow]
			}
		}
		name := decodeSFTPName(rawName)
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") || strings.ContainsAny(name, "\x00\r\n\t") || safePath(name) != nil {
			continue
		}
		size, _ := strconv.ParseInt(fields[4], 10, 64)
		item := map[string]any{"name": name, "path": path.Join(relativePath, name), "dir": dir, "symlink": symlink, "size": size, "modified": strings.Join(fields[5:8], " ")}
		if metadata := reportedFileUnixMetadata(fields[0], fields[2], fields[3]); metadata != nil {
			item["unix"] = metadata
		}
		items = append(items, item)
		if limit > 0 && len(items) >= limit {
			break
		}
	}
	return items
}

func (a *App) sftpRead(remoteFile string) ([]byte, error) {
	return a.sftpReadExpected(remoteFile, nil)
}

func (a *App) sftpReadAtGeneration(remoteFile string, generation uint64) ([]byte, error) {
	return a.sftpReadExpected(remoteFile, &generation)
}

func (a *App) sftpReadExpected(remoteFile string, expected *uint64) ([]byte, error) {
	return a.readSFTPContent("workspace", sshControlSocket, expected, func(fs *transferFS) (transferFile, error) {
		// Workspace cache/system-document paths may intentionally be outside the
		// workspace directory. Preserve this existing absolute-path interface.
		return fs.client.Open(remoteFile)
	})
}

func (a *App) sftpWrite(remoteFile string, b []byte) error {
	return a.sftpWriteExpected(remoteFile, b, nil)
}

func (a *App) sftpWriteAtGeneration(remoteFile string, b []byte, generation uint64) error {
	return a.sftpWriteExpected(remoteFile, b, &generation)
}

func (a *App) sftpWriteExpected(remoteFile string, b []byte, expected *uint64) error {
	return a.mutateSFTP("workspace", sshControlSocket, expected, func(fs *transferFS) error {
		fs.base = "/" // Explicit absolute API also serves configured remote cache/system paths.
		return fs.writeAtomic(strings.TrimPrefix(remoteFile, "/"), b, true)
	})
}

// sftpEnsureParents creates missing ancestors for a workspace write. SFTP has
// no mkdir -p, so probe one directory at a time and create only absent paths.
// This keeps atomic uploads working for first writes such as .cache/aide/x.py.
func (a *App) sftpEnsureParents(remoteFile string) error {
	return a.sftpEnsureParentsExpected(remoteFile, nil)
}

func (a *App) sftpEnsureParentsExpected(remoteFile string, expected *uint64) error {
	parent := path.Dir(path.Clean(remoteFile))
	if parent == "." || parent == "/" {
		return nil
	}
	absolute := strings.HasPrefix(parent, "/")
	current := "."
	if absolute {
		current = "/"
	}
	for _, part := range strings.Split(strings.Trim(parent, "/"), "/") {
		if part == "" || part == "." {
			continue
		}
		current = path.Join(current, part)
		if a.sftpExistsExpected(current, expected) {
			continue
		}
		if err := a.sftpMakeDirectoryExpected(current, expected); err != nil {
			// A concurrent writer may have created it between the probe and mkdir.
			if a.sftpExistsExpected(current, expected) {
				continue
			}
			return fmt.Errorf("SFTP 创建父目录 %q 失败: %w", current, err)
		}
	}
	return nil
}

func (a *App) sftpExists(remoteFile string) bool {
	return a.sftpExistsExpected(remoteFile, nil)
}

func (a *App) sftpExistsExpected(remoteFile string, expected *uint64) bool {
	out, err := a.sftpBatchExpected("ls -l "+shellQuoteRemote(remoteFile)+"\n", expected)
	if err != nil || strings.Contains(out, "Couldn't") || strings.Contains(out, "No such file") {
		return false
	}
	return true
}

func sftpCommandFailed(out string) bool {
	return sftpCommandDiagnosticFailed(out)
}

// sftpMakeDirectory and sftpRenameDirectory are intentionally limited to
// directory-picker operations. Their callers validate relative or remote
// browse paths before composing these quoted SFTP commands.
func (a *App) sftpMakeDirectory(remotePath string) error {
	return a.sftpMakeDirectoryExpected(remotePath, nil)
}

func (a *App) sftpMakeDirectoryExpected(remotePath string, expected *uint64) error {
	return a.mutateSFTP("workspace", sshControlSocket, expected, func(fs *transferFS) error { fs.base = "/"; return fs.Mkdir(strings.TrimPrefix(remotePath, "/")) })
}

func (a *App) sftpRenameDirectory(oldPath, newPath string) error {
	return a.mutateSFTP("workspace", sshControlSocket, nil, func(fs *transferFS) error {
		fs.base = "/"
		return fs.Publish(strings.TrimPrefix(oldPath, "/"), strings.TrimPrefix(newPath, "/"))
	})
}

// sftpRemove removes one regular file or one empty directory.
func (a *App) sftpRemove(remotePath string, dir bool) error {
	return a.mutateSFTP("workspace", sshControlSocket, nil, func(fs *transferFS) error { fs.base = "/"; return fs.Remove(strings.TrimPrefix(remotePath, "/"), dir) })
}

// sftpRemoveWorkspacePath preflights a complete subtree before deleting it so
// protected paths cannot cause a partially deleted tree. SFTP reports symlinks
// as link entries; they are unlinked, never traversed.
func (a *App) sftpRemoveWorkspacePath(relativePath string, dir bool) error {
	return a.mutateSFTP("workspace", sshControlSocket, nil, func(fs *transferFS) error {
		type entry struct {
			path string
			dir  bool
		}
		var entries []entry
		var scan func(string, bool, int) error
		scan = func(p string, isDir bool, depth int) error {
			if err := safePath(p); err != nil {
				return err
			}
			if depth > 128 || len(entries) >= 100000 {
				return errors.New("远端目录超过安全递归删除上限")
			}
			if _, err := fs.remotePath(p); err != nil {
				return err
			}
			if isDir {
				count := 0
				err := fs.readDirEach(context.Background(), p, func(info os.FileInfo) error {
					count++
					if count >= 2000 {
						return errors.New("目录条目过多，无法安全递归删除")
					}
					return scan(path.Join(p, info.Name()), info.IsDir(), depth+1)
				})
				if err != nil {
					return err
				}
			}
			entries = append(entries, entry{p, isDir})
			return nil
		}
		if err := scan(relativePath, dir, 0); err != nil {
			return err
		}
		for _, item := range entries {
			if err := fs.Remove(item.path, item.dir); err != nil {
				return err
			}
		}
		return nil
	})
}

func shellQuoteRemote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// ── 来源级 SFTP（每来源独立 ControlMaster socket；复用 ensure 语义） ──

func sourceSocket(id string) string { return "/tmp/aide-src-" + id + ".sock" }

func (a *App) sftpTargetOf(src Source) string {
	u := src.Config.Username
	if u == "" {
		u = "root"
	}
	return u + "@" + src.Config.Host
}

// sftpConnIdentity 取决定 ControlMaster 连接对象的关键字段；任一变化即应重建会话。
func sftpConnIdentity(src Source) string {
	identity := fmt.Sprintf("%s|%d|%s|%s", src.Config.Host, src.Config.Port, src.Config.Username, src.Config.Auth) + fmt.Sprintf("|%s|%d", src.Config.RelayHost, src.Config.RelayPort)
	if isSFTPRelay(src) {
		identity += "|" + src.Config.Path
	}
	return identity
}

// killSourceSession 关闭某来源的 ControlMaster 并清理其 socket/凭据临时文件
// （来源删除或连接参数变更时调用；清理失败静默忽略，绝不 panic）。
func (a *App) killSourceSession(id, target string) {
	if a.sshBin == "" {
		return
	}
	sock := sourceSocket(id)
	generation := a.invalidateSSHSession(sock)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	unlock, err := a.lockSSHSession(ctx, sock)
	if err != nil {
		return
	}
	defer unlock()
	if err := a.closeSSHMaster(ctx, sock, target); err == nil {
		a.acknowledgeSSHReset(sock, generation)
	}
}

func (a *App) ensureSourceSession(ctx context.Context, src Source) error {
	ctx, stop := context.WithTimeout(ctx, sshTimeout)
	defer stop()
	if src.Config.Host == "" {
		return fmt.Errorf("未配置主机")
	}
	sock := sourceSocket(src.ID)
	a.mu.Lock()
	current, ok := a.findSource(src.ID)
	if !ok || !current.Enabled || current.Type != "sftp" || sftpConnIdentity(current) != sftpConnIdentity(src) {
		a.mu.Unlock()
		return fmt.Errorf("SFTP 来源已变化或停用，请重新访问目录")
	}
	secPassword, secKey := a.sourceCredentialLocked(src.ID)
	generation := a.sshSessionGeneration(sock)
	a.mu.Unlock()
	return a.ensureSourceSessionCredentials(ctx, src, secPassword, secKey, generation)
}

// Draft directory pickers use request-scoped credentials and their own socket.
func (a *App) ensureSourceSessionCredentials(ctx context.Context, src Source, secPassword, secKey string, generation uint64) error {
	sock := sourceSocket(src.ID)
	unlock, err := a.lockSSHSession(ctx, sock)
	if err != nil {
		return fmt.Errorf("等待 SFTP 连接失败: %w", err)
	}
	defer unlock()
	if generation != a.sshSessionGeneration(sock) {
		return fmt.Errorf("SFTP 连接配置已变化，请重新访问目录")
	}
	base := sshConnectionArgs(sock, src.Config.Port)
	if isSFTPRelay(src) {
		proxy, cleanup, err := a.sftpRelayProxy(src)
		if err != nil {
			return err
		}
		defer cleanup()
		base = append(base, "-o", "ProxyCommand="+proxy)
	}
	if err := a.prepareSSHMaster(ctx, sock, a.sftpTargetOf(src), generation); err != nil {
		return err
	}
	if err := exec.CommandContext(ctx, a.sshBin, append([]string{"-S", sock, "-O", "check"}, append(base, a.sftpTargetOf(src))...)...).Run(); err == nil {
		if generation != a.sshSessionGeneration(sock) {
			a.closeSSHMaster(ctx, sock, a.sftpTargetOf(src))
			return fmt.Errorf("SFTP 连接配置已变化，请重新访问目录")
		}
		return nil
	}
	if err := prepareSSHReconnect(ctx, sock); err != nil {
		return err
	}
	args := append([]string{"-fNM", "-o", "ControlMaster=yes", "-o", "ControlPersist=600"}, append(base, a.sftpTargetOf(src))...)
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	if src.Config.Auth == "key" && secKey != "" {
		keyPath := sock + ".key"
		if err := os.WriteFile(keyPath, []byte(secKey), 0600); err != nil {
			return err
		}
		// master 认证完成后（本函数返回时）立即删除：后续会话复用 ControlPath，
		// 私钥正文不再需要落盘；master 若掉线，下次 ensureSourceSession 会重写。
		defer os.Remove(keyPath)
		args = append([]string{"-i", keyPath}, args...)
	} else if src.Config.Auth == "password" && secPassword != "" {
		ask := sock + ".askpass"
		if err := os.WriteFile(ask, []byte("#!/bin/sh\necho "+shellQuote(secPassword)+"\n"), 0700); err != nil {
			return err
		}
		// master 认证完成后立即删除 askpass，口令不长期驻留 /tmp。
		defer os.Remove(ask)
		env = append(env, "SSH_ASKPASS="+ask, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=aide:0")
		args = append([]string{"-o", "NumberOfPasswordPrompts=1"}, args...)
	}
	cmd := exec.CommandContext(ctx, a.sshBin, args...)
	cmd.Env = env
	cmd.Dir = "/home/aide"
	cmd.WaitDelay = 2 * time.Second
	if err := os.MkdirAll("/home/aide/.ssh", 0700); err != nil {
		return fmt.Errorf("SSH 本地配置目录不可用: %w", err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return sshProcessError(ctx, "SFTP 连接失败", out, err)
	}
	if generation != a.sshSessionGeneration(sock) {
		a.closeSSHMaster(ctx, sock, a.sftpTargetOf(src))
		return fmt.Errorf("SFTP 连接配置已变化，请重新访问目录")
	}
	if err := exec.CommandContext(ctx, a.sshBin, append([]string{"-S", sock, "-O", "check"}, append(base, a.sftpTargetOf(src))...)...).Run(); err != nil {
		return sshProcessError(ctx, "SFTP 会话未建立", nil, err)
	}
	if generation != a.sshSessionGeneration(sock) {
		a.closeSSHMaster(ctx, sock, a.sftpTargetOf(src))
		return fmt.Errorf("SFTP 连接配置已变化，请重新访问目录")
	}
	return nil
}

func (a *App) sftpBatchSource(src Source, batch string) (string, error) {
	return a.sftpBatchSourceExpected(src, batch, nil, false)
}

func (a *App) sftpBatchSourceExpected(src Source, batch string, expected *uint64, write bool) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sftpTimeout)
	defer cancel()
	generation := a.sshSessionGeneration(sourceSocket(src.ID))
	if expected != nil && generation != *expected {
		return "", fmt.Errorf("SFTP 连接配置已变化，请重新生成提案")
	}
	if err := a.ensureSourceSession(ctx, src); err != nil {
		return "", err
	}
	if generation != a.sshSessionGeneration(sourceSocket(src.ID)) {
		return "", fmt.Errorf("SFTP 连接配置已变化，请重新访问目录")
	}
	if write {
		a.mu.Lock()
		current, ok := a.findSource(src.ID)
		allowed := ok && current.RW && sourceAIVisible(current, a.wsID()) && markdownSourceIdentity(current) == markdownSourceIdentity(src)
		a.mu.Unlock()
		if !allowed {
			return "", fmt.Errorf("引用来源的可见或可写权限已变化，写入未执行")
		}
	}
	port := src.Config.Port
	if port == 0 {
		port = 22
	}
	args := []string{"-o", "ControlPath=" + sourceSocket(src.ID), "-o", "BatchMode=yes", "-o", "LogLevel=ERROR", "-P", fmt.Sprint(port), "-b", "-", a.sftpTargetOf(src)}
	previousSocket, _ := os.Stat(sourceSocket(src.ID))
	out, err := a.runSFTPBatch(ctx, args, batch)
	if err != nil && ctx.Err() == nil && isSFTPDirectoryBatch(batch) && isSFTPTransportFailure(string(out)) {
		if generation != a.sshSessionGeneration(sourceSocket(src.ID)) {
			return "", fmt.Errorf("SFTP 连接配置已变化，请重新访问目录")
		}
		a.resetSSHMasterIfUnchanged(ctx, sourceSocket(src.ID), a.sftpTargetOf(src), previousSocket)
		if reconnectErr := a.ensureSourceSession(ctx, src); reconnectErr != nil {
			return "", reconnectErr
		}
		if generation != a.sshSessionGeneration(sourceSocket(src.ID)) {
			return "", fmt.Errorf("SFTP 连接配置已变化，请重新访问目录")
		}
		out, err = a.runSFTPBatch(ctx, args, batch)
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("SFTP 操作超时")
	}
	if err != nil {
		return "", sshProcessError(ctx, "SFTP 失败", out, err)
	}
	return string(out), nil
}

func (a *App) sftpListSource(src Source, p string) ([]map[string]any, error) {
	remoteDir := pathJoinRemote(src.Config.Path, p)
	out, err := a.sftpBatchSource(src, "cd "+shellQuoteRemote(remoteDir)+"\nls -l\n")
	if err != nil {
		return nil, err
	}
	return parseSourceSFTPListing(out, p), nil
}

func parseSourceSFTPListing(out, p string) []map[string]any {
	items := []map[string]any{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "sftp>") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 || (fields[0][0] != 'd' && fields[0][0] != '-' && fields[0][0] != 'l') {
			continue
		}
		name := decodeSFTPName(strings.Join(fields[8:], " "))
		if fields[0][0] == 'l' || name == "" || name == "." || name == ".." || strings.Contains(name, "/") || strings.ContainsAny(name, "\x00\r\n\t") || safePath(name) != nil {
			continue
		}
		item := map[string]any{"name": name, "path": path.Join(p, name), "dir": fields[0][0] == 'd', "modified": strings.Join(fields[5:8], " ")}
		if size, e := strconv.ParseInt(fields[4], 10, 64); e == nil && size >= 0 {
			item["size"] = size
		}
		items = append(items, item)
		if len(items) >= 2000 {
			break
		}
	}
	return items
}

func (a *App) sftpReadSource(src Source, p string) ([]byte, error) {
	return a.sftpReadSourceExpected(src, p, nil)
}
func (a *App) sftpReadSourceExpected(src Source, p string, expected *uint64) ([]byte, error) {
	a.mu.Lock()
	current, ok := a.findSource(src.ID)
	valid := ok && current.Enabled && markdownSourceIdentity(current) == markdownSourceIdentity(src)
	a.mu.Unlock()
	if !valid {
		return nil, errors.New("SFTP 来源已变化或停用，请重新访问")
	}
	return a.readSFTPContent(src.ID, sourceSocket(src.ID), expected, func(fs *transferFS) (transferFile, error) {
		return fs.Open(p, os.O_RDONLY)
	})
}

func (a *App) sftpWriteSource(src Source, p string, b []byte) error {
	return a.sftpWriteSourceExpected(src, p, b, nil)
}
func (a *App) sftpWriteSourceExpected(src Source, p string, b []byte, expected *uint64) error {
	generation := a.sshSessionGeneration(sourceSocket(src.ID))
	a.mu.Lock()
	current, ok := a.findSource(src.ID)
	valid := ok && current.Enabled && markdownSourceIdentity(current) == markdownSourceIdentity(src)
	a.mu.Unlock()
	if !valid {
		return errors.New("SFTP 来源已变化或停用，请重新访问")
	}
	if expected == nil {
		expected = &generation
	}
	return a.mutateSFTP(src.ID, sourceSocket(src.ID), expected, func(fs *transferFS) error { return fs.writeAtomic(p, b, false) })
}
