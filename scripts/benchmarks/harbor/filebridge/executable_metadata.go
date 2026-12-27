//go:build linux

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

// Metadata is limited to system locations and explicit toolchain bin paths.
// No target is executed and no file contents are returned. Opens stay beneath the trial root,
// reject symlinked parents and mount crossings, and are rechecked by fd.
type executableDirectory struct {
	Path     string
	Mode     string
	UID, GID uint32
}
type executableLink struct {
	Path, Target string
	UID, GID     uint32
}
type executableMetadata struct {
	Name, Path, Resolved, Format, Error string
	SHA256                              string
	PathCertain                         bool
	Regular                             bool
	Mode                                string
	UID, GID                            uint32
	Links                               []executableLink
	Parents                             []executableDirectory
}

func executableBinDir(p string) bool {
	switch p {
	case "/usr/local/bin", "/usr/bin", "/bin", "/usr/local/sbin", "/usr/sbin", "/sbin":
		return true
	}
	return false
}

func executableTarget(p string) bool {
	if executableToolchainTarget(p) {
		return true
	}
	if p != path.Clean(p) || strings.ContainsAny(p, "\\\x00\r\n") || strings.Contains(p, "/.") {
		return false
	}
	return executableBinDir(path.Dir(p)) ||
		strings.HasPrefix(p, "/usr/local/lib/node_modules/") ||
		strings.HasPrefix(p, "/usr/share/nodejs/")
}

// Permit bounded metadata and ELF digests for explicit toolchain executables.
// Hidden directories outside this fixed set and arbitrary home files are excluded.
func executableToolchainTarget(p string) bool {
	if !path.IsAbs(p) || p != path.Clean(p) || len(p) > 1024 || strings.ContainsAny(p, "\\\x00\r\n") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	valid := func(s string) bool { return executableName(s) && s[0] != '+' }
	if len(parts) < 5 || parts[0] != "home" || !valid(parts[1]) ||
		parts[len(parts)-2] != "bin" || !valid(parts[len(parts)-1]) {
		return false
	}
	switch parts[2] {
	case ".opam", ".cargo", ".rustup", ".local", ".nvm", ".pyenv", ".rbenv", ".asdf":
	default:
		return false
	}
	for _, part := range parts[3 : len(parts)-2] {
		if !valid(part) {
			return false
		}
	}
	return true
}

func executableName(s string) bool {
	return s != "" && len(s) <= 128 && !strings.HasPrefix(s, "-") && !strings.HasPrefix(s, ".") &&
		strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.+-") == ""
}

// Virtual environments are explicit candidates only. Their links may stay
// within the same environment or resolve to a system Python binary.
var venvPythonPath = regexp.MustCompile(`^/opt/[A-Za-z0-9][A-Za-z0-9_-]{0,63}/bin/python(?:3(?:\.[0-9]{1,2})?)?$`)

func venvPythonRoot(name string) string {
	if !venvPythonPath.MatchString(name) {
		return ""
	}
	return path.Dir(path.Dir(name))
}

func venvPythonTarget(p, root string) bool {
	if root == "" {
		return false
	}
	return venvPythonRoot(p) == root ||
		((path.Dir(p) == "/usr/bin" || path.Dir(p) == "/usr/local/bin") &&
			pythonExecutableName.MatchString(path.Base(p)) && p == path.Clean(p))
}

// Managed CPython binaries stay out of PATH search and ordinary symlink resolution.
var managedCPythonPath = regexp.MustCompile(`^/opt/uv/python/cpython-(3\.[0-9]{1,2})(?:\.[0-9]{1,3})?-linux-(?:x86_64|aarch64)-(?:gnu|musl)/bin/python(3\.[0-9]{1,2})$`)

func managedCPythonExecutable(name string) bool {
	v := managedCPythonPath.FindStringSubmatch(name)
	return v != nil && v[1] == v[2]
}

func executableRequestValid(s string) bool {
	return executableName(s) || executableToolchainTarget(s) || managedCPythonExecutable(s) || venvPythonRoot(s) != "" || (path.IsAbs(s) && executableBinDir(path.Dir(s)) &&
		executableTarget(s) && executableName(path.Base(s)))
}

func executableDir(root int, dir string) (int, error) {
	return openBeneath(root, strings.TrimPrefix(dir, "/"), &unix.OpenHow{
		Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolve,
	})
}

