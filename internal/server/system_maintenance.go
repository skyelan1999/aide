package server

import (
	"aide/internal/localmounts"
	"errors"
	"net/http"
	"path/filepath"
	"time"
)

// Maintenance is dispatched to the host companion. The host asks for consent
// before running any fixed operation, including requests written outside the UI.
func (a *App) systemMaintenance(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	dir := a.localMountDir()
	host := readMountObject(filepath.Join(dir, "host.json"))
	updated, _ := host["updated"].(float64)
	age := time.Now().Unix() - int64(updated)
	ready := updated != 0 && age >= 0 && age < 12 && host["maintenanceProtocol"] == float64(2)
	sourceAvailable, _ := host["sourceAvailable"].(bool)
	gitUpdateAvailable, _ := host["gitUpdateAvailable"].(bool)
	gitUpdateAvailable = ready && sourceAvailable && gitUpdateAvailable
	result := readMountObject(filepath.Join(dir, "maintenance-result.json"))
	reply := readMountObject(filepath.Join(dir, "maintenance-response.json"))
	if r.Method == http.MethodGet {
		jsonOut(w, 200, map[string]any{"hostReady": ready, "sourceAvailable": sourceAvailable, "gitUpdateAvailable": gitUpdateAvailable, "response": reply, "result": result})
		return
	}
	var input struct{ Action string }
	if err := decode(w, r, &input); err != nil {
		fail(w, 400, err)
		return
	}
	switch input.Action {
	case "stop", "docker-clean", "clean-cache", "clean", "verify", "source-update":
	default:
		fail(w, 400, errors.New("未知维护操作"))
		return
	}
	if !ready {
		fail(w, 409, errors.New("本机维护服务未连接，请使用新版启动器重新启动 Aide"))
		return
	}
	if input.Action == "clean" && !sourceAvailable {
		fail(w, 409, errors.New("清理并重新构建仅适用于源码安装"))
		return
	}
	if input.Action == "source-update" && !gitUpdateAvailable {
		fail(w, 409, errors.New("拉取并构建仅适用于 Git 管理的源码安装，且需要新版维护服务"))
		return
	}
	request := readMountObject(filepath.Join(dir, "maintenance-request.json"))
	if created, ok := request["created"].(float64); ok {
		elapsed := time.Now().Unix() - int64(created)
		if elapsed >= 0 && elapsed < 180 && (reply["id"] != request["id"] || reply["state"] == "running") {
			fail(w, 409, errors.New("已有维护操作等待本机处理"))
			return
		}
	}
	if state, _ := result["state"].(string); state == "confirming" || state == "running" {
		if stamp, ok := result["updated"].(float64); ok {
			age := time.Now().Unix() - int64(stamp)
			if stamp > 0 && age >= 0 && age < 1800 {
				fail(w, 409, errors.New("已有维护操作正在进行"))
				return
			}
		}
	}
	id := newID()
	if err := localmounts.Write(filepath.Join(dir, "maintenance-request.json"), map[string]any{
		"id": id, "action": input.Action, "created": time.Now().Unix(),
	}); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 202, map[string]string{"id": id})
}
