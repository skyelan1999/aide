package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Payload sizes exclude TLS, headers, and independent verification reads.
type ppSaveTransfer struct {
	Mode          string `json:"mode"`
	FileBytes     int64  `json:"fileBytes"`
	UploadBytes   int64  `json:"uploadBytes"`
	DownloadBytes int64  `json:"downloadBytes"`
	ElapsedMs     int64  `json:"elapsedMs"`
	RequestMs     int64  `json:"requestMs"`
}

type ppSaveBody struct {
	mode   string
	reader io.Reader
	size   int64
}

func (a *App) planPP365Save(ctx context.Context, src Source, c *pp365Client, token string, stage *pluginDocumentStage, d *pluginDocumentBinding, f *os.File, digest string) (ppSaveBody, error) {
	full := ppSaveBody{"full", io.NewSectionReader(f, 0, stage.Size), stage.Size}
	// A successful read with no patch capability identifies a legacy server.
	if c.stageLegacy.Load() && digest != d.SnapshotVersion {
		return full, nil
	}
	res, err := c.do(ctx, http.MethodHead, "/v1/documents/"+c.doc+"/download", token, nil, "")
	if errors.Is(err, errPP365HeadUnsupported) {
		return full, nil
	}
	if err != nil {
		return ppSaveBody{}, err
	}
	res.Body.Close()
	rev, err := pp365ResponseRevision(res)
	if err != nil || rev != d.RemoteRevision || d.RemoteReferenceVersion != "" && d.RemoteReferenceVersion != c.binding+"."+rev {
		return ppSaveBody{}, errPP365Conflict
	}
	if digest == d.SnapshotVersion && res.ContentLength == stage.Size {
		return ppSaveBody{mode: "unchanged"}, nil
	}
	stream := res.Header.Get("X-PP365-Stream-Delta") == "1"
	if !stream && (res.Header.Get("Accept-Patch") != "application/vnd.pp365.delta+json" || stage.Size > maxExternalTextFile || res.ContentLength > maxExternalTextFile) {
		return full, nil
	}
	if limit, _ := strconv.ParseInt(res.Header.Get("X-PP365-Delta-Limit"), 10, 64); limit > 0 && stage.Size > limit {
		return ppSaveBody{}, errors.New("项目超过 pp365 服务端大小限制")
	}
	var base *os.File
	if d.Snapshot != "" {
		base, err = os.Open(d.Snapshot)
	} else {
		// Approved proposals and direct tools share the authenticated revision cache.
		base, err = os.CreateTemp(filepath.Dir(stage.Path), ".pp-base-*")
		if err == nil {
			defer os.Remove(base.Name())
			_, err = a.readPP365Cache(ctx, src, c, rev, res.ContentLength, false, base)
			if errors.Is(err, errPP365CacheMiss) {
				base.Close()
				return full, nil
			}
		}
	}
	if base != nil {
		defer base.Close()
	}
	if err != nil {
		return ppSaveBody{}, err
	}
	info, err := base.Stat()
	if err != nil {
		return ppSaveBody{}, err
	}
	n := info.Size()
	if res.ContentLength >= 0 && n != res.ContentLength {
		return ppSaveBody{}, errPP365Conflict
	}
	if !stream && n > maxExternalTextFile {
		return full, nil
	}
	sha, err := pluginDocumentDigest(ctx, io.NewSectionReader(base, 0, n))
	if err != nil {
		return ppSaveBody{}, err
	}
	if sha != d.SnapshotVersion {
		return ppSaveBody{}, errPP365Conflict
	}
	if stream {
		body, e := ppStreamPatch(ctx, base, n, f, stage.Size)
		if e != nil {
			return ppSaveBody{}, e
		}
		if body.size > 0 && body.size < stage.Size {
			return body, nil
		}
		return full, nil
	}
	old, e := io.ReadAll(io.NewSectionReader(base, 0, n))
	if e != nil {
		return ppSaveBody{}, e
	}
	next, e := io.ReadAll(io.NewSectionReader(f, 0, stage.Size))
	if e != nil {
		return ppSaveBody{}, e
	}
	wire, e := makePPRawDelta(old, next)
	if e != nil {
		return ppSaveBody{}, e
	}
	if int64(len(wire)) >= stage.Size {
		return full, nil
	}
	return ppSaveBody{"delta", bytes.NewReader(wire), int64(len(wire))}, nil
}

