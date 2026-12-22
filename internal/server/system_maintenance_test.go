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
		"updated": time.Now().Unix(), "maintenanceProtocol": 1,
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
