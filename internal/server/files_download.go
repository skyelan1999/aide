package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// ===== 下载、归档与解压（自 files.go 拆出，内容与顺序不变）=====

type archiveItem struct {
	name     string
	data     []byte // Compatibility for small in-memory producers and tests.
	filePath string
	size     int64
	spoolDir string
	dir      bool
}

func validArchivePath(p string) error {
	if p == "" || p == "." || path.Clean(p) != p {
		return errors.New("需要工作区内的文件或文件夹")
	}
	return safePath(p)
}

func archiveContentType(p string) string {
	if ct := mime.TypeByExtension(strings.ToLower(path.Ext(p))); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func archiveName(p string) string {
	name := path.Base(p)
	if name == "." || name == "/" || name == "" {
		return "download"
	}
	return name
}

func (a *App) sourceEntry(src Source, p string) (map[string]any, error) {
	items, err := a.listSourceDir(src, path.Dir(p))
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item["name"] == path.Base(p) {
			return item, nil
		}
	}
	return nil, os.ErrNotExist
}

func checkedRaw(b []byte) ([]byte, error) {
	return b, nil
}

// effectiveFileExt recognizes a backup by the type of the original file while
// retaining the actual .bak path for all reads and writes. Only one suffix is
// removed, matching the browser's preview routing.
func effectiveFileExt(p string) string {
	p = strings.ToLower(p)
	if !strings.HasSuffix(p, ".bak") {
		return path.Ext(p)
	}
	p = strings.TrimSuffix(p, ".bak")
	p = backupVersionSuffix.ReplaceAllString(p, "")
	return path.Ext(p)
}

var backupVersionSuffix = regexp.MustCompile(`(?:\.v\d+(?:\.\d+)*|\.pre-[^.]+)+$`)

func (a *App) downloadTarget(r *http.Request) (string, Source, bool, bool, error) {
	p := r.URL.Query().Get("path")
	if err := validArchivePath(p); err != nil {
		return "", Source{}, false, false, err
	}
	if sourceID := r.URL.Query().Get("source"); sourceID != "" {
		a.mu.Lock()
		src, ok := a.findSource(sourceID)
		a.mu.Unlock()
		if !ok || !src.Enabled {
			return "", Source{}, false, false, errors.New("来源不存在或已停用")
		}
		item, err := a.sourceEntry(src, p)
		if err != nil {
			return "", Source{}, false, false, err
		}
		dir, _ := item["dir"].(bool)
		return p, src, true, dir, nil
	}
	if r.URL.Query().Get("root") != "workspace" {
		return "", Source{}, false, false, errors.New("仅工作目录或引用支持下载")
	}
	info, err := a.workspaceFileProperties(p)
	if err != nil {
		return "", Source{}, false, false, err
	}
	dir, _ := info["dir"].(bool)
	return p, Source{}, false, dir, nil
}

func (a *App) downloadRaw(p string, src Source, hasSource bool) ([]byte, error) {
	var b []byte
	var err error
	if hasSource && src.Type == "mcp" {
		b, err = a.readSourceText(src, p)
	} else if hasSource {
		b, err = a.readSourceRaw(src, p)
	} else if a.workspaceMode() == "ssh" {
		// Archive/download inputs are relative to the selected workspace. The
		// legacy absolute-path text helper also serves explicit system caches,
		// so use the root-confined transfer channel for this file operation.
		b, err = a.readSFTPContent("workspace", sshControlSocket, nil, func(fs *transferFS) (transferFile, error) {
			return fs.Open(p, os.O_RDONLY)
		})
	} else {
		b, err = readRawBytes(a.workspace, p)
	}
	if err != nil {
		return nil, err
	}
	return checkedRaw(b)
}

func (a *App) downloadChildren(p string, src Source, hasSource bool) ([]map[string]any, error) {
	if hasSource {
		return a.listSourceDir(src, p)
	}
	return a.listWorkspaceDir(p)
}

func (a *App) collectArchive(p string, src Source, hasSource, dir bool) ([]archiveItem, error) {
	return a.collectArchiveContext(context.Background(), p, src, hasSource, dir)
}

