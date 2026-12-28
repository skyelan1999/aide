//go:build linux

// Runs only inside the disposable trial. It does not execute user code.
// The caller supplies one base64-encoded JSON request, never a shell program.
package main

import (
	"bufio"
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
const maxRangeText = 12 << 10
const maxInspectableFile = 256 << 20
const resolve = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV

type request struct {
	Op           string
	Path         string
	Paths        []string
	Names        []string
	Executable   string
	Source       string
	BlockedRoots []string
	SkillsRoot   string
	Version      string
	Content      string
	OldText      string
	ExpectedHash string
	Offset       *int64
	Limit        *int64
	ByteOffset   *int64
	ByteLimit    *int64
}
type snapshot struct {
	Executables   []executableMetadata   `json:",omitempty"`
	Paths         []pathMetadata         `json:",omitempty"`
	PythonRuntime *pythonRuntimeMetadata `json:",omitempty"`
	// These facts describe the checks performed by the file helper.
	Regular              bool   `json:"Regular,omitempty"`
	LinkCount            uint64 `json:"LinkCount,omitempty"`
	PathGuard            string `json:"PathGuard,omitempty"`
	WriteDenied          bool   `json:"WriteDenied,omitempty"`
	Image                []byte `json:"Image,omitempty"`
	Exists               bool
	Version              string
	Hash                 string
	Content              string
	FileSize             int64  `json:"FileSize,omitempty"`
	RangeKind            string `json:"RangeKind,omitempty"`
	NextOffset           int64  `json:"NextOffset,omitempty"`
	NextByteOffset       int64  `json:"NextByteOffset,omitempty"`
	More                 bool   `json:"More"`
	Error                string
	FileHash, EditedHash string `json:",omitempty"`
	ExcerptStart         int64  `json:",omitempty"`
	rangeIdentity        string
	mode                 uint32
}

func readAt(dir int, name string) (snapshot, error) { return loadAt(dir, name, false) }

func rangeVersion(st *unix.Stat_t) string {
	return fmt.Sprintf("range:%d:%d:%d:%d:%o:%d:%d:%d:%d:%d:%d:%d", st.Dev, st.Ino, st.Uid, st.Gid, st.Mode, st.Nlink, st.Size, st.Mtim.Sec, st.Mtim.Nsec, st.Ctim.Sec, st.Ctim.Nsec, st.Mode&0777)
}

func readRangeAt(dir int, name string, r request) (snapshot, error) {
	lineRange := r.Offset != nil || r.Limit != nil
	byteRange := r.ByteOffset != nil || r.ByteLimit != nil
	if lineRange == byteRange {
		return snapshot{}, errors.New("provide exactly one bounded read range")
	}
	if lineRange && (r.Offset == nil || r.Limit == nil || *r.Offset < 0 || *r.Limit < 1 || *r.Limit > 512) {
		return snapshot{}, errors.New("invalid line range")
	}
	if byteRange && (r.ByteOffset == nil || r.ByteLimit == nil || *r.ByteOffset < 0 || *r.ByteLimit < 1 || *r.ByteLimit > maxRangeText) {
		return snapshot{}, errors.New("invalid byte range")
	}
	fd, err := openBeneath(dir, name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NOCTTY, Resolve: resolve})
	if errors.Is(err, unix.ENOENT) {
		return snapshot{Version: "missing"}, nil
	}
	if err != nil {
		return snapshot{}, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var before unix.Stat_t
	if err = unix.Fstat(fd, &before); err != nil {
		return snapshot{}, err
	}
	if before.Mode&unix.S_IFMT != unix.S_IFREG || before.Nlink != 1 || before.Mode&07000 != 0 || before.Size < 0 || before.Size > maxInspectableFile {
		return snapshot{}, fmt.Errorf("requires a single-link regular text file up to %d bytes", maxInspectableFile)
	}
	var content []byte
	var nextOffset, nextByteOffset int64
	var more bool
	rangeKind := ""
	if lineRange {
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return snapshot{}, err
		}
		content, nextOffset, nextByteOffset, more, err = readLineRange(f, *r.Offset, *r.Limit)
		rangeKind = "lines"
	} else {
		offset, limit := *r.ByteOffset, *r.ByteLimit
		if offset > before.Size {
			return snapshot{}, errors.New("byteOffset exceeds file size")
		}
		if offset < before.Size {
			var first [1]byte
			if _, err = f.ReadAt(first[:], offset); err != nil {
				return snapshot{}, err
			}
			if first[0]&0xC0 == 0x80 {
				return snapshot{}, errors.New("byteOffset must be at a UTF-8 character boundary")
			}
		}
		buf := make([]byte, limit)
		n, readErr := f.ReadAt(buf, offset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return snapshot{}, readErr
		}
		end := n
		for at := 0; at < end; {
			_, size := utf8.DecodeRune(buf[at:end])
			if size == 1 && buf[at] >= utf8.RuneSelf {
				if !utf8.FullRune(buf[at:end]) {
					end = at
					break
				}
				return snapshot{}, errors.New("file range is not valid UTF-8 text")
			}
			at += size
		}
		if end == 0 && n > 0 {
			return snapshot{}, errors.New("byteLimit is too small for the next UTF-8 character")
		}
		content = buf[:end]
		if bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) {
			return snapshot{}, errors.New("file range is binary or invalid UTF-8")
		}
		nextByteOffset = offset + int64(end)
		more = nextByteOffset < before.Size
		rangeKind = "bytes"
	}
	if err != nil {
		return snapshot{}, err
	}
	if bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) {
		return snapshot{}, errors.New("file range is binary or invalid UTF-8")
	}
	var after unix.Stat_t
	if err = unix.Fstat(fd, &after); err != nil {
		return snapshot{}, err
	}
	if rangeVersion(&before) != rangeVersion(&after) {
		return snapshot{}, errors.New("file changed during bounded read; read the range again")
	}
	return snapshot{
		Exists: true, Regular: true, LinkCount: uint64(before.Nlink), Version: rangeVersion(&before), Hash: fmt.Sprintf("%x", sha256.Sum256(content)), Content: string(content),
		FileSize: before.Size, RangeKind: rangeKind, NextOffset: nextOffset, NextByteOffset: nextByteOffset, More: more,
		mode: before.Mode & 0777,
	}, nil
}

