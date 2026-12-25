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

func TestCoqMetadataIsBoundToVisibleSource(t *testing.T) {
	paths := []string{"/app/Proof.v", "/app/.Proof.aux", "/app/.lia.cache", "/app/.nia.cache"}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "app"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "app", ".Proof.aux")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	got, err := inspectPaths(fd, paths, nil)
	if err != nil || len(got) != 4 || got[1].Type != "symlink" || got[2].Type != "missing" {
		t.Fatalf("metadata=%+v err=%v", got, err)
	}
	for _, invalid := range [][]string{
		{"/app/.Proof.aux"}, {"/app/Other.v", "/app/.Proof.aux"},
		{"/app/Proof.v", "/app/.env"}, {"/app/Proof.v", "/app/.other.cache"},
		{"/app/Proof.v", "/app/.hidden/.Proof.aux"}, {"/app/.hidden/Proof.v", "/app/.hidden/.Proof.aux"},
		{"/app/.lia.cache"}, {"/app/Proof.v", "/output/.lia.cache"},
	} {
		if _, err := inspectPaths(fd, invalid, nil); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	got, err = inspectPaths(fd, paths, []string{"/app/.Proof.aux"})
	if err != nil || got[1].Type != "unavailable" {
		t.Fatalf("mount boundary: %+v %v", got, err)
	}
}

func TestPathMetadataIncludesOnlyAllowedWorkspaceRoots(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "app"), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(root, "output")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	got, err := inspectPaths(fd, []string{"/app", "/output"}, nil)
	if err != nil || len(got) != 2 || got[0].Type != "directory" || got[0].Mode != "0750" || got[1].Type != "symlink" {
		t.Fatalf("metadata = %+v, error = %v", got, err)
	}
	got, err = inspectPaths(fd, []string{"/app"}, []string{"/app"})
	if err != nil || len(got) != 1 || got[0].Type != "unavailable" {
		t.Fatalf("blocked metadata = %+v, error = %v", got, err)
	}
	if _, err := inspectPaths(fd, []string{"/", "/etc"}, nil); err == nil {
		t.Fatal("accepted paths outside workspace roots")
	}
}

func TestNextMetadataIsBoundToExactCLI(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "app"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(root, "app", ".next")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	paths := []string{"/app/node_modules/next/dist/bin/next", "/app/.next"}
	got, err := inspectPaths(fd, paths, nil)
	if err != nil || len(got) != 2 || got[1].Type != "symlink" {
		t.Fatalf("metadata=%+v err=%v", got, err)
	}
	got, err = inspectPaths(fd, paths, []string{"/app/.next"})
	if err != nil || got[1].Type != "unavailable" {
		t.Fatalf("blocked metadata=%+v err=%v", got, err)
	}
	for _, invalid := range [][]string{
		{"/app/.next"}, {"/app/other/next", "/app/.next"},
		{"/app/node_modules/next/dist/bin/next", "/app/.next/config"},
		{"/app/node_modules/next/dist/bin/next", "/app/.env"},
		{"/app/node_modules/next/dist/bin/next", "/app/.next/../.env"},
	} {
		if _, err := inspectPaths(fd, invalid, nil); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}