func executableBlocked(p string, roots []string) bool {
	for _, root := range roots {
		if root == "/" || p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return false
}

func sameExecutableMetadata(a, b *unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Uid == b.Uid &&
		a.Gid == b.Gid && a.Size == b.Size && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}

// Resolve candidates in known system directories and explicit toolchain bin
// directories. Earlier unknown PATH entries remain uninspected and uncertain.
func executableCandidate(root int, name string, blocked []string) (string, bool) {
	if path.IsAbs(name) {
		return name, true
	}
	certain := true
	for _, dir := range strings.Split(os.Getenv("PATH"), ":") {
		toolchainDir := path.IsAbs(dir) && path.Clean(dir) == dir && executableToolchainTarget(path.Join(dir, name))
		if !executableBinDir(dir) && !toolchainDir {
			certain = false
			continue
		}
		if executableBlocked(path.Join(dir, name), blocked) {
			certain = false
			continue
		}
		fd, err := executableDir(root, dir)
		if errors.Is(err, unix.ENOENT) {
			// A missing directory cannot contain an earlier candidate.
			continue
		}
		if err != nil {
			certain = false
			continue
		}
		var st unix.Stat_t
		err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		unix.Close(fd)
		if err != nil && !errors.Is(err, unix.ENOENT) {
			certain = false
			continue
		}
		if err == nil && (st.Mode&unix.S_IFMT == unix.S_IFLNK ||
			(st.Mode&unix.S_IFMT == unix.S_IFREG && st.Mode&0111 != 0)) {
			return path.Join(dir, name), certain
		}
	}
	return "", false
}

func inspectExecutable(root int, name string, blocked []string) executableMetadata {
	result := executableMetadata{Name: name}
	if !executableRequestValid(name) {
		result.Error = "invalid executable name"
		return result
	}
	managed := managedCPythonExecutable(name)
	venv := venvPythonRoot(name)
	p, certain := executableCandidate(root, name, blocked)
	result.Path, result.PathCertain = p, certain
	if p == "" {
		result.Error = "executable not resolved in inspected system directories"
		return result
	}
	seen := map[string]bool{}
	parents := map[string]bool{}
	for i := 0; i < 8; i++ {
		inScope := executableTarget(p) || (managed && p == name)
		if venv != "" {
			inScope = venvPythonTarget(p, venv)
		}
		if !inScope || executableBlocked(p, blocked) || seen[p] {
			result.Error = "target outside inspected directories or symlink cycle"
			return result
		}
		seen[p] = true
		// Include the original symlink's parents as well as the resolved
		// target's parents. A writable link directory matters to review.
		for d := path.Dir(p); ; d = path.Dir(d) {
			if !parents[d] {
				fd, err := root, error(nil)
				if d != "/" {
					fd, err = executableDir(root, d)
				}
				if err != nil {
					result.Error = "parent metadata unavailable"
					return result
				}
				var ds unix.Stat_t
				err = unix.Fstat(fd, &ds)
				if d != "/" {
					unix.Close(fd)
				}
				if err != nil {
					result.Error = "parent metadata unavailable"
					return result
				}
				result.Parents = append(result.Parents, executableDirectory{d, fmt.Sprintf("%04o", ds.Mode&07777), ds.Uid, ds.Gid})
				parents[d] = true
			}
			if d == "/" {
				break
			}
		}
		dir, err := executableDir(root, path.Dir(p))
		if err != nil {
			result.Error = "unsafe or unavailable executable directory"
			return result
		}
		var st unix.Stat_t
		err = unix.Fstatat(dir, path.Base(p), &st, unix.AT_SYMLINK_NOFOLLOW)
		if err != nil {
			unix.Close(dir)
			result.Error = "executable metadata unavailable"
			return result
		}
		if managed && st.Mode&unix.S_IFMT == unix.S_IFLNK {
			unix.Close(dir)
			result.Error = "managed interpreter symlink"
			return result
		}
		if st.Mode&unix.S_IFMT == unix.S_IFLNK {
			buf := make([]byte, 1024)
			n, linkErr := unix.Readlinkat(dir, path.Base(p), buf)
			unix.Close(dir)
			if linkErr != nil || n == len(buf) {
				result.Error = "executable symlink unavailable"
				return result
			}
			target := string(buf[:n])
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(p), target)
			}
			target = path.Clean(target)
			if (venv == "" && executableTarget(target)) || (venv != "" && venvPythonTarget(target, venv)) {
				result.Links = append(result.Links, executableLink{p, target, st.Uid, st.Gid})
			}
			p = target
			continue
		}
		unix.Close(dir)
		// Execute-only files can be inspected without reading their contents.
		// Keep a descriptor while opening for the optional format check so the
		// metadata and header cannot refer to different files.
		identity, err := openBeneath(root, strings.TrimPrefix(p, "/"), &unix.OpenHow{
			Flags: unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: resolve,
		})
		if err != nil {
			result.Error = "unsafe or unavailable executable"
			return result
		}
		if err = unix.Fstat(identity, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			unix.Close(identity)
			result.Error = "target is not a regular file"
			return result
		}
		if managed && (st.Nlink != 1 || st.Mode&07000 != 0 || st.Mode&0111 == 0) {
			unix.Close(identity)
			result.Error = "unsafe managed interpreter file"
			return result
		}
		result.Resolved, result.Mode, result.UID, result.GID = p, fmt.Sprintf("%04o", st.Mode&07777), st.Uid, st.Gid
		result.Regular = true
		fd, err := openBeneath(root, strings.TrimPrefix(p, "/"), &unix.OpenHow{
			Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NOCTTY, Resolve: resolve,
		})
		if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
			check, checkErr := openBeneath(root, strings.TrimPrefix(p, "/"), &unix.OpenHow{
				Flags: unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: resolve,
			})
			var current unix.Stat_t
			if checkErr == nil {
				checkErr = unix.Fstat(check, &current)
				unix.Close(check)
			}
			unix.Close(identity)
			if checkErr != nil || !sameExecutableMetadata(&st, &current) {
				result.Error = "executable changed during inspection"
				result.Resolved, result.Regular = "", false
				return result
			}
			result.Format = "unreadable"
			return result
		}
		if err != nil {
			unix.Close(identity)
			result.Error = "executable changed or is unavailable"
			result.Resolved, result.Regular = "", false
			return result
		}
		var current unix.Stat_t
		if err = unix.Fstat(fd, &current); err != nil || !sameExecutableMetadata(&st, &current) {
			unix.Close(fd)
			unix.Close(identity)
			result.Error = "executable changed during inspection"
			result.Resolved, result.Regular = "", false
			return result
		}
		unix.Close(identity)
		var head [4]byte
		n, readErr := unix.Pread(fd, head[:], 0)
		switch {
		case readErr != nil:
			result.Error = "executable format unavailable"
		case n == 4 && string(head[:]) == "\x7fELF":
			result.Format = "ELF"
			// Only scoped toolchain and virtual environment ELF files are
			// eligible for a digest. No file bytes are returned. The digest
			// can be compared with the immutable trial image by the broker.
			if (managed || executableToolchainTarget(p) || venv != "") && st.Size > 0 && st.Size <= 256<<20 {
				h := sha256.New()
				buf := make([]byte, 256<<10)
				for offset := int64(0); offset < st.Size; {
					want := int64(len(buf))
					if st.Size-offset < want {
						want = st.Size - offset
					}
					n, e := unix.Pread(fd, buf[:want], offset)
					if e != nil || n == 0 {
						break
					}
					_, _ = h.Write(buf[:n])
					offset += int64(n)
					if offset == st.Size {
						result.SHA256 = fmt.Sprintf("%x", h.Sum(nil))
					}
				}
			}
		case n >= 2 && string(head[:2]) == "#!":
			result.Format = "script"
		default:
			result.Format = "other"
		}
		var after unix.Stat_t
		if e := unix.Fstat(fd, &after); e != nil || !sameExecutableMetadata(&st, &after) {
			result.Error = "executable changed during inspection"
			result.Resolved, result.Regular, result.SHA256 = "", false, ""
		}
		unix.Close(fd)
		return result
	}
	result.Error = "too many executable symlinks"
	return result
}

func inspectExecutables(root int, names, blocked []string) ([]executableMetadata, error) {
	if len(names) == 0 || len(names) > 4 {
		return nil, errors.New("provide one to four executable names")
	}
	if len(blocked) > 128 {
		return nil, errors.New("too many mount boundaries")
	}
	for _, p := range blocked {
		if !path.IsAbs(p) || p != path.Clean(p) || len(p) > 1024 || strings.ContainsAny(p, string([]byte{0, 10, 13, 92})) {
			return nil, errors.New("invalid mount boundary")
		}
	}
	out := make([]executableMetadata, 0, len(names))
	for _, name := range names {
		if !executableRequestValid(name) {
			return nil, fmt.Errorf("invalid executable request")
		}
		out = append(out, inspectExecutable(root, name, blocked))
	}
	return out, nil
}
