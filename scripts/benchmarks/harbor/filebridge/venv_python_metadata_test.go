//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPythonVenvMetadataIsStaticAndScoped(t *testing.T) {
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
	write("/opt/example-venv/lib/python3.12/site-packages/example/__init__.py", "# fixture\n", 0644)
	write("/opt/example-venv/lib/python3.12/site-packages/startup.pth", "import fixture_startup\n", 0644)
	write("/app/tool.py", "import example\n", 0644)
	bin := filepath.Join(root, "opt/example-venv/bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"python3": "/usr/bin/python3.12", "python3.11": "/etc/passwd",
		"python3.10": "/opt/other-venv/bin/python3",
	} {
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	exe := "/opt/example-venv/bin/python3"
	meta := inspectExecutable(fd, exe, nil)
	if meta.Error != "" || meta.Resolved != "/usr/bin/python3.12" || !meta.Regular || meta.SHA256 == "" ||
		len(meta.Links) != 1 || len(meta.Parents) == 0 {
		t.Fatalf("missing interpreter evidence: %+v", meta)
	}
	for _, name := range []string{"/opt/example-venv/bin/python3.11", "/opt/example-venv/bin/python3.10",
		"/opt/other-venv/bin/python3", "/tmp/python3"} {
		if got := inspectExecutable(fd, name, nil); got.Error == "" || got.Regular {
			t.Errorf("accepted out-of-scope executable %q: %+v", name, got)
		}
	}
	if got := inspectExecutable(fd, exe, []string{"/opt/example-venv"}); got.Error == "" {
		t.Fatal("accepted a blocked virtual environment")
	}
	got, err := inspectPythonRuntime(fd, exe, "/app/tool.py", nil)
	if err != nil {
		t.Fatal(err)
	}
	site := "/opt/example-venv/lib/python3.12/site-packages"
	facts := map[string]bool{}
	for _, item := range got.SourceExcerpts {
		facts[item.Path] = item.Complete && item.SHA256 != ""
	}
	if !facts[site+"/example/__init__.py"] || !facts[site+"/startup.pth"] {
		t.Fatalf("missing bounded package evidence: %+v", got.SourceExcerpts)
	}
	cfg := false
	for _, item := range got.StartupFiles {
		cfg = cfg || item.Path == "/opt/example-venv/pyvenv.cfg" && item.SHA256 != ""
	}
	if !cfg {
		t.Fatal("missing virtual environment configuration metadata")
	}
	blocked, err := inspectPythonInlineRuntime(fd, exe, "import example", []string{site})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range blocked.SourceExcerpts {
		if strings.HasPrefix(item.Path, site+"/") {
			t.Fatal("read a blocked package")
		}
	}
	withoutConfig, err := inspectPythonInlineRuntime(fd, exe, "import example", []string{"/opt/example-venv/pyvenv.cfg"})
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range withoutConfig.CandidateRoots {
		if candidate == site {
			t.Fatal("used an unverified virtual environment")
		}
	}
}