func readLineRange(f *os.File, offset, limit int64) ([]byte, int64, int64, bool, error) {
	reader := bufio.NewReaderSize(f, 16<<10)
	var output bytes.Buffer
	var lineNumber, selected, byteOffset int64
	for {
		capture := lineNumber >= offset && selected < limit
		lineStartByte := byteOffset
		var line []byte
		eof := false
		for {
			fragment, err := reader.ReadSlice('\n')
			byteOffset += int64(len(fragment))
			if capture {
				if output.Len()+len(line)+len(fragment) > maxRangeText {
					if output.Len() == 0 {
						return nil, 0, 0, false, fmt.Errorf("line exceeds bounded read size; use byteOffset=%d and byteLimit", lineStartByte)
					}
					return output.Bytes(), lineNumber, lineStartByte, true, nil
				}
				line = append(line, fragment...)
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, 0, 0, false, err
			}
			if errors.Is(err, io.EOF) && len(fragment) == 0 {
				eof = true
				break
			}
			if capture {
				output.Write(line)
				selected++
			}
			lineNumber++
			if errors.Is(err, io.EOF) {
				eof = true
			}
			break
		}
		if eof {
			if offset > lineNumber {
				return nil, 0, 0, false, errors.New("line offset exceeds file length")
			}
			return output.Bytes(), lineNumber, byteOffset, false, nil
		}
		if selected >= limit || output.Len() >= maxRangeText {
			_, err := reader.Peek(1)
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, 0, 0, false, err
			}
			return output.Bytes(), lineNumber, byteOffset, err == nil, nil
		}
	}
}

func loadAt(dir int, name string, image bool) (snapshot, error) {
	limit := int64(maxText)
	if image {
		limit = 4 << 20
	}
	return loadBoundedAt(dir, name, image, limit)
}

