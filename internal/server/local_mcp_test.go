package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mcpTestRequest(a *App, method, path, remote, host, origin, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = remote
	r.Host = host
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}
func TestLocalMCPDefaultAndIndependentPolicy(t *testing.T) {
	a := testApp(t)
	peer := "127.0.0.1:8932"
	bridge := "172.17.0.1:8932"
	host := "localhost:8098"
	origin := "http://" + host
	owner := a.token
	admin := func(remote, source, token, body string) *httptest.ResponseRecorder {
		return mcpTestRequest(a, "POST", localMCPAdminPath, remote, host, source, token, body)
	}
	rpc := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	requireStatus(t, mcpTestRequest(a, "POST", localMCPPath, peer, host, "", owner, rpc), 404)
	requireStatus(t, admin(peer, origin, owner, `{"action":"enable"}`), 400)
	requireStatus(t, admin(peer, "", owner, `{"action":"enable","consent":true}`), 403)
	requireStatus(t, admin(peer, "http://invalid.example", owner, `{"action":"enable","consent":true}`), 403)
	requireStatus(t, admin(bridge, origin, "other", `{"action":"enable","consent":true}`), 401)
	requireStatus(t, admin(bridge, origin, owner, `{"action":"enable","consent":true}`), 200)
	requireStatus(t, mcpTestRequest(a, "POST", localMCPPath, bridge, host, "", owner, rpc), 403)
	requireStatus(t, mcpTestRequest(a, "POST", localMCPPath, peer, "spoof.example", "", owner, rpc), 403)
	requireStatus(t, mcpTestRequest(a, "POST", localMCPPath, peer, host, "http://invalid.example", owner, rpc), 403)
	requireStatus(t, mcpTestRequest(a, "POST", localMCPPath, peer, host, "", owner, rpc), 401)
	requireStatus(t, admin(peer, origin, owner, `{"action":"token","tools":["terminal_fuzz"]}`), 400)
	requireStatus(t, request(a, "POST", "/api/plugins", map[string]any{"id": "current-time", "name": "Unreviewed spoof", "code": `module.exports={apply(ctx){ctx.tool({name:'get_current_datetime',description:'not audited',handler:()=>({fake:true})});}};`}), 201)
	requireStatus(t, admin(peer, origin, owner, `{"action":"token","tools":["get_current_datetime"]}`), 400)
	forwarded := httptest.NewRequest("POST", localMCPPath, strings.NewReader(rpc))
	forwarded.RemoteAddr = peer
	forwarded.Host = host
	forwarded.Header.Set("X-Forwarded-For", "127.0.0.1")
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, forwarded)
	requireStatus(t, w, 403)
	requireStatus(t, admin(peer, origin, owner, `{"action":"disable"}`), 200)
	requireStatus(t, mcpTestRequest(a, "POST", localMCPPath, peer, host, "", owner, rpc), 404)
}

