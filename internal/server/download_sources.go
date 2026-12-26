package server

import (
	"context"
	"io"
	"net/http"
	"time"
)

// Bound DNS, connection, redirects and stalled reads, not the time required to
// download a healthy multi-GB file. A parent deadline or cancellation still wins.
const sourceIdleTimeout = 25 * time.Second

type downloadBody struct {
	io.ReadCloser
	timer  *time.Timer
	idle   time.Duration
	cancel context.CancelFunc
}

func (b *downloadBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.timer.Reset(b.idle)
	}
	return n, err
}

func (b *downloadBody) Close() error {
	b.timer.Stop()
	b.cancel()
	return b.ReadCloser.Close()
}

func downloadWithIdleTimeout(client *http.Client, req *http.Request, idle time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	timer := time.AfterFunc(idle, cancel)
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		timer.Stop()
		cancel()
		return nil, err
	}
	resp.Body = &downloadBody{ReadCloser: resp.Body, timer: timer, idle: idle, cancel: cancel}
	return resp, nil
}
