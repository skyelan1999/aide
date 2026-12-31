package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// The grant owns the temporary bytes. Only a completed edit counts towards the
// draft's operation and JSON budgets. There is one writer per reference.
const mcpPPPart = 96 << 10
const mcpPPFileBudget = 256 << 20

var mcpPPMime = regexp.MustCompile("^[a-zA-Z0-9!#$&^_.+-]+/[a-zA-Z0-9!#$&^_.+-]+$")

type mcpPPUpload struct {
	id, path, mime, digest, reason string
	size, received                 int64
	f                              *os.File
	unlinked                       bool
}

type mcpPPUploadKey struct{}
type mcpPPUploads map[string]*mcpPPUpload

func (u *mcpPPUpload) close() {
	if u == nil {
		return
	}
	_ = u.f.Close()
	if u.f.Name() != "" && !u.unlinked {
		_ = os.Remove(u.f.Name())
	}
}

// Caller holds st.mu. Closing after the plugin returns also covers callbacks
// from a revoked grant while pp_save is preparing a proposal.
func (st *mcpPPState) clearUploads() {
	st.download.close()
	st.download = nil
	st.incoming.close()
	st.incoming = nil
	for _, u := range st.uploads {
		u.close()
	}
	st.uploads = nil
}

func (st *mcpPPState) cleanupOnExpiry(ctx context.Context) {
	if !st.cleanupRegistered {
		st.cleanupRegistered = true
		context.AfterFunc(ctx, func() { st.mu.Lock(); defer st.mu.Unlock(); st.clearUploads() })
	}
}

func mcpPPPath(path string) bool {
	if len(path) > 4096 || strings.ContainsAny(path, "\\%:?#") || strings.IndexFunc(path, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return false
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 || !strings.HasSuffix(parts[len(parts)-2], ".assets") || len([]rune(parts[len(parts)-1])) > 255 {
		return false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	return true
}

func (u *mcpPPUpload) progress() map[string]any {
	return map[string]any{"state": "uploading", "uploadId": u.id, "assetPath": u.path, "size": u.size, "nextOffset": u.received, "chunkBytes": mcpPPPart, "saved": false}
}

func (u *mcpPPUpload) write(p map[string]any) error {
	off, ok := p["offset"].(float64)
	data, _ := p["contentBase64"].(string)
	if !ok || off < 0 || off > float64(u.received) || off != float64(int64(off)) || len(data) == 0 || len(data) > base64.StdEncoding.EncodedLen(mcpPPPart) {
		return fmt.Errorf("分块偏移或长度无效，下一字节为 %d", u.received)
	}
	b, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil || len(b) == 0 || len(b) > mcpPPPart || base64.StdEncoding.EncodeToString(b) != data {
		return errMCPPPInvalid
	}
	pos := int64(off)
	end := pos + int64(len(b))
	if end > u.size {
		return errors.New("分块超过声明的附件大小")
	}
	if pos < u.received {
		// Retries of already acknowledged ranges must be byte-identical.
		old := make([]byte, len(b))
		if end > u.received {
			return errMCPPPStale
		}
		if _, err = u.f.ReadAt(old, pos); err != nil || !bytes.Equal(old, b) {
			return errors.New("已接收的分块内容不同，请取消后重新上传")
		}
		return nil
	}
	if n, err := u.f.WriteAt(b, pos); err != nil || n != len(b) {
		return errors.New("附件临时存储失败，请核对磁盘空间")
	}
	u.received = end
	return nil
}

// A nil response with no error hands a verified upload to the ordinary stage
// path. No external caller can manufacture a completed transfer by digest.
func (st *mcpPPState) upload(ctx context.Context, args map[string]any) (map[string]any, error) {
	p, ok := args["payload"].(map[string]any)
	if !ok || ctx.Err() != nil {
		return nil, errMCPPPInvalid
	}
	action, _ := p["action"].(string)
	u := st.incoming
	if action == "begin" {
		path, _ := p["assetPath"].(string)
		mime, _ := p["mime"].(string)
		digest, _ := p["sha256"].(string)
		n, ok := p["size"].(float64)
		size := int64(n)
		reason, _ := args["reason"].(string)
		if len(p) != 5 || !ok || size < 1 || size > mcpPPFileBudget || float64(size) != n || !mcpPPPath(path) || len(mime) > 255 || !mcpPPMime.MatchString(mime) || len(digest) != 64 || strings.ToLower(digest) != digest {
			return nil, errors.New("请提供 .assets 内的新路径、MIME、大小（1 字节至 256 MiB）和小写 SHA-256")
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return nil, errMCPPPInvalid
		}
		if u != nil {
			if path == u.path && mime == u.mime && size == u.size && digest == u.digest && reason == u.reason {
				return u.progress(), nil
			}
			return nil, errors.New("此引用已有待完成的上传，请先查询或取消")
		}
		total := size
		for _, done := range st.uploads {
			if done.path == path {
				return nil, errors.New("草稿中已有同路径附件")
			}
			total += done.size
		}
		if total > mcpPPFileBudget || len(st.edits) >= 50 {
			return nil, errors.New("此草稿分块附件总量超过 256 MiB 或已满 50 批，请先提交现有草稿")
		}
		f, err := os.CreateTemp("", "aide-pp-transfer-*")
		if err != nil {
			return nil, errors.New("无法创建附件临时存储")
		}
		u = &mcpPPUpload{id: newID(), path: path, mime: mime, size: size, digest: digest, reason: reason, f: f, unlinked: os.Remove(f.Name()) == nil}
		st.incoming = u
		st.cleanupOnExpiry(ctx)
		return u.progress(), nil
	}
	if u == nil || p["uploadId"] != u.id {
		return nil, errMCPPPStale
	}
	if action == "chunk" {
		if len(p) != 4 {
			return nil, errMCPPPInvalid
		}
		if err := u.write(p); err != nil {
			return nil, err
		}
		return u.progress(), nil
	}
	if len(p) != 2 {
		return nil, errMCPPPInvalid
	}
	switch action {
	case "status":
		return u.progress(), nil
	case "abort":
		u.close()
		st.incoming = nil
		return map[string]any{"state": "aborted", "saved": false}, nil
	case "finish":
		if u.received != u.size {
			return nil, fmt.Errorf("附件不完整，请从字节 %d 继续", u.received)
		}
		h := sha256.New()
		if n, err := io.Copy(h, io.NewSectionReader(u.f, 0, u.size)); err != nil || n != u.size || hex.EncodeToString(h.Sum(nil)) != u.digest {
			u.close()
			st.incoming = nil
			return nil, errors.New("附件 SHA-256 校验失败，已丢弃临时文件，请重新开始")
		}
		args["reason"] = u.reason
		args["operation"] = "designAsset"
		args["payload"] = map[string]any{"uploadId": u.id, "assetPath": u.path, "mime": u.mime, "size": u.size, "sha256": u.digest}
		return nil, nil
	}
	return nil, errMCPPPInvalid
}

// Only the current PP invocation receives a reader for its own draft. No
// client-provided filename, local source or hash can select a file here.
func (files mcpPPUploads) part(id string, off int64) (map[string]any, error) {
	u := files[id]
	if u == nil || off < 0 || off >= u.size || u.received != u.size {
		return nil, localMCPProjectDenied
	}
	b := make([]byte, min(int64(mcpPPPart), u.size-off))
	if _, err := u.f.ReadAt(b, off); err != nil {
		return nil, errMCPPPUnavailable
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(b), "offset": off + int64(len(b)), "size": u.size, "sha256": u.digest}, nil
}
