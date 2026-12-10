package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ===== 槽位切换与更新代理接口（自 updates.go 拆出，内容与顺序不变）=====

func inactiveSlot(active string) string {
	if active == "A" {
		return "B"
	}
	return "A"
}

func slotImageRef(slot string) string { return "aide:slot-" + strings.ToLower(slot) }

func (a *App) switchUpdateSlot(w http.ResponseWriter, r *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	var req struct {
		Target string `json:"target"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
		fail(w, 400, errors.New("切换请求无效"))
		return
	}
	if req.Target != "A" && req.Target != "B" {
		fail(w, 400, errors.New("目标槽必须是 A 或 B"))
		return
	}
	a.updatesMu.Lock()
	defer a.updatesMu.Unlock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		fail(w, 500, err)
		return
	}
	if state.Pending != nil {
		fail(w, 409, errors.New("已有槽切换正在处理"))
		return
	}
	if req.Target == state.ActiveSlot {
		fail(w, 400, errors.New("该槽已经处于活动状态"))
		return
	}
	slot := state.Slots[req.Target]
	if slot.ImageID == "" || !updateImageIDPattern.MatchString(slot.ImageID) || slotImageRef(req.Target) != slot.ImageRef {
		fail(w, 400, errors.New("目标槽还没有可用的软件包"))
		return
	}
	opIDBytes := make([]byte, 16)
	if _, err := rand.Read(opIDBytes); err != nil {
		fail(w, 500, errors.New("创建切换操作编号失败"))
		return
	}
	state.Pending = &updateOperation{ID: hex.EncodeToString(opIDBytes), Target: req.Target, Status: "requested", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	state.LastMessage = "正在等待启动器切换到槽 " + req.Target
	if err := a.saveUpdateStateLocked(state); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 202, map[string]any{"status": "queued", "targetSlot": req.Target, "operationId": state.Pending.ID})
}

func (a *App) updateAgentCommand(w http.ResponseWriter, _ *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	a.updatesMu.Lock()
	defer a.updatesMu.Unlock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		fail(w, 500, err)
		return
	}
	if state.Pending == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	slot := state.Slots[state.Pending.Target]
	if slot.PackageID != "" && !updatePackageIDPattern.MatchString(slot.PackageID) || !updateImageIDPattern.MatchString(slot.ImageID) || slot.Tag == "" || !releaseTagPattern.MatchString(slot.Tag) {
		fail(w, 500, errors.New("目标槽元数据无效"))
		return
	}
	// Bash treats adjacent tab characters as one IFS separator. Use explicit
	// sentinels for optional package fields so manual activation commands keep
	// their columns aligned when no uploaded package is involved.
	packageID, imageSHA256 := slot.PackageID, slot.ImageSHA256
	if packageID == "" {
		packageID = "-"
	}
	if imageSHA256 == "" {
		imageSHA256 = "-"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", state.Pending.ID, state.Pending.Target, packageID, slot.Tag, slot.ImageID, slot.Platform, imageSHA256, slotImageRef(state.Pending.Target), slot.Version)
}

func (a *App) updateAgentProgress(w http.ResponseWriter, r *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	var req struct {
		OperationID string `json:"operationId"`
		Status      string `json:"status"`
		Progress    int    `json:"progress"`
		Message     string `json:"message"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil || len(req.Message) > 500 || req.Progress < 0 || req.Progress > 100 {
		fail(w, 400, errors.New("升级进度无效"))
		return
	}
	allowed := map[string]bool{"preparing": true, "downloading": true, "verifying": true, "importing": true, "activating": true, "health-check": true, "rollback": true}
	if !allowed[req.Status] {
		fail(w, 400, errors.New("升级阶段无效"))
		return
	}
	a.updatesMu.Lock()
	defer a.updatesMu.Unlock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		fail(w, 500, err)
		return
	}
	if state.Pending == nil || state.Pending.ID != req.OperationID {
		fail(w, 409, errors.New("升级操作已变化或不存在"))
		return
	}
	state.Pending.Status, state.Pending.Progress, state.Pending.Message = req.Status, req.Progress, req.Message
	state.LastMessage = req.Message
	if err := a.saveUpdateStateLocked(state); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, state.Pending)
}

func (a *App) downloadUpdatePackage(w http.ResponseWriter, r *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	id := r.PathValue("id")
	if !updatePackageIDPattern.MatchString(id) {
		fail(w, 404, errors.New("升级包不存在"))
		return
	}
	path := filepath.Join(a.updatePackagesPath(), id+".zip")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		fail(w, 404, errors.New("升级包不存在"))
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	http.ServeFile(w, r, path)
}

func (a *App) updateAgentResult(w http.ResponseWriter, r *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	var req struct {
		OperationID string `json:"operationId"`
		Success     bool   `json:"success"`
		Message     string `json:"message"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil || len(req.Message) > 1000 {
		fail(w, 400, errors.New("升级结果无效"))
		return
	}
	a.updatesMu.Lock()
	defer a.updatesMu.Unlock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		fail(w, 500, err)
		return
	}
	if state.Pending == nil || state.Pending.ID != req.OperationID {
		fail(w, 409, errors.New("升级操作已变化或不存在"))
		return
	}
	if req.Success {
		state.ActiveSlot = state.Pending.Target
		state.LastMessage = "已切换到槽 " + state.ActiveSlot
	} else {
		state.LastMessage = "槽切换失败：" + req.Message
	}
	state.Pending = nil
	if err := a.saveUpdateStateLocked(state); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, state)
}

func (a *App) updateAgentSync(w http.ResponseWriter, r *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	var req updateSlotsState
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		fail(w, 400, errors.New("启动器槽状态无效"))
		return
	}
	if req.ActiveSlot != "A" && req.ActiveSlot != "B" || req.Slots == nil {
		fail(w, 400, errors.New("启动器槽状态缺少活动槽"))
		return
	}
	for _, key := range []string{"A", "B"} {
		slot := req.Slots[key]
		if slot.ImageID != "" && (!updateImageIDPattern.MatchString(slot.ImageID) || slot.ImageRef != slotImageRef(key) || (slot.Platform != "linux/arm64" && slot.Platform != "linux/amd64") || (slot.Tag != "" && !releaseTagPattern.MatchString(slot.Tag)) || (slot.PackageID != "" && !updatePackageIDPattern.MatchString(slot.PackageID))) {
			fail(w, 400, errors.New("启动器槽镜像元数据无效"))
			return
		}
	}
	if req.Slots[req.ActiveSlot].ImageID == "" {
		fail(w, 400, errors.New("启动器活动槽缺少镜像 ID"))
		return
	}
	a.updatesMu.Lock()
	defer a.updatesMu.Unlock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		fail(w, 500, err)
		return
	}
	if state.Pending == nil {
		state.ActiveSlot = req.ActiveSlot
		state.LastMessage = "宿主启动器已同步当前活动槽"
	}
	// A launcher reports only its currently running image. Preserve the other
	// slot's package metadata, which was validated and stored by the upload API.
	active := req.Slots[req.ActiveSlot]
	if active.ImageID != "" {
		state.Slots[req.ActiveSlot] = active
	}
	if err := a.saveUpdateStateLocked(state); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, state)
}
