package server

import (
	"context"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// One encrypted file per reference. The filename contains neither the URL nor
// the grant. A new grant for the same document gets a different binding.
func (a *App) pp365CachePath(id string) string {
	return filepath.Join(a.dataPath, "pp365-cache", hash([]byte(id))+".cache")
}

func (a *App) pp365CurrentLocked(src Source, c *pp365Client) bool {
	live, ok := a.findSource(src.ID)
	return ok && live.Enabled && live.Type == "pp365" && a.pp365Clients[src.ID] == c &&
		markdownSourceIdentity(live) == markdownSourceIdentity(src) && a.vault != nil && a.vault.Unlocked()
}

// Derive a fresh file key from the vault grant, a random salt and the exact
// server revision. Never retain the grant or the file key in the client.
func (a *App) pp365CacheCipher(src Source, c *pp365Client, rev string, salt []byte) (cipher.AEAD, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.pp365CurrentLocked(src, c) {
		return nil, errPP365Auth
	}
	g := a.sourceCredentialEntryLocked(src.ID).PP365
	if g == nil || g.Device != c.binding || g.URL != src.Config.URL {
		return nil, errPP365Auth
	}
	mac := hmac.New(sha256.New, []byte(g.Token))
	mac.Write([]byte("aide/pp365/cache/v1\x00" + src.ID + "\x00" + g.URL + "\x00" + g.Device + "\x00" + rev))
	mac.Write(salt)
	key := mac.Sum(nil)
	defer zeroBytes(key)
	return gcmFor(key)
}

const pp365CacheBlock = 256 << 10

var errPP365CacheMiss = errors.New("pp365 本地副本不可用")

// Full blocks are followed by exactly one short block (possibly empty).
// The per-file key and monotonic nonce bind the order. A truncated file,
// including one ending exactly at a block boundary, cannot pass validation.
func (a *App) readPP365Cache(ctx context.Context, src Source, c *pp365Client, rev string, size int64, preview bool, out io.Writer) (int64, error) {
	f, err := os.Open(a.pp365CachePath(src.ID))
	if err != nil {
		return 0, errPP365CacheMiss
	}
	defer f.Close()
	var salt [32]byte
	if _, err = io.ReadFull(f, salt[:]); err != nil {
		return 0, errPP365CacheMiss
	}
	box, err := a.pp365CacheCipher(src, c, rev, salt[:])
	if err != nil {
		return 0, err
	}
	if size >= 0 {
		st, e := f.Stat()
		if e != nil || st.Size() != int64(len(salt))+size+(size/pp365CacheBlock+1)*int64(box.Overhead()) {
			return 0, errPP365CacheMiss
		}
	}
	buf := make([]byte, pp365CacheBlock+box.Overhead())
	nonce := make([]byte, box.NonceSize())
	var total int64
	for seq := uint64(0); ; seq++ {
		if err = ctx.Err(); err != nil {
			return 0, err
		}
		n, e := io.ReadFull(f, buf)
		if e != nil && e != io.ErrUnexpectedEOF {
			return 0, errPP365CacheMiss
		}
		binary.BigEndian.PutUint64(nonce, seq)
		plain, e := box.Open(buf[:0], nonce, buf[:n], nil)
		if e != nil {
			return 0, errPP365CacheMiss
		}
		if preview && len(plain) > attachmentPreviewPrefix {
			plain = plain[:attachmentPreviewPrefix]
		}
		if _, e = out.Write(plain); e != nil {
			return 0, e
		}
		total += int64(len(plain))
		if preview || n < len(buf) {
			if !preview && size >= 0 && total != size {
				return 0, errPP365CacheMiss
			}
			return total, nil
		}
	}
}

// Copy once into the caller's private destination and an optional cache file.
// A full/unwritable cache must not prevent an otherwise successful open/save.
func (a *App) copyPP365(ctx context.Context, src Source, c *pp365Client, rev string, size int64, in io.Reader, out io.Writer, expectedHash string) (int64, error) {
	path := a.pp365CachePath(src.ID)
	dir := filepath.Dir(path)
	var tmp *os.File
	var box cipher.AEAD
	var salt [32]byte
	if os.MkdirAll(dir, 0700) == nil {
		if _, err := rand.Read(salt[:]); err == nil {
			box, _ = a.pp365CacheCipher(src, c, rev, salt[:])
			if box != nil {
				tmp, _ = os.CreateTemp(dir, ".fetch-")
			}
		}
	}
	discardTemp := func() {
		if tmp != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
			tmp = nil
		}
	}
	defer discardTemp()
	var nonce []byte
	if tmp != nil {
		nonce = make([]byte, box.NonceSize())
		if _, err := tmp.Write(salt[:]); err != nil {
			discardTemp()
		}
	}
	// A saved stage is re-read after the HTTP transfer. Publish it only if
	// it still matches the exact bytes acknowledged by the server.
	h := sha256.New()
	if expectedHash != "" {
		in = io.TeeReader(in, h)
	}
	buf := make([]byte, pp365CacheBlock, pp365CacheBlock+32)
	var total int64
	for seq := uint64(0); ; seq++ {
		if tmp == nil && out == io.Discard {
			return 0, errPP365CacheMiss
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		// Distinguish a clean final short block from a truncated chunked HTTP body.
		n := 0
		for n < len(buf) {
			m, e := in.Read(buf[n:])
			n += m
			if e == io.EOF {
				break
			}
			if e != nil {
				return 0, errors.New("pp365 文件读取中断")
			}
		}
		total += int64(n)
		if size >= 0 && total > size {
			return 0, errors.New("pp365 文件长度不一致")
		}
		if written, e := out.Write(buf[:n]); e != nil {
			if tmp == nil || !errors.Is(e, syscall.ENOSPC) {
				return 0, e
			}
			// Release the optional cache first if the stage and cache compete for space.
			discardTemp()
			if _, e = out.Write(buf[written:n]); e != nil {
				return 0, e
			}
		}
		if tmp != nil {
			binary.BigEndian.PutUint64(nonce, seq)
			if _, e := tmp.Write(box.Seal(buf[:0], nonce, buf[:n], nil)); e != nil {
				discardTemp()
			}
		}
		if n < len(buf) {
			break
		}
	}
	if total == 0 || size >= 0 && total != size {
		return 0, errors.New("pp365 文件读取中断")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if expectedHash != "" && hex.EncodeToString(h.Sum(nil)) != expectedHash {
		return 0, errPP365Conflict
	}
	if tmp != nil && tmp.Close() == nil {
		a.mu.Lock()
		if a.pp365CurrentLocked(src, c) && os.Rename(tmp.Name(), path) == nil {
			tmp = nil
		}
		a.mu.Unlock()
	}
	return total, nil
}

// Called after the registry has been updated, also after a restart when a
// deleted reference may no longer have a live client.
func (a *App) sweepPP365CacheLocked(startup bool) {
	dir := filepath.Dir(a.pp365CachePath(""))
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keep := make(map[string]bool)
	for _, src := range a.sourceRegistry.Sources {
		if src.Type == "pp365" && src.Enabled {
			keep[filepath.Base(a.pp365CachePath(src.ID))] = true
		}
	}
	for _, f := range files {
		orphan := strings.HasSuffix(f.Name(), ".cache") && !keep[f.Name()]
		if !f.IsDir() && (orphan || startup && strings.HasPrefix(f.Name(), ".fetch-")) {
			_ = os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}

// Never turn a confirmed remote write into a failure because of local caching.
func (a *App) cachePP365Save(ctx context.Context, src Source, c *pp365Client, rev string, size int64, in io.Reader, expectedHash string) {
	select {
	case c.fetch <- struct{}{}:
		defer func() { <-c.fetch }()
		_, _ = a.copyPP365(ctx, src, c, rev, size, in, io.Discard, expectedHash)
	case <-ctx.Done():
	case <-a.bgCtx.Done():
	}
}
