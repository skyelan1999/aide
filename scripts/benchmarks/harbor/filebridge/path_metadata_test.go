//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPathMetadataDoesNotFollowLinksOrReadContents(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "app")
	if err := os.Mkdir(app, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "input.txt"), []byte("private fixture"), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(app, "input.txt"), filepath.Join(app, "hard")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(app, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(app, "dirlink")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	paths := []string{"/app/input.txt", "/app/hard", "/app/link", "/app/missing", "/app/dirlink/passwd", "/app/blocked"}
	got, err := inspectPaths(fd, paths, []string{"/app/blocked"})
	if err != nil {
		t.Fatal(err)
	}
	for i, typ := range []string{"regular", "regular", "symlink", "missing", "unavailable", "unavailable"} {
		if got[i].Path != paths[i] || got[i].Type != typ {
			t.Fatalf("unexpected metadata: %+v", got[i])
		}
	}
	if got[0].Links != 2 || got[0].Mode != "0640" || got[2].Links != 1 {
		t.Fatalf("unexpected stat facts: %+v", got)
	}
	for _, invalid := range [][]string{
		{}, {"/etc/passwd"}, {"/app/../etc/passwd"}, {"/app/.env"}, {"/app/id_rsa"},
		{"/app/secret.key"}, {"/app/input.txt", "/app/input.txt"},
	} {
		if _, err := inspectPaths(fd, invalid, nil); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	if _, err := inspectPaths(fd, paths, []string{"/app/../etc"}); err == nil {
		t.Fatal("accepted invalid mount boundary")
	}
}
