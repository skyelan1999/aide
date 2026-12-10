package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ===== SFTP 批处理与会话代际（自 ssh_session.go 拆出，内容与顺序不变）=====

func (a *App) sftpArgs() []string {
	port := a.wsConfig.Workspace.Port
	if port == 0 {
		port = 22
	}
	return []string{"-o", "ControlPath=" + sshControlSocket, "-o", "BatchMode=yes", "-o", "LogLevel=ERROR", "-P", fmt.Sprint(port)}
}

func (a *App) sftpBatch(batch string) (string, error) {
	return a.sftpBatchExpected(batch, nil)
}

func (a *App) sftpBatchExpected(batch string, expected *uint64) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sftpTimeout)
	defer cancel()
	a.mu.Lock()
	generation := a.sshSessionGeneration(sshControlSocket)
	args := append(a.sftpArgs(), "-b", "-", a.sshTarget())
	target := a.sshTarget()
	a.mu.Unlock()
	if expected != nil && generation != *expected {
		return "", fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
	}
	// SFTP is deliberately non-interactive, so it must reuse the authenticated
	// SSH control connection. Saving a workspace closes that connection; ensure
	// it is available before the first subsequent refresh or directory browse.
	if err := a.ensureSSHSession(ctx); err != nil {
		return "", err
	}
	if generation != a.sshSessionGeneration(sshControlSocket) {
		return "", fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
	}
	previousSocket, _ := os.Stat(sshControlSocket)
	out, err := a.runWorkspaceSFTPBatch(ctx, args, batch, generation, expected != nil)
	if err != nil && ctx.Err() == nil && isSFTPDirectoryBatch(batch) && isSFTPTransportFailure(string(out)) {
		if generation != a.sshSessionGeneration(sshControlSocket) {
			return "", fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
		}
		// Never replay a write: a failed upload/rename might already have applied.
		// Do not close a newer master installed by another concurrent browse.
		a.resetSSHMasterIfUnchanged(ctx, sshControlSocket, target, previousSocket)
		if reconnectErr := a.ensureSSHSession(ctx); reconnectErr != nil {
			return "", reconnectErr
		}
		if generation != a.sshSessionGeneration(sshControlSocket) {
			return "", fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
		}
		out, err = a.runWorkspaceSFTPBatch(ctx, args, batch, generation, expected != nil)
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("SFTP 操作超时")
	}
	if err != nil {
		return "", sshProcessError(ctx, "SFTP 失败", out, err)
	}
	return string(out), nil
}

// Applying a proposal pins every transfer to its original connection generation.
// Hold the lifecycle gate for that transfer so a config switch cannot replace the
// shared control socket between validation and the client's mux handshake.
func (a *App) runWorkspaceSFTPBatch(ctx context.Context, args []string, batch string, generation uint64, pinned bool) ([]byte, error) {
	if !pinned {
		return a.runSFTPBatch(ctx, args, batch)
	}
	unlock, err := a.lockSSHSession(ctx, sshControlSocket)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if generation != a.sshSessionGeneration(sshControlSocket) {
		return nil, fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
	}
	return a.runSFTPBatch(ctx, args, batch)
}

func (a *App) runSFTPBatch(ctx context.Context, args []string, batch string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, a.sftpBin, args...)
	cmd.Stdin = strings.NewReader(batch)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	cmd.WaitDelay = 2 * time.Second
	w := &knowledgeLimitWriter{max: 4 << 20, stop: func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}}
	// Using one writer for both streams keeps exec's capture serialized and
	// preserves OpenSSH diagnostics without an unbounded CombinedOutput buffer.
	cmd.Stdout, cmd.Stderr = w, w
	err := cmd.Run()
	out := w.buf.Bytes()
	if w.overflow {
		return nil, errors.New("SFTP 输出超过 4 MiB 限制")
	}
	// OpenSSH sftp's ls can print a readdir failure while exiting zero. Preserve
	// command diagnostics as operation errors for reads and writes alike.
	if err == nil && sftpCommandDiagnosticFailed(string(out)) {
		err = fmt.Errorf("SFTP 操作失败")
	}
	return out, err
}

func sftpCommandDiagnosticFailed(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		// Check diagnostic line prefixes, rather than words anywhere in a file
		// listing: a regular filename may itself contain "Permission denied".
		if strings.HasPrefix(line, "remote ") || strings.HasPrefix(line, "couldn't ") ||
			strings.HasPrefix(line, "can't ") || strings.HasPrefix(line, "stat remote:") ||
			strings.HasPrefix(line, "open local ") || strings.HasPrefix(line, "write local ") ||
			(strings.HasPrefix(line, "file \"") && strings.HasSuffix(line, " not found.")) ||
			line == "failure" || line == "permission denied" {
			return true
		}
	}
	return false
}

func isSFTPDirectoryBatch(batch string) bool {
	lines := strings.Split(strings.TrimSpace(batch), "\n")
	return len(lines) == 2 && strings.HasPrefix(lines[0], "cd ") && lines[1] == "ls -l"
}

func isSFTPTransportFailure(out string) bool {
	out = strings.ToLower(out)
	for _, refusal := range []string{"permission denied", "no such file", "not a directory", "host key verification failed", "host identification has changed"} {
		if strings.Contains(out, refusal) {
			return false
		}
	}
	for _, detail := range []string{"connection closed", "connection reset", "broken pipe", "connection refused", "control socket connect", "lost connection"} {
		if strings.Contains(out, detail) {
			return true
		}
	}
	return false
}

func (a *App) resetSSHMasterIfUnchanged(ctx context.Context, sock, target string, previous os.FileInfo) {
	if previous == nil {
		return // No socket identity evidence; ensure will check before reconnecting.
	}
	unlock, err := a.lockSSHSession(ctx, sock)
	if err != nil {
		return
	}
	defer unlock()
	current, err := os.Stat(sock)
	if err == nil && os.SameFile(previous, current) && previous.ModTime() == current.ModTime() {
		a.closeSSHMaster(ctx, sock, target)
	}
}

// sftpList 列远程目录：返回 {name, path, dir} 列表（与 listLocalDir 同构）。
func (a *App) sftpList(p string) ([]map[string]any, error) {
	return a.sftpListRemote(a.workspaceRemotePath(p), p)
}
