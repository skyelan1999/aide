package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// remoteRunSeq 为每次远程执行生成唯一 runID，避免并发命令的 PGID 标记互相覆盖。
var remoteRunSeq int64

// 单 SSH 会话实现（FR-77 / LIM-28）：
// OpenSSH ControlMaster（ControlPersist）复用一条 master 连接；
// 密码经 SSH_ASKPASS 注入（无交互终端）；私钥经 -i 指向临时密钥文件。
// sshBin/sftpBin 可注入以支持测试替身。

const (
	sshControlSocket = "/tmp/aide-ssh.sock"
	sshTimeout       = 10 * time.Second
	remoteCmdTimeout = 60 * time.Second
	sftpTimeout      = 30 * time.Second
)

// Only connection establishment and teardown are serialized. Once the master
// exists, SFTP transfers keep their independent channels. Acquire credentials
// before this gate: config/source updates may hold a.mu while closing a master.
type sshSessionLifecycle struct {
	gate chan struct{}
	refs int
}

type sshSessionVersion struct {
	generation  uint64
	invalidated bool
}

func (a *App) sshSessionGeneration(sock string) uint64 {
	a.sshLifecycleMu.Lock()
	defer a.sshLifecycleMu.Unlock()
	return a.sshGenerations[sock].generation
}

func (a *App) invalidateSSHSession(sock string) uint64 {
	a.sshLifecycleMu.Lock()
	defer a.sshLifecycleMu.Unlock()
	if a.sshGenerations == nil {
		a.sshGenerations = make(map[string]sshSessionVersion)
	}
	version := a.sshGenerations[sock]
	version.generation++
	version.invalidated = true
	a.sshGenerations[sock] = version
	return version.generation
}

func (a *App) acknowledgeSSHReset(sock string, generation uint64) bool {
	a.sshLifecycleMu.Lock()
	defer a.sshLifecycleMu.Unlock()
	version := a.sshGenerations[sock]
	if version.generation != generation {
		return false
	}
	version.invalidated = false
	if a.sshGenerations != nil {
		a.sshGenerations[sock] = version
	}
	return true
}

// Called with the lifecycle gate held, before trusting -O check. A teardown may
// have timed out behind a long transfer; its live old master remains invalidated.
func (a *App) prepareSSHMaster(ctx context.Context, sock, target string, generation uint64) error {
	a.sshLifecycleMu.Lock()
	version := a.sshGenerations[sock]
	a.sshLifecycleMu.Unlock()
	if version.generation != generation {
		return fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
	}
	if version.invalidated {
		if err := a.closeSSHMaster(ctx, sock, target); err != nil {
			return err
		}
		if !a.acknowledgeSSHReset(sock, generation) {
			return fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
		}
	}
	return nil
}

func (a *App) lockSSHSession(ctx context.Context, sock string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.sshLifecycleMu.Lock()
	if a.sshLifecycles == nil {
		a.sshLifecycles = make(map[string]*sshSessionLifecycle)
	}
	lifecycle := a.sshLifecycles[sock]
	if lifecycle == nil {
		lifecycle = &sshSessionLifecycle{gate: make(chan struct{}, 1)}
		lifecycle.gate <- struct{}{}
		a.sshLifecycles[sock] = lifecycle
	}
	lifecycle.refs++
	a.sshLifecycleMu.Unlock()
	releaseRef := func() {
		a.sshLifecycleMu.Lock()
		lifecycle.refs--
		if lifecycle.refs == 0 {
			delete(a.sshLifecycles, sock)
		}
		a.sshLifecycleMu.Unlock()
	}
	select {
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	case <-lifecycle.gate:
		return func() { lifecycle.gate <- struct{}{}; releaseRef() }, nil
	}
}

func (a *App) closeSSHMaster(ctx context.Context, sock, target string) error {
	args := []string{"-S", sock, "-O", "exit"}
	if target != "" {
		args = append(args, target)
	}
	_ = exec.CommandContext(ctx, a.sshBin, args...).Run()
	return removeSSHMasterFiles(sock)
}

func removeSSHMasterFiles(sock string) error {
	if err := os.Remove(sock); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("清理 SSH 会话失败: %w", err)
	}
	_ = os.Remove(sock + ".askpass")
	_ = os.Remove(sock + ".key")
	return nil
}

