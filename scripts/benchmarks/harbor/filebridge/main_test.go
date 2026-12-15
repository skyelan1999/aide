//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func TestFileLifecycle(t *testing.T) {
	root := t.TempDir()
	d := filepath.Join(root, "app")
	if err := os.Mkdir(d, 0755); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	invoke := func(op, p, v, c string) snapshot {
		t.Helper()
		got, e := operate(fd, request{Op: op, Path: p, Version: v, Content: c})
		if e != nil {
			t.Fatal(e)
		}
		return got
	}
	deny := func(p, v, c string) {
		t.Helper()
		if _, e := operate(fd, request{Op: "write", Path: p, Version: v, Content: c}); e == nil {
			t.Fatalf("unexpected write to %q", p)
		}
	}
	name := "/app/input.txt"
	missing := invoke("read", name, "", "")
	if missing.Exists || missing.Version != "missing" {
		t.Fatal(missing)
	}
	first := invoke("write", name, "missing", "原文\n")
	if !first.Exists || first.Content != "原文\n" {
		t.Fatal(first)
	}
	deny(name, "missing", "replace")
	updated := invoke("write", name, first.Version, "updated\n")
	deny(name, first.Version, "stale")
	if !updated.Exists || updated.Content != "updated\n" || updated.Hash == first.Hash {
		t.Fatal(updated)
	}
	file := filepath.Join(d, "input.txt")
	if err := os.Chmod(file, 0755); err != nil {
		t.Fatal(err)
	}
	deny(name, updated.Version, "bad permissions")
	old := invoke("read", name, "", "")
	updated = invoke("write", name, old.Version, "ok")
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0755 {
		t.Fatal(st, err)
	}
	for _, s := range []string{"/app/../outside", "/app//x", "/app/.git/x", "/etc/y", "/app/nodir/x", "/app/x\nz", "/app/./y", "/app/.env"} {
		deny(s, "missing", "bad")
	}
	deny("/app/large", "missing", strings.Repeat("a", 32769))
	deny("/app/zero", "missing", "x\x00y")
	if err := os.Symlink("input.txt", filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	deny("/app/link", updated.Version, "bad")
	if err := os.Symlink(".", filepath.Join(d, "sub")); err != nil {
		t.Fatal(err)
	}
	deny("/app/sub/x", "missing", "bad")
	if err := os.Link(file, filepath.Join(d, "hard")); err != nil {
		t.Fatal(err)
	}
	deny(name, updated.Version, "bad")
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "ok" {
		t.Fatal(err)
	}
}

func TestBoundedRangeReads(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "app"), 0755); err != nil {
		t.Fatal(err)
	}
	rootFD, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(rootFD)

	lines := "alpha\n" + strings.Repeat("βeta\n", 5000)
	if err := os.WriteFile(filepath.Join(root, "app", "lines.txt"), []byte(lines), 0644); err != nil {
		t.Fatal(err)
	}
	offset, limit := int64(2), int64(3)
	got, err := operate(rootFD, request{Op: "read", Path: "/app/lines.txt", Offset: &offset, Limit: &limit})
	if err != nil || !got.Exists || got.RangeKind != "lines" || got.Content != "βeta\nβeta\nβeta\n" || got.NextOffset != 5 || !got.More || got.FileSize != int64(len(lines)) {
		t.Fatalf("line range: snapshot=%+v err=%v", got, err)
	}
	if _, err = operate(rootFD, request{Op: "read", Path: "/app/lines.txt", Offset: &offset}); err == nil {
		t.Fatal("accepted incomplete line range")
	}
	if _, err = operate(rootFD, request{Op: "write", Path: "/app/lines.txt", Offset: &offset, Limit: &limit}); err == nil {
		t.Fatal("accepted a range for a write")
	}

	longLine := strings.Repeat("x", maxRangeText-1) + "🧪" + strings.Repeat("y", 10000)
	if err := os.WriteFile(filepath.Join(root, "app", "long.txt"), []byte(longLine), 0644); err != nil {
		t.Fatal(err)
	}
	zero, byteLimit := int64(0), int64(maxRangeText)
	first, err := operate(rootFD, request{Op: "read", Path: "/app/long.txt", ByteOffset: &zero, ByteLimit: &byteLimit})
	if err != nil || first.RangeKind != "bytes" || len(first.Content) != maxRangeText-1 || first.NextByteOffset != maxRangeText-1 || !first.More {
		t.Fatalf("first byte range: snapshot=%+v err=%v", first, err)
	}
	secondOffset := first.NextByteOffset
	second, err := operate(rootFD, request{Op: "read", Path: "/app/long.txt", ByteOffset: &secondOffset, ByteLimit: &byteLimit})
	if err != nil || second.Content == "" || second.NextByteOffset <= secondOffset || !utf8.ValidString(second.Content) {
		t.Fatalf("second byte range: snapshot=%+v err=%v", second, err)
	}
	badBoundary := int64(maxRangeText)
	if _, err = operate(rootFD, request{Op: "read", Path: "/app/long.txt", ByteOffset: &badBoundary, ByteLimit: &byteLimit}); err == nil {
		t.Fatal("accepted a byte range starting inside a UTF-8 rune")
	}
	wrongModeOffset, wrongModeLimit := int64(0), int64(1)
	if _, err = operate(rootFD, request{Op: "read", Path: "/app/long.txt", Offset: &wrongModeOffset, Limit: &wrongModeLimit, ByteOffset: &zero, ByteLimit: &byteLimit}); err == nil {
		t.Fatal("accepted mixed line and byte ranges")
	}
}

func TestOpenBeneathFallbackLifecycleAndSymlinkDenial(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "app", "data")
	if err := os.MkdirAll(data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "input.txt"), []byte("authorized input"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("input.txt", filepath.Join(data, "link.txt")); err != nil {
		t.Fatal(err)
	}
	rootFD, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(rootFD)

	dirFD, err := openBeneathFallback(rootFD, "app/data", &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolve})
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dirFD)
	fd, err := openBeneathFallback(dirFD, "input.txt", &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: resolve})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, readErr := unix.Read(fd, buf)
	_ = unix.Close(fd)
	if readErr != nil || string(buf[:n]) != "authorized input" {
		t.Fatalf("read through fallback: %q, %v", buf[:n], readErr)
	}
	if _, err := openBeneathFallback(dirFD, "link.txt", &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_CLOEXEC, Resolve: resolve}); err == nil {
		t.Fatal("fallback followed a symlink")
	}
	if _, err := openBeneathFallback(rootFD, "../outside", &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_CLOEXEC, Resolve: resolve}); err == nil {
		t.Fatal("fallback accepted parent traversal")
	}
}
