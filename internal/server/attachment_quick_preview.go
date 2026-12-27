package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Quick previews are read-only, bounded, and never invoke a plugin or converter.
const attachmentPreviewPrefix = 64 << 10
const attachmentPreviewFileLimit = 8 << 20

var attachmentPreviewSlots = make(chan struct{}, 3)

func attachmentQuickKind(p string) string {
	switch effectiveFileExt(p) {
	case ".pp":
		return "project"
	case ".md", ".markdown", ".mdown":
		return "markdown"
	case ".csv", ".tsv":
		return "table"
	case ".txt", ".log", ".json", ".jsonl", ".yaml", ".yml", ".toml", ".ini", ".xml", ".html", ".css", ".js", ".ts", ".tsx", ".jsx", ".go", ".py", ".java", ".c", ".h", ".cpp", ".rs", ".sh", ".sql", ".rb", ".swift", ".kt":
		return "text"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return "image"
	case ".pdf":
		return "pdf"
	case ".docx":
		return "docx"
	case ".xlsx":
		return "xlsx"
	case ".pptx":
		return "pptx"
	}
	return ""
}

func readAttachmentPrefix(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, attachmentPreviewPrefix))
}

// The project and text previews only need the beginning of a file, including
// when the file is much larger than the editor's in-memory limit.
func (a *App) attachmentPreviewPrefix(ctx context.Context, r *http.Request) ([]byte, error) {
	q := r.URL.Query()
	p, rootName, source := q.Get("path"), q.Get("root"), q.Get("source")
	if !knowledgeSafePath(p) {
		return nil, errors.New("文件路径无效")
	}
	var b []byte
	var err error
	var current func() bool
	if source == "" && (rootName == "local" || strings.HasPrefix(rootName, "mount:")) {
		a.mu.Lock()
		root, e := a.root(rootName)
		a.mu.Unlock()
		if e != nil {
			return nil, e
		}
		f, e := openPreviewLocal(root, p)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		b, err = readAttachmentPrefix(f)
		current = func() bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			now, e := a.root(rootName)
			return e == nil && root == now
		}
	} else {
		ar, e := a.knowledgeViewerArea(rootName, source, "", "")
		if e != nil || ar.unavailableReason != "" || source != "" && !a.sourceAIAllowed(source) {
			return nil, errors.New("文件来源不可用")
		}
		current = func() bool { return a.knowledgeAreaCurrent(ar) && (source == "" || a.sourceAIAllowed(source)) }
		if !current() {
			return nil, errors.New("文件来源已变化")
		}
		switch {
		case ar.local():
			root, e := a.openLocalSourceRoot(ctx, ar.location)
			if e != nil {
				return nil, e
			}
			defer root.Close()
			f, e := openPreviewLocal(root, p)
			if e != nil {
				return nil, e
			}
			defer f.Close()
			b, err = readAttachmentPrefix(f)
		case ar.kind == "pp365":
			client, token, e := a.pp365Source(ctx, ar.src, p, false)
			if e != nil {
				return nil, e
			}
			res, e := client.do(ctx, http.MethodGet, "/v1/documents/"+client.doc+"/download", token, nil, "")
			if e != nil {
				return nil, e
			}
			defer res.Body.Close()
			rev := res.Header.Get("X-PP365-Revision")
			if !pp365ID.MatchString(rev) || res.Header.Get("ETag") != `"`+rev+`"` {
				return nil, errors.New("pp365 文件版本无效")
			}
			b, err = readAttachmentPrefix(res.Body)
		case ar.kind == "ssh" || ar.kind == "sftp" || ar.kind == "workspace-sftp" || ar.kind == "relay":
			fs, e := a.streamTransferFS(ctx, checkoutSource(ar), false)
			if e != nil {
				return nil, e
			}
			defer fs.Close()
			f, e := fs.Open(p, os.O_RDONLY)
			if e != nil {
				return nil, e
			}
			defer f.Close()
			info, e := f.Stat()
			if e != nil || !info.Mode().IsRegular() {
				return nil, errors.New("仅支持普通文件")
			}
			b, err = readAttachmentPrefix(f)
		default:
			// Other source drivers only support bounded whole-file reads.
			b, err = a.knowledgeAreaRead(ctx, ar, p, attachmentPreviewPrefix)
		}
	}
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if current == nil || !current() {
		return nil, errors.New("文件来源已变化")
	}
	return b, nil
}

func (a *App) readAttachmentQuickPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	p := r.URL.Query().Get("path")
	kind := attachmentQuickKind(p)
	if kind == "" || !knowledgeSafePath(p) {
		fail(w, http.StatusUnsupportedMediaType, errors.New("暂不支持快速预览"))
		return
	}
	select {
	case attachmentPreviewSlots <- struct{}{}:
		defer func() { <-attachmentPreviewSlots }()
	default:
		fail(w, http.StatusTooManyRequests, errors.New("快速预览正在处理，请稍后重试"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var b []byte
	var err error
	if kind == "text" || kind == "markdown" || kind == "table" || kind == "project" {
		b, err = a.attachmentPreviewPrefix(ctx, r)
	} else {
		source := r.URL.Query().Get("source")
		if source != "" && !a.sourceAIAllowed(source) {
			fail(w, 403, errors.New("文件来源不可用"))
			return
		}
		var current func() bool
		b, current, err = a.readBoundedPreviewInput(ctx, r, attachmentPreviewFileLimit)
		if err == nil && (current == nil || !current() || source != "" && !a.sourceAIAllowed(source)) {
			err = errors.New("文件来源已变化")
		}
		if err == nil && len(b) > attachmentPreviewFileLimit {
			err = errors.New("文件超过快速预览限制")
		}
	}
	if err != nil {
		fail(w, 422, fmt.Errorf("暂不支持快速预览"))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Aide-Quick-Preview-Kind", kind)
	_, _ = w.Write(b)
}
