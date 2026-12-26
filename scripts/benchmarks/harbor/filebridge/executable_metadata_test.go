//go:build linux

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestExecutableMetadataIsBoundedAndNeverExecutes(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"usr/local/bin", "usr/bin", "usr/local/lib/node_modules/pkg"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, content []byte) {
		if err := os.WriteFile(filepath.Join(root, name), content, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write("usr/local/bin/tool", []byte{0x7f, 'E', 'L', 'F', 0, 1, 2})
	write("usr/local/lib/node_modules/pkg/cli", []byte("#!/bin/sh\nexit 99\n"))
	for name, target := range map[string]string{
		"usr/local/bin/linked": "../lib/node_modules/pkg/cli",
		"usr/local/bin/escape": "/etc/passwd",
		"usr/local/bin/cycle":  "cycle",
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	t.Setenv("PATH", "/usr/local/bin:/usr/bin")
	got, err := inspectExecutables(fd, []string{"tool", "linked", "escape", "cycle"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Format != "ELF" || !got[0].Regular || !got[0].PathCertain || got[0].Resolved != "/usr/local/bin/tool" || len(got[0].Parents) == 0 {
		t.Fatalf("incorrect executable facts: %+v", got[0])
	}
	if got[1].Format != "script" || got[1].Resolved != "/usr/local/lib/node_modules/pkg/cli" {
		t.Fatalf("incorrect symlink facts: %+v", got[1])
	}
	if got[2].Error == "" || got[3].Error == "" {
		t.Fatal("escape or cycle was accepted")
	}
	if m := inspectExecutable(fd, "linked", []string{"/usr/local/lib/node_modules"}); m.Error == "" || m.Resolved != "" {
		t.Fatalf("mounted symlink target was inspected: %+v", m)
	}
	if m := inspectExecutable(fd, "/usr/local/bin/tool", []string{"/usr/local/bin"}); m.Error == "" {
		t.Fatal("mounted executable was inspected")
	}
	t.Setenv("PATH", "/uninspected:/usr/local/bin")
	if m := inspectExecutable(fd, "tool", nil); m.PathCertain || m.Format != "ELF" {
		t.Fatalf("uninspected PATH was treated as certain: %+v", m)
	}
	for _, names := range [][]string{{}, {"../tool"}, {"/etc/passwd"}, {".hidden"}, {"tool", "tool", "tool", "tool", "tool"}} {
		if _, err := inspectExecutables(fd, names, nil); err == nil {
			t.Fatalf("accepted %q", names)
		}
	}
}

func TestExecutableMetadataUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read execute-only files")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "usr/local/bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "tool")
	if err := os.WriteFile(file, []byte("not a readable header"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0111); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	m := inspectExecutable(fd, "/usr/local/bin/tool", nil)
	if m.Error != "" || !m.Regular || m.Format != "unreadable" || m.Mode != "0111" || m.Resolved != "/usr/local/bin/tool" {
		t.Fatalf("unexpected execute-only metadata: %+v", m)
	}
}

func TestUserToolchainMetadataIsScoped(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "home/test/.opam/switch/bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tool"), []byte{0x7f, 'E', 'L', 'F'}, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	const tool = "/home/test/.opam/switch/bin/tool"
	got, err := inspectExecutables(fd, []string{tool}, nil)
	if err != nil || len(got) != 1 || !got[0].Regular || got[0].Format != "ELF" ||
		got[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte{0x7f, 'E', 'L', 'F'})) ||
		got[0].Resolved != tool || len(got[0].Parents) == 0 {
		t.Fatalf("unexpected toolchain metadata: %+v, %v", got, err)
	}
	if m := inspectExecutable(fd, "/home/test/.opam/switch/bin/escape", nil); m.Error == "" || m.Regular {
		t.Fatalf("symlink escape accepted: %+v", m)
	}
	if m := inspectExecutable(fd, tool, []string{"/home/test/.opam"}); m.Error == "" || m.Regular {
		t.Fatalf("mounted toolchain accepted: %+v", m)
	}
	for _, name := range []string{"/home/test/.ssh/bin/tool", "/home/test/.opam/../.ssh/bin/tool", "/home/test/.opam/config", "/home/test/.opam/.secret/bin/tool"} {
		if _, err := inspectExecutables(fd, []string{name}, nil); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
}

func TestExecutablePathResolvesOnlyScopedToolchainDirectories(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"home/test/.opam/switch/bin", "usr/local/bin", "home/test/.ssh/bin"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"home/test/.opam/switch/bin/coqc", "usr/local/bin/coqc"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("unused"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)

	t.Setenv("PATH", "/home/test/.opam/switch/bin:/usr/local/bin")
	m := inspectExecutable(fd, "coqc", nil)
	if !m.PathCertain || !m.Regular || m.Format != "other" || m.Resolved != "/home/test/.opam/switch/bin/coqc" {
		t.Fatalf("scoped toolchain was not resolved: %+v", m)
	}
	t.Setenv("PATH", "/home/test/.ssh/bin:/home/test/.opam/switch/bin:/usr/local/bin")
	m = inspectExecutable(fd, "coqc", nil)
	if m.PathCertain || m.Resolved != "/home/test/.opam/switch/bin/coqc" {
		t.Fatalf("uninspected earlier PATH entry was treated as certain: %+v", m)
	}
	t.Setenv("PATH", "/home/test/.opam/switch/bin:/usr/local/bin")
	m = inspectExecutable(fd, "coqc", []string{"/home/test/.opam"})
	if m.PathCertain || m.Resolved != "/usr/local/bin/coqc" {
		t.Fatalf("blocked earlier PATH entry was treated as certain: %+v", m)
	}
}

func TestScopedToolchainDigestOnlyForRegularELF(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "home/test/.opam/switch/bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	elf := []byte("\x7fELFfixture")
	for name, data := range map[string][]byte{"tool": elf, "script": []byte("#!/bin/sh\n"), "plain": []byte("ordinary")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	base := "/home/test/.opam/switch/bin/"
	m := inspectExecutable(fd, base+"tool", nil)
	want := fmt.Sprintf("%x", sha256.Sum256(elf))
	if m.Error != "" || m.Format != "ELF" || m.SHA256 != want {
		t.Fatalf("ELF metadata: %+v", m)
	}
	for _, name := range []string{"script", "plain"} {
		m = inspectExecutable(fd, base+name, nil)
		if m.Error != "" || m.SHA256 != "" {
			t.Fatalf("unexpected digest: %+v", m)
		}
	}
	if err := os.Symlink("tool", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	m = inspectExecutable(fd, base+"link", []string{base + "tool"})
	if m.SHA256 != "" || m.Error == "" {
		t.Fatalf("blocked target: %+v", m)
	}
}

func TestExecutableCandidateSkipsOnlyAbsentAllowedDirectories(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"usr/bin", "home/test/.local"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "usr/bin/tool"), []byte("fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	t.Setenv("PATH", "/home/test/.local/bin:/usr/bin")
	check := func(blocked []string, wantCertain bool) {
		t.Helper()
		got, certain := executableCandidate(fd, "tool", blocked)
		if got != "/usr/bin/tool" || certain != wantCertain {
			t.Fatalf("candidate %q, certain %v, want system tool and %v", got, certain, wantCertain)
		}
	}
	check(nil, true)
	check([]string{"/home/test/.local"}, false)
	bin := filepath.Join(root, "home/test/.local/bin")
	if err := os.Symlink("/usr/bin", bin); err != nil {
		t.Fatal(err)
	}
	check(nil, false)
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("not a directory"), 0644); err != nil {
		t.Fatal(err)
	}
	check(nil, false)
	t.Setenv("PATH", "/tmp/uninspected:/usr/bin")
	check(nil, false)
}

func TestManagedPythonExecutableIsExplicitAndScoped(t *testing.T) {
	const exe = "/opt/uv/python/cpython-3.12.8-linux-aarch64-gnu/bin/python3.12"
	root := t.TempDir()
	p := filepath.Join(root, exe)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	elf := []byte{0x7f, 'E', 'L', 'F'}
	if err := os.WriteFile(p, elf, 0755); err != nil {
		t.Fatal(err)
	}
	got, err := inspectExecutables(fd, []string{exe}, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("explicit managed CPython metadata unavailable: %v", err)
	}
	m := got[0]
	if m.Error != "" || m.Path != exe || m.Resolved != exe || m.Format != "ELF" || !m.Regular ||
		m.SHA256 != fmt.Sprintf("%x", sha256.Sum256(elf)) || len(m.Parents) != 6 || m.Parents[5].Path != "/" {
		t.Fatalf("incomplete managed interpreter facts: %+v", m)
	}
	t.Setenv("PATH", filepath.Dir(exe))
	if m := inspectExecutable(fd, "python3.12", nil); m.Regular || m.PathCertain {
		t.Fatal("expanded PATH search")
	}
	if m := inspectExecutable(fd, exe, []string{"/opt/uv"}); m.Regular || m.Error == "" {
		t.Fatal("accepted blocked mount")
	}
	for _, bad := range []string{exe + "1", exe + "/./", exe + "\n", "/tmp" + exe, filepath.Dir(exe) + "/python3",
		"/opt/uv/python/cpython-3.12-linux-x86_64-gnu/bin/python3.11",
		"/opt/uv/python/../python/cpython-3.12-linux-x86_64-gnu/bin/python3.12"} {
		if _, err := inspectExecutables(fd, []string{bad}, nil); err == nil {
			t.Errorf("unexpected inspection of %q", bad)
		}
	}
	if err := os.Link(p, p+".hard"); err != nil {
		t.Fatal(err)
	}
	if m := inspectExecutable(fd, exe, nil); m.Regular || m.SHA256 != "" || m.Error == "" {
		t.Fatal("accepted hard link")
	}
	if err := os.Remove(p + ".hard"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if m := inspectExecutable(fd, exe, nil); m.Error == "" || m.Regular || m.SHA256 != "" {
		t.Fatal("accepted non-executable managed file")
	}
	if err := os.MkdirAll(filepath.Join(root, "usr/bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p, filepath.Join(root, "usr/bin/python3.12")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "usr/bin/python3.12"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin/python3.12", p); err != nil {
		t.Fatal(err)
	}
	if m := inspectExecutable(fd, exe, nil); m.Error == "" || m.Regular || len(m.Links) != 0 {
		t.Fatal("followed symlink")
	}

	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin", filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	if m := inspectExecutable(fd, exe, nil); m.Error == "" || m.Regular || m.SHA256 != "" {
		t.Fatal("followed parent link")
	}
}
