package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHash(t *testing.T) {
	if got := Hash([]byte("hello")); got != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("Hash = %s", got)
	}
	if Hash([]byte("a")) == Hash([]byte("b")) {
		t.Fatal("hash collision on distinct input")
	}
}

func TestWriteTextCreatesParentsAndOverwrites(t *testing.T) {
	root, dir := newTestRoot(t)

	if err := WriteText(root, "nested/dir/a.txt", []byte("first")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "nested", "dir", "a.txt")); err != nil || string(b) != "first" {
		t.Fatalf("file = %q,%v", b, err)
	}

	// 既有文件的权限位必须保留，而不是被 0644 覆盖。
	target := filepath.Join(dir, "nested", "dir", "a.txt")
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteText(root, "nested/dir/a.txt", []byte("second")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "second" {
		t.Fatalf("content = %q", b)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("perm = %o, want 600", perm)
	}
}

func TestWriteTextLeavesNoTempFile(t *testing.T) {
	root, dir := newTestRoot(t)
	if err := WriteText(root, "atom.txt", []byte("payload")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".aide-write-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

func TestWriteTextRejectsUnsafePath(t *testing.T) {
	root, _ := newTestRoot(t)
	cases := []struct {
		p    string
		want error
	}{
		{"../escape.txt", ErrPathUnreachable},
		{".data/x.txt", ErrPathUnreachable},
		{"/abs.txt", ErrRelativePathRequired},
		{"", ErrRelativePathRequired},
	}
	for _, tc := range cases {
		if err := WriteText(root, tc.p, []byte("x")); !errors.Is(err, tc.want) {
			t.Fatalf("WriteText(%q) = %v, want %v", tc.p, err, tc.want)
		}
	}
}

func TestCheckVersion(t *testing.T) {
	root, _ := newTestRoot(t)

	if err := CheckVersion(root, "missing.txt", ""); err != nil {
		t.Fatalf("new file with empty hash must pass: %v", err)
	}
	if err := CheckVersion(root, "missing.txt", "abc"); !errors.Is(err, ErrFileDeleted) {
		t.Fatalf("deleted err = %v", err)
	}
	if err := CheckVersion(root, "a.txt", Hash([]byte("hello"))); err != nil {
		t.Fatalf("matching hash: %v", err)
	}
	if err := CheckVersion(root, "a.txt", Hash([]byte("stale"))); !errors.Is(err, ErrFileChanged) {
		t.Fatalf("changed err = %v", err)
	}
	// 非普通文件的内容策略错误原样透出，不被误判成冲突。
	if err := CheckVersion(root, "sub", ""); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("dir err = %v", err)
	}
}

func TestCheckReadVersion(t *testing.T) {
	if err := CheckReadVersion(nil, os.ErrNotExist, ""); err != nil {
		t.Fatalf("missing + empty: %v", err)
	}
	if err := CheckReadVersion(nil, os.ErrNotExist, "h"); !errors.Is(err, ErrFileDeleted) {
		t.Fatalf("missing + hash: %v", err)
	}
	if err := CheckReadVersion([]byte("x"), ErrBinaryContent, "h"); !errors.Is(err, ErrBinaryContent) {
		t.Fatalf("read error must propagate: %v", err)
	}
	if err := CheckReadVersion([]byte("x"), nil, Hash([]byte("x"))); err != nil {
		t.Fatalf("match: %v", err)
	}
}

func TestWriteThenReadRoundTrip(t *testing.T) {
	root, _ := newTestRoot(t)
	if err := WriteText(root, "round.json", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	b, err := ReadText(root, "round.json")
	if err != nil || string(b) != `{"a":1}` {
		t.Fatalf("round trip = %q,%v", b, err)
	}
	if err := CheckVersion(root, "round.json", Hash([]byte(`{"a":1}`))); err != nil {
		t.Fatalf("version after write: %v", err)
	}
}
