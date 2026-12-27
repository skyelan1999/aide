package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAttachmentQuickPreview(t *testing.T) {
	a := testApp(t)
	write := func(root, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	prefix := strings.Repeat("x", attachmentPreviewPrefix+100)
	write(a.workspace.Name(), "large.md", prefix)
	write(a.workspace.Name(), "table.tsv", "a\tb\n1\t2")
	write(a.workspace.Name(), "large.pdf", strings.Repeat("x", attachmentPreviewFileLimit+1))
	get := func(path, root, source string) *httptest.ResponseRecorder {
		t.Helper()
		q := url.Values{"path": {path}, "root": {root}, "source": {source}}
		return request(a, "GET", "/api/file/quick-preview?"+q.Encode(), nil)
	}
	w := get("large.md", "workspace", "")
	requireStatus(t, w, 200)
	if w.Body.Len() != attachmentPreviewPrefix || w.Header().Get("X-Aide-Quick-Preview-Kind") != "markdown" ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("prefix or response headers incorrect")
	}
	requireStatus(t, get("table.tsv", "workspace", ""), 200)
	requireStatus(t, get("large.pdf", "workspace", ""), 422)
	requireStatus(t, get("unknown.zip", "workspace", ""), 415)
	if get("../escape.md", "workspace", "").Code == 200 {
		t.Fatal("path traversal accepted")
	}
	if err := os.Symlink(filepath.Join(a.workspace.Name(), "large.md"), filepath.Join(a.workspace.Name(), "link.md")); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, get("link.md", "workspace", ""), 422)
	write(a.reference.Name(), "reference.md", "reference")
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources,
		Source{ID: "quick-ref", Type: "local", Enabled: true},
		Source{ID: "hidden-ref", Type: "local", Enabled: true, AIHiddenWorkspaces: []string{a.wsID()}},
		Source{ID: "disabled-ref", Type: "local", Enabled: false})
	w = get("reference.md", "source", "quick-ref")
	requireStatus(t, w, 200)
	if w.Body.String() != "reference" {
		t.Fatal("incorrect source content")
	}
	for _, source := range []string{"hidden-ref", "disabled-ref", "missing"} {
		if get("reference.md", "source", source).Code == 200 {
			t.Fatalf("unavailable source %s accepted", source)
		}
	}
}

func TestAttachmentQuickPreviewPP365(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, rev := strings.Repeat("d", 32), strings.Repeat("a", 32)
	grant, token := "v1."+strings.Repeat("A", 124), strings.Repeat("c", 64)
	var downloads, checks atomic.Int32
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" && r.Header.Get("Authorization") == "Bearer "+grant {
			_ = json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Permission: "read", Name: "test.pp", Expires: time.Now().Unix() + 900})
			return
		}
		if (r.Method != "GET" && r.Method != "HEAD") || r.URL.Path != "/v1/documents/"+doc+"/download" || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" {
			downloads.Add(1)
		} else {
			checks.Add(1)
		}
		servePP365Fixture(w, r, rev, []byte(`{"format":"professional-project","schemaVersion":3,"header":{"name":"Example"}}`), false)
	}))
	defer remote.Close()
	fingerprint := sha256.Sum256(remote.Certificate().Raw)
	link := remote.URL + "/share/" + doc + "#access=" + grant + "&cert=" + hex.EncodeToString(fingerprint[:])
	a := testApp(t)
	src := Source{ID: "quick-pp", Type: "pp365", Enabled: true}
	requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{
		"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}},
	}), 200)
	for i := 0; i < 2; i++ {
		before := checks.Load()
		w := request(a, "GET", "/api/file/quick-preview?root=source&source=quick-pp&path=test.pp", nil)
		requireStatus(t, w, 200)
		if w.Header().Get("X-Aide-Quick-Preview-Kind") != "project" || !strings.Contains(w.Body.String(), "Example") || downloads.Load() != 1 {
			t.Fatal("incorrect pp365 preview")
		}
		if i > 0 && checks.Load() == before {
			t.Fatal("cached preview reused without checking the server")
		}
	}
	if request(a, "GET", "/api/file/quick-preview?root=source&source=quick-pp&path=other.pp", nil).Code == 200 {
		t.Fatal("read outside pp365 grant")
	}
}
