package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalMCPNamedConnectionsLifecycle(t *testing.T) {
	a := testApp(t)
	peer, host := "127.0.0.1:8932", "localhost:8098"
	admin := func(body string, status int) *httptest.ResponseRecorder {
		w := mcpTestRequest(a, "POST", localMCPAdminPath, peer, host, "http://"+host, a.token, body)
		requireStatus(t, w, status)
		return w
	}
	rpc := func(tok, sid, body string, status int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", localMCPPath, strings.NewReader(body))
		r.RemoteAddr = peer
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		if sid != "" {
			r.Header.Set("Mcp-Session-Id", sid)
		}
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, r)
		requireStatus(t, w, status)
		return w
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "report.txt"), []byte("private test data"), 0600); err != nil {
		t.Fatal(err)
	}
	admin(`{"action":"enable","consent":true}`, 200)
	admin(`{"action":"set_mode","mode":"read-write","consent":true}`, 200)
	const fields = `"action":"token","tools":["aide_read_workspace_file"],"readFiles":["report.txt"],"permanent":true,`
	admin("{"+fields+`"software":"Client","name":"Test"}`, 400)
	admin("{"+fields+`"software":"Client","consent":true}`, 400)
	admin("{"+fields+`"software":"Client","name":"Test","tags":["a","a"],"consent":true}`, 400)
	type reply struct {
		Token, ConnectionID string
		ExpiresAt           any
	}
	issue := func(name string) reply {
		w := admin("{"+fields+`"software":"Client","name":"`+name+`","tags":["qa"],"consent":true}`, 200)
		var out reply
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ExpiresAt != nil || len(out.Token) != 64 || out.ConnectionID == "" {
			t.Fatal("missing permanent grant")
		}
		return out
	}
	one, two := issue("First"), issue("Second")
	const init = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"Synthetic","version":"1.0"}}}`
	const read = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"aide_read_workspace_file","arguments":{"path":"report.txt","mode":"text"}}}`
	sid := rpc(one.Token, "", init, 200).Header().Get("Mcp-Session-Id")
	if sid == "" {
		t.Fatal("missing session")
	}
	rpc(two.Token, sid, read, 404)
	rpc(one.Token, sid, read, 200)
	rpc(two.Token, "", strings.Replace(init, "Synthetic", two.Token, 1), 200)
	persisted, err := os.ReadFile(a.localMCPConnectionsPath())
	if err != nil || strings.Contains(string(persisted), one.Token) || strings.Contains(string(persisted), two.Token) {
		t.Fatal("invalid credential storage")
	}
	admin(`{"action":"update_connection","connectionId":"`+one.ConnectionID+`","name":"Renamed","software":"Desk","tags":["work"]}`, 200)
	rpc(one.Token, sid, read, 200)
	a.Close()
	a, err = New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	rpc(one.Token, sid, read, 404)
	if !strings.Contains(rpc(one.Token, "", read, 200).Body.String(), "private test data") {
		t.Fatal("original file unavailable after restart")
	}
	admin(`{"action":"set_mode","mode":"read-only"}`, 200)
	rpc(one.Token, "", read, 401)
	admin(`{"action":"set_mode","mode":"read-write","consent":true}`, 200)
	rpc(one.Token, "", read, 200)
	admin(`{"action":"revoke_connection","connectionId":"`+one.ConnectionID+`"}`, 200)
	rpc(one.Token, "", read, 401)
	rpc(two.Token, "", read, 200)
	report := mcpTestRequest(a, "GET", localMCPAuditExportPath, peer, host, "", a.token, "")
	requireStatus(t, report, 200)
	text := report.Body.String()
	for _, s := range []string{one.Token, two.Token, "private test data", "tokenHash"} {
		if strings.Contains(text, s) {
			t.Fatal("secret in audit")
		}
	}
	for _, s := range []string{sid, "Renamed", "Synthetic", "permanent", "grantedTools", "resultBytes", "previousName", "scope_unavailable", "revoke_connection", one.ConnectionID, two.ConnectionID} {
		if !strings.Contains(text, s) {
			t.Fatalf("audit missing %s", s)
		}
	}
}