// Called with the lifecycle gate held after a failed control check. A restart
// may leave a socket with no listener. A check timeout is not proof of that:
// preserve live/replaced sockets and only remove a confirmed refused endpoint.
func prepareSSHReconnect(ctx context.Context, sock string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("SSH 会话检查失败: %w", err)
	}
	previous, err := os.Lstat(sock)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查 SSH 控制 socket 失败: %w", err)
	}
	if previous.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("SSH 控制路径不是 socket，请检查连接配置")
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", sock)
	if err == nil {
		conn.Close()
		return fmt.Errorf("SSH 控制连接仍在运行但未通过会话检查，请稍后重试")
	}
	if ctx.Err() != nil {
		return fmt.Errorf("SSH 会话检查失败: %w", ctx.Err())
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("检查 SSH 控制连接失败: %w", err)
	}
	current, err := os.Lstat(sock)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查 SSH 控制 socket 失败: %w", err)
	}
	if !os.SameFile(previous, current) || previous.ModTime() != current.ModTime() {
		return fmt.Errorf("SSH 控制连接已变化，请重新访问目录")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("SSH 会话检查失败: %w", err)
	}
	// No listener remains: do not send -O exit, which could reach a replacement.
	return removeSSHMasterFiles(sock)
}

// killSSHSession 关闭既有 master 连接（配置变化时调用；仅允许一个会话）。
func (a *App) killSSHSession() {
	if a.sshBin == "" {
		return
	}
	// Invalidate before waiting: a connecting client may outlive this timeout.
	generation := a.invalidateSSHSession(sshControlSocket)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	unlock, err := a.lockSSHSession(ctx, sshControlSocket)
	if err != nil {
		return
	}
	defer unlock()
	if err := a.closeSSHMaster(ctx, sshControlSocket, a.sshTarget()); err == nil {
		a.acknowledgeSSHReset(sshControlSocket, generation)
	}
}

func (a *App) sshTarget() string {
	u := a.wsConfig.Workspace.Username
	if u == "" {
		u = "root"
	}
	return u + "@" + a.wsConfig.Workspace.Host
}

func (a *App) sshCommonArgs() []string {
	return sshConnectionArgs(sshControlSocket, a.wsConfig.Workspace.Port)
}

func sshConnectionArgs(sock string, port int) []string {
	if port == 0 {
		port = 22
	}
	return []string{
		"-o", "ControlPath=" + sock,
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=/home/aide/.ssh/known_hosts",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=2",
		"-o", "LogLevel=ERROR",
		"-p", fmt.Sprint(port),
	}
}