func loadBoundedAt(dir int, name string, image bool, limit int64) (snapshot, error) {
	fd, err := openBeneath(dir, name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NOCTTY, Resolve: resolve})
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
	var end unix.Stat_t
	if err = unix.Fstat(fd, &end); err != nil || rangeVersion(&end) != rangeVersion(&st) || int64(len(b)) != st.Size {
		return snapshot{}, errors.New("file changed during read")
	}
	if int64(len(b)) > limit || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return snapshot{}, errors.New("binary or oversized file")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(b))
	// Exclude ctime: exchanging names changes ctime even for a matching file.
	version := fmt.Sprintf("%d:%d:%d:%d:%o:%d:%d:%s", st.Dev, st.Ino, st.Uid, st.Gid, st.Mode, st.Mtim.Sec, st.Mtim.Nsec, hash)
	return snapshot{Exists: true, Regular: true, LinkCount: uint64(st.Nlink), Version: version, Hash: hash, Content: string(b), rangeIdentity: rangeVersion(&st), mode: st.Mode & 0777}, nil
}

// openBeneath uses openat2 when the kernel exposes it. Some container hosts
// filter that syscall as ENOSYS, so retain the same path guarantees with an
// openat walk: every component is opened relative to an already-open directory
// with O_NOFOLLOW, and mount IDs (or device IDs on older kernels) are checked
// against the starting directory.
func openBeneath(dir int, name string, how *unix.OpenHow) (int, error) {
	fd, err := unix.Openat2(dir, name, how)
	if !errors.Is(err, unix.ENOSYS) {
		return fd, err
	}
	return openBeneathFallback(dir, name, how)
}

func openBeneathFallback(dir int, name string, how *unix.OpenHow) (int, error) {
	if name == "" || strings.HasPrefix(name, "/") || path.Clean(name) != name ||
		strings.ContainsAny(name, "\\\x00\r\n") ||
		how.Resolve&unix.RESOLVE_BENEATH == 0 || how.Resolve&unix.RESOLVE_NO_SYMLINKS == 0 || how.Resolve&unix.RESOLVE_NO_XDEV == 0 {
		return -1, unix.EINVAL
	}
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return -1, unix.EINVAL
		}
	}
	var rootStat unix.Stat_t
	if err := unix.Fstat(dir, &rootStat); err != nil {
		return -1, err
	}
	rootMount, hasRootMount := mountID(dir)
	cur, err := unix.Dup(dir)
	if err != nil {
		return -1, err
	}
	unix.CloseOnExec(cur)
	owned := true
	closeCurrent := func() {
		if owned {
			_ = unix.Close(cur)
			owned = false
		}
	}
	for i, part := range parts {
		final := i == len(parts)-1
		flags := int(how.Flags) | unix.O_NOFOLLOW | unix.O_CLOEXEC
		mode := uint32(how.Mode)
		if !final {
			flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NOCTTY
			mode = 0
		}
		next, openErr := unix.Openat(cur, part, flags, mode)
		if openErr != nil {
			closeCurrent()
			return -1, openErr
		}
		if hasRootMount {
			if mount, ok := mountID(next); !ok || mount != rootMount {
				_ = unix.Close(next)
				closeCurrent()
				return -1, unix.EXDEV
			}
		} else {
			var st unix.Stat_t
			if statErr := unix.Fstat(next, &st); statErr != nil || st.Dev != rootStat.Dev {
				_ = unix.Close(next)
				closeCurrent()
				if statErr != nil {
					return -1, statErr
				}
				return -1, unix.EXDEV
			}
		}
		if final {
			closeCurrent()
			return next, nil
		}
		closeCurrent()
		cur, owned = next, true
	}
	closeCurrent()
	return -1, unix.EINVAL
}

func mountID(fd int) (uint64, bool) {
	var st unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_STATX_SYNC_AS_STAT, unix.STATX_MNT_ID, &st); err != nil || st.Mask&unix.STATX_MNT_ID == 0 {
		return 0, false
	}
	return st.Mnt_id, true
}

