//go:build linux

package main

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

// pathMetadata describes a momentary observation. It contains no file content
// or link target and cannot authorize a later operation.
type pathMetadata struct {
	Path  string
	Type  string
	Mode  string `json:",omitempty"`
	UID   uint32
	Links uint64
}

func metadataWorkspaceRoot(p string) bool {
	switch p {
	case "/app", "/output", "/workspace", "/results":
		return true
	default:
		return false
	}
}

func validMetadataPath(p string) bool {
	// Root directory metadata is useful for checking explicit local paths.
	// It exposes no contents and retains the same no-follow mount boundary.
	if metadataWorkspaceRoot(p) {
		return true
	}
	if len(p) > 1024 || path.Clean(p) != p || strings.ContainsAny(p, "\\\x00\r\n") ||
		!(strings.HasPrefix(p, "/app/") || strings.HasPrefix(p, "/output/") ||
			strings.HasPrefix(p, "/workspace/") || strings.HasPrefix(p, "/results/")) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	switch strings.ToLower(path.Base(p)) {
	case "id_rsa", "id_ed25519", "credentials", "credentials.json", "auth.json", "access-token", "authorized_keys", "shadow":
		return false
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".pem", ".key", ".p12":
		return false
	}
	return true
}

// Coq auxiliary files are metadata-only exceptions. Each must be tied to a
// visible, explicitly requested .v source. Hidden file contents remain blocked.
func coqMetadataSource(p string, paths []string) bool {
	if p != path.Clean(p) || len(p) > 1024 || strings.ContainsAny(p, "\\\x00\r\n") {
		return false
	}
	base := path.Base(p)
	var source string
	if strings.HasPrefix(base, ".") && strings.HasSuffix(base, ".aux") {
		stem := strings.TrimSuffix(strings.TrimPrefix(base, "."), ".aux")
		if !coqMetadataStem(stem) {
			return false
		}
		source = path.Join(path.Dir(p), stem+".v")
	} else if p != "/app/.lia.cache" && p != "/app/.nia.cache" {
		return false
	}
	for _, candidate := range paths {
		if !validMetadataPath(candidate) || !strings.HasSuffix(candidate, ".v") {
			continue
		}
		stem := strings.TrimSuffix(path.Base(candidate), ".v")
		if coqMetadataStem(stem) && (source == "" || candidate == source) {
			return true
		}
	}
	return false
}

// The Next default output directory may be inspected as metadata only when
// the same request contains the exact visible CLI path. No contents or link
// targets are exposed, and the usual no-follow and mount checks still apply.
func nextMetadataSource(p string, paths []string) bool {
	if p != "/app/.next" {
		return false
	}
	for _, candidate := range paths {
		if candidate == "/app/node_modules/next/dist/bin/next" && validMetadataPath(candidate) {
			return true
		}
	}
	return false
}

func coqMetadataStem(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && (r >= '0' && r <= '9' || r == '_')) {
			return false
		}
	}
	return true
}

func inspectPaths(root int, paths, blocked []string) ([]pathMetadata, error) {
	if len(paths) == 0 || len(paths) > 16 || len(blocked) > 128 {
		return nil, errors.New("invalid path metadata request")
	}
	for _, p := range blocked {
		if !path.IsAbs(p) || path.Clean(p) != p || len(p) > 1024 || strings.ContainsAny(p, "\\\x00\r\n") {
			return nil, errors.New("invalid mount boundary")
		}
	}
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if (!validMetadataPath(p) && !coqMetadataSource(p, paths) && !nextMetadataSource(p, paths)) || seen[p] {
			return nil, errors.New("invalid or duplicate path")
		}
		seen[p] = true
	}
	result := make([]pathMetadata, 0, len(paths))
	for _, p := range paths {
		m := pathMetadata{Path: p, Type: "unavailable"}
		if !executableBlocked(p, blocked) {
			// Open each parent without following links or crossing mounts.
			// O_PATH on the final component observes a link without following it.
			parent := root
			var err error
			if !metadataWorkspaceRoot(p) {
				parent, err = openBeneath(root, strings.TrimPrefix(path.Dir(p), "/"), &unix.OpenHow{
					Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolve,
				})
			}
			if err == nil {
				fd, openErr := openBeneath(parent, path.Base(p), &unix.OpenHow{
					Flags: unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: resolve,
				})
				if !metadataWorkspaceRoot(p) {
					_ = unix.Close(parent)
				}
				if errors.Is(openErr, unix.ENOENT) {
					m.Type = "missing"
				} else if openErr == nil {
					var st unix.Stat_t
					if unix.Fstat(fd, &st) == nil {
						switch st.Mode & unix.S_IFMT {
						case unix.S_IFREG:
							m.Type = "regular"
						case unix.S_IFDIR:
							m.Type = "directory"
						case unix.S_IFLNK:
							m.Type = "symlink"
						default:
							m.Type = "other"
						}
						m.Mode = fmt.Sprintf("%04o", st.Mode&07777)
						m.UID, m.Links = st.Uid, uint64(st.Nlink)
					}
					_ = unix.Close(fd)
				}
			}
		}
		result = append(result, m)
	}
	return result, nil
}
