package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Progress is opt-in. Existing API clients continue to receive ordinary JSON.
type pluginProgressKey struct{}
type pluginDownloadProgressKey struct{}

type pluginProgressEvent struct {
	Type       string `json:"type"`
	Stage      string `json:"stage,omitempty"`
	Bytes      int64  `json:"bytes,omitempty"`
	Total      int64  `json:"total,omitempty"`
	Status     int    `json:"status,omitempty"`
	Data       any    `json:"data,omitempty"`
	IncidentID string `json:"incidentId,omitempty"`
}

// Keep the ordinary HTTP failure diagnostics when the handler's JSON result
// is captured for the progress stream.
type pluginProgressResult struct {
	*httptest.ResponseRecorder
	outer http.ResponseWriter
}

func (r *pluginProgressResult) recordFailure(status int, err error) string {
	if recorder, ok := r.outer.(interface{ recordFailure(int, error) string }); ok {
		return recorder.recordFailure(status, err)
	}
	return ""
}

type pluginProgressWriter struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	failed bool
}

func (p *pluginProgressWriter) send(event pluginProgressEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failed {
		return
	}
	if err := json.NewEncoder(p.w).Encode(event); err != nil {
		p.failed = true
		return
	}
	if err := http.NewResponseController(p.w).Flush(); err != nil {
		p.failed = true
	}
}

func reportPluginProgress(ctx context.Context, stage string, done, total int64) {
	if p, ok := ctx.Value(pluginProgressKey{}).(*pluginProgressWriter); ok {
		p.send(pluginProgressEvent{Type: "progress", Stage: stage, Bytes: done, Total: total})
	}
}

// Stream progress while preserving the existing transactional handlers and
// their final status/body. A disconnected observer never triggers a retry.
func withPluginProgress(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept"), "application/x-ndjson") {
			next(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		// HTTP/1 otherwise consumes the unread request body on the first flush.
		// Multipart uploads and progress responses must be allowed concurrently.
		_ = http.NewResponseController(w).EnableFullDuplex()
		p := &pluginProgressWriter{w: w}
		ctx := context.WithValue(r.Context(), pluginProgressKey{}, p)
		p.send(pluginProgressEvent{Type: "progress", Stage: "resolving"})
		result := &pluginProgressResult{ResponseRecorder: httptest.NewRecorder(), outer: w}
		next(result, r.WithContext(ctx))
		raw := bytes.TrimSpace(result.Body.Bytes())
		var data any = json.RawMessage(raw)
		if !json.Valid(raw) {
			data = map[string]string{"error": "插件操作未返回有效结果，请刷新列表核对状态"}
			if result.Code < 400 {
				result.Code = http.StatusInternalServerError
			}
		}
		p.send(pluginProgressEvent{Type: "result", Status: result.Code, Data: data, IncidentID: result.Header().Get("X-AIDE-Incident-ID")})
	}
}

// Only package transfers opt into counting. Catalog and Git tree requests
// must not be reported as package bytes.
func withPluginDownloadProgress(ctx context.Context, expected int64) context.Context {
	return context.WithValue(ctx, pluginDownloadProgressKey{}, expected)
}

type pluginProgressReader struct {
	io.Reader
	ctx         context.Context
	total, done int64
	last        time.Time
}

func (p *pluginProgressReader) Read(buf []byte) (int, error) {
	n, err := p.Reader.Read(buf)
	p.done += int64(n)
	if time.Since(p.last) >= 120*time.Millisecond || err == io.EOF {
		reportPluginProgress(p.ctx, "downloading", p.done, p.total)
		p.last = time.Now()
	}
	return n, err
}