// Resynchronize at record boundaries after insertions. V3 records (including
// attachment parts) are normally one line each. Long lines are bounded too.
func ppParts(ctx context.Context, f io.ReaderAt, size int64, visit func(int64, []byte) bool) error {
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, size), 128<<10)
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := r.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull && err != io.EOF {
			return err
		}
		if len(b) == 0 {
			return io.ErrUnexpectedEOF
		}
		if !visit(off, b) {
			return nil
		}
		off += int64(len(b))
	}
	return nil
}

func ppStreamPatch(ctx context.Context, base io.ReaderAt, n int64, next io.ReaderAt, size int64) (ppSaveBody, error) {
	const capParts = 1 << 19
	index := make(map[[32]byte][]int64)
	count := 0
	err := ppParts(ctx, base, n, func(off int64, b []byte) bool {
		k := sha256.Sum256(b)
		index[k] = append(index[k], off)
		count++
		return count < capParts
	})
	if err != nil {
		return ppSaveBody{}, err
	}
	type span struct{ pos, start, length int64 }
	var spans []span
	var cursor int64
	err = ppParts(ctx, next, size, func(off int64, b []byte) bool {
		key := sha256.Sum256(b)
		list := index[key]
		for len(list) > 0 && list[0] < cursor {
			list = list[1:]
		}
		pos := int64(-1)
		if len(list) > 0 {
			pos = list[0]
			cursor = pos + int64(len(b))
			list = list[1:]
		}
		if _, ok := index[key]; ok {
			index[key] = list
		}
		if len(spans) > 0 {
			prev := &spans[len(spans)-1]
			if prev.pos == -1 && pos == -1 || prev.pos >= 0 && prev.pos+prev.length == pos {
				prev.length += int64(len(b))
				return true
			}
		}
		spans = append(spans, span{pos, off, int64(len(b))})
		return len(spans) < capParts
	})
	if err != nil || len(spans) >= capParts {
		return ppSaveBody{}, err
	}
	var readers []io.Reader
	var wire int64
	for _, s := range spans {
		var header [16]byte
		binary.BigEndian.PutUint64(header[:8], uint64(s.pos))
		binary.BigEndian.PutUint64(header[8:], uint64(s.length))
		readers = append(readers, bytes.NewReader(header[:]))
		wire += 16
		if s.pos < 0 {
			readers = append(readers, io.NewSectionReader(next, s.start, s.length))
			wire += s.length
		}
	}
	return ppSaveBody{"stream", io.MultiReader(readers...), wire}, nil
}

func sendPP365Save(ctx context.Context, c *pp365Client, token, rev, digest string, size int64, body ppSaveBody) (*http.Response, error) {
	method, endpoint, media := http.MethodPut, "/v1/documents/"+c.doc+"/stream", "application/vnd.professional-project.stream+json"
	if body.mode == "stream" {
		method, media = http.MethodPatch, "application/vnd.pp365.stream-delta.v1"
	}
	if body.mode == "delta" {
		method, media, endpoint = http.MethodPatch, "application/vnd.pp365.delta+json", "/v1/documents/"+c.doc
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+endpoint, body.reader)
	if err != nil {
		return nil, err
	}
	req.ContentLength = body.size
	req.GetBody = nil // never replay a partially acknowledged write
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", media)
	req.Header.Set("If-Match", `"`+rev+`"`)
	req.Header.Set("X-Content-SHA256", digest)
	if method == http.MethodPatch {
		req.Header.Set("X-PP365-Size", strconv.FormatInt(size, 10))
		req.Header.Set("Idempotency-Key", "aide-"+hash([]byte(c.binding+rev+digest+body.mode)))
		req.Header.Set("X-PP365-Conflict-Policy", "reject")
	}
	if body.mode != "full" && body.size <= 1<<20 {
		return c.http.Do(req)
	}
	transport, ok := c.http.Transport.(*http.Transport)
	if !ok {
		return nil, errors.New("pp365 传输配置不可用")
	}
	t := transport.Clone()
	t.ResponseHeaderTimeout = 0
	req.Header.Set("Expect", "100-continue")
	req.Close = true
	t.ExpectContinueTimeout = 2 * time.Second
	client := *c.http
	client.Transport = t
	client.Timeout = 0
	return client.Do(req)
}
