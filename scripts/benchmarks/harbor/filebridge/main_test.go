//go:build linux

package main

import (
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
