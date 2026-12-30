package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// fileInfo is a freshness hint only. A write always checks the full original
// digest (local) or the bound server revision (pp365) again at publication.
func (a *App) pluginFileInfo(ctx context.Context, ar knowledgeArea, name string) (any, error) {
	if ar.kind == "pp365" {
		c, token, err := a.pp365Source(ctx, ar.src, name, false)
		if err != nil {
			return nil, err
		}
		rev, res, err := c.headRevision(ctx, token)
		if err != nil {
			return nil, err
		}
		return map[string]any{"revision": c.binding + "." + rev, "size": res.ContentLength}, nil
	}
	s, err := workbenchFileSelection(pluginSourceID(ar), name)
	if err != nil {
		return nil, err
	}
	return a.localFileInfo(ctx, s)
}

func (c *pp365Client) headRevision(ctx context.Context, token string) (string, *http.Response, error) {
	res, err := c.do(ctx, http.MethodHead, "/v1/documents/"+c.doc+"/download", token, nil, "")
	if err != nil {
		return "", nil, err
	}
	defer res.Body.Close()
	rev, err := pp365ResponseRevision(res)
	if err == nil {
		c.presenceSupported.Store(res.Header.Get("X-PP365-Presence") == "1")
		c.presenceNames.Store(res.Header.Get("X-PP365-Presence-Names") == "1")
	}
	return rev, res, err
}

func (a *App) localFileInfo(ctx context.Context, s pluginDocumentSelection) (map[string]any, error) {
	name := s.Path
	fs, err := a.pluginDocumentFS(ctx, s, false)
	if err != nil {
		return nil, err
	}
	defer fs.Close()
	if err = pluginDocumentSafePath(fs, name); err != nil {
		return nil, err
	}
	st, err := fs.Stat(name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("无法读取文件版本")
	}
	return map[string]any{"revision": fileMarker(st), "size": st.Size()}, nil
}
func fileMarker(st os.FileInfo) string {
	return fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
}

func (a *App) beginPluginStreamCheckout(ctx context.Context, areas []knowledgeArea, ar knowledgeArea, temp string, total *int64, entries map[string]*pluginSourceCheckout, in pluginSourceRequest, gen int64) (any, error) {
	if !in.Write || in.AllowCreate || in.SQLite || in.Recursive || !strings.EqualFold(path.Ext(in.Path), ".pp") || in.Slot != "save" {
		return nil, errors.New("流式签出仅支持原有的可写 .pp 文件")
	}
	s, e := workbenchFileSelection(pluginSourceID(ar), in.Path)
	if e != nil {
		return nil, e
	}
	if ar.kind == "pp365" {
		if _, _, e = a.pp365Source(ctx, ar.src, in.Path, true); e != nil {
			return nil, e
		}
	} else {
		fs, err := a.pluginDocumentFS(ctx, s, true)
		if err != nil {
			return nil, err
		}
		fs.Close()
	}
	// Dedicated slot, separate from the normal read-only snapshot.
	in.Operation = "stageFile"
	in.Write = false
	in.Slot = "right"
	v, e := a.pluginSourceRequest(ctx, areas, temp, total, map[string]bool{}, in)
	if e != nil {
		return nil, e
	}
	m := v.(map[string]any)
	version, _ := m["revision"].(string)
	entry := &pluginSourceCheckout{area: ar, path: in.Path, local: m["path"].(string), hash: m["sha256"].(string), write: true, existed: true, lockGen: gen, stream: true, revision: version}
	if !a.pluginCheckoutEntryCurrent(entry) {
		return nil, errors.New("来源已更改，暂存已取消")
	}
	entries["save"] = entry
	m["hash"] = entry.hash
	m["writable"] = true
	m["exists"] = true
	return m, nil
}

