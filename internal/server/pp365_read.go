package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

type pp365ReadMode uint8

const (
	pp365Stage pp365ReadMode = iota
	pp365Text
	pp365Prefix
	pp365Warm
)

type pp365ReadOptions struct {
	mode  pp365ReadMode
	limit int64
	// An approved proposal needs an independent readback from the remote.
	remoteOnly bool
}

type pp365ReadResult struct {
	version      string
	data         []byte
	path, digest string
	size         int64
}

// Start only after the source and its credential have both been persisted.
// Reserve the new client's gate before returning to the browser so an immediate
// open waits for the warm transfer instead of racing it.
func (a *App) warmPP365Locked(id string) {
	src, ok := a.findSource(id)
	c := a.pp365Clients[id]
	if !ok || !src.Enabled || c == nil {
		return
	}
	ctx, cancel := context.WithCancel(a.bgCtx)
	c.stopWarm = cancel
	c.fetch <- struct{}{}
	a.background(func() {
		defer cancel()
		defer func() { <-c.fetch }()
		client, token, err := a.pp365Source(ctx, src, src.Config.PPFile, false)
		if err == nil && client == c {
			_, _ = a.fetchPP365(ctx, src, c, token, pp365ReadOptions{mode: pp365Warm, remoteOnly: true})
		}
	})
}

func (a *App) openPP365(ctx context.Context, src Source, name string, opts pp365ReadOptions) (pp365ReadResult, error) {
	c, token, err := a.pp365Source(ctx, src, name, false)
	if err != nil {
		return pp365ReadResult{}, err
	}
	select {
	case c.fetch <- struct{}{}:
		defer func() { <-c.fetch }()
	default:
		select {
		case c.fetch <- struct{}{}:
			defer func() { <-c.fetch }()
		case <-ctx.Done():
			return pp365ReadResult{}, ctx.Err()
		case <-a.bgCtx.Done():
			return pp365ReadResult{}, a.bgCtx.Err()
		}
		// A lengthy transfer may have outlived the ticket or the registration.
		current, fresh, e := a.pp365Source(ctx, src, name, false)
		if e != nil {
			return pp365ReadResult{}, e
		}
		if current != c {
			return pp365ReadResult{}, errPP365Auth
		}
		token = fresh
	}
	return a.fetchPP365(ctx, src, c, token, opts)
}

func pp365ResponseRevision(res *http.Response) (string, error) {
	rev := res.Header.Get("X-PP365-Revision")
	if !pp365ID.MatchString(rev) || res.Header.Get("ETag") != `"`+rev+`"` {
		return "", errPP365Conflict
	}
	return rev, nil
}

// Every cache hit requires a current authenticated HEAD. A failed authorization
// or a network error never serves stale bytes. Old servers without HEAD can
// still serve an authenticated GET.
func (a *App) fetchPP365(ctx context.Context, src Source, c *pp365Client, token string, opts pp365ReadOptions) (pp365ReadResult, error) {
	endpoint := "/v1/documents/" + c.doc
	if opts.mode != pp365Text {
		endpoint += "/download"
	}
	if !opts.remoteOnly {
		if st, err := os.Lstat(a.pp365CachePath(src.ID)); err == nil && st.Mode().IsRegular() {
			res, err := c.do(ctx, http.MethodHead, endpoint, token, nil, "")
			if err == nil {
				res.Body.Close()
				result, e := a.receivePP365(ctx, src, c, opts, res, true)
				if !errors.Is(e, errPP365CacheMiss) {
					return result, e
				}
			} else if !errors.Is(err, errPP365HeadUnsupported) {
				return pp365ReadResult{}, err
			}
		}
	}
	res, err := c.do(ctx, http.MethodGet, endpoint, token, nil, "")
	if err != nil {
		return pp365ReadResult{}, err
	}
	defer res.Body.Close()
	return a.receivePP365(ctx, src, c, opts, res, false)
}

func (a *App) receivePP365(ctx context.Context, src Source, c *pp365Client, opts pp365ReadOptions, res *http.Response, cached bool) (pp365ReadResult, error) {
	var result pp365ReadResult
	rev, err := pp365ResponseRevision(res)
	if err != nil {
		return result, err
	}
	c.stageLegacy.Store(res.Header.Get("Accept-Patch") == "" && res.Header.Get("X-PP365-Stream-Delta") == "")
	result.version = c.binding + "." + rev
	size := res.ContentLength
	switch opts.mode {
	case pp365Warm:
		_, err = a.copyPP365(ctx, src, c, rev, size, res.Body, io.Discard, "")
	case pp365Prefix:
		if cached {
			var b bytes.Buffer
			_, err = a.readPP365Cache(ctx, src, c, rev, size, true, &b)
			result.data = b.Bytes()
		} else {
			result.data, err = readAttachmentPrefix(res.Body)
		}
	case pp365Text:
		tooLarge := errors.New("pp365 文件超过当前编辑器的大小限制")
		if size > opts.limit {
			return result, tooLarge
		}
		if cached {
			var b bytes.Buffer
			if size < 0 {
				return result, errPP365CacheMiss
			}
			_, err = a.readPP365Cache(ctx, src, c, rev, size, false, &b)
			result.data = b.Bytes()
		} else {
			result.data, err = io.ReadAll(io.LimitReader(res.Body, opts.limit+1))
			if err != nil || size >= 0 && int64(len(result.data)) != size {
				return result, errors.New("pp365 文件读取中断")
			}
		}
		if err != nil {
			return result, err
		}
		if int64(len(result.data)) > opts.limit {
			return result, tooLarge
		}
		if !json.Valid(result.data) {
			return result, errors.New("pp365 文件格式无效")
		}
		if !cached {
			_, _ = a.copyPP365(ctx, src, c, rev, int64(len(result.data)), bytes.NewReader(result.data), io.Discard, "")
		}
		c.rememberRevision(rev, result.data, res.Header.Get("Accept-Patch") == "application/vnd.pp365.delta+json")
	case pp365Stage:
		dir := filepath.Join(a.dataPath, "plugin-document-staging")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return result, err
		}
		f, e := os.CreateTemp(dir, "remote-")
		if e != nil {
			return result, e
		}
		h := sha256.New()
		if cached {
			result.size, err = a.readPP365Cache(ctx, src, c, rev, size, false, io.MultiWriter(f, h))
		} else {
			// Hash the source exactly once even if a short disk write needs a retry.
			result.size, err = a.copyPP365(ctx, src, c, rev, size, io.TeeReader(res.Body, h), f, "")
		}
		if err == nil {
			err = f.Sync()
		}
		if e = f.Close(); err == nil {
			err = e
		}
		if err != nil {
			_ = os.Remove(f.Name())
			return result, err
		}
		result.path = f.Name()
		result.digest = hex.EncodeToString(h.Sum(nil))
	}
	if err != nil {
		return pp365ReadResult{}, err
	}
	a.mu.Lock()
	current := a.pp365CurrentLocked(src, c)
	a.mu.Unlock()
	if !current || ctx.Err() != nil {
		if result.path != "" {
			_ = os.Remove(result.path)
		}
		if ctx.Err() != nil {
			return pp365ReadResult{}, ctx.Err()
		}
		return pp365ReadResult{}, errPP365Auth
	}
	return result, nil
}
