package main

import (
	"aide/internal/localmounts"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var maintenanceID = regexp.MustCompile("^[a-f0-9]{32}$")

func maintenanceProtocol(ctx context.Context) int {
	if runtime.GOOS != "windows" {
		return 1
	}
	launcher := nativeWindowsLauncher()
	if launcher == "" {
		return 0
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := command(probe, launcher, "--maintenance-contract")
	if err != nil || strings.TrimSpace(string(out)) != "aide-maintenance=1" {
		return 0
	}
	return 1
}

func maintenanceMessage(action string) (string, bool) {
	switch action {
	case "stop":
		return "停止 Aide？正在执行的任务和通话将中断，数据和镜像会保留。", true
	case "docker-clean":
		return "清理 Aide 的 Docker 环境？这会停止 Aide 并移除本安装的容器、专用镜像和构建器。持久数据和工作区会保留。", true
	case "clean-cache":
		return "清理 Docker 构建缓存？默认构建器由其他项目共享，未使用的构建缓存也会被清除。容器、镜像和卷会保留。", true
	}
	return "", false
}

func maintenanceResult(dir, id, action, state, message string) error {
	return localmounts.Write(filepath.Join(dir, "maintenance-result.json"), map[string]any{
		"id": id, "action": action, "state": state, "message": message, "updated": time.Now().Unix(),
	})
}

// Only the host companion can start a fixed operation. A separate process
// survives stopping this companion and records the outcome locally.
func dispatchMaintenance(root, docker, dir string) {
	if runtime.GOOS == "windows" {
		return // The Windows supervisor owns the process job and dispatches outside it.
	}
	raw, err := os.ReadFile(filepath.Join(dir, "maintenance-request.json"))
	var req request
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &req) != nil ||
		!maintenanceID.MatchString(req.ID) || time.Now().Unix()-req.Created < 0 || time.Now().Unix()-req.Created >= 180 {
		return
	}
	if _, ok := maintenanceMessage(req.Action); !ok {
		return
	}
	prior, _ := os.ReadFile(filepath.Join(dir, "maintenance-response.json"))
	var previous response
	if json.Unmarshal(prior, &previous) == nil && previous.ID == req.ID {
		return
	}
	// The host is authoritative even if another caller writes the request file.
	// Keep an active confirmation or operation from being replaced by a new one.
	active, _ := os.ReadFile(filepath.Join(dir, "maintenance-result.json"))
	var current struct {
		State   string `json:"state"`
		Updated int64  `json:"updated"`
	}
	if json.Unmarshal(active, &current) == nil && (current.State == "confirming" || current.State == "running") {
		age := time.Now().Unix() - current.Updated
		if current.Updated > 0 && age >= 0 && age < 1800 {
			return
		}
	}
	reply := filepath.Join(dir, "maintenance-response.json")
	if localmounts.Write(reply, response{ID: req.ID, State: "running"}) != nil {
		return
	}
	if maintenanceResult(dir, req.ID, req.Action, "confirming", "") != nil {
		return
	}
	executable, err := os.Executable()
	var log *os.File
	if err == nil {
		log, err = os.OpenFile(filepath.Join(dir, "maintenance.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	}
	if err == nil {
		defer log.Close()
		cmd := exec.Command(executable, "-root", root, "-docker", docker, "-mode", "maintenance-run",
			"-maintenance-action", req.Action, "-maintenance-id", req.ID)
		cmd.Stdout, cmd.Stderr = log, log
		detachBridge(cmd)
		err = cmd.Start()
		if err == nil {
			go func() { _ = cmd.Wait() }()
		}
	}
	if err != nil {
		_ = maintenanceResult(dir, req.ID, req.Action, "error", "无法启动本机维护进程，请查看维护日志")
	}
	_ = localmounts.Write(reply, response{ID: req.ID, State: "done"})
}

func confirmMaintenance(ctx context.Context, action string) (bool, error) {
	message, ok := maintenanceMessage(action)
	if !ok {
		return false, errors.New("unknown maintenance action")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat("/usr/bin/osascript"); err != nil {
			return false, err
		}
		cmd = exec.CommandContext(ctx, "/usr/bin/osascript", "-e",
			fmt.Sprintf("display dialog %q buttons {\"取消\", \"确认\"} default button \"取消\" cancel button \"取消\"", message))
	case "linux":
		if tool, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.CommandContext(ctx, tool, "--question", "--title=Aide 运行维护", "--text="+message, "--default-cancel")
		} else if tool, err := exec.LookPath("kdialog"); err == nil {
			cmd = exec.CommandContext(ctx, tool, "--title", "Aide 运行维护", "--yesno", message)
		} else {
			return false, errors.New("本机缺少可用的确认窗口，请在图形桌面运行 Aide")
		}
	default:
		return false, errors.New("本机不支持此确认窗口")
	}
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, nil
	}
	return false, err
}

func runMaintenance(root, docker, id, action string) {
	if !maintenanceID.MatchString(id) {
		return
	}
	if _, ok := maintenanceMessage(action); !ok {
		return
	}
	dir := filepath.Join(root, ".aide-data/storage/data/local-mounts")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	approved, err := confirmMaintenance(ctx, action)
	if err != nil {
		_ = maintenanceResult(dir, id, action, "error", err.Error())
		return
	}
	if !approved {
		_ = maintenanceResult(dir, id, action, "cancelled", "操作已取消")
		return
	}
	// Ask the native desktop to preserve any unsaved work before stopping.
	if action != "clean-cache" {
		var quit *exec.Cmd
		if runtime.GOOS == "darwin" {
			script := filepath.Join(root, "scripts/build-macos-desktop.py")
			if _, statErr := os.Stat(script); statErr == nil {
				quit = exec.CommandContext(ctx, "python3", script, "--root", root, "--prepare-quit")
			}
		} else if runtime.GOOS == "linux" {
			script := filepath.Join(root, "scripts/linux-desktop.py")
			if _, statErr := os.Stat(script); statErr == nil {
				quit = exec.CommandContext(ctx, "python3", script, "--prepare-update")
			}
		}
		if quit != nil {
			quit.Stdout, quit.Stderr = os.Stdout, os.Stderr
			if err := quit.Run(); err != nil {
				_ = maintenanceResult(dir, id, action, "cancelled", "工作台未确认退出，维护已取消")
				return
			}
		}
	}
	_ = maintenanceResult(dir, id, action, "running", "")
	operation := action
	if action == "docker-clean" {
		operation = "docker_clean"
	}
	python, err := exec.LookPath("python3")
	if err == nil {
		cmd := exec.CommandContext(ctx, python, filepath.Join(root, "scripts/launcher.py"), operation)
		cmd.Env = append(os.Environ(), "AIDE_DOCKER_BIN="+docker, "DOCKER_BIN="+docker)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		err = cmd.Run()
	}
	if err != nil {
		_ = maintenanceResult(dir, id, action, "error", "维护未完成，请查看本机维护日志")
		return
	}
	_ = maintenanceResult(dir, id, action, "done", "维护操作已完成")
}
