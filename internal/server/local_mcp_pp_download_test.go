package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMCPPPDownloadBoundToReceipt(t *testing.T) {
	dir := t.TempDir()
	a := &App{dataPath: t.TempDir()}
	b := bytes.Repeat([]byte("a"), mcpPPPart+17)
	if err := os.WriteFile(filepath.Join(dir, "output.pp"), b, 0600); err != nil {
		t.Fatal(err)
	}
	p := "doc.assets/file.bin"
	meta := map[string]any{"nextOffset": float64(mcpPPPart), "size": float64(len(b)), "sha256": hash(nil), "assetPath": p, "mime": "application/octet-stream"}
	raw := map[string]any{"referenceResult": map[string]any{"result": meta}}
	d := &mcpPPDownload{}
	defer d.close()
	if a.captureMCPPPAttachment(context.Background(), dir, raw, d) == nil || d.file != nil {
		t.Fatal("bad digest accepted")
	}
	meta["sha256"] = hash(b)
	if err := a.captureMCPPPAttachment(context.Background(), dir, raw, d); err != nil {
		t.Fatal(err)
	}
	if d.file == nil {
		t.Skip("unlinked temporary files unsupported")
	}
	d.base = projectReadReceipt{version: "v", origin: "o"}
	st := &mcpPPState{version: "v", ref: mcpPPReference{origin: "o"}, download: d}
	opts := map[string]any{"assetPath": p}
	q := map[string]any{"options": opts}
	if !d.matches(st, q) {
		t.Fatal("missing cache")
	}
	opts["expectedSHA256"] = hash(nil)
	if d.matches(st, q) {
		t.Fatal("digest mismatch")
	}
	opts["expectedSHA256"] = hash(b)
	if !d.matches(st, q) {
		t.Fatal("pinned cache")
	}
	opts["assetPath"] = "other"
	if d.matches(st, q) {
		t.Fatal("different path")
	}
	opts["assetPath"] = p
	opts["unexpected"] = true
	if d.matches(st, q) {
		t.Fatal("extra options")
	}
	delete(opts, "unexpected")
	st.version = "new"
	if d.matches(st, q) {
		t.Fatal("stale version")
	}
	st.version = "v"
	st.ref.origin = "other"
	if d.matches(st, q) {
		t.Fatal("different origin")
	}
	st.ref.origin = "o"
	first, err := d.rangeReply(0)
	if err != nil || first["nextOffset"] != int64(mcpPPPart) || first["contentBase64"] != base64.StdEncoding.EncodeToString(b[:mcpPPPart]) {
		t.Fatal("first range")
	}
	last, err := d.rangeReply(mcpPPPart)
	if err != nil || last["nextOffset"] != nil || last["contentBase64"] != base64.StdEncoding.EncodeToString(b[mcpPPPart:]) {
		t.Fatal("last range")
	}
	if _, err := d.rangeReply(int64(len(b) + 1)); err == nil {
		t.Fatal("range past end")
	}
	d.expires = time.Now().Add(-time.Second)
	if d.matches(st, q) {
		t.Fatal("expired cache")
	}
	st.clearUploads()
	if d.file != nil || st.download != nil {
		t.Fatal("file left open")
	}
}
