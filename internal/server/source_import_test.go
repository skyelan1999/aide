package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const sourceImportEndpoint = "/api/sources/import"

func importRequestFor(t *testing.T, a *App, kind, raw string) sourceImportRequest {
	t.Helper()
	list := request(a, "GET", "/api/sources", nil)
	requireStatus(t, list, 200)
	var in sourceImportRequest
	if json.Unmarshal(list.Body.Bytes(), &in) != nil || in.Workspace != a.wsID() || in.WorkspaceRevision == nil || *in.WorkspaceRevision != a.wsRevision {
		t.Fatal("missing current workspace scope")
	}
	in.Type, in.Mode, in.URL = kind, "read", raw
	return in
}

func importedSource(t *testing.T, resp *httptest.ResponseRecorder, existing bool) Source {
	t.Helper()
	requireStatus(t, resp, 200)
	var result struct {
		Existing *bool  `json:"existing"`
		Source   Source `json:"source"`
	}
	if json.Unmarshal(resp.Body.Bytes(), &result) != nil || result.Existing == nil || *result.Existing != existing || !sourceIDPattern.MatchString(result.Source.ID) {
		t.Fatal("incorrect source import result")
	}
	return result.Source
}

func TestSourceImportLink(t *testing.T) {
	a := testApp(t)
	before := len(a.sourceRegistry.Sources)
	in := importRequestFor(t, a, "link", "https://Docs.Example.com:443/guide.html")
	src := importedSource(t, request(a, "POST", sourceImportEndpoint, in), false)
	if src.Name != "docs.example.com" || src.Config.URL != "https://docs.example.com/guide.html" || !isBrowserLink(src) || !src.Enabled || src.RW {
		t.Fatal("invalid browser link")
	}
	in.Name = "another name"
	in.URL = src.Config.URL
	repeated := importedSource(t, request(a, "POST", sourceImportEndpoint, in), true)
	if repeated.ID != src.ID || repeated.Name != src.Name || len(a.sourceRegistry.Sources) != before+1 {
		t.Fatal("import must not duplicate, replace or rename an existing source")
	}
	src.Config.URL = "https://1.1.1.1/docs"
	src.Config.Username = "unused"
	cmd, err := a.browserLinkCommand(t.Context(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args[1:], " ")
	if !strings.HasPrefix(args, "-q ") || !strings.Contains(args, "--max-redirs 0") ||
		!strings.Contains(args, "--noproxy *") || strings.Contains(args, "unused") || !strings.HasSuffix(args, "-- https://1.1.1.1/docs") {
		t.Fatal("browser links must not redirect or use proxy, curlrc or saved credentials")
	}
	src.Config.URL = "https://127.0.0.1/edited"
	if _, err := a.browserLinkCommand(t.Context(), src, nil); err == nil {
		t.Fatal("a saved link must still be validated when read")
	}
}

func TestSourceImportBoundary(t *testing.T) {
	a := testApp(t)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("POST", sourceImportEndpoint, nil))
	requireStatus(t, w, 401)
	n := len(a.sourceRegistry.Sources)
	in := importRequestFor(t, a, "link", "https://example.com/page")
	for _, raw := range []string{
		"file:///tmp/project", "https://user@example.com/", "https://example.com:8123/",
		"https://example.com/?token=unsafe", "https://example.com/#access=unsafe", "https://example.com/%23handoff=unsafe",
		"https://example.com/share/" + newID(), "http://example.com/", "https://localhost/", "https://host.local/",
		"https://127.0.0.1/", "https://[::1]/", "https://10.0.0.1/", "https://169.254.169.254/",
		"https://127.1/", "https://0x7f000001/", "https://0177.000.000.001/", "https://2130706433/",
	} {
		bad := in
		bad.URL = raw
		reply := request(a, "POST", sourceImportEndpoint, bad)
		requireStatus(t, reply, 400)
		if strings.Contains(reply.Body.String(), "unsafe") {
			t.Fatal("server leaked submitted link")
		}
	}
	invalid := in
	invalid.Mode = "write"
	requireStatus(t, request(a, "POST", sourceImportEndpoint, invalid), 400)
	invalid.Type = "mcp"
	requireStatus(t, request(a, "POST", sourceImportEndpoint, invalid), 400)
	requireStatus(t, request(a, "POST", sourceImportEndpoint, map[string]any{"type": "link", "url": in.URL, "mode": "read",
		"workspace": in.Workspace, "workspaceRevision": in.WorkspaceRevision, "config": map[string]string{"command": "ignored"}}), 400)
	invalid = in
	invalid.WorkspaceRevision = nil
	requireStatus(t, request(a, "POST", sourceImportEndpoint, invalid), 409)
	invalid = in
	invalid.Workspace += "stale"
	requireStatus(t, request(a, "POST", sourceImportEndpoint, invalid), 409)
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", sourceImportEndpoint, in), 423)
	if _, err := a.writeLockState(false); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.settings.SandboxMode = "read-only"
	a.mu.Unlock()
	requireStatus(t, request(a, "POST", sourceImportEndpoint, in), 403)
	if len(a.sourceRegistry.Sources) != n {
		t.Fatal("invalid import modified registry")
	}
}

