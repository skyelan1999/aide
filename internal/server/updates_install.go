package server

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ===== 更新包上传、暂存与在线安装（自 updates.go 拆出，内容与顺序不变）=====

func (a *App) updateSlots(w http.ResponseWriter, _ *http.Request) {
	a.updatesMu.Lock()
	defer a.updatesMu.Unlock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, map[string]any{
		"version": state.Version, "activeSlot": state.ActiveSlot, "slots": state.Slots,
		"pending": state.Pending, "download": state.Download, "lastMessage": state.LastMessage, "updatedAt": state.UpdatedAt,
		"runtimeMode": a.updateRuntimeMode(),
	})
}

func (a *App) uploadUpdatePackage(w http.ResponseWriter, r *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, updatePackageMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		fail(w, 413, errors.New("升级包超过 2 GiB 或 multipart 数据无效"))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	if err := os.MkdirAll(a.updatePackagesPath(), 0700); err != nil {
		fail(w, 500, err)
		return
	}
	tmp, err := os.CreateTemp(a.updatePackagesPath(), ".upload-*.zip")
	if err != nil {
		fail(w, 500, err)
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	packagePath := tmpPath
	if files := r.MultipartForm.File["package"]; len(files) > 0 {
		if len(files) != 1 || !strings.EqualFold(filepath.Ext(files[0].Filename), ".zip") {
			_ = tmp.Close()
			fail(w, 400, errors.New("请选择一个 aide 应用内升级 ZIP 包，不能选择平台启动器 ZIP"))
			return
		}
		file, err := files[0].Open()
		if err != nil {
			_ = tmp.Close()
			fail(w, 400, errors.New("读取升级 ZIP 包失败"))
			return
		}
		n, copyErr := io.Copy(tmp, io.LimitReader(file, updatePackageMaxBytes+1))
		closeFileErr := file.Close()
		closeErr := tmp.Close()
		if copyErr != nil || closeFileErr != nil || closeErr != nil {
			fail(w, 500, errors.New("保存升级包失败"))
			return
		}
		if n > updatePackageMaxBytes {
			fail(w, 413, errors.New("升级包超过 2 GiB"))
			return
		}
	} else if files := r.MultipartForm.File["files"]; len(files) > 0 {
		var paths []string
		if err := json.Unmarshal([]byte(r.FormValue("paths")), &paths); err != nil || len(paths) != len(files) {
			_ = tmp.Close()
			fail(w, 400, errors.New("无法读取所选升级文件夹，请重新选择完整文件夹"))
			return
		}
		if err := tmp.Close(); err != nil {
			fail(w, 500, errors.New("准备升级文件夹失败"))
			return
		}
		if err := zipUpdateFolder(files, paths, tmpPath); err != nil {
			var maxErr *updatePackageSizeError
			if errors.As(err, &maxErr) {
				fail(w, 413, errors.New("升级文件夹超过 2 GiB"))
			} else {
				fail(w, 400, err)
			}
			return
		}
	} else {
		_ = tmp.Close()
		fail(w, 400, errors.New("请选择 aide 应用内升级 ZIP 包，或选择解压后的完整升级文件夹"))
		return
	}
	manifest, imageHash, err := validateUpdatePackage(packagePath)
	if err != nil && len(r.MultipartForm.File["package"]) == 1 {
		// A full release bundle is both a first-run runtime package and an
		// upgrade source. Normalize its embedded docker-images/ payload back to
		// the small, strict updater archive stored for the host agent.
		normalizedPath := tmpPath + ".payload.zip"
		defer os.Remove(normalizedPath)
		if normalizeEmbeddedUpdatePackage(tmpPath, normalizedPath) == nil {
			if _, _, normalizedErr := validateUpdatePackage(normalizedPath); normalizedErr == nil {
				packagePath = normalizedPath
				manifest, imageHash, err = validateUpdatePackage(packagePath)
			}
		}
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	if manifest.Platform != runtimePlatform() {
		fail(w, 400, fmt.Errorf("升级包平台 %s 与当前运行镜像 %s 不匹配", manifest.Platform, runtimePlatform()))
		return
	}
	if !releaseTagPattern.MatchString(manifest.ReleaseTag) {
		fail(w, 400, errors.New("升级包版本标记无效"))
		return
	}
	if err := a.stageUpdatePackage(packagePath, manifest, imageHash, ""); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "保存升级包") || strings.Contains(err.Error(), "编号") {
			status = http.StatusInternalServerError
		}
		fail(w, status, err)
		return
	}
	a.updatesMu.Lock()
	state, err := a.loadUpdateStateLocked()
	a.updatesMu.Unlock()
	if err != nil {
		fail(w, 500, err)
		return
	}
	target := inactiveSlot(state.ActiveSlot)
	jsonOut(w, http.StatusCreated, map[string]any{"packageId": state.Slots[target].PackageID, "targetSlot": target, "slot": state.Slots[target]})
}