// Copy the untrusted plugin output to host-owned storage before admitting a
// write. Never accept plugin-supplied absolute paths, URLs or revision IDs.
func stageCheckoutOutput(ctx context.Context, temp string, entry *pluginSourceCheckout) (*pluginDocumentStage, error) {
	root, e := os.OpenRoot(temp)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if e = pluginDocumentSafePath(&transferFS{root: root}, entry.local); e != nil {
		return nil, e
	}
	in, e := root.Open(entry.local)
	if e != nil {
		return nil, e
	}
	defer in.Close()
	st, e := in.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, errors.New("签出文件无效")
	}
	f, e := os.CreateTemp("", "aide-checkout-output-*.pp")
	if e != nil {
		return nil, e
	}
	valid := false
	defer func() {
		f.Close()
		if !valid {
			os.Remove(f.Name())
		}
	}()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(in, st.Size()))
	if e != nil || ctx.Err() != nil || n != st.Size() || f.Sync() != nil {
		return nil, errors.New("文件暂存中断，未修改原件")
	}
	if e = f.Close(); e != nil {
		return nil, e
	}
	valid = true
	return &pluginDocumentStage{Path: f.Name(), Version: entry.hash, Size: n, Received: n, ExpectedSHA256: hex.EncodeToString(h.Sum(nil)), Ready: true}, nil
}
func (a *App) commitPluginStreamCheckout(ctx context.Context, temp string, entry *pluginSourceCheckout) (any, error) {
	s, err := workbenchFileSelection(pluginSourceID(entry.area), entry.path)
	if err != nil {
		return nil, err
	}
	stage, err := stageCheckoutOutput(ctx, temp, entry)
	if err != nil {
		return nil, err
	}
	defer os.Remove(stage.Path)
	locked := func() error {
		if ctx.Err() != nil || !a.pluginCheckoutEntryCurrentLocked(entry) {
			return errors.New("保存前来源或工作区已改变")
		}
		return nil
	}
	admit := func() error { a.mu.Lock(); defer a.mu.Unlock(); return locked() }
	if err = admit(); err != nil {
		return nil, err
	}
	next, version := stage.ExpectedSHA256, entry.revision
	if next != entry.hash {
		if entry.area.kind == "pp365" {
			_, base, ok := strings.Cut(entry.revision, ".")
			if !ok {
				return nil, errPP365Conflict
			}
			f, e := os.Open(filepath.Clean(stage.Path))
			if e != nil {
				return nil, e
			}
			head := make([]byte, 256)
			n, e := f.Read(head)
			f.Close()
			if e != nil {
				return nil, e
			}
			if strings.HasPrefix(string(head[:n]), `{"format":"professional-project","schemaVersion":3,`) {
				binding := &pluginDocumentBinding{SnapshotVersion: entry.hash, RemoteRevision: base, RemoteReferenceVersion: entry.revision}
				next, err = a.commitPP365Document(ctx, s, stage, binding, admit, true)
				version = binding.RemoteReferenceVersion
			} else {
				if stage.Size > maxExternalTextFile {
					return nil, errors.New("旧格式大文件请先在 PP 中升级为 v3，原件已保留")
				}
				b, e := os.ReadFile(stage.Path)
				if e != nil {
					return nil, e
				}
				version, err = a.writePP365(ctx, entry.area.src, entry.path, version, b)
			}
		} else {
			next, err = a.commitPluginDocument(ctx, s, stage, admit, locked)
			version = "" // Next metadata check will refresh the local mtime.
		}
		if err != nil {
			return nil, err
		}
	}
	entry.saved = true
	if err = admit(); err != nil {
		return nil, errors.New("保存状态需重新读取核对")
	}
	return map[string]any{"saved": true, "hash": next, "revision": version, "path": entry.path, "source": pluginSourceID(entry.area)}, nil
}

func customerWriteTool(tool string) bool {
	switch tool {
	case "ppc_project", "ppc_review_risk", "ppc_feedback_patch", "ppc_request_change", "ppc_review_change":
		return true
	}
	return false
}
