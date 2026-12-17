//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

// Metadata is limited to system executable locations. No target is executed
// and no file contents are returned. All opens stay beneath the trial root,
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
	if p != path.Clean(p) || strings.ContainsAny(p, "\\\x00\r\n") || strings.Contains(p, "/.") {
		return false
	}
	return executableBinDir(path.Dir(p)) ||
		strings.HasPrefix(p, "/usr/local/lib/node_modules/") ||
		strings.HasPrefix(p, "/usr/share/nodejs/")
}

func executableName(s string) bool {
	return s != "" && len(s) <= 128 && !strings.HasPrefix(s, "-") && !strings.HasPrefix(s, ".") &&
		strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.+-") == ""
}

func executableRequestValid(s string) bool {
	return executableName(s) || (path.IsAbs(s) && executableBinDir(path.Dir(s)) &&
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
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Uid == b.Uid && a.Gid == b.Gid
}

// Resolve only candidates in known system directories. Earlier unknown PATH
// entries make resolution uncertain; they are never inspected.
func executableCandidate(root int, name string, blocked []string) (string, bool) {
	if path.IsAbs(name) {
		return name, true
	}
	certain := true
	for _, dir := range strings.Split(os.Getenv("PATH"), ":") {
		if !executableBinDir(dir) {
			certain = false
			continue
		}
		if executableBlocked(path.Join(dir, name), blocked) {
			certain = false
			continue
		}
		fd, err := executableDir(root, dir)
		if err != nil {
			certain = false
			continue
		}
		var st unix.Stat_t
		err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		unix.Close(fd)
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
	p, certain := executableCandidate(root, name, blocked)
	result.Path, result.PathCertain = p, certain
	if p == "" {
		result.Error = "executable not resolved in inspected system directories"
		return result
	}
	seen := map[string]bool{}
	parents := map[string]bool{}
	for i := 0; i < 8; i++ {
		if !executableTarget(p) || executableBlocked(p, blocked) || seen[p] {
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
			if executableTarget(target) {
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
		unix.Close(fd)
		switch {
		case readErr != nil:
			result.Error = "executable format unavailable"
		case n == 4 && string(head[:]) == "\x7fELF":
			result.Format = "ELF"
		case n >= 2 && string(head[:2]) == "#!":
			result.Format = "script"
		default:
			result.Format = "other"
		}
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
