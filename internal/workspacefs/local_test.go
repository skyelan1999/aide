package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newTestRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.md"), []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{'a', 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "c.txt"), []byte("deep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "a.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, dir
}

func TestReadText(t *testing.T) {
	root, _ := newTestRoot(t)
	b, err := ReadText(root, "a.txt")
	if err != nil || string(b) != "hello" {
		t.Fatalf("ReadText = %q,%v", b, err)
	}
	if b, err := ReadText(root, "sub/c.txt"); err != nil || string(b) != "deep" {
		t.Fatalf("nested ReadText = %q,%v", b, err)
	}
}

func TestReadTextRejections(t *testing.T) {
	root, _ := newTestRoot(t)

	if _, err := ReadText(root, "sub"); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("directory err = %v, want ErrNotRegularFile", err)
	}
	if _, err := ReadText(root, "blob.bin"); !errors.Is(err, ErrBinaryContent) {
		t.Fatalf("binary err = %v, want ErrBinaryContent", err)
	}
	if _, err := ReadText(root, "../escape.txt"); !errors.Is(err, ErrPathUnreachable) {
		t.Fatalf("traversal err = %v, want ErrPathUnreachable", err)
	}
	if _, err := ReadText(root, "/etc/passwd"); !errors.Is(err, ErrRelativePathRequired) {
		t.Fatalf("absolute err = %v, want ErrRelativePathRequired", err)
	}
	if _, err := ReadText(root, ".data/x"); !errors.Is(err, ErrPathUnreachable) {
		t.Fatalf("reserved err = %v, want ErrPathUnreachable", err)
	}
}

func TestReadTextWithOpenerSeam(t *testing.T) {
	called := ""
	open := func(p string) (*os.File, error) {
		called = p
		return nil, os.ErrNotExist
	}
	if _, err := ReadTextWith("a.txt", open); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opener error not propagated: %v", err)
	}
	if called != "a.txt" {
		t.Fatalf("opener received %q", called)
	}
	// 路径策略先于打开函数生效。
	if _, err := ReadTextWith("../x", open); !errors.Is(err, ErrPathUnreachable) {
		t.Fatalf("policy must run before opener: %v", err)
	}
	if called != "a.txt" {
		t.Fatalf("opener should not be called for rejected path, got %q", called)
	}
}

func TestStatAndExists(t *testing.T) {
	root, _ := newTestRoot(t)

	info, err := Stat(root, "a.txt")
	if err != nil || info.Name() != "a.txt" || info.IsDir() {
		t.Fatalf("Stat = %v,%v", info, err)
	}
	if info, err := Stat(root, "sub"); err != nil || !info.IsDir() {
		t.Fatalf("Stat(dir) = %v,%v", info, err)
	}
	if _, err := Stat(root, "missing.txt"); err == nil {
		t.Fatal("Stat(missing) must fail")
	}

	if !Exists(root, "a.txt") || !Exists(root, "sub") {
		t.Fatal("existing entries must report true")
	}
	if Exists(root, "missing.txt") {
		t.Fatal("missing entry must report false")
	}
}

func TestListFiltersAndOrdering(t *testing.T) {
	root, _ := newTestRoot(t)
	entries, err := List(root, ".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	want := []string{"sub", "a.txt", "b.md", "blob.bin"}
	if len(names) != len(want) {
		t.Fatalf("entries = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("entries = %v, want %v", names, want)
		}
	}
	if !entries[0].Dir || entries[0].Path != "sub" {
		t.Fatalf("first entry = %+v", entries[0])
	}
	if entries[1].Path != "a.txt" || entries[1].Dir {
		t.Fatalf("file entry = %+v", entries[1])
	}
	for _, e := range entries {
		if e.Name == ".DS_Store" || e.Name == "link.txt" {
			t.Fatalf("unsafe entry leaked: %+v", e)
		}
	}
}

func TestListNestedAndMissing(t *testing.T) {
	root, _ := newTestRoot(t)
	entries, err := List(root, "sub")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "sub/c.txt" {
		t.Fatalf("nested entries = %+v", entries)
	}
	if _, err := List(root, "nope"); err == nil {
		t.Fatal("List(missing) must fail")
	}
}

func TestFSReaderParity(t *testing.T) {
	root, _ := newTestRoot(t)
	fs := New(root)
	var r Reader = fs
	b, err := r.ReadText("a.txt")
	if err != nil || string(b) != "hello" {
		t.Fatalf("FS.ReadText = %q,%v", b, err)
	}
	if !r.Exists("b.md") {
		t.Fatal("FS.Exists false")
	}
	if _, err := r.Stat("b.md"); err != nil {
		t.Fatalf("FS.Stat: %v", err)
	}
	if entries, err := r.List("."); err != nil || len(entries) == 0 {
		t.Fatalf("FS.List = %v,%v", entries, err)
	}
}