func TestSourceImportPP365(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, code, ticket := newID(), strings.Repeat("b", 64), strings.Repeat("c", 64)
	token := "v1." + strings.Repeat("A", 124)
	second := "v1." + strings.Repeat("F", 124)
	secondTicket, revision := strings.Repeat("e", 64), newID()
	prefetched := make(chan string, 2)
	awaitPrefetch := func(want string) {
		t.Helper()
		select {
		case got := <-prefetched:
			if got != want {
				t.Fatal("wrong grant used to prefetch browser reference")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("browser reference was not prefetched before opening")
		}
	}
	var handoffs atomic.Int32
	a := testApp(t)
	n := len(a.sourceRegistry.Sources)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == "GET" || r.Method == "HEAD") && r.URL.Path == "/v1/documents/"+doc+"/download" && r.URL.RawQuery == "" {
			auth := r.Header.Get("Authorization")
			if auth != "Bearer "+ticket && auth != "Bearer "+secondTicket {
				t.Error("missing download ticket")
				w.WriteHeader(401)
				return
			}
			servePP365Fixture(w, r, revision, []byte(`{"tasks":[]}`), true)
			if r.Method == "GET" {
				select {
				case prefetched <- auth:
				default:
					t.Error("duplicate browser reference prefetch")
				}
			}
			return
		}
		if r.Method != "POST" || r.URL.RawQuery != "" {
			t.Error("unexpected method or query")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/v1/shares/" + doc + "/handoff":
			if r.Header.Get("Authorization") != "Bearer "+code || handoffs.Add(1) != 1 {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access": token})
		case "/v1/shares/exchange":
			permission, session := "write", ticket
			switch r.Header.Get("Authorization") {
			case "Bearer " + token:
			case "Bearer " + second:
				permission, session = "read", secondTicket
			default:
				t.Error("wrong access grant")
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(pp365Session{Token: session, Document: doc, Permission: permission, Name: "test.pp", Expires: time.Now().Unix() + 900})
		default:
			t.Error("unexpected path")
			w.WriteHeader(404)
		}
	}))
	defer remote.Close()
	base := remote.URL + "/share/" + doc
	pin := fmt.Sprintf("&cert=%x", sha256.Sum256(remote.Certificate().Raw))
	in := importRequestFor(t, a, "pp365", base+"#handoff="+code+pin)
	result := request(a, "POST", sourceImportEndpoint, in)
	src := importedSource(t, result, false)
	if src.RW || !src.Config.PPWrite || src.Config.URL != base || src.Config.PPFile != "test.pp" || !a.vault.Has(sourceVaultID(src.ID)) {
		t.Fatal("permission, public metadata or vault mismatch")
	}
	awaitPrefetch("Bearer " + ticket)
	replay := request(a, "POST", sourceImportEndpoint, in)
	requireStatus(t, replay, 400)
	in.Mode = "write"
	in.URL = base + "#access=" + token + pin
	repeat := importedSource(t, request(a, "POST", sourceImportEndpoint, in), true)
	if repeat.RW || repeat.ID != src.ID {
		t.Fatal("reimport changed existing permissions")
	}
	in.URL = base + "#access=" + second + pin
	other := importedSource(t, request(a, "POST", sourceImportEndpoint, in), false)
	if other.ID == src.ID || other.RW || other.Config.PPWrite || len(a.sourceRegistry.Sources) != n+2 {
		t.Fatal("distinct grants were merged or readonly permission widened")
	}
	awaitPrefetch("Bearer " + secondTicket)
	registry, err := os.ReadFile(a.sourcesPath())
	if err != nil {
		t.Fatal(err)
	}
	visible := string(registry) + result.Body.String() + replay.Body.String() + request(a, "GET", "/api/sources", nil).Body.String()
	for _, secret := range []string{token, second, ticket, secondTicket, code, pin, "#access=", "#handoff="} {
		if strings.Contains(visible, secret) {
			t.Fatal("credential visible outside vault")
		}
	}
}