func (a *App) collectArchiveContext(ctx context.Context, p string, src Source, hasSource, dir bool) (items []archiveItem, err error) {
	spoolDir, err := os.MkdirTemp("", "aide-archive-input-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(spoolDir)
		}
	}()
	sourceID := "workspace"
	if hasSource {
		sourceID = src.ID
	}
	var fs *transferFS
	if a.transferSourceStreaming(sourceID) {
		fs, err = a.streamTransferFS(ctx, sourceID, false)
		if err != nil {
			return nil, err
		}
		defer fs.Close()
	}
	var walk func(string, string, bool) error
	walk = func(actual, entry string, isDir bool) error {
		if err = ctx.Err(); err != nil {
			return err
		}
		if isDir {
			items = append(items, archiveItem{name: strings.TrimSuffix(entry, "/") + "/", spoolDir: spoolDir, dir: true})
			children, listErr := a.downloadChildren(actual, src, hasSource)
			if listErr != nil {
				return listErr
			}
			for _, child := range children {
				childPath, ok := child["path"].(string)
				if !ok || safePath(childPath) != nil {
					return errors.New("目录包含无效路径")
				}
				childName, _ := child["name"].(string)
				childDir, _ := child["dir"].(bool)
				if walkErr := walk(childPath, path.Join(entry, childName), childDir); walkErr != nil {
					return walkErr
				}
			}
			return nil
		}
		var filePath string
		var size int64
		if fs != nil {
			var input transferFile
			input, err = fs.Open(actual, os.O_RDONLY)
			if err == nil {
				filePath, size, err = spoolArchiveReaderContext(ctx, spoolDir, input)
				err = errors.Join(err, input.Close())
			}
		} else {
			// Legacy reference drivers expose byte slices rather than random-access
			// files. Keep their protocol compatibility without imposing a byte cap.
			var data []byte
			data, err = a.downloadRaw(actual, src, hasSource)
			if err == nil {
				filePath, size, err = spoolArchiveReaderContext(ctx, spoolDir, bytes.NewReader(data))
			}
		}
		if err != nil {
			return err
		}
		items = append(items, archiveItem{name: entry, filePath: filePath, size: size, spoolDir: spoolDir})
		return nil
	}
	if err = walk(p, archiveName(p), dir); err != nil {
		return nil, err
	}
	return items, nil
}