// ensureSSHSession 建立/复用唯一 master 会话。返回错误信息（供用户界面反馈）。
func (a *App) ensureSSHSession(ctx context.Context) error {
	ctx, stop := context.WithTimeout(ctx, sshTimeout)
	defer stop()
	a.mu.Lock()
	config := a.wsConfig.Workspace
	password, keyMaterial, passphrase, directKeyPath := a.wsRuntimeCredentials()
	generation := a.sshSessionGeneration(sshControlSocket)
	a.mu.Unlock()
	host := config.Host
	if host == "" {
		return fmt.Errorf("未配置远程主机")
	}
	unlock, err := a.lockSSHSession(ctx, sshControlSocket)
	if err != nil {
		return fmt.Errorf("等待 SSH 连接失败: %w", err)
	}
	defer unlock()
	if generation != a.sshSessionGeneration(sshControlSocket) {
		return fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
	}
	username := config.Username
	if username == "" {
		username = "root"
	}
	target := username + "@" + host
	base := sshConnectionArgs(sshControlSocket, config.Port)
	if err := a.prepareSSHMaster(ctx, sshControlSocket, target, generation); err != nil {
		return err
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	check := exec.CommandContext(checkCtx, a.sshBin, append([]string{"-S", sshControlSocket, "-O", "check"}, append(base, target)...)...)
	if err := check.Run(); err == nil {
		if generation != a.sshSessionGeneration(sshControlSocket) {
			a.closeSSHMaster(ctx, sshControlSocket, target)
			return fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
		}
		return nil // 会话已存在
	}
	if err := checkCtx.Err(); err != nil {
		return fmt.Errorf("SSH 会话检查失败: %w", err)
	}
	if err := prepareSSHReconnect(ctx, sshControlSocket); err != nil {
		return err
	}
	args := append([]string{"-fNM", "-o", "ControlMaster=yes", "-o", "ControlPersist=600"}, append(base, target)...)
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	// 凭据从加密 vault 解密（#38）；ref 模式直接引用已校验路径，不写临时文件。
	auth := config.Auth
	if auth == "key" {
		switch {
		case directKeyPath != "":
			// 引用路径模式：直接使用（保存时已校验在挂载根内），私钥不落地副本
			args = append([]string{"-i", directKeyPath}, args...)
		case keyMaterial != "":
			// 粘贴/导入副本：解密后写入受控临时文件（0600），defer 用完即删
			tmpDir := a.ensureSecretsTmpDir()
			tmp, err := os.CreateTemp(tmpDir, "aide-sshkey-*")
			if err != nil {
				return fmt.Errorf("创建临时密钥文件失败: %w", err)
			}
			tmpPath := tmp.Name()
			if _, err := tmp.WriteString(keyMaterial); err != nil {
				tmp.Close()
				os.Remove(tmpPath)
				return fmt.Errorf("写入临时密钥失败: %w", err)
			}
			tmp.Close()
			_ = os.Chmod(tmpPath, 0600)
			defer os.Remove(tmpPath) // 主连接建立后立即删除，私钥不留存
			args = append([]string{"-i", tmpPath}, args...)
		default:
			return fmt.Errorf("SSH 密钥未配置或凭证保险库已锁定（请在工作空间设置中解锁）")
		}
		// 私钥口令经 SSH_ASKPASS 注入（不写命令行参数）
		if passphrase != "" {
			ask := sshControlSocket + ".askpass"
			script := "#!/bin/sh\necho " + shellQuote(passphrase) + "\n"
			if err := os.WriteFile(ask, []byte(script), 0700); err != nil {
				return fmt.Errorf("写入 askpass 失败: %w", err)
			}
			defer os.Remove(ask)
			env = append(env, "SSH_ASKPASS="+ask, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=aide:0")
		}
	} else if auth == "password" && password != "" {
		ask := sshControlSocket + ".askpass"
		script := "#!/bin/sh\necho " + shellQuote(password) + "\n"
		if err := os.WriteFile(ask, []byte(script), 0700); err != nil {
			return fmt.Errorf("写入 askpass 失败: %w", err)
		}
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
		return sshProcessError(ctx, "SSH 连接失败", out, err)
	}
	if generation != a.sshSessionGeneration(sshControlSocket) {
		a.closeSSHMaster(ctx, sshControlSocket, target)
		return fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
	}
	// 复检
	checkCtx2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel2()
	check2 := exec.CommandContext(checkCtx2, a.sshBin, append([]string{"-S", sshControlSocket, "-O", "check"}, append(base, target)...)...)
	if err := check2.Run(); err != nil {
		return sshProcessError(ctx, "SSH 会话未建立", nil, err)
	}
	if generation != a.sshSessionGeneration(sshControlSocket) {
		a.closeSSHMaster(ctx, sshControlSocket, target)
		return fmt.Errorf("SSH 连接配置已变化，请重新访问目录")
	}
	return nil
}

func sshProcessError(ctx context.Context, prefix string, out []byte, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", prefix, ctx.Err())
	}
	if detail := strings.TrimSpace(string(out)); detail != "" {
		return fmt.Errorf("%s: %s", prefix, detail)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// wsRuntimeCredentials 为运行时取 SSH 凭据：优先从加密 vault 解密；未解锁时回退旧明文（迁移过渡）。
// 返回：登录密码、私钥正文（ref 模式为空）、私钥口令、直接使用的密钥路径（ref 模式非空）。
// 返回的明文由调用方（ensureSSHSession）尽快消费；这里用完即清切片。
func (a *App) wsRuntimeCredentials() (password, keyMaterial, passphrase, directKeyPath string) {
	if a.vault != nil && a.vault.Unlocked() {
		if b, e := a.vault.Get(VaultIDWSPassword); e == nil {
			password = string(b)
			zeroBytes(b)
		}
		if b, e := a.vault.Get(VaultIDWSKey); e == nil {
			keyMaterial = string(b)
			zeroBytes(b)
		}
		if b, e := a.vault.Get(VaultIDWSPassphrase); e == nil {
			passphrase = string(b)
			zeroBytes(b)
		}
	}
	// 旧明文回退（vault 未解锁/迁移前）
	if password == "" {
		password = a.wsSecrets.Password
	}
	if keyMaterial == "" {
		keyMaterial = a.wsSecrets.Key
	}
	// 引用路径模式：直接使用保存时校验过的容器路径（翻译到真实 fs 路径）
	if a.wsConfig.Workspace.KeyMode == "ref" && strings.TrimSpace(a.wsConfig.Workspace.KeyRefPath) != "" {
		if realPath, _, err := a.resolveHostPath(a.wsConfig.Workspace.KeyRefPath); err == nil {
			directKeyPath = realPath
		}
	}
	return
}
