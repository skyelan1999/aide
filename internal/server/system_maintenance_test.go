package server

import (
	"aide/internal/localmounts"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSystemMaintenanceRequiresHostAndSerializesRequests(t *testing.T) {
	a := testApp(t)
	path := "/api/system-maintenance"
	post := func(action string) *httptest.ResponseRecorder {
		return request(a, http.MethodPost, path, map[string]any{"action": action})
	}
	requireStatus(t, post("arbitrary-command"), http.StatusBadRequest)
	requireStatus(t, post("stop"), http.StatusConflict)
	if err := localmounts.Write(filepath.Join(a.localMountDir(), "host.json"), map[string]any{
		"updated": time.Now().Unix(), "maintenanceProtocol": 2, "sourceAvailable": true,
	}); err != nil {
		t.Fatal(err)
	}
	response := post("clean-cache")
	requireStatus(t, response, http.StatusAccepted)
	var accepted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("invalid receipt: %s", response.Body.String())
	}
	content, err := os.ReadFile(filepath.Join(a.localMountDir(), "maintenance-request.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored struct{ ID, Action string }
	if err := json.Unmarshal(content, &stored); err != nil || stored.ID != accepted.ID || stored.Action != "clean-cache" {
		t.Fatalf("invalid host request: %s", content)
	}
	requireStatus(t, post("stop"), http.StatusConflict)
	if err := localmounts.Write(filepath.Join(a.localMountDir(), "maintenance-response.json"), map[string]any{"id": accepted.ID, "state": "done"}); err != nil {
		t.Fatal(err)
	}
	if err := localmounts.Write(filepath.Join(a.localMountDir(), "maintenance-result.json"), map[string]any{
		"id": accepted.ID, "state": "confirming", "updated": time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, post("docker-clean"), http.StatusConflict)
	if err := localmounts.Write(filepath.Join(a.localMountDir(), "maintenance-result.json"), map[string]any{
		"id": accepted.ID, "state": "cancelled", "updated": time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, post("stop"), http.StatusAccepted)
	unauthenticated := httptest.NewRecorder()
	a.Handler().ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, path, nil))
	if unauthenticated.Code == http.StatusOK {
		t.Fatal("unauthenticated maintenance status")
	}
}

func TestSystemMaintenanceCleanAndVerifyCapabilities(t *testing.T) {
	a := testApp(t)
	dir := a.localMountDir()
	host := func(protocol int, source bool) {
		t.Helper()
		if err := localmounts.Write(filepath.Join(dir, "host.json"), map[string]any{
			"updated": time.Now().Unix(), "maintenanceProtocol": protocol, "sourceAvailable": source,
		}); err != nil {
			t.Fatal(err)
		}
	}
	post := func(action string) *httptest.ResponseRecorder {
		return request(a, http.MethodPost, "/api/system-maintenance", map[string]any{"action": action})
	}
	host(1, true)
	requireStatus(t, post("verify"), http.StatusConflict)
	host(2, false)
	requireStatus(t, post("clean"), http.StatusConflict)
	requireStatus(t, post("verify"), http.StatusAccepted)
	if err := os.Remove(filepath.Join(dir, "maintenance-request.json")); err != nil {
		t.Fatal(err)
	}
	host(2, true)
	requireStatus(t, post("clean"), http.StatusAccepted)
}

func TestSystemMaintenanceSourceUpdateRequiresGitCapability(t *testing.T) {
	a := testApp(t)
	dir := a.localMountDir()
	host := func(source, git bool) {
		t.Helper()
		if err := localmounts.Write(filepath.Join(dir, "host.json"), map[string]any{
			"updated": time.Now().Unix(), "maintenanceProtocol": 2,
			"sourceAvailable": source, "gitUpdateAvailable": git,
		}); err != nil {
			t.Fatal(err)
		}
	}
	post := func() *httptest.ResponseRecorder {
		return request(a, http.MethodPost, "/api/system-maintenance", map[string]any{"action": "source-update"})
	}
	for _, capability := range [][2]bool{{false, false}, {true, false}, {false, true}} {
		host(capability[0], capability[1])
		requireStatus(t, post(), http.StatusConflict)
	}
	host(true, true)
	requireStatus(t, post(), http.StatusAccepted)
}