func (a *App) downloadFile(w http.ResponseWriter, r *http.Request) {
	if !a.transferSourceStreaming(r.URL.Query().Get("source")) {
		a.legacyReferenceDownload(w, r)
		return
	}
	p, _, _, dir, err := a.downloadTarget(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if dir || r.URL.Query().Get("archive") == "1" {
		a.legacyLargeArchive(w, r, p)
		return
	}
	a.streamFileDownload(w, r)
}

func (a *App) legacyReferenceDownload(w http.ResponseWriter, r *http.Request) {
	p, src, hasSource, dir, err := a.downloadTarget(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	archive := r.URL.Query().Get("archive") == "1" || dir
	name := archiveName(p)
	var body []byte
	if archive {
		items, err := a.collectArchiveContext(r.Context(), p, src, hasSource, dir)
		if err != nil {
			fail(w, 400, err)
			return
		}
		defer cleanupArchiveItems(items)
		tmp, err := os.CreateTemp("", "aide-archive-download-*")
		if err != nil {
			fail(w, 500, err)
			return
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		defer tmp.Close()
		if err = encodeArchiveFormatTo(r.Context(), items, "zip", tmp); err != nil {
			fail(w, 500, err)
			return
		}
		if _, err = tmp.Seek(0, io.SeekStart); err != nil {
			fail(w, 500, err)
			return
		}
		name += ".zip"
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		_, _ = io.Copy(w, tmp)
		return
	} else {
		body, err = a.downloadRaw(p, src, hasSource)
		if err != nil {
			fail(w, 400, err)
			return
		}
		w.Header().Set("Content-Type", archiveContentType(p))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Write(body)
}

// createWorkspaceArchive writes the generated ZIP alongside its source instead of returning it as a download.
func (a *App) createWorkspaceArchive(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Root   string `json:"root"`
		Source string `json:"source"`
		Path   string `json:"path"`
		Format string `json:"format"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, errors.New("请求格式错误"))
		return
	}
	if body.Source != "" {
		a.sourceFileActionFormatContext(r.Context(), w, body.Root, body.Source, body.Path, "archive", "", body.Format)
		return
	}
	if body.Root != "workspace" || validArchivePath(body.Path) != nil {
		fail(w, 400, errors.New("需要工作目录中的文件或文件夹"))
		return
	}
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	info, err := a.workspaceFileProperties(body.Path)
	if err != nil {
		fail(w, 400, err)
		return
	}
	dir, _ := info["dir"].(bool)
	format, err := normalizeArchiveFormat(body.Format)
	if err != nil {
		fail(w, 400, err)
		return
	}
	items, err := a.collectArchiveContext(r.Context(), body.Path, Source{}, false, dir)
	if err != nil {
		fail(w, 400, err)
		return
	}
	defer cleanupArchiveItems(items)
	dest := archiveNameForFormat(body.Path, format)
	fs, err := a.streamTransferFS(r.Context(), "workspace", true)
	if err != nil {
		fail(w, 400, err)
		return
	}
	defer fs.Close()
	if err = writeArchiveToTransferFS(r.Context(), fs, dest, items, format); err != nil {
		status := 500
		if errors.Is(err, os.ErrExist) {
			status = 409
		}
		fail(w, status, err)
		return
	}
	jsonOut(w, 200, map[string]string{"path": dest})
}

type extractedArchiveFile struct {
	path     string
	data     []byte // Compatibility for small in-memory producers and tests.
	filePath string
	size     int64
	spoolDir string
	dir      bool
}

func cleanArchiveEntryPath(raw string, isDir bool) (string, error) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", errors.New("ZIP 包含不安全路径")
	}
	// ZIP names should use '/', but archives produced on Windows sometimes use
	// '\\' or prefix entries with './'. Normalize those harmless forms before
	// applying traversal checks; never let a drive, rooted, or parent path through.
	name := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(name, "/") {
		return "", errors.New("ZIP 包含不安全路径")
	}
	first := strings.SplitN(name, "/", 2)[0]
	if len(first) >= 2 && ((first[0] >= 'A' && first[0] <= 'Z') || (first[0] >= 'a' && first[0] <= 'z')) && first[1] == ':' {
		return "", errors.New("ZIP 包含不安全路径")
	}
	parts := strings.Split(name, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", errors.New("ZIP 包含不安全路径")
		default:
			cleanParts = append(cleanParts, part)
		}
	}
	name = strings.Join(cleanParts, "/")
	if name == "" && isDir {
		return "", nil // Ignore an archive's harmless explicit current-directory entry.
	}
	if name == "" || path.Clean(name) != name || safePath(name) != nil {
		return "", errors.New("ZIP 包含不安全路径")
	}
	return name, nil
}

func availableArchiveDestination(base string, exists func(string) bool) (string, error) {
	if !exists(base) {
		return base, nil
	}
	parent, name := path.Dir(base), path.Base(base)
	for suffix := 2; suffix <= 10000; suffix++ {
		candidate := path.Join(parent, name+" ("+strconv.Itoa(suffix)+")")
		if !exists(candidate) {
			return candidate, nil
		}
	}
	return "", errors.New("找不到可用的解压目标目录")
}

func (a *App) extractArchive(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Root   string `json:"root"`
		Source string `json:"source"`
		Path   string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, errors.New("请求格式错误"))
		return
	}
	if body.Source != "" {
		a.sourceFileActionContext(r.Context(), w, body.Root, body.Source, body.Path, "extract", "")
		return
	}
	if body.Root != "workspace" || validArchivePath(body.Path) != nil || archiveExtension(body.Path) == "" {
		fail(w, 400, errors.New("需要工作目录中的受支持归档文件"))
		return
	}
	fs, err := a.streamTransferFS(r.Context(), "workspace", true)
	if err != nil {
		fail(w, 400, err)
		return
	}
	defer fs.Close()
	input, err := fs.Open(body.Path, os.O_RDONLY)
	if err != nil {
		fail(w, 400, err)
		return
	}
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = input.Close()
		fail(w, 400, errors.New("归档输入不是普通文件"))
		return
	}
	files, err := readArchiveFilesFromReader(r.Context(), input, info.Size(), body.Path)
	closeErr := input.Close()
	if err = errors.Join(err, closeErr); err != nil {
		fail(w, 400, err)
		return
	}
	defer cleanupExtractedArchive(files)
	destBase := path.Join(path.Dir(body.Path), archiveDestinationName(body.Path))
	if err := validArchivePath(destBase); err != nil {
		fail(w, 400, err)
		return
	}
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	var lookupErr error
	dest, err := availableArchiveDestination(destBase, func(candidate string) bool {
		if lookupErr != nil {
			return true
		}
		_, statErr := fs.Stat(candidate)
		if statErr != nil && !os.IsNotExist(statErr) {
			lookupErr = statErr
		}
		return statErr == nil
	})
	if lookupErr != nil {
		fail(w, 400, lookupErr)
		return
	}
	if err != nil {
		fail(w, 409, err)
		return
	}
	if err = writeExtractedArchiveContext(r.Context(), fs, dest, files); err != nil {
		status := 500
		if fs.root == nil {
			status = 400
		}
		if errors.Is(err, os.ErrExist) {
			status = 409
		}
		fail(w, status, err)
		return
	}
	jsonOut(w, 200, map[string]string{"path": dest})
}