func TestSourceImportHandoffGuards(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	a := testApp(t)
	n := len(a.sourceRegistry.Sources)
	doc, code := newID(), strings.Repeat("a", 64)
	var hits atomic.Int32
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch hits.Add(1) {
		case 1:
			http.Redirect(w, r, "/forbidden", 307)
		case 2:
			json.NewEncoder(w).Encode(map[string]string{"access": "https://untrusted.example/#access=" + code})
		case 3:
			json.NewEncoder(w).Encode(map[string]string{"access": strings.Repeat("b", 64)})
		case 4:
			a.mu.Lock()
			a.wsRevision++
			a.mu.Unlock()
			json.NewEncoder(w).Encode(pp365Session{Token: strings.Repeat("e", 64), Document: doc, Name: "test.pp", Permission: "write", Expires: time.Now().Unix() + 900})
		case 5:
			a.mu.Lock()
			a.wsRevision++
			a.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]string{"access": strings.Repeat("b", 64)})
		default:
			t.Error("unexpected request")
		}
	}))
	defer remote.Close()
	base := remote.URL + "/share/" + doc + "#handoff=" + code
	pin := fmt.Sprintf("&cert=%x", sha256.Sum256(remote.Certificate().Raw))
	in := importRequestFor(t, a, "pp365", base+pin)
	for _, suffix := range []string{"x" + pin, pin + "&aide=0", pin + "&access=" + code, pin + "&handoff=" + code, pin + pin} {
		bad := in
		bad.URL = base + suffix
		requireStatus(t, request(a, "POST", sourceImportEndpoint, bad), 400)
	}
	if hits.Load() != 0 {
		t.Fatal("invalid fragment initiated request")
	}
	for i := int32(1); i <= 2; i++ {
		requireStatus(t, request(a, "POST", sourceImportEndpoint, in), 400)
		if hits.Load() != i {
			t.Fatal("redirect followed or invalid response accepted")
		}
	}
	requireStatus(t, request(a, "POST", sourceImportEndpoint, in), 409)
	in = importRequestFor(t, a, "pp365", base+pin)
	requireStatus(t, request(a, "POST", sourceImportEndpoint, in), 409)
	if hits.Load() != 5 || len(a.sourceRegistry.Sources) != n || len(a.pp365Clients) != 0 {
		t.Fatal("workspace changed while exchanging grant")
	}
}

func TestSourceImportBoundGrantAndRollback(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	a := testApp(t)
	seed, err := a.messageVaultSecret("message:device", VaultTypeMessageIdentity)
	if err != nil {
		t.Fatal(err)
	}
	zeroBytes(seed)
	doc := newID()
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/shares/"+doc+"/handoff" {
			json.NewEncoder(w).Encode(map[string]string{"access": strings.Repeat("a", 64)})
			return
		}
		var req struct{ Proof struct{ Signature []byte } }
		if r.URL.Path != "/v1/shares/exchange" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Proof.Signature) == 0 {
			t.Error("device requirement was not preserved")
			w.WriteHeader(403)
			return
		}
		json.NewEncoder(w).Encode(pp365Session{Token: strings.Repeat("e", 64), Document: doc, Name: "test.pp", Permission: "write", Expires: time.Now().Unix() + 900})
	}))
	defer remote.Close()
	in := importRequestFor(t, a, "pp365", fmt.Sprintf("%s/share/%s#handoff=%s&cert=%x&aide=1", remote.URL, doc, strings.Repeat("f", 64), sha256.Sum256(remote.Certificate().Raw)))
	in.Mode = "write"
	// Force the registry rename to fail after the encrypted credential is saved.
	before, entries := len(a.sourceRegistry.Sources), len(a.vault.List())
	if err := os.Rename(a.sourcesPath(), a.sourcesPath()+".before"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(a.sourcesPath(), 0700); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", sourceImportEndpoint, in), 500)
	if len(a.sourceRegistry.Sources) != before || len(a.vault.List()) != entries || len(a.pp365Clients) != 0 {
		t.Fatal("failed source save left credentials or registration behind")
	}
	if err := os.Remove(a.sourcesPath()); err != nil {
		t.Fatal(err)
	}
	in.URL = strings.Replace(in.URL, strings.Repeat("f", 64), strings.Repeat("d", 64), 1)
	src := importedSource(t, request(a, "POST", sourceImportEndpoint, in), false)
	if !src.RW || !src.Config.PPWrite {
		t.Fatal("verified write grant lost permission")
	}
}