func (a *App) installUpdateOnline(w http.ResponseWriter, r *http.Request) {
	if !a.requireReleaseUpdateRuntime(w) {
		return
	}
	var req struct {
		Tag string `json:"tag"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil || !releaseTagPattern.MatchString(req.Tag) {
		fail(w, http.StatusBadRequest, errors.New("Release 版本标记无效"))
		return
	}
	a.updatesMu.Lock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		a.updatesMu.Unlock()
		fail(w, 500, err)
		return
	}
	if state.Pending != nil {
		a.updatesMu.Unlock()
		fail(w, 409, errors.New("当前有槽切换正在进行，请等待结束后再安装"))
		return
	}
	if state.Download != nil && state.Download.Status != "failed" && state.Download.Status != "complete" {
		a.updatesMu.Unlock()
		fail(w, 409, errors.New("已有 Release 下载正在进行"))
		return
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		a.updatesMu.Unlock()
		fail(w, 500, errors.New("创建下载操作编号失败"))
		return
	}
	id := hex.EncodeToString(idBytes[:])
	state.Download = &updateOperation{ID: id, Target: inactiveSlot(state.ActiveSlot), Status: "queued", Message: "等待开始官方 Release 下载", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	state.LastMessage = "等待开始官方 Release 下载"
	if err := a.saveUpdateStateLocked(state); err != nil {
		a.updatesMu.Unlock()
		fail(w, 500, err)
		return
	}
	a.updatesMu.Unlock()
	go a.runOnlineUpdateDownload(req.Tag, id)
	jsonOut(w, http.StatusAccepted, map[string]any{"status": "queued", "operationId": id, "targetSlot": state.Download.Target})
}

func (a *App) runOnlineUpdateDownload(tag, operationID string) {
	setProgress := func(status string, progress int, message string) bool {
		a.updatesMu.Lock()
		defer a.updatesMu.Unlock()
		state, err := a.loadUpdateStateLocked()
		if err != nil || state.Download == nil || state.Download.ID != operationID {
			return false
		}
		state.Download.Status, state.Download.Progress, state.Download.Message = status, progress, message
		state.LastMessage = message
		return a.saveUpdateStateLocked(state) == nil
	}
	failDownload := func(err error) {
		msg := "Release 在线安装失败：" + err.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
		setProgress("failed", 0, msg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if !setProgress("looking-up", 1, "正在读取官方 Release 信息") {
		return
	}
	releases, err := a.officialReleases(ctx)
	if err != nil {
		failDownload(err)
		return
	}
	var selected *githubRelease
	for i := range releases {
		if releases[i].TagName == tag && !releases[i].Draft {
			selected = &releases[i]
			break
		}
	}
	if selected == nil {
		failDownload(errors.New("官方 Release 中找不到所选版本"))
		return
	}
	assetName, assetURL := releaseBundleForPlatform(*selected, runtimePlatform())
	if assetURL == "" {
		failDownload(errors.New("所选 Release 没有当前平台的应用内升级包"))
		return
	}
	var asset releaseAsset
	for _, v := range selected.Assets {
		if v.BrowserDownloadURL == assetURL {
			asset = v
			break
		}
	}
	for _, url := range releaseDownloadURLs(asset) {
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		if !setProgress("downloading", 2, "正在从官方 Release 下载 "+assetName) {
			return
		}
		err = a.downloadAndStageUpdate(ctx, url, tag, asset.Digest, operationID, setProgress)
		if err == nil {
			return
		}
		var fatal fatalUpdateError
		if errors.As(err, &fatal) {
			break
		}
	}
	failDownload(err)
}

// Never repeat a failed local write or slot transition against another source.
type fatalUpdateError struct{ error }

func (a *App) downloadAndStageUpdate(ctx context.Context, assetURL, tag, digest, operationID string, setProgress func(string, int, string) bool) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "aide-update-installer")
	resp, err := downloadWithIdleTimeout(a.releaseClient(), req, sourceIdleTimeout)
	if err != nil {
		return errors.New("无法连接升级包来源或下载超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载服务返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > updatePackageMaxBytes {
		return errors.New("升级包超过 2 GiB")
	}
	if err := os.MkdirAll(a.updatePackagesPath(), 0700); err != nil {
		return fatalUpdateError{errors.New("无法准备升级包目录")}
	}
	tmp, err := os.CreateTemp(a.updatePackagesPath(), ".online-*.zip")
	if err != nil {
		return fatalUpdateError{errors.New("无法创建升级包临时文件")}
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	hasher := sha256.New()
	var received int64
	buf := make([]byte, 1<<20)
	lastPercent := -1
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			received += int64(n)
			_, _ = hasher.Write(buf[:n])
			if received > updatePackageMaxBytes {
				_ = tmp.Close()
				return errors.New("升级包超过 2 GiB")
			}
			if _, err = tmp.Write(buf[:n]); err != nil {
				_ = tmp.Close()
				return fatalUpdateError{errors.New("保存下载内容失败")}
			}
			percent := 0
			if resp.ContentLength > 0 {
				percent = int(float64(received) / float64(resp.ContentLength) * 78)
				if percent > 78 {
					percent = 78
				}
			}
			if percent != lastPercent {
				if !setProgress("downloading", percent, fmt.Sprintf("正在下载官方升级包：%.1f / %.1f MiB", float64(received)/(1<<20), float64(maxInt64(resp.ContentLength, 0))/(1<<20))) {
					_ = tmp.Close()
					return fatalUpdateError{context.Canceled}
				}
				lastPercent = percent
			}
		}
		if readErr == io.EOF {
			if resp.ContentLength > 0 && resp.ContentLength != received {
				_ = tmp.Close()
				return io.ErrUnexpectedEOF
			}
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			return errors.New("下载升级包中断")
		}
	}
	if err := tmp.Close(); err != nil {
		return fatalUpdateError{errors.New("完成升级包写入失败")}
	}
	if digest != "" && digest != "sha256:"+hex.EncodeToString(hasher.Sum(nil)) {
		return errors.New("发布包 SHA256 与官方摘要不匹配")
	}
	setProgress("verifying", 82, "下载完成，正在校验发布包 SHA256 与镜像清单")
	packagePath := tmpPath
	manifest, imageHash, err := validateUpdatePackage(packagePath)
	if err != nil {
		normalized := tmpPath + ".payload.zip"
		defer os.Remove(normalized)
		if normalizeEmbeddedUpdatePackage(tmpPath, normalized) == nil {
			packagePath = normalized
			manifest, imageHash, err = validateUpdatePackage(packagePath)
		}
	}
	if err != nil {
		return err
	}
	if manifest.ReleaseTag != tag || manifest.Platform != runtimePlatform() {
		return errors.New("升级包版本或平台与所选 Release 不匹配")
	}
	if !setProgress("staging", 94, "校验通过，正在写入非活动槽") {
		return fatalUpdateError{context.Canceled}
	}
	if err := a.stageUpdatePackage(packagePath, manifest, imageHash, operationID); err != nil {
		return fatalUpdateError{err}
	}
	return nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (a *App) stageUpdatePackage(packagePath string, manifest updatePackageManifest, imageHash, downloadOperationID string) error {
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return errors.New("创建升级包编号失败")
	}
	packageID := hex.EncodeToString(idBytes[:])
	storedPath := filepath.Join(a.updatePackagesPath(), packageID+".zip")
	a.updatesMu.Lock()
	defer a.updatesMu.Unlock()
	state, err := a.loadUpdateStateLocked()
	if err != nil {
		return err
	}
	if state.Pending != nil {
		return errors.New("当前有槽切换正在进行，请等待结束后再添加软件包")
	}
	if downloadOperationID == "" && state.Download != nil && state.Download.Status != "failed" && state.Download.Status != "complete" {
		return errors.New("正在从官方 Release 下载升级包，请等待下载完成")
	}
	if downloadOperationID != "" && (state.Download == nil || state.Download.ID != downloadOperationID) {
		return errors.New("Release 下载操作已结束")
	}
	target := inactiveSlot(state.ActiveSlot)
	oldPackageID := state.Slots[target].PackageID
	if err := os.Rename(packagePath, storedPath); err != nil {
		return errors.New("保存升级包失败")
	}
	state.Slots[target] = updateSlot{Version: strings.TrimPrefix(manifest.ReleaseTag, "v"), Tag: manifest.ReleaseTag, ImageRef: slotImageRef(target), ImageID: manifest.ImageID, Platform: manifest.Platform, PackageID: packageID, ImageSHA256: imageHash}
	if downloadOperationID != "" {
		state.Download.Status = "complete"
		state.Download.Progress = 100
		state.Download.Message = "升级包已校验并暂存到槽 " + target
	}
	if downloadOperationID == "" {
		state.Download = nil
	}
	state.LastMessage = "升级包已校验并暂存到槽 " + target
	if err := a.saveUpdateStateLocked(state); err != nil {
		_ = os.Remove(storedPath)
		return err
	}
	if oldPackageID != "" && oldPackageID != packageID {
		_ = os.Remove(filepath.Join(a.updatePackagesPath(), oldPackageID+".zip"))
	}
	return nil
}

// normalizeEmbeddedUpdatePackage extracts exactly one sibling set of
// manifest.json, SHA256SUMS, and *-image.tar.gz from a full runtime ZIP. It
// never writes archive paths to disk and emits the same normalized three-file
// ZIP accepted by validateUpdatePackage and consumed by the host agents.
func normalizeEmbeddedUpdatePackage(source, destination string) error {
	zr, err := zip.OpenReader(source)
	if err != nil {
		return errors.New("升级包不是有效 ZIP")
	}
	defer zr.Close()
	type candidate struct {
		entries map[string]*zip.File
		total   uint64
	}
	candidates := map[string]*candidate{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.ReplaceAll(f.Name, "\\", "/")
		clean := path.Clean(name)
		if name == "" || strings.HasPrefix(name, "/") || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			continue
		}
		base := path.Base(clean)
		if base != "manifest.json" && base != "SHA256SUMS" && !strings.HasSuffix(base, "-image.tar.gz") {
			continue
		}
		parent := path.Dir(clean)
		group := candidates[parent]
		if group == nil {
			group = &candidate{entries: map[string]*zip.File{}}
			candidates[parent] = group
		}
		if group.entries[base] != nil || f.UncompressedSize64 > uint64(updatePackageMaxBytes) {
			return errors.New("完整运行包中的升级文件重复或过大")
		}
		group.entries[base] = f
		group.total += f.UncompressedSize64
	}
	var selected *candidate
	for _, group := range candidates {
		if group.entries["manifest.json"] == nil || group.entries["SHA256SUMS"] == nil {
			continue
		}
		images := 0
		for name := range group.entries {
			if strings.HasSuffix(name, "-image.tar.gz") {
				images++
			}
		}
		if images != 1 {
			continue
		}
		if selected != nil {
			return errors.New("完整运行包中发现多个升级文件夹")
		}
		selected = group
	}
	if selected == nil || selected.total > uint64(updatePackageMaxBytes) {
		return errors.New("完整运行包中未找到唯一、完整的升级文件夹")
	}
	w, err := os.Create(destination)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	for _, name := range []string{"manifest.json", "SHA256SUMS"} {
		if err = copyUpdateEntry(zw, name, selected.entries[name]); err != nil {
			break
		}
	}
	if err == nil {
		for name, entry := range selected.entries {
			if strings.HasSuffix(name, "-image.tar.gz") {
				err = copyUpdateEntry(zw, name, entry)
				break
			}
		}
	}
	zipErr := zw.Close()
	fileErr := w.Close()
	if err != nil {
		return err
	}
	if zipErr != nil || fileErr != nil {
		return errors.New("无法整理完整运行包中的升级文件")
	}
	return nil
}

func copyUpdateEntry(zw *zip.Writer, name string, source *zip.File) error {
	if source == nil {
		return errors.New("完整运行包升级文件不完整")
	}
	header := &zip.FileHeader{Name: name, Method: zip.Store}
	entry, err := zw.CreateHeader(header)
	if err != nil {
		return err
	}
	r, err := source.Open()
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(entry, io.LimitReader(r, updatePackageMaxBytes+1))
	closeErr := r.Close()
	if copyErr != nil || closeErr != nil {
		return errors.New("读取完整运行包升级文件失败")
	}
	return nil
}

type updatePackageSizeError struct{}

func (*updatePackageSizeError) Error() string { return "update package exceeds size limit" }

// zipUpdateFolder rebuilds the exact three-entry update archive from a browser
// directory upload. The browser locates and submits only the three package
// files from one shared parent directory; their paths are validated and never
// used as ZIP paths.
func zipUpdateFolder(files []*multipart.FileHeader, paths []string, destination string) error {
	if len(paths) != len(files) || len(files) < 3 || len(files) > 64 {
		return errors.New("升级文件夹必须只包含 manifest.json、SHA256SUMS 和一个 Docker 镜像归档")
	}
	w, err := os.Create(destination)
	if err != nil {
		return errors.New("创建升级文件夹临时包失败")
	}
	zw := zip.NewWriter(w)
	var total int64
	parent := ""
	parentSet := false
	seen := map[string]bool{}
	for i, fh := range files {
		rel := strings.ReplaceAll(paths[i], `\`, "/")
		if rel == "" || strings.HasPrefix(rel, "/") {
			err = errors.New("升级文件夹包含无效文件路径")
			break
		}
		parts := strings.Split(rel, "/")
		for _, part := range parts {
			if part == "" || part == "." || part == ".." {
				err = errors.New("升级文件夹包含无效文件路径")
				break
			}
		}
		if err != nil {
			break
		}
		name := parts[len(parts)-1]
		if name == ".DS_Store" || strings.HasPrefix(name, "._") || slices.Contains(parts, "__MACOSX") {
			continue
		}
		currentParent := strings.Join(parts[:len(parts)-1], "/")
		if !parentSet {
			parent = currentParent
			parentSet = true
		} else if currentParent != parent {
			err = errors.New("请选择同一个完整升级文件夹中的文件")
			break
		}
		if name != "manifest.json" && name != "SHA256SUMS" && !strings.HasSuffix(name, "-image.tar.gz") {
			err = errors.New("升级文件夹必须只包含 manifest.json、SHA256SUMS 和一个 Docker 镜像归档")
			break
		}
		if seen[name] {
			err = errors.New("升级文件夹包含重复文件")
			break
		}
		seen[name] = true
		if total+fh.Size > updatePackageMaxBytes {
			err = &updatePackageSizeError{}
			break
		}
		total += fh.Size
		entry, createErr := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if createErr != nil {
			err = errors.New("写入升级文件夹失败")
			break
		}
		reader, openErr := fh.Open()
		if openErr != nil {
			err = errors.New("读取升级文件夹失败")
			break
		}
		written, copyErr := io.Copy(entry, io.LimitReader(reader, updatePackageMaxBytes+1))
		closeErr := reader.Close()
		if copyErr != nil || closeErr != nil || written != fh.Size {
			err = errors.New("读取升级文件夹中的文件失败")
			break
		}
	}
	if err == nil && (!seen["manifest.json"] || !seen["SHA256SUMS"] || len(seen) != 3) {
		err = errors.New("升级文件夹必须包含 manifest.json、SHA256SUMS 和一个 Docker 镜像归档")
	}
	zipErr := zw.Close()
	fileErr := w.Close()
	if err != nil {
		return err
	}
	if zipErr != nil || fileErr != nil {
		return errors.New("完成升级文件夹打包失败")
	}
	return nil
}

func validateUpdatePackage(path string) (updatePackageManifest, string, error) {
	var manifest updatePackageManifest
	zr, err := zip.OpenReader(path)
	if err != nil {
		return manifest, "", errors.New("升级包不是有效 ZIP")
	}
	defer zr.Close()
	if len(zr.File) != 3 {
		return manifest, "", errors.New("升级包必须恰好包含 manifest.json、SHA256SUMS 和一个镜像归档")
	}
	entries := map[string]*zip.File{}
	var total uint64
	for _, f := range zr.File {
		if f.Name != "manifest.json" && f.Name != "SHA256SUMS" && !strings.HasSuffix(f.Name, "-image.tar.gz") {
			return manifest, "", errors.New("升级包包含不支持的文件")
		}
		if _, exists := entries[f.Name]; exists || f.UncompressedSize64 > uint64(updatePackageMaxBytes) {
			return manifest, "", errors.New("升级包文件重复或过大")
		}
		entries[f.Name] = f
		total += f.UncompressedSize64
	}
	if total > uint64(updatePackageMaxBytes) {
		return manifest, "", errors.New("升级包解压后超过 2 GiB")
	}
	readEntry := func(name string, limit int64) ([]byte, error) {
		entry := entries[name]
		if entry == nil || entry.UncompressedSize64 > uint64(limit) {
			return nil, errors.New("升级包缺少必需文件或文件过大：" + name)
		}
		rc, err := entry.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, limit+1))
	}
	manifestBytes, err := readEntry("manifest.json", 32<<10)
	if err != nil || json.Unmarshal(manifestBytes, &manifest) != nil || manifest.Format != "aide-update-package" || manifest.Version != 1 {
		return manifest, "", errors.New("升级包 manifest 无效")
	}
	if !releaseTagPattern.MatchString(manifest.ReleaseTag) || !updateImageIDPattern.MatchString(manifest.ImageID) {
		return manifest, "", errors.New("升级包版本或 Docker image ID 无效")
	}
	arch := strings.TrimPrefix(manifest.Platform, "linux/")
	if arch != "arm64" && arch != "amd64" || manifest.Platform != "linux/"+arch {
		return manifest, "", errors.New("升级包平台不受支持")
	}
	expectedImageName := "aide-" + manifest.ReleaseTag + "-linux-" + arch + "-image.tar.gz"
	if manifest.ImageArchive != expectedImageName || entries[expectedImageName] == nil {
		return manifest, "", errors.New("升级包镜像文件名与清单不匹配")
	}
	sums, err := readEntry("SHA256SUMS", 1<<20)
	if err != nil {
		return manifest, "", err
	}
	var expectedHash string
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == expectedImageName {
			expectedHash = fields[0]
			break
		}
	}
	if !regexp.MustCompile(`^[a-fA-F0-9]{64}$`).MatchString(expectedHash) {
		return manifest, "", errors.New("SHA256SUMS 中缺少有效镜像校验值")
	}
	img, err := entries[expectedImageName].Open()
	if err != nil {
		return manifest, "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, img)
	closeErr := img.Close()
	if err != nil || closeErr != nil {
		return manifest, "", errors.New("无法读取升级镜像")
	}
	actualHash := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actualHash, expectedHash) {
		return manifest, "", errors.New("升级镜像 SHA256 不匹配")
	}
	return manifest, actualHash, nil
}
