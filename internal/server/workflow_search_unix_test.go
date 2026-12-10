//go:build unix

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 单个文件不可读（权限不足）不应让整次搜索失败；其余文件仍要正常命中。
func TestSearchTextSkipsUnreadableFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 不受文件权限限制，无法构造不可读文件")
	}
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "good.md"), []byte("needle here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(workspace, "blocked.md")
	if err := os.WriteFile(blocked, []byte("needle hidden\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(blocked, 0o600)
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	a := &App{}
	got := a.searchText(root, "needle", ".")
	if !strings.Contains(got, "good.md:1:needle here") {
		t.Fatalf("readable file was not searched: %q", got)
	}
	if strings.Contains(got, "搜索失败") {
		t.Fatalf("unreadable file aborted the whole search: %q", got)
	}
}