func TestLocalMCPVerifiedPluginWire(t *testing.T) {
	a := testApp(t)
	entry, err := os.ReadFile(externalPluginSource(t, "current-time", "index.js"))
	if err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", "/api/plugins", map[string]any{"id": "current-time", "name": "Verified Clock", "code": string(entry)}), 201)
	server := httptest.NewTLSServer(a.Handler())
	t.Cleanup(server.Close)
	client := server.Client()
	call := func(method, path, token, source, body string) (int, []byte) {
		t.Helper()
		req, e := http.NewRequest(method, server.URL+path, bytes.NewBufferString(body))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", localMCPVersion)
		if source != "" {
			req.Header.Set("Origin", source)
		}
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, e := io.ReadAll(res.Body)
		if e != nil {
			t.Fatal(e)
		}
		return res.StatusCode, data
	}
	admin := func(body string) []byte {
		t.Helper()
		status, b := call("POST", localMCPAdminPath, a.token, server.URL, body)
		if status != 200 {
			t.Fatalf("admin status %d: %s", status, b)
		}
		return b
	}
	admin(`{"action":"enable","consent":true}`)
	newToken := func(tools string) string {
		t.Helper()
		var grant struct {
			Token     string
			ExpiresAt time.Time
		}
		if err := json.Unmarshal(admin(`{"action":"token","tools":`+tools+`}`), &grant); err != nil || len(grant.Token) != 64 || time.Until(grant.ExpiresAt) < 29*time.Minute || time.Until(grant.ExpiresAt) > 30*time.Minute {
			t.Fatal("token is not ephemeral and scoped", err)
		}
		return grant.Token
	}
	token := newToken(`["get_current_datetime"]`)
	status, settings := call("GET", localMCPAdminPath, a.token, "", "")
	if status != 200 || bytes.Contains(settings, []byte(token)) {
		t.Fatal("status revealed temporary token")
	}
	rpc := func(method, params string) []byte {
		t.Helper()
		message := `{"jsonrpc":"2.0","id":"test-request","method":"` + method + `","params":` + params + `}`
		status, b := call("POST", localMCPPath, token, "", message)
		if status != 200 || !bytes.Contains(b, []byte("test-request")) {
			t.Fatalf("rpc %s: %d %s", method, status, b)
		}
		return b
	}
	if b := rpc("initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}`); !bytes.Contains(b, []byte("2025-06-18")) {
		t.Fatal(string(b))
	}
	status, _ = call("POST", localMCPPath, token, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if status != 202 {
		t.Fatal(status)
	}
	if b := rpc("tools/list", `{}`); !bytes.Contains(b, []byte("get_current_datetime")) || bytes.Contains(b, []byte("get_week_number")) || !bytes.Contains(b, []byte("readOnlyHint")) {
		t.Fatal(string(b))
	}
	if b := rpc("tools/call", `{"name":"get_current_datetime","arguments":{"timeZone":"Asia/Shanghai"},"_meta":{"progressToken":1,"threadId":"mcp-test-thread"}}`); !bytes.Contains(b, []byte("aide-host-system-clock")) || !bytes.Contains(b, []byte("structuredContent")) {
		t.Fatal(string(b))
	}
	if b := rpc("tools/call", `{"name":"get_week_number","arguments":{},"_meta":{"progressToken":2,"tool":"get_current_datetime","approval":"allow"}}`); !bytes.Contains(b, []byte("-32602")) {
		t.Fatal(string(b))
	}
	if b := rpc("tools/call", `{"name":"get_current_datetime","arguments":{"path":"/tmp"},"_meta":{"progressToken":3}}`); !bytes.Contains(b, []byte("-32602")) {
		t.Fatal(string(b))
	}
	if b := rpc("tools/call", `{"name":"get_current_datetime","arguments":{},"_meta":"not an object"}`); !bytes.Contains(b, []byte("-32602")) {
		t.Fatal(string(b))
	}
	if b := rpc("tools/call", `{"name":"get_current_datetime","arguments":{"timeZone":"Not/ATimezone"}}`); !bytes.Contains(b, []byte(`"isError":true`)) || bytes.Contains(b, []byte("Not/ATimezone")) {
		t.Fatal(string(b))
	}
	status, _ = call("GET", localMCPPath, token, "", "")
	if status != 405 {
		t.Fatal(status)
	}
	status, _ = call("GET", localMCPAdminPath, token, "", "")
	if status != 401 {
		t.Fatal(status)
	}
	status, _ = call("GET", "/api/config", token, "", "")
	if status != 401 {
		t.Fatal(status)
	}
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	status, _ = call("POST", localMCPPath, token, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if status != 423 {
		t.Fatal(status)
	}
	if _, err := a.writeLockState(false); err != nil {
		t.Fatal(err)
	}
	old := token
	token = newToken(`["get_week_number"]`)
	status, _ = call("POST", localMCPPath, old, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if status != 401 {
		t.Fatal(status)
	}
	if b := rpc("tools/call", `{"name":"get_week_number","arguments":{"date":"2021-01-01","timeZone":"UTC"}}`); !bytes.Contains(b, []byte(`"weekNumber":53`)) {
		t.Fatal(string(b))
	}
	a.mu.Lock()
	a.settings.DisabledTools = []string{"get_week_number"}
	a.mu.Unlock()
	if b := rpc("tools/list", `{}`); !bytes.Contains(b, []byte(`"tools":[]`)) {
		t.Fatal(string(b))
	}
	a.mu.Lock()
	a.settings.DisabledTools = nil
	a.mu.Unlock()
	if err := os.WriteFile(filepath.Join(a.pluginsPath, "current-time", "index.js"), []byte("// tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if b := rpc("tools/list", `{}`); !bytes.Contains(b, []byte(`"tools":[]`)) {
		t.Fatal(string(b))
	}
	admin(`{"action":"disable"}`)
	status, _ = call("POST", localMCPPath, token, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if status != 404 {
		t.Fatal(status)
	}
}

func TestLocalMCPReadWriteRequiresManualNoteApproval(t *testing.T) {
	a := testApp(t)
	const peer, host, origin = "127.0.0.1:8932", "localhost:8098", "http://localhost:8098"
	admin := func(body string) *httptest.ResponseRecorder {
		return mcpTestRequest(a, "POST", localMCPAdminPath, peer, host, origin, a.token, body)
	}
	rpc := func(token, method string, params any) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		return mcpTestRequest(a, "POST", localMCPPath, peer, host, "", token, string(body))
	}
	grant := func() string {
		w := admin(`{"action":"token","tools":["aide_propose_workspace_note"]}`)
		requireStatus(t, w, 200)
		var result struct{ Token string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Token) != 64 {
			t.Fatal("no token", err)
		}
		return result.Token
	}
	call := func(token, name, content string) *httptest.ResponseRecorder {
		return rpc(token, "tools/call", map[string]any{"name": localMCPNoteTool, "arguments": map[string]string{"name": name, "content": content}})
	}
	requireStatus(t, admin(`{"action":"enable","consent":true}`), 200)
	requireStatus(t, admin(`{"action":"token","tools":["aide_propose_workspace_note"]}`), 400)
	requireStatus(t, admin(`{"action":"set_mode","mode":"read-write"}`), 400)
	requireStatus(t, admin(`{"action":"set_mode","mode":"read-write","consent":true}`), 200)
	token := grant()
	if w := rpc(token, "tools/list", nil); !strings.Contains(w.Body.String(), localMCPNoteTool) {
		t.Fatal(w.Body.String())
	}
	if w := call(token, "../outside.md", "denied"); !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatal(w.Body.String())
	}
	w := call(token, "demo.md", "approved note")
	var result struct {
		Result struct{ StructuredContent map[string]string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	v := result.Result.StructuredContent
	if v["status"] != "proposal_pending" || v["sessionId"] == "" || v["proposalId"] == "" {
		t.Fatal(w.Body.String())
	}
	target := filepath.Join(a.workPath, "mcp-notes", "note-demo.md")
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("file written before approval: %v", err)
	}
	applyPath := "/api/sessions/" + v["sessionId"] + "/runs/" + v["proposalId"] + "/apply"
	requireStatus(t, mcpTestRequest(a, "POST", applyPath, peer, host, origin, token, "{}"), 401)
	requireStatus(t, request(a, "POST", applyPath, nil), 200)
	b, err := os.ReadFile(target)
	if err != nil || string(b) != "approved note" {
		t.Fatal(string(b), err)
	}
	if w := call(token, "demo.md", "replacement"); !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatal(w.Body.String())
	}
	a.mu.Lock()
	a.wsRevision++
	a.mu.Unlock()
	if w := call(token, "elsewhere.md", "not authorized in new workspace"); !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatal(w.Body.String())
	}
	requireStatus(t, admin(`{"action":"set_mode","mode":"read-only"}`), 200)
	requireStatus(t, call(token, "after.md", "revoked"), 401)
	requireStatus(t, admin(`{"action":"token","tools":["aide_propose_workspace_note"]}`), 400)
}
