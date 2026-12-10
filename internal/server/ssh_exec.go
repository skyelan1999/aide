package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

// ===== 远程命令执行与进程组清理（自 ssh_session.go 拆出，内容与顺序不变）=====

// execRemote 通过唯一 master 会话执行远程命令；输出经 io.Writer 流式返回。
//
// 取消/超时清理语义（远程 shell 取消链）：远端命令被包进一个独立会话/进程组
// （setsid），启动瞬间把该组 PGID 写入远端标记文件。命令正常结束时由包装脚本
// 自行删除标记；一旦 ctx 被取消（用户点停止）或超时，CommandContext 只会杀掉本地
// ssh 客户端——setsid 出去的远端进程组并不会随之退出——因此本函数在返回前另开
// 一条 SSH 连接显式 `kill -- -PGID` 把整个远端进程组（含子孙）收掉并复核。
// 注意：workflow 的心跳只是本地定时 ticker，绝不能当作远端存活证据；远端是否被
// 真正清理由 cleanupRemoteGroup 的复核行（AIDE-CLEANUP:reaped/...）证明。
func (a *App) execRemote(ctx context.Context, command string, stdout, stderr io.Writer) (int, error) {
	return a.execRemoteSession(ctx, command, stdout, stderr, nil)
}

func (a *App) execRemoteSession(ctx context.Context, command string, stdout, stderr io.Writer, session *taskSSHSession) (int, error) {
	return a.execRemoteSessionInput(ctx, command, nil, stdout, stderr, session)
}

func (a *App) execRemoteSessionInput(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer, session *taskSSHSession) (int, error) {
	runID := fmt.Sprintf("%d-%d", time.Now().UnixNano(), atomic.AddInt64(&remoteRunSeq, 1))
	pgidFile := "/tmp/.aide-remote-" + runID + ".pgid"
	// EXIT cleanup preserves the user's last status, including an explicit exit.
	inner := remoteCommandInner(pgidFile, command)
	// SSH may launch us as a process-group leader; setsid then forks. Wait for
	// that child so its status and lifetime, rather than the launcher, is observed.
	wrapped := "setsid -w bash -c " + shellQuote(inner)
	var args []string
	var bin string
	if session != nil {
		args, bin = session.args(wrapped), session.bin
	} else {
		args = append([]string{"-S", sshControlSocket}, a.sshCommonArgs()...)
		args, bin = append(args, a.sshTarget(), wrapped), a.sshBin
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// CommandContext 会在取消时终止本地 ssh 客户端；WaitDelay 防止失联的
	// ControlMaster/管道让 Wait 永久停住。
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if ctx.Err() != nil {
		// 用户取消或超时：显式清除远端进程组（详见 cleanupRemoteGroup）。
		receipt := a.cleanupRemoteGroupSession(pgidFile, session)
		return -1, fmt.Errorf("远程命令已取消或超时；%s", receipt)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() == 255 {
			return 255, fmt.Errorf("SSH 连接中断或远程命令返回 255")
		}
		return ee.ExitCode(), nil
	}
	return -1, fmt.Errorf("远程执行失败: %w", err)
}

func remoteCommandInner(pgidFile, command string) string {
	return "trap " + shellQuote("rm -f "+shellQuote(pgidFile)) + " EXIT; echo $$ > " + shellQuote(pgidFile) + "; " + command
}

// execRemotePTY runs a command through an allocated SSH terminal while retaining
// the remote process-group marker used by execRemote cancellation cleanup.
func (a *App) execRemotePTY(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	return a.execRemotePTYSession(ctx, command, stdin, stdout, stderr, nil)
}

func (a *App) execRemotePTYSession(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer, session *taskSSHSession) (int, error) {
	runID := fmt.Sprintf("%d-%d", time.Now().UnixNano(), atomic.AddInt64(&remoteRunSeq, 1))
	pgidFile := "/tmp/.aide-remote-" + runID + ".pgid"
	inner := remoteCommandInner(pgidFile, command)
	wrapped := "setsid -w -c bash -c " + shellQuote(inner)
	var args []string
	bin := a.sshBin
	if session != nil {
		args = append([]string{"-tt"}, session.args(wrapped)...)
		bin = session.bin
	} else {
		args = append([]string{"-tt", "-S", sshControlSocket}, a.sshCommonArgs()...)
		args = append(args, a.sshTarget(), wrapped)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide", "TERM=xterm-256color"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if ctx.Err() != nil {
		receipt := a.cleanupRemoteGroupSession(pgidFile, session)
		return -1, fmt.Errorf("交互远程命令已取消或超时；%s", receipt)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() == 255 {
			return 255, fmt.Errorf("SSH 连接中断或远程命令返回 255")
		}
		return ee.ExitCode(), nil
	}
	return -1, fmt.Errorf("远程交互执行失败: %w", err)
}

// cleanupRemoteGroup 显式清除远端进程组：读标记文件里的 PGID，先 TERM 后 KILL
// 整个负进程组（kill -- -PGID，覆盖子孙），再复核组内是否还有存活进程，最后删标记。
// 返回形如 "AIDE-CLEANUP:reaped:1234" 的结果行（日志/取证用）；失败或未得到
// 确认也返回对应收据。它使用独立 context，绝不复用已被取消的 ctx。
func (a *App) cleanupRemoteGroup(pgidFile string) string {
	return a.cleanupRemoteGroupSession(pgidFile, nil)
}

func (a *App) cleanupRemoteGroupSession(pgidFile string, session *taskSSHSession) string {
	bin := a.sshBin
	if session != nil {
		bin = session.bin
	}
	if bin == "" {
		return "AIDE-CLEANUP:unconfirmed:no-ssh-client"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	inner := remoteGroupCleanupInner(pgidFile)
	remote := "bash -c " + shellQuote(inner)
	var args []string
	if session != nil {
		args = session.args(remote)
	} else {
		args = append([]string{"-S", sshControlSocket}, a.sshCommonArgs()...)
		args = append(args, a.sshTarget(), remote)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/aide"}
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	line := strings.TrimSpace(out.String())
	if i := strings.LastIndex(line, "AIDE-CLEANUP:"); i >= 0 {
		return strings.TrimSpace(line[i:])
	}
	if err != nil {
		return "AIDE-CLEANUP:failed:" + err.Error()
	}
	return "AIDE-CLEANUP:unconfirmed"
}

func remoteGroupCleanupInner(pgidFile string) string {
	pgf := shellQuote(pgidFile)
	return "p=$(cat " + pgf + " 2>/dev/null); res=absent;" +
		"case \"$p\" in ''|*[!0-9]*) ;; *)" +
		"if kill -0 -- -\"$p\" 2>/dev/null; then " +
		"kill -TERM -- -\"$p\" 2>/dev/null; sleep 0.3; kill -KILL -- -\"$p\" 2>/dev/null; sleep 0.2;" +
		"if kill -0 -- -\"$p\" 2>/dev/null; then res=still-alive; else res=reaped; fi;" +
		"else res=already-gone; fi;; esac;" +
		"rm -f " + pgf + "; echo \"AIDE-CLEANUP:$res:$p\""
}

// ── SFTP（经同一 master 会话，无需二次认证） ──