func validSkillRead(r request) bool {
	root := r.SkillsRoot
	if r.Op != "read" || root == "" || len(root) > 1024 || path.Clean(root) != root ||
		strings.ContainsAny(root, "\\\x00\r\n") || path.Base(root) != "skills" || path.Base(path.Dir(root)) != ".agents" ||
		!(strings.HasPrefix(root, "/app/") || strings.HasPrefix(root, "/output/") || strings.HasPrefix(root, "/workspace/") || strings.HasPrefix(root, "/results/")) ||
		path.Clean(r.Path) != r.Path || len(r.Path) > 1024 || strings.ContainsAny(r.Path, "\\\x00\r\n") ||
		path.Base(r.Path) != "SKILL.md" || path.Dir(path.Dir(r.Path)) != root {
		return false
	}
	parts := strings.Split(root, "/")[1:]
	for i, part := range parts {
		if part == "" || (strings.HasPrefix(part, ".") && !(part == ".agents" && i == len(parts)-2)) {
			return false
		}
	}
	child := path.Base(path.Dir(r.Path))
	return child != "" && !strings.HasPrefix(child, ".")
}

// A replacement needs write access to both the file (when present) and its
// parent directory. Report only definite permission failures. The actual write
// still performs its own checks because permissions may change after a read.
func fileWriteDenied(dir int, name string, exists bool) bool {
	denied := func(err error) bool {
		return errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EROFS)
	}
	if err := unix.Faccessat(dir, ".", unix.W_OK|unix.X_OK, unix.AT_EACCESS); err != nil {
		return denied(err)
	}
	if exists {
		return denied(unix.Faccessat(dir, name, unix.W_OK, unix.AT_EACCESS|unix.AT_SYMLINK_NOFOLLOW))
	}
	return false
}

