package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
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

func TestWorkbenchFileRevisionScope(t *testing.T) {
	a, key := fileAccessFixture(t)
	const name = "watch.pr"
	p := filepath.Join(a.workPath, name)
	if err := os.WriteFile(p, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	query := map[string]any{"action": "revision", "mode": "open", "source": "workspace", "path": name}
	one := fileAccessResult(t, a, key, "r1", "files.select", query)
	if one["origin"] != "file" || one["size"] != float64(4) || one["revision"] == "" || one["content"] != nil {
		t.Fatal(one)
	}
	target := workbenchWriteTarget{a.wsRevision, "", name}
	a.noteFileWrite(target, one["revision"].(string), "digest")
	query["version"] = "digest"
	two := fileAccessResult(t, a, key, "r2", "files.select", query)
	if two["origin"] != "aide" || two["sameContent"] != true {
		t.Fatal(two)
	}
	a.mu.Lock()
	a.workbenchWrites.applying = target
	a.mu.Unlock()
	if v := fileAccessResult(t, a, key, "r3", "files.select", query); v["writing"] != true || v["revision"] != nil {
		t.Fatal(v)
	}
	a.mu.Lock()
	a.workbenchWrites.applying = workbenchWriteTarget{}
	a.mu.Unlock()
	if err := os.WriteFile(p, []byte("independent"), 0600); err != nil {
		t.Fatal(err)
	}
	if v := fileAccessResult(t, a, key, "r4", "files.select", query); v["revision"] == one["revision"] || v["origin"] != "file" {
		t.Fatal(v)
	}
	if a.pluginWorkbenchBridges[key].Document != nil {
		t.Fatal("probe bound a document")
	}
	requireStatus(t, fileAccessCall(a, key, "r4", "files.select", query), 403)
	for i, path := range []string{".", "../watch.pr", "watch.exe"} {
		query["path"] = path
		requireStatus(t, fileAccessCall(a, key, fmt.Sprintf("invalid%d", i), "files.select", query), 400)
	}
}

func TestWorkbenchFileRevisionPP365(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, token, grant := newID(), newID()+newID(), "v1."+strings.Repeat("A", 124)
	rev, parent := newID(), newID()
	var denied atomic.Bool
	var probes atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" && r.Header.Get("Authorization") == "Bearer "+grant {
			json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Name: "demo.pp", Permission: "read", Expires: time.Now().Unix() + 900})
			return
		}
		if r.URL.Path != "/v1/documents/"+doc+"/download" || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(403)
			return
		}
		if r.Method == "HEAD" {
			probes.Add(1)
		}
		if denied.Load() {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("X-PP365-Updated-By", url.PathEscape("张三 + 工程"))
		w.Header().Set("X-PP365-Parent", parent)
		servePP365Fixture(w, r, rev, []byte("test"), false)
	}))
	defer server.Close()
	a, key := fileAccessConfiguredFixture(t, func(a *App) {
		src := Source{ID: "ref", Type: "pp365", Enabled: true}
		link := fmt.Sprintf("%s/share/%s#access=%s&cert=%x", server.URL, doc, grant, sha256.Sum256(server.Certificate().Raw))
		requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}}}), 200)
	})
	a.mu.Lock()
	client := a.pp365Clients["ref"]
	a.mu.Unlock()
	query := map[string]any{"action": "revision", "mode": "open", "source": "source:ref", "path": "demo.pp", "version": client.binding + "." + parent}
	first := fileAccessResult(t, a, key, "r1", "files.select", query)
	if first["account"] != "张三 + 工程" || first["origin"] != "remote" || first["revision"] != client.binding+"."+rev || first["multiple"] != false || probes.Load() < 1 {
		t.Fatal(first)
	}
	query["version"] = client.binding + "." + newID()
	if v := fileAccessResult(t, a, key, "r2", "files.select", query); v["multiple"] != true {
		t.Fatal(v)
	}
	a.noteRemoteWrite(client, rev)
	if v := fileAccessResult(t, a, key, "r3", "files.select", query); v["origin"] != "aide" || v["account"] != nil {
		t.Fatal(v)
	}
	denied.Store(true)
	requireStatus(t, fileAccessCall(a, key, "r4", "files.select", query), 409)
	for _, v := range []string{"%ff", "Bad%0d%0aName", "%E2%80%AEabc", "%", ""} {
		if workbenchAccountName(v) != "" {
			t.Fatal("invalid actor accepted")
		}
	}
}
