//go:build linux

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPythonRuntimeMetadataIsStaticAndScoped(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(root, strings.TrimPrefix(name, "/"))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("/usr/local/bin/python3.11", "\x7fELFsynthetic", 0755)
	if err := os.Symlink("python3.11", filepath.Join(root, "usr/local/bin/python3")); err != nil {
		t.Fatal(err)
	}
	source := "import numpy as np\nfrom scipy.optimize import minimize\nimport os\n"
	write("/app/compute.py", source, 0644)
	write("/usr/local/lib/python3.11/site-packages/numpy/__init__.py", "# synthetic\n", 0644)
	write("/usr/local/lib/python3.11/site-packages/scipy/__init__.py", "# synthetic\n", 0644)
	write("/usr/local/lib/python3.11/site-packages/startup.pth", "import startup\n", 0644)
	write("/app/sitecustomize.py", "# synthetic\n", 0644)
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "app/numpy.py")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	got, err := inspectPythonRuntime(fd, "/usr/local/bin/python3", "/app/compute.py",
		[]string{"/usr/local/lib/python3.11/site-packages/scipy"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Interpreter != "/usr/local/bin/python3.11" ||
		got.EntrySHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(source))) ||
		strings.Join(got.Imports, ",") != "numpy,scipy,os" || got.Limitations == "" {
		t.Fatalf("unexpected runtime evidence: %+v", got)
	}
	facts := map[string]pythonPathFact{}
	for _, item := range append(got.Candidates, got.StartupFiles...) {
		facts[item.Path] = item
	}
	for p, typ := range map[string]string{
		"/app/numpy.py":         "symlink",
		"/app/sitecustomize.py": "regular",
		"/usr/local/lib/python3.11/site-packages/numpy/__init__.py": "regular",
		"/usr/local/lib/python3.11/site-packages/scipy/__init__.py": "unavailable",
		"/usr/local/lib/python3.11/site-packages/startup.pth":       "regular",
	} {
		if facts[p].Type != typ {
			t.Errorf("%s: got %+v, want %s", p, facts[p], typ)
		}
	}
	if facts["/app/numpy.py"].SHA256 != "" {
		t.Fatal("followed a symlink")
	}
	excerpts := map[string]pythonSourceExcerpt{}
	for _, item := range got.SourceExcerpts {
		excerpts[item.Path] = item
	}
	if e := excerpts["/usr/local/lib/python3.11/site-packages/numpy/__init__.py"]; !e.Complete || e.Text != "# synthetic\n" || e.SHA256 == "" {
		t.Fatalf("missing initializer excerpt: %+v", e)
	}
	if e := excerpts["/usr/local/lib/python3.11/site-packages/startup.pth"]; !e.Complete || e.Text != "import startup\n" {
		t.Fatalf("missing startup excerpt: %+v", e)
	}
	if _, ok := excerpts["/app/sitecustomize.py"]; ok {
		t.Fatal("task file exposed outside normal read evidence")
	}
	write("/usr/local/lib/python3.11/site-packages/large/__init__.py", strings.Repeat("界", 4000), 0644)
	fact := pythonPathMetadata(fd, "/usr/local/lib/python3.11/site-packages/large/__init__.py", nil)
	excerpt := pythonSourceMetadata(fd, fact, nil, 8192)
	if excerpt == nil || excerpt.Complete || len(excerpt.Text) > 8192 || len(excerpt.Text)%3 != 0 {
		t.Fatalf("invalid truncated excerpt: %+v", excerpt)
	}
	fact.SHA256 = "changed"
	if pythonSourceMetadata(fd, fact, nil, 8192) != nil {
		t.Fatal("accepted a mismatched digest")
	}
	if pythonSourceMetadata(fd, facts["/app/numpy.py"], nil, 8192) != nil {
		t.Fatal("followed a symlink for source")
	}
	for _, tc := range [][2]string{{"../python3", "/app/compute.py"}, {"python3", "/etc/passwd"},
		{"python3", "/app/../etc/passwd"}, {"python3", "/app/.hidden.py"}} {
		if _, err := inspectPythonRuntime(fd, tc[0], tc[1], nil); err == nil {
			t.Errorf("accepted invalid target %q", tc)
		}
	}
	if _, err := inspectPythonRuntime(fd, "/usr/local/bin/python3", "/app/compute.py", []string{"/app"}); err == nil {
		t.Fatal("accepted a blocked entry")
	}
	inline := "import numpy as np; from scipy.optimize import minimize; import os"
	observed, err := inspectPythonInlineRuntime(fd, "/usr/local/bin/python3", inline,
		[]string{"/usr/local/lib/python3.11/site-packages/scipy"})
	if err != nil {
		t.Fatal(err)
	}
	if observed.Entry != "-c" || observed.SourceKind != "inline" ||
		observed.EntrySHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(inline))) ||
		strings.Join(observed.Imports, ",") != "numpy,scipy,os" {
		t.Fatalf("unexpected inline evidence: %+v", observed)
	}
	for _, dir := range observed.CandidateRoots {
		if strings.HasPrefix(dir, "/app") {
			t.Fatalf("isolated inline invocation included task directory: %s", dir)
		}
	}
	for _, source := range []string{"", "import os\nprint(1)", "x\x00y", strings.Repeat("x", (8<<10)+1), string([]byte{0xff})} {
		if _, err := inspectPythonInlineRuntime(fd, "python3", source, nil); err == nil {
			t.Error("accepted invalid inline source")
		}
	}
	if _, err := inspectPythonInlineRuntime(fd, "/tmp/python3", inline, nil); err == nil {
		t.Fatal("accepted invalid inline executable")
	}
	if _, err := inspectPythonInlineRuntime(fd, "python3", inline, []string{"/usr/../etc"}); err == nil {
		t.Fatal("accepted invalid mount boundary")
	}
}

func TestPythonRuntimeAliasRequiresVersionedPython3(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"usr/local/bin/python3.11": "\x7fELFsynthetic",
		"app/tool.py":              "import example\n",
		"usr/local/lib/python3.11/site-packages/example/__init__.py": "# synthetic\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("python3.11", filepath.Join(root, "usr/local/bin/python")); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	got, err := inspectPythonRuntime(fd, "/usr/local/bin/python", "/app/tool.py", nil)
	if err != nil || got.Interpreter != "/usr/local/bin/python3.11" || len(got.SourceExcerpts) == 0 {
		t.Fatalf("versioned alias evidence unavailable: %+v, %v", got, err)
	}
	if err := os.Remove(filepath.Join(root, "usr/local/bin/python")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "usr/local/bin/python"), []byte("\x7fELFsynthetic"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectPythonRuntime(fd, "/usr/local/bin/python", "/app/tool.py", nil); err == nil {
		t.Fatal("accepted an alias without a verified versioned Python 3 target")
	}
}
