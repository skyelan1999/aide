package workspacefs

import (
	"path/filepath"
	"strings"
	"testing"
)

func testRoots() Roots {
	return Roots{
		HostLocal:    filepath.Join(string(filepath.Separator), "host", "local"),
		WorkPath:     filepath.Join(string(filepath.Separator), "workspace"),
		LocalMount:   "/local",
		ContextMount: "/context",
	}
}

func TestResolveContainerPathEmpty(t *testing.T) {
	got, display, err := ResolveContainerPath(testRoots(), "   ")
	if err != nil || got != "" || display != "" {
		t.Fatalf("empty = %q,%q,%v", got, display, err)
	}
}

func TestResolveContainerPathVirtualRoots(t *testing.T) {
	roots := testRoots()
	cases := []struct {
		in      string
		want    string
		display string
	}{
		{"/workspace", roots.WorkPath, "/workspace"},
		{"/workspace/docs/a.md", filepath.Join(roots.WorkPath, "docs", "a.md"), "/workspace/docs/a.md"},
		{"/context", roots.ContextMount, "/context"},
		{"/context/ref.md", "/context/ref.md", "/context/ref.md"},
		{"/local", roots.LocalMount, "/local"},
		{"/local/notes.txt", "/local/notes.txt", "/local/notes.txt"},
	}
	for _, tc := range cases {
		got, display, err := ResolveContainerPath(roots, tc.in)
		if err != nil || got != tc.want || display != tc.display {
			t.Fatalf("Resolve(%q) = %q,%q,%v want %q,%q", tc.in, got, display, err, tc.want, tc.display)
		}
	}
}

func TestResolveContainerPathRejectsEscapes(t *testing.T) {
	roots := testRoots()
	cases := []struct{ in, wantMsg string }{
		{"/workspaceXYZ", "路径 /workspaceXYZ 越出工作区根"},
		{"/workspace/../etc", "路径 /workspace/../etc 越出工作区根"},
		{"/context/../../etc", "路径 /context/../../etc 越出参考根"},
	}
	for _, tc := range cases {
		if _, _, err := ResolveContainerPath(roots, tc.in); err == nil || err.Error() != tc.wantMsg {
			t.Fatalf("Resolve(%q) err = %v, want %q", tc.in, err, tc.wantMsg)
		}
	}
}

func TestResolveContainerPathRelative(t *testing.T) {
	roots := testRoots()
	got, display, err := ResolveContainerPath(roots, "docs/design.md")
	if err != nil || got != filepath.Join(roots.WorkPath, "docs", "design.md") || display != "docs/design.md" {
		t.Fatalf("relative = %q,%q,%v", got, display, err)
	}
	if _, _, err := ResolveContainerPath(roots, "../escape.md"); err == nil || !strings.HasPrefix(err.Error(), "相对路径 ../escape.md 越出工作区") {
		t.Fatalf("relative escape err = %v", err)
	}
}

func TestResolveContainerPathHostPaths(t *testing.T) {
	roots := testRoots()
	// 宿主机根内的绝对路径 → /local 下对应位置。
	inside := filepath.Join(roots.HostLocal, "proj", "a.txt")
	got, display, err := ResolveContainerPath(roots, inside)
	if err != nil || got != "/local/proj/a.txt" || display != inside {
		t.Fatalf("host inside = %q,%q,%v", got, display, err)
	}
	// ~ 展开后走同一条规则。
	got, _, err = ResolveContainerPath(roots, "~/proj/a.txt")
	if err != nil || got != "/local/proj/a.txt" {
		t.Fatalf("home = %q,%v", got, err)
	}
	// 宿主机根外一律拒绝。
	if _, _, err := ResolveContainerPath(roots, filepath.Join(string(filepath.Separator), "etc", "passwd")); err == nil ||
		!strings.Contains(err.Error(), "不在可访问范围内") {
		t.Fatalf("host outside err = %v", err)
	}
}

func TestResolveContainerPathWindowsDrives(t *testing.T) {
	roots := Roots{HostLocal: `C:\Users\me`, WorkPath: "/workspace", LocalMount: "/local", ContextMount: "/context"}
	cases := []struct{ in, want string }{
		{`C:\Users\me`, "/local"},
		{`C:\Users\me\proj\a.txt`, "/local/proj/a.txt"},
		{`c:/Users/me/proj/a.txt`, "/local/proj/a.txt"},
	}
	for _, tc := range cases {
		got, _, err := ResolveContainerPath(roots, tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("windows(%q) = %q,%v want %q", tc.in, got, err, tc.want)
		}
	}
	if _, _, err := ResolveContainerPath(roots, `D:\other\a.txt`); err == nil || !strings.Contains(err.Error(), "不在可访问范围内") {
		t.Fatalf("other drive err = %v", err)
	}
}
