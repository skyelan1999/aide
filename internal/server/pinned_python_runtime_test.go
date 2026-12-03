package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPinnedPythonRuntimeIdentity(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	member, err := writer.Create("demo_dependency.py")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = member.Write([]byte("VALUE = 17\n"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	sum := hash(archive)
	base := filepath.Join(dir, sum+".zip")
	if err := os.WriteFile(base, archive, 0644); err != nil {
		t.Fatal(err)
	}
	rt := pinnedPythonRuntime{SHA256: sum, Origin: "synthetic fixture", Packages: []string{"demo_dependency"}}
	manifest, _ := json.Marshal(rt)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0644); err != nil {
		t.Fatal(err)
	}
	got, err := readPinnedPythonRuntime(dir)
	if err != nil || got.SHA256 != sum {
		t.Fatalf("manifest: %v %v", got, err)
	}
	script := []byte("import sys, demo_dependency\nassert sys.flags.isolated and sys.flags.no_site\nprint(demo_dependency.VALUE)\n")
	job := &reviewedPythonScript{Path: "job.py", Source: string(script), SHA256: hash(script), IsolatedImports: true, Runtime: got}
	if err := os.WriteFile(filepath.Join(dir, "job.py"), script, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "demo_dependency.py"), []byte("VALUE=99"), 0644); err != nil {
		t.Fatal(err)
	}
	checked := pinnedPythonCommand("python3 -I -B job.py", job, dir)
	if !strings.HasPrefix(checked, "/usr/local/bin/python3 -I -S -B -c ") {
		t.Fatal("expected isolated no-site interpreter")
	}
	if runtime.GOOS != "linux" {
		t.Skip("frozen archive import requires Linux")
	}
	if _, err := os.Stat("/usr/local/bin/python3"); err != nil {
		t.Skip("container Python unavailable")
	}
	run := func() (string, error) {
		c := exec.Command("sh", "-c", checked)
		c.Dir = dir
		b, e := c.CombinedOutput()
		return strings.TrimSpace(string(b)), e
	}
	if out, e := run(); e != nil || out != "17" {
		t.Fatalf("approved runtime: %q %v", out, e)
	}
	if err := os.WriteFile(base, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, e := run(); e == nil || !strings.Contains(out, "reviewed Python runtime changed") {
		t.Fatalf("unverified runtime: %q %v", out, e)
	}
}
