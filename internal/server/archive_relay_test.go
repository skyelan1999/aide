package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestReferenceRelayExtractTarGzip(t *testing.T) {
	a := testApp(t)
	root := t.TempDir()
	src := relayTestSource(t, a, root, true)
	relayTestStart(t, a, src)
	dir := filepath.Join(root, "work space")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "project-1234.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	payload := bytes.Repeat([]byte("test file via relay\n"), 80000)
	if err := tw.WriteHeader(&tar.Header{Name: "repo-1234/src/main.cpp", Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	for _, closer := range []interface{ Close() error }{tw, gz, f} {
		if err := closer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	path := "work space/project-1234.tar.gz"
	body := map[string]string{"root": "context", "source": src.ID, "path": path}
	for _, want := range []string{"work space/project-1234", "work space/project-1234-1"} {
		w := request(a, "POST", "/api/file/extract", body)
		requireStatus(t, w, 200)
		var out map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out["path"] != want || out["source"] != src.ID {
			t.Fatalf("unexpected extraction result: %s (%v)", w.Body.String(), err)
		}
		got, err := os.ReadFile(filepath.Join(root, out["path"], "repo-1234", "src", "main.cpp"))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("extracted bytes: %d, %v", len(got), err)
		}
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal("original archive missing", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.tar.gz"), []byte("not a tarball"), 0600); err != nil {
		t.Fatal(err)
	}
	body["path"] = "work space/broken.tar.gz"
	requireStatus(t, request(a, "POST", "/api/file/extract", body), 400)
	if _, err := os.Stat(filepath.Join(dir, "broken")); !os.IsNotExist(err) {
		t.Fatal("invalid archive published output", err)
	}
	if paths, err := filepath.Glob(filepath.Join(dir, ".aide-unpack-*")); err != nil || len(paths) != 0 {
		t.Fatalf("unexpected staged dirs: %v %v", paths, err)
	}
}
