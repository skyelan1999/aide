package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type pp365ShortStage struct{ bytes.Buffer }

func (w *pp365ShortStage) Write(p []byte) (int, error) {
	if w.Len() == 0 && len(p) > 1 {
		n, _ := w.Buffer.Write(p[:len(p)/2])
		return n, syscall.ENOSPC
	}
	return w.Buffer.Write(p)
}

func TestPP365CacheAcrossOpens(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, token, grant := newID(), newID()+newID(), "v1."+strings.Repeat("A", 124)
	const label = "private design contents"
	body := []byte(`{"name":"` + label + `","padding":"`)
	// Exact block boundary, beyond the old in-memory delta baseline.
	body = append(body, bytes.Repeat([]byte{'a'}, 17<<20-len(body)-2)...)
	body = append(body, '"', '}')
	next := bytes.Clone(body)
	next[len(body)-3] = 'b'
	rev1, rev2 := newID(), newID()
	var updated, unsupported, wrongTag atomic.Bool
	var denied atomic.Int32
	var gets, heads atomic.Int32
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" && r.Header.Get("Authorization") == "Bearer "+grant {
			json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Name: "design.pp", Permission: "read", Expires: time.Now().Unix() + 900})
			return
		}
		address := "/v1/documents/" + doc
		if r.Header.Get("Authorization") != "Bearer "+token || (r.URL.Path != address && r.URL.Path != address+"/download") || r.Header.Get("Cache-Control") != "no-cache" {
			t.Error("missing authentication, cache revalidation or scope")
			w.WriteHeader(403)
			return
		}
		if status := denied.Load(); status != 0 {
			w.WriteHeader(int(status))
			return
		}
		switch r.Method {
		case "GET":
			gets.Add(1)
		case "HEAD":
			heads.Add(1)
			if unsupported.Load() {
				w.WriteHeader(405)
				return
			}
			if wrongTag.Load() {
				w.Header().Set("ETag", `"`+rev2+`"`)
				w.Header().Set("X-PP365-Revision", rev1)
				return
			}
		default:
			w.WriteHeader(405)
			return
		}
		if updated.Load() {
			servePP365Fixture(w, r, rev2, next, true)
		} else {
			servePP365Fixture(w, r, rev1, body, true)
		}
	}))
	defer remote.Close()
	a := testApp(t)
	src := Source{ID: "cached", Type: "pp365", Enabled: true}
	link := fmt.Sprintf("%s/share/%s#access=%s&cert=%x", remote.URL, doc, grant, sha256.Sum256(remote.Certificate().Raw))
	requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}}}), 200)
	src, _ = a.findSource(src.ID)
	cache := a.pp365CachePath(src.ID)
	ctx := t.Context()
	open := func(want []byte, rev string) error {
		path, digest, version, n, err := a.stagePP365Document(ctx, src, src.Config.PPFile)
		if err != nil {
			return err
		}
		defer os.Remove(path)
		if path == cache || !strings.HasSuffix(version, "."+rev) || digest != hash(want) || int64(len(want)) != n {
			return fmt.Errorf("incorrect snapshot metadata")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		actual, err := pluginDocumentDigest(ctx, f)
		if err != nil || actual != digest {
			return fmt.Errorf("snapshot content mismatch")
		}
		return nil
	}
	if err := open(body, rev1); err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(cache)
	if err != nil || len(encrypted) <= len(body) || bytes.Contains(encrypted, []byte(label)) || bytes.Contains(encrypted, []byte(grant)) || bytes.Contains(encrypted, []byte(token)) {
		t.Fatal("cache missing or unprotected", err)
	}
	if gets.Load() != 1 || heads.Load() != 1 {
		t.Fatalf("registration + open: %d GET, %d HEAD", gets.Load(), heads.Load())
	}
	// An interrupted refresh must leave the previous encrypted file intact.
	a.mu.Lock()
	client := a.pp365Clients[src.ID]
	a.mu.Unlock()
	if _, err = a.copyPP365(ctx, src, client, rev2, int64(len(next)), bytes.NewReader(next[:pp365CacheBlock]), io.Discard, ""); err == nil {
		t.Fatal("accepted incomplete refresh")
	}
	short := new(pp365ShortStage)
	h := sha256.New()
	sample := next[:pp365CacheBlock+7]
	n, e := a.copyPP365(ctx, src, client, rev2, int64(len(sample)), io.TeeReader(bytes.NewReader(sample), h), short, "")
	if e != nil || n != int64(len(sample)) || !bytes.Equal(short.Bytes(), sample) || fmt.Sprintf("%x", h.Sum(nil)) != hash(sample) {
		t.Fatal("stage not recovered after cache competed for space", e)
	}
	if previous, e := os.ReadFile(cache); e != nil || !bytes.Equal(previous, encrypted) {
		t.Fatal("incomplete refresh replaced previous cache", e)
	}
	if tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(cache), ".fetch-*")); len(tmp) != 0 {
		t.Fatal("incomplete refresh left temporary files")
	}
	a.Close()
	a, err = New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err = open(body, rev1); err != nil {
		t.Fatal(err)
	}
	// Size limits on ordinary text reads must still apply on a warm cache.
	if _, _, err = a.readPP365(ctx, src, src.Config.PPFile, 1024); err == nil {
		t.Fatal("editor limit was ignored")
	}
	if gets.Load() != 1 {
		t.Fatal("restart or size check fetched the body again")
	}
	updated.Store(true)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := open(next, rev2); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if gets.Load() != 2 {
		t.Fatalf("same-size remote change fetched %d bodies, want one", gets.Load()-1)
	}
	// Corrupt the last tag after many blocks. No partially written stage may escape.
	f, err := os.OpenFile(cache, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	off := int64(len(encrypted) - 1)
	if _, err = f.ReadAt(encrypted[:1], off); err != nil {
		t.Fatal(err)
	}
	encrypted[0] ^= 1
	if _, err = f.WriteAt(encrypted[:1], off); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err = open(next, rev2); err != nil {
		t.Fatal(err)
	}
	if gets.Load() != 3 {
		t.Fatal("corrupt cache not replaced")
	}
	stages, _ := filepath.Glob(filepath.Join(a.dataPath, "plugin-document-staging", "remote-*"))
	if len(stages) != 0 {
		t.Fatal("partial stage left behind")
	}
	for _, status := range []int32{401, 403, 404, 503} {
		denied.Store(status)
		if err = open(next, rev2); err == nil {
			t.Fatalf("used stale bytes on HTTP %d", status)
		}
	}
	denied.Store(0)
	wrongTag.Store(true)
	if err = open(next, rev2); err == nil {
		t.Fatal("accepted mismatched ETag")
	}
	wrongTag.Store(false)
	unsupported.Store(true)
	if err = open(next, rev2); err != nil {
		t.Fatal(err)
	}
	if gets.Load() != 4 {
		t.Fatal("HEAD fallback did not re-download")
	}
	unsupported.Store(false)
	// Simulate an unusable cache directory even when running as root.
	dir := filepath.Dir(cache)
	if err = os.Rename(dir, dir+".hold"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = open(next, rev2); err != nil || gets.Load() != 5 {
		t.Fatal("unavailable cache blocked cloud read", err)
	}
	if err = os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(dir+".hold", dir); err != nil {
		t.Fatal(err)
	}
	t.Logf("17 MiB project: registration + first open + restart = 1 GET; 3 simultaneous opens after same-size edit = 1 more GET; corruption and old server = 1 GET each")
	remote.Close()
	if err = open(next, rev2); err == nil {
		t.Fatal("offline open served stale data")
	}
	requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{}}), 200)
	if _, err = os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("deleted source left cached file", err)
	}
}

func TestPP365CacheRemovalDuringWarm(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, token, grant := newID(), newID()+newID(), "v1."+strings.Repeat("B", 124)
	started, stopped := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Name: "wait.pp", Permission: "read", Expires: time.Now().Unix() + 900})
			return
		}
		w.Header().Set("ETag", `"`+doc+`"`)
		w.Header().Set("X-PP365-Revision", doc)
		io.WriteString(w, "{")
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
		close(stopped)
	}))
	defer remote.Close()
	defer close(release)
	a := testApp(t)
	src := Source{ID: "warm", Type: "pp365", Enabled: true}
	link := fmt.Sprintf("%s/share/%s#access=%s&cert=%x", remote.URL, doc, grant, sha256.Sum256(remote.Certificate().Raw))
	requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}}}), 200)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no warm transfer")
	}
	requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{}}), 200)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("removal did not cancel warm transfer")
	}
	a.Close()
	files, _ := os.ReadDir(filepath.Dir(a.pp365CachePath(src.ID)))
	if len(files) != 0 {
		t.Fatal("removed reference left transfer artifacts")
	}
}
