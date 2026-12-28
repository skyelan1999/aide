//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPythonVenvLiteralSubmoduleEvidence(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(root, strings.TrimPrefix(name, "/"))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("/usr/bin/python3.12", "\x7fELFsynthetic", 0755)
	write("/opt/example-venv/pyvenv.cfg", "home = /usr/bin\n", 0644)
	site := "/opt/example-venv/lib/python3.12/site-packages"
	write(site+"/example/__init__.py", "# package\n", 0644)
	write(site+"/example/linalg.py", "# direct module\n", 0644)
	write("/app/tool.py", "from example.linalg import (\n    Solver,\n)\n", 0644)
	bin := filepath.Join(root, "opt/example-venv/bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin/python3.12", filepath.Join(bin, "python3")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	for _, blocked := range [][]string{nil, {site + "/example/linalg.py"}} {
		got, err := inspectPythonRuntime(fd, "/opt/example-venv/bin/python3", "/app/tool.py", blocked)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range got.SourceExcerpts {
			if item.Path == site+"/example/linalg.py" {
				found = item.Complete && item.SHA256 != "" && item.Text == "# direct module\n"
			}
		}
		if found != (blocked == nil) {
			t.Fatalf("direct module evidence present=%t, blocked=%v", found, blocked)
		}
	}
}
