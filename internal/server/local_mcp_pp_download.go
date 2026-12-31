package server

import (
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// One checked body per grant and reference. The project reader resolves the
// attachment and returns the first range. Later ranges must still pass a
// live, authenticated revision check. Drafts always replay the edits.
type mcpPPDownloadKey struct{}
type mcpPPDownload struct {
	file               *os.File
	base               projectReadReceipt
	reply              map[string]any
	path, digest, mime string
	size               int64
	expires            time.Time
}

func (d *mcpPPDownload) close() {
	if d != nil && d.file != nil {
		_ = d.file.Close()
		d.file = nil
	}
}

func (a *App) captureMCPPPAttachment(ctx context.Context, dir string, raw any, d *mcpPPDownload) error {
	result, _ := raw.(map[string]any)
	ref, _ := result["referenceResult"].(map[string]any)
	meta, _ := ref["result"].(map[string]any)
	if meta == nil || meta["nextOffset"] == nil {
		return nil
	}
	size, _ := meta["size"].(float64)
	if size <= mcpPPPart || size > mcpPPFileBudget {
		return nil
	}
	// Older compatible plugins only provide the requested range.
	if _, err := os.Lstat(filepath.Join(dir, "output.pp")); os.IsNotExist(err) {
		return nil
	}
	output, err := a.receiveProject(ctx, dir, meta, false)
	if err != nil {
		return errMCPPPUnavailable
	}
	path := a.projectBlob(output.ID)
	f, err := os.Open(path)
	removed := os.Remove(path)
	if err != nil || removed != nil {
		if f != nil {
			_ = f.Close()
		}
		_ = os.Remove(path)
		return nil // host cannot retain an unlinked temporary file
	}
	d.file = f
	d.path, _ = meta["assetPath"].(string)
	d.mime, _ = meta["mime"].(string)
	d.digest = output.SHA256
	d.size = output.Size
	d.expires = time.Now().Add(time.Minute)
	return nil
}

func (d *mcpPPDownload) matches(st *mcpPPState, args map[string]any) bool {
	if d == nil || d.file == nil || d.base.version != st.version || d.base.origin != st.ref.origin || !time.Now().Before(d.expires) {
		return false
	}
	opts, _ := args["options"].(map[string]any)
	if opts["assetPath"] != d.path {
		return false
	}
	want, set := opts["expectedSHA256"]
	return !set && len(opts) == 1 || set && want == d.digest && len(opts) == 2
}

func (a *App) readMCPPPRange(ctx context.Context, st *mcpPPState, args map[string]any) (map[string]any, error) {
	d := st.download
	if d == nil {
		return nil, nil
	}
	keep := false
	defer func() {
		if !keep {
			d.close()
			st.download = nil
		}
	}()
	if !d.matches(st, args) {
		return nil, nil
	}
	n, _ := args["offset"].(float64)
	off := int64(n)
	if off < 0 || off > d.size || float64(off) != n {
		return nil, errMCPPPInvalid
	}
	a.mu.Lock()
	ar, ok := pluginSourceArea(a.pluginSourceAreasLocked(), st.ref.ID)
	a.mu.Unlock()
	if !ok || ar.kind != "pp365" || ar.origin != st.ref.origin {
		return nil, localMCPProjectDenied
	}
	c, token, err := a.pp365Source(ctx, ar.src, st.ref.Path, false)
	if err != nil {
		return nil, localMCPProjectDenied
	}
	res, err := c.do(ctx, http.MethodHead, "/v1/documents/"+c.doc+"/download", token, nil, "")
	if errors.Is(err, errPP365HeadUnsupported) {
		return nil, nil
	}
	if err != nil {
		return nil, errMCPPPUnavailable
	}
	res.Body.Close()
	rev, err := pp365ResponseRevision(res)
	if err != nil || c.binding+"."+rev != d.base.version {
		return nil, errMCPPPStale
	}
	part, err := d.rangeReply(off)
	if err != nil || ctx.Err() != nil {
		return nil, errMCPPPUnavailable
	}
	keep = part["nextOffset"] != nil
	reply := maps.Clone(d.reply)
	reply["result"] = part
	return reply, nil
}

func (d *mcpPPDownload) rangeReply(off int64) (map[string]any, error) {
	if off < 0 || off > d.size || d.file == nil {
		return nil, errMCPPPInvalid
	}
	b := make([]byte, min(mcpPPPart, d.size-off))
	if len(b) > 0 {
		if _, err := d.file.ReadAt(b, off); err != nil {
			return nil, err
		}
	}
	var next any
	if end := off + int64(len(b)); end < d.size {
		next = end
	}
	return map[string]any{"assetPath": d.path, "sha256": d.digest, "size": d.size, "mime": d.mime, "offset": off, "contentBase64": base64.StdEncoding.EncodeToString(b), "nextOffset": next}, nil
}
