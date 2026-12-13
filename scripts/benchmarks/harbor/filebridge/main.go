//go:build linux

// Runs only inside the disposable trial. It does not execute user code.
// The caller supplies one base64-encoded JSON request, never a shell program.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const maxText = 32 << 10
const resolve = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV

type request struct {
	Op      string
	Path    string
	Version string
	Content string
}
type snapshot struct {
	Image   []byte `json:"Image,omitempty"`
	Exists  bool
	Version string
	Hash    string
	Content string
	Error   string
	mode    uint32
}

func readAt(dir int, name string) (snapshot, error) { return loadAt(dir, name, false) }
func loadAt(dir int, name string, image bool) (snapshot, error) {
	limit := int64(maxText)
	if image {
		limit = 4 << 20
	}
	fd, err := unix.Openat2(dir, name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NOCTTY, Resolve: resolve})
	if errors.Is(err, unix.ENOENT) {
		return snapshot{Version: "missing"}, nil
	}
	if err != nil {
		return snapshot{}, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return snapshot{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Mode&07000 != 0 || st.Size > limit {
		return snapshot{}, fmt.Errorf("requires a single-link regular file up to %d bytes", limit)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return snapshot{}, err
	}
	if image {
		if int64(len(b)) > limit || !(bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) || bytes.HasPrefix(b, []byte("\xff\xd8\xff"))) {
			return snapshot{}, errors.New("expected PNG or JPEG")
		}
		return snapshot{Exists: true, Image: b, Hash: fmt.Sprintf("%x", sha256.Sum256(b))}, nil
	}
	if len(b) > maxText || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return snapshot{}, errors.New("binary or oversized file")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(b))
	// Exclude ctime: exchanging names changes ctime even for a matching file.
	version := fmt.Sprintf("%d:%d:%d:%d:%o:%d:%d:%s", st.Dev, st.Ino, st.Uid, st.Gid, st.Mode, st.Mtim.Sec, st.Mtim.Nsec, hash)
	return snapshot{Exists: true, Version: version, Hash: hash, Content: string(b), mode: st.Mode & 0777}, nil
}
func operate(root int, r request) (snapshot, error) {
	if path.Clean(r.Path) != r.Path || strings.ContainsAny(r.Path, "\\\x00\r\n") ||
		(!strings.HasPrefix(r.Path, "/app/") && !strings.HasPrefix(r.Path, "/output/")) {
		return snapshot{}, errors.New("use a canonical trial path under /app or /output")
	}
	for _, part := range strings.Split(r.Path, "/") {
		if strings.HasPrefix(part, ".") {
			return snapshot{}, errors.New("hidden paths are outside the file bridge")
		}
	}
	dir, err := unix.Openat2(root, strings.TrimPrefix(path.Dir(r.Path), "/"), &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolve})
	if err != nil {
		return snapshot{}, fmt.Errorf("unsafe or missing parent directory: %w", err)
	}
	defer unix.Close(dir)
	name := path.Base(r.Path)
	if r.Op == "image" {
		return loadAt(dir, name, true)
	}
	before, err := readAt(dir, name)
	if err != nil || r.Op == "read" {
		return before, err
	}
	if r.Op != "write" || r.Version != before.Version {
		return snapshot{}, errors.New("version mismatch; read_file again")
	}
	if len(r.Content) > maxText || strings.IndexByte(r.Content, 0) >= 0 || !utf8.ValidString(r.Content) {
		return snapshot{}, errors.New("requires UTF-8 text up to 32 KiB")
	}
	if before.Exists {
		if err = unix.Faccessat(dir, name, unix.W_OK, unix.AT_EACCESS|unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return snapshot{}, err
		}
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return snapshot{}, err
	}
	tmp := fmt.Sprintf(".aide-%x", nonce)
	fd, err := unix.Openat(dir, tmp, unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_WRONLY|unix.O_CLOEXEC, 0600)
	if err != nil {
		return snapshot{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = unix.Unlinkat(dir, tmp, 0)
		}
	}()
	f := os.NewFile(uintptr(fd), tmp)
	defer f.Close()
	if _, err = f.WriteString(r.Content); err != nil {
		return snapshot{}, err
	}
	mode := uint32(0644)
	if before.Exists {
		mode = before.mode
	}
	if err = unix.Fchmod(fd, mode); err != nil {
		return snapshot{}, err
	}
	if err = f.Sync(); err != nil {
		return snapshot{}, err
	}
	staged, err := readAt(dir, tmp)
	if err != nil || staged.Content != r.Content {
		return snapshot{}, errors.New("staged content changed")
	}
	if before.Exists {
		if err = unix.Renameat2(dir, tmp, dir, name, unix.RENAME_EXCHANGE); err != nil {
			return snapshot{}, err
		}
		displaced, err := readAt(dir, tmp)
		if err != nil || displaced.Version != before.Version {
			cleanup = false
			current, e := readAt(dir, name)
			if e != nil || current.Version != staged.Version || unix.Renameat2(dir, tmp, dir, name, unix.RENAME_EXCHANGE) != nil {
				return snapshot{}, fmt.Errorf("concurrent update; inspect both target and %s before proceeding", tmp)
			}
			cleanup = true
			return snapshot{}, errors.New("version changed during write; rolled back")
		}
	} else {
		if err = unix.Renameat2(dir, tmp, dir, name, unix.RENAME_NOREPLACE); err != nil {
			return snapshot{}, err
		}
		cleanup = false
	}
	after, err := readAt(dir, name)
	if err != nil || after.Version != staged.Version || after.Content != r.Content {
		cleanup = false
		return snapshot{}, errors.New("readback failed; inspect target before continuing")
	}
	return after, nil
}
func run() (snapshot, error) {
	var r request
	if len(os.Args) != 2 {
		return snapshot{}, errors.New("expected one request")
	}
	b, err := base64.StdEncoding.DecodeString(os.Args[1])
	if err != nil || !utf8.Valid(b) || json.Unmarshal(b, &r) != nil {
		return snapshot{}, errors.New("invalid request")
	}
	root, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return snapshot{}, err
	}
	defer unix.Close(root)
	return operate(root, r)
}
func main() {
	s, err := run()
	if err != nil {
		s = snapshot{Error: err.Error()}
	}
	_ = json.NewEncoder(os.Stdout).Encode(s)
}
