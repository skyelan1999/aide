package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProfessionalProjectStagedManualSave(t *testing.T) {
	a := testApp(t)
	manifest := `{"id":"professional-project","name":"PP fixture","version":"1.0.0","main":"index.js","workbench":{"protocol":1,"entry":"viewer.html","title":"PP","fileAccess":{"protocol":1,"extensions":[".pp"]}}}`
	requireStatus(t, pluginBundleRequest(t, a, map[string]string{"manifest.json": manifest, "index.js": `module.exports={apply(){}}`, "viewer.html": "<!doctype html><title>PP</title>"}), 201)
	opened := request(a, "POST", "/api/plugins/professional-project/workbench/open", map[string]any{})
	requireStatus(t, opened, 200)
	var v struct {
		URL    string `json:"url"`
		Bridge struct {
			Key string `json:"instanceId"`
		} `json:"bridge"`
	}
	if err := json.Unmarshal(opened.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, workbenchRequest(a, "GET", v.URL, false), 200)
	call := func(id, method string, args map[string]any) *httptest.ResponseRecorder {
		return request(a, "POST", "/api/plugins/professional-project/workbench/"+v.Bridge.Key+"/call", map[string]any{"protocol": 1, "requestId": id, "method": method, "arguments": args})
	}
	result := func(id, method string, args map[string]any) map[string]any {
		w := call(id, method, args)
		requireStatus(t, w, 200)
		var reply struct {
			Result map[string]any `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Result
	}
	requireStatus(t, call("unbound", "file.save.staged", nil), 403)
	requireStatus(t, call("wrong_extension", "files.select", map[string]any{"action": "bind", "mode": "save", "source": "workspace", "path": "other.txt", "version": ""}), 400)
	result("bind", "files.select", map[string]any{"action": "bind", "mode": "save", "source": "workspace", "path": "large.pp", "version": ""})
	data := []byte(strings.Repeat("架构文档🙂\n", 60000))
	result("begin", "document.save.begin", map[string]any{"size": len(data), "version": ""})
	requireStatus(t, call("early", "file.save.staged", nil), 409)
	for off, i := 0, 0; off < len(data); i++ {
		end := off + 256*1024
		if end > len(data) {
			end = len(data)
		}
		got := result(fmt.Sprintf("chunk_%d", i), "document.save.chunk", map[string]any{"offset": off, "data": base64.StdEncoding.EncodeToString(data[off:end])})
		if got["received"] != float64(end) {
			t.Fatal(got)
		}
		off = end
	}
	if _, err := os.Stat(filepath.Join(a.workPath, "large.pp")); !os.IsNotExist(err) {
		t.Fatal("staging wrote target")
	}
	result("ready", "document.save.request", nil)
	saved := result("save", "file.save.staged", nil)
	if saved["saved"] != true || saved["version"] != hash(data) {
		t.Fatal(saved)
	}
	got, err := os.ReadFile(filepath.Join(a.workPath, "large.pp"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("saved bytes differ", err)
	}
	result("begin2", "document.save.begin", map[string]any{"size": 4, "version": hash(data)})
	result("chunk2", "document.save.chunk", map[string]any{"offset": 0, "data": base64.StdEncoding.EncodeToString([]byte("next"))})
	result("ready2", "document.save.request", nil)
	if err := os.WriteFile(filepath.Join(a.workPath, "large.pp"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, call("conflict", "file.save.staged", nil), 409)
	got, _ = os.ReadFile(filepath.Join(a.workPath, "large.pp"))
	if string(got) != "external" {
		t.Fatal("conflict overwrote target")
	}
	result("abort", "document.save.abort", nil)
}

func TestProfessionalProjectStagedPP365Save(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, revision, token := strings.Repeat("d", 32), strings.Repeat("a", 32), strings.Repeat("c", 64)
	grant := "v1." + strings.Repeat("A", 124)
	var mu sync.Mutex
	content := []byte("original")
	var downloads, checks int
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" && r.Header.Get("Authorization") == "Bearer "+grant {
			_ = json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Permission: "write", Name: "test.pp", Expires: time.Now().Unix() + 900})
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case (r.Method == "GET" || r.Method == "HEAD") && r.URL.Path == "/v1/documents/"+doc+"/download":
			if r.Method == "GET" {
				downloads++
			} else {
				checks++
			}
			servePP365Fixture(w, r, revision, content, false)
		case r.Method == "PUT" && r.URL.Path == "/v1/documents/"+doc+"/stream":
			if r.Header.Get("If-Match") != `"`+revision+`"` {
				w.WriteHeader(http.StatusConflict)
				return
			}
			data, err := io.ReadAll(r.Body)
			sum := sha256.Sum256(data)
			if err != nil || r.Header.Get("X-Content-SHA256") != hex.EncodeToString(sum[:]) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			content = data
			revision = strings.Repeat("b", 32)
			w.Header().Set("ETag", `"`+revision+`"`)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": revision})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()
	pin := sha256.Sum256(remote.Certificate().Raw)
	link := remote.URL + "/share/" + doc + "#access=" + grant + "&cert=" + hex.EncodeToString(pin[:])
	a := testApp(t)
	src := Source{ID: "pp-test", Type: "pp365", Enabled: true, RW: true}
	requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{
		"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}},
	}), 200)
	manifest := `{"id":"professional-project","name":"PP fixture","version":"1.0.0","main":"index.js","workbench":{"protocol":1,"entry":"viewer.html","title":"PP","fileAccess":{"protocol":1,"extensions":[".pp"]}}}`
	requireStatus(t, pluginBundleRequest(t, a, map[string]string{"manifest.json": manifest, "index.js": `module.exports={apply(){}}`, "viewer.html": "<!doctype html><title>PP</title>"}), 201)
	opened := request(a, "POST", "/api/plugins/professional-project/workbench/open", map[string]any{})
	requireStatus(t, opened, 200)
	var v struct {
		URL    string `json:"url"`
		Bridge struct {
			Key string `json:"instanceId"`
		} `json:"bridge"`
	}
	if err := json.Unmarshal(opened.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, workbenchRequest(a, "GET", v.URL, false), 200)
	call := func(id, method string, args map[string]any) *httptest.ResponseRecorder {
		return request(a, "POST", "/api/plugins/professional-project/workbench/"+v.Bridge.Key+"/call", map[string]any{"protocol": 1, "requestId": id, "method": method, "arguments": args})
	}
	result := func(id, method string, args map[string]any) map[string]any {
		w := call(id, method, args)
		requireStatus(t, w, 200)
		var reply struct {
			Result map[string]any `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Result
	}
	version := hash(content)
	result("bind", "files.select", map[string]any{"action": "bind", "mode": "save", "source": "source:pp-test", "path": "test.pp", "version": version})
	data := []byte(strings.Repeat("架构文档🙂\n", 60000))
	result("begin", "document.save.begin", map[string]any{"size": len(data), "version": version})
	for off, i := 0, 0; off < len(data); i++ {
		end := off + 256*1024
		if end > len(data) {
			end = len(data)
		}
		result(fmt.Sprintf("chunk_%d", i), "document.save.chunk", map[string]any{"offset": off, "data": base64.StdEncoding.EncodeToString(data[off:end])})
		off = end
	}
	result("ready", "document.save.request", nil)
	saved := result("save", "file.save.staged", nil)
	if saved["saved"] != true || saved["version"] != hash(data) {
		t.Fatal(saved)
	}
	ref, ok := saved["referenceVersion"].(string)
	if !ok || !strings.HasSuffix(ref, "."+strings.Repeat("b", 32)) {
		t.Fatal("missing updated pp365 reference version", saved)
	}
	// Verify a fresh selection without replacing the original binding, which
	// must still reject the conflicting save below.
	mu.Lock()
	beforeChecks, beforeDownloads := checks, downloads
	mu.Unlock()
	reopened := result("reopen", "files.select", map[string]any{"action": "target", "mode": "open", "source": "source:pp-test", "path": "test.pp"})
	mu.Lock()
	if reopened["version"] != hash(data) || checks <= beforeChecks || downloads != beforeDownloads {
		t.Error("saved version was not revalidated and reused on next open")
	}
	if !bytes.Equal(content, data) {
		t.Error("remote content differs")
	}
	revision = strings.Repeat("e", 32)
	content = []byte("external")
	mu.Unlock()
	result("begin2", "document.save.begin", map[string]any{"size": 4, "version": hash(data)})
	result("chunk2", "document.save.chunk", map[string]any{"offset": 0, "data": base64.StdEncoding.EncodeToString([]byte("next"))})
	result("ready2", "document.save.request", nil)
	requireStatus(t, call("conflict", "file.save.staged", nil), 409)
	mu.Lock()
	if string(content) != "external" {
		t.Error("conflict overwrote remote content")
	}
	mu.Unlock()
	result("abort", "document.save.abort", nil)
}