func operate(root int, r request) (snapshot, error) {
	skillRead := validSkillRead(r)
	if r.SkillsRoot != "" && !skillRead {
		return snapshot{}, errors.New("invalid read-only skill path")
	}
	sharedInput := strings.HasPrefix(r.Path, "/shared/")
	if sharedInput {
		if (r.Op != "read" && r.Op != "image") || r.Version != "" || r.Content != "" ||
			r.OldText != "" || r.ExpectedHash != "" {
			return snapshot{}, errors.New("shared input is read-only")
		}
		switch strings.ToLower(path.Base(r.Path)) {
		case "id_rsa", "id_ed25519", "credentials", "credentials.json", "auth.json", "access-token", "authorized_keys", "shadow":
			return snapshot{}, errors.New("credential path blocked")
		}
		switch strings.ToLower(path.Ext(r.Path)) {
		case ".pem", ".key", ".p12":
			return snapshot{}, errors.New("credential path blocked")
		}
	}
	if path.Clean(r.Path) != r.Path || strings.ContainsAny(r.Path, "\\\x00\r\n") ||
		(!strings.HasPrefix(r.Path, "/app/") && !strings.HasPrefix(r.Path, "/output/") && !strings.HasPrefix(r.Path, "/workspace/") && !strings.HasPrefix(r.Path, "/results/") && !sharedInput) {
		return snapshot{}, errors.New("use a canonical trial path or read-only /shared input")
	}
	for _, part := range strings.Split(r.Path, "/") {
		if strings.HasPrefix(part, ".") && !(skillRead && part == ".agents") {
			return snapshot{}, errors.New("hidden paths are outside the file bridge")
		}
	}
	dir, err := openBeneath(root, strings.TrimPrefix(path.Dir(r.Path), "/"), &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolve})
	if err != nil {
		return snapshot{}, fmt.Errorf("unsafe or missing parent directory: %w", err)
	}
	defer unix.Close(dir)
	name := path.Base(r.Path)
	if r.Op == "image" {
		return loadAt(dir, name, true)
	}
	ranged := r.Offset != nil || r.Limit != nil || r.ByteOffset != nil || r.ByteLimit != nil
	if ranged {
		if r.Op != "read" {
			return snapshot{}, errors.New("bounded ranges are supported only for reads")
		}
		result, err := readRangeAt(dir, name, r)
		if sharedInput {
			result.WriteDenied = true
		}
		return result, err
	}
	edit := r.Op == "preview_edit" || r.OldText != "" || r.ExpectedHash != ""
	readText := readAt
	if edit {
		readText = func(dir int, name string) (snapshot, error) {
			return loadBoundedAt(dir, name, false, maxEditFile)
		}
	}
	before, err := readText(dir, name)
	if err != nil {
		return before, err
	}
	if r.Op == "read" && !edit {
		before.WriteDenied = sharedInput || fileWriteDenied(dir, name, before.Exists)
		return before, nil
	}
	if len(r.Content) > maxText || strings.IndexByte(r.Content, 0) >= 0 || !utf8.ValidString(r.Content) {
		return snapshot{}, errors.New("requires UTF-8 text up to 32 KiB")
	}
	if edit {
		preview, updated, err := prepareEdit(before, r)
		if err != nil {
			return snapshot{}, err
		}
		if r.Op == "preview_edit" {
			preview.WriteDenied = fileWriteDenied(dir, name, true)
			return preview, nil
		}
		if r.Op != "write" || r.ExpectedHash != preview.EditedHash {
			return snapshot{}, errors.New("edit no longer matches approved content")
		}
		r.Content = updated
	} else if r.Op != "write" || r.Version != before.Version {
		return snapshot{}, errors.New("version mismatch; read_file again")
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
	staged, err := readText(dir, tmp)
	if err != nil || staged.Content != r.Content {
		return snapshot{}, errors.New("staged content changed")
	}
	if before.Exists {
		if err = unix.Renameat2(dir, tmp, dir, name, unix.RENAME_EXCHANGE); err != nil {
			return snapshot{}, err
		}
		displaced, err := readText(dir, tmp)
		if err != nil || displaced.Version != before.Version {
			cleanup = false
			current, e := readText(dir, name)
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
	after, err := readText(dir, name)
	if err != nil || after.Version != staged.Version || after.Content != r.Content {
		cleanup = false
		return snapshot{}, errors.New("readback failed; inspect target before continuing")
	}
	if edit {
		// The complete readback was verified locally. Never send the whole
		// file over the bridge for an anchored edit.
		after.FileSize, after.Content = int64(len(after.Content)), ""
	}
	return after, nil
}

// pathGuard reports the resolution protection available to this helper.
// Device-only fallback cannot distinguish bind mounts on the same device.
func pathGuard(root int) string {
	fd, err := unix.Openat2(root, ".", &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolve})
	if err == nil {
		_ = unix.Close(fd)
		return "openat2-no-xdev"
	}
	if !errors.Is(err, unix.ENOSYS) {
		return "unknown"
	}
	if _, ok := mountID(root); ok {
		return "mount-id"
	}
	return "device-id"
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
	if r.Op == "executable_metadata" {
		metadata, err := inspectExecutables(root, r.Names, r.BlockedRoots)
		return snapshot{Executables: metadata}, err
	}
	if r.Op == "python_runtime_metadata" {
		metadata, err := inspectPythonRuntime(root, r.Executable, r.Path, r.BlockedRoots)
		return snapshot{PythonRuntime: metadata}, err
	}
	if r.Op == "python_inline_runtime_metadata" {
		metadata, err := inspectPythonInlineRuntime(root, r.Executable, r.Source, r.BlockedRoots)
		return snapshot{PythonRuntime: metadata}, err
	}
	if r.Op == "path_metadata" {
		metadata, err := inspectPaths(root, r.Paths, r.BlockedRoots)
		return snapshot{Paths: metadata}, err
	}
	s, err := operate(root, r)
	if err == nil {
		s.PathGuard = pathGuard(root)
	}
	return s, err
}
func main() {
	s, err := run()
	if err != nil {
		s = snapshot{Error: err.Error()}
	}
	_ = json.NewEncoder(os.Stdout).Encode(s)
}
