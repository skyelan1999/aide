package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalMCPPersistSettingsAndAuditWithoutGrant(t *testing.T) {
	a := testApp(t)
	peer, host := "127.0.0.1:8932", "localhost:8098"
	get := func(app *App, p, token string) *httptest.ResponseRecorder {
		return mcpTestRequest(app, "GET", p, peer, host, "", token, "")
	}
	admin := func(app *App, body string) *httptest.ResponseRecorder {
		return mcpTestRequest(app, "POST", localMCPAdminPath, peer, host, "http://"+host, app.token, body)
	}
	requireStatus(t, admin(a, `{"action":"enable","consent":true}`), 200)
	requireStatus(t, admin(a, `{"action":"set_mode","mode":"read-write","consent":true}`), 200)
	if err := os.WriteFile(filepath.Join(a.workPath, "report.txt"), []byte("never log this body"), 0600); err != nil {
		t.Fatal(err)
	}
	issue := admin(a, `{"action":"token","tools":["aide_read_workspace_file"],"readFiles":["report.txt"]}`)
	requireStatus(t, issue, 200)
	var grant struct{ Token string }
	if err := json.Unmarshal(issue.Body.Bytes(), &grant); err != nil || len(grant.Token) != 64 {
		t.Fatal("missing grant")
	}
	rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"aide_read_workspace_file","arguments":{"path":"report.txt","mode":"text"}}}`
	call := func(app *App) *httptest.ResponseRecorder {
		return mcpTestRequest(app, "POST", localMCPPath, peer, host, "", grant.Token, rpc)
	}
	requireStatus(t, call(a), 200)
	requireStatus(t, get(a, localMCPAuditPath, grant.Token), 401)
	path := a.localMCPSettingsPath()
	pref, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(pref), grant.Token) || strings.Contains(string(pref), "report.txt") {
		t.Fatal("incorrect preference persistence")
	}
	restarted := func(app *App) *App {
		app.Close()
		next, err := New(app.workPath, app.refPath, app.dataPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(next.Close)
		return next
	}
	b := restarted(a)
	status := get(b, localMCPAdminPath, b.token)
	requireStatus(t, status, 200)
	if !strings.Contains(status.Body.String(), `"enabled":true`) || !strings.Contains(status.Body.String(), `"mode":"read-write"`) || !strings.Contains(status.Body.String(), `"expiresAt":null`) {
		t.Fatal(status.Body.String())
	}
	requireStatus(t, call(b), 401)
	report := get(b, localMCPAuditPath, b.token)
	requireStatus(t, report, 200)
	var log struct {
		Events     []localMCPAuditEvent
		SaveFailed bool
	}
	if err := json.Unmarshal(report.Body.Bytes(), &log); err != nil || log.SaveFailed || len(log.Events) != 5 || log.Events[4].Action != "authenticate" || log.Events[4].Outcome != "rejected" {
		t.Fatal(report.Body.String())
	}
	row := log.Events[3]
	if row.Tool != localMCPReadTool || row.Operation != "text" || row.Outcome != "ok" || row.Path != "report.txt" || row.At.IsZero() || strings.Contains(report.Body.String(), grant.Token) || strings.Contains(report.Body.String(), "never log this body") {
		t.Fatal(report.Body.String())
	}
	requireStatus(t, admin(b, `{"action":"disable"}`), 200)
	c := restarted(b)
	status = get(c, localMCPAdminPath, c.token)
	if !strings.Contains(status.Body.String(), `"enabled":false`) || !strings.Contains(status.Body.String(), `"mode":"read-only"`) {
		t.Fatal(status.Body.String())
	}
	requireStatus(t, call(c), 404)
}
