package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeProjectPermissionFixture(t *testing.T, a *App) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(a.workPath, ".aide"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"version":1,"rules":[{"id":"project-allow","decision":"allow","tool":"read_file","paths":["public/**"]},{"id":"project-deny","decision":"deny","tool":"read_file","paths":["private/**"]},{"id":"project-ask","decision":"ask","tool":"run_shell","commands":["git status"]}]}`
	if err := os.WriteFile(filepath.Join(a.workPath, ".aide", "permissions.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func projectRuleIDs(rules []DeclarativeRule) string {
	ids := make([]string, 0, len(rules))
	for _, rule := range rules {
		ids = append(ids, rule.ID+":"+rule.Decision)
	}
	return strings.Join(ids, ",")
}

func TestWorkspaceTrustGatesOnlyProjectAllow(t *testing.T) {
	a := testApp(t)
	writeProjectPermissionFixture(t, a)

	rules, err := a.projectDeclarativeRulesLocked()
	if err != nil {
		t.Fatal(err)
	}
	if got := projectRuleIDs(rules); got != "project-deny:deny,project-ask:ask" {
		t.Fatalf("untrusted project granted an allowance: %s", got)
	}

	request := httptest.NewRequest(http.MethodPut, "/api/workspace/trust", strings.NewReader(`{"trusted":true}`))
	response := httptest.NewRecorder()
	a.workspaceTrustAPI(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("trust failed: %d %s", response.Code, response.Body.String())
	}
	rules, err = a.projectDeclarativeRulesLocked()
	if err != nil {
		t.Fatal(err)
	}
	if got := projectRuleIDs(rules); got != "project-allow:allow,project-deny:deny,project-ask:ask" {
		t.Fatalf("trusted rules not restored: %s", got)
	}

	response = httptest.NewRecorder()
	a.workspaceTrustAPI(response, httptest.NewRequest(http.MethodPut, "/api/workspace/trust", strings.NewReader(`{"trusted":false}`)))
	if response.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", response.Code, response.Body.String())
	}
	rules, err = a.projectDeclarativeRulesLocked()
	if err != nil || projectRuleIDs(rules) != "project-deny:deny,project-ask:ask" {
		t.Fatalf("revoke did not fail closed: rules=%s err=%v", projectRuleIDs(rules), err)
	}
}

func TestWorkspaceTrustPersistsAndChangesWithRemoteIdentity(t *testing.T) {
	a := testApp(t)
	identity := workspaceTrustIdentity(a.wsConfig)
	if _, err := a.workspaceTrust.set(identity, true); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newWorkspaceTrustStore(a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	a.workspaceTrust = reloaded
	if !a.currentWorkspaceTrusted() {
		t.Fatal("trust did not survive store reload")
	}

	other := a.wsConfig
	other.Workspace.Mode = "ssh"
	other.Workspace.Host = "example.internal"
	other.Workspace.Path = "/srv/project"
	other.Workspace.Username = "builder"
	other.Workspace.Port = 22
	if a.workspaceTrusted(other) {
		t.Fatal("local trust leaked to an SSH identity")
	}
	changedAccount := other
	changedAccount.Workspace.Username = "root"
	if workspaceTrustIdentity(other) == workspaceTrustIdentity(changedAccount) {
		t.Fatal("remote account was not part of trust identity")
	}
}

func TestWorkspaceTrustStoreRejectsInvalidState(t *testing.T) {
	data := t.TempDir()
	if err := os.MkdirAll(ConfigDir(data), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ConfigDir(data), "workspace-trust.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"entries":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newWorkspaceTrustStore(data); err == nil {
		t.Fatal("malformed trust state was accepted")
	}
	if err := os.WriteFile(path, []byte(`{"version":99,"entries":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newWorkspaceTrustStore(data); err == nil {
		t.Fatal("unknown trust schema was accepted")
	}
}

func TestWorkspaceTrustAPIReportsStableIdentity(t *testing.T) {
	a := testApp(t)
	response := httptest.NewRecorder()
	a.workspaceTrustAPI(response, httptest.NewRequest(http.MethodGet, "/api/workspace/trust", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET trust: %d %s", response.Code, response.Body.String())
	}
	var body struct {
		Trusted  bool   `json:"trusted"`
		Identity string `json:"identity"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Trusted || body.Identity != workspaceTrustIdentity(a.wsConfig) {
		t.Fatalf("unexpected trust state: %+v", body)
	}
}
