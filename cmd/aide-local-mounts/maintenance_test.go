package main

import (
	"aide/internal/localmounts"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestMaintenanceRejectsUnknownAndExpiredRequests(t *testing.T) {
	dir := t.TempDir()
	for _, req := range []request{
		{ID: "not-an-id", Action: "stop", Created: time.Now().Unix()},
		{ID: "0123456789abcdef0123456789abcdef", Action: "unknown", Created: time.Now().Unix()},
		{ID: "0123456789abcdef0123456789abcdef", Action: "stop", Created: time.Now().Add(-5 * time.Minute).Unix()},
	} {
		if err := localmounts.Write(filepath.Join(dir, "maintenance-request.json"), req); err != nil {
			t.Fatal(err)
		}
		dispatchMaintenance("/unused", "unused", dir)
		if _, err := os.Stat(filepath.Join(dir, "maintenance-response.json")); !os.IsNotExist(err) {
			t.Fatalf("dispatched invalid request: %#v", req)
		}
	}
	for _, action := range []string{"stop", "docker-clean", "clean-cache", "clean"} {
		if message, ok := maintenanceMessage(action); !ok || message == "" {
			t.Fatalf("missing confirmation for %q", action)
		}
	}
	if message, ok := maintenanceMessage("verify"); !ok || message != "" {
		t.Fatal("verification should be available without confirmation")
	}
}

func TestMaintenanceVerifyReportsOnlyKnownChecks(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("Python is required for the POSIX launcher fixture")
	}
	root := t.TempDir()
	scripts := filepath.Join(root, "scripts")
	if err := os.MkdirAll(scripts, 0700); err != nil {
		t.Fatal(err)
	}
	// The fake launcher can only print a report and fail. Verification must not
	// ask for confirmation or attempt to stop the desktop.
	script := `import sys
assert sys.argv[1:] == ["verify"]
print('{"checks":{"docker":"pass","runtime":"unhealthy","unknown":"pass"}}')
sys.exit(1)
`
	if err := os.WriteFile(filepath.Join(scripts, "launcher.py"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	const id = "0123456789abcdef0123456789abcdef"
	runMaintenance(root, "unused", id, "verify")
	dir := filepath.Join(root, ".aide-data/storage/data/local-mounts")
	raw, err := os.ReadFile(filepath.Join(dir, "maintenance-result.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Action, State string
		Checks        map[string]string
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.Action != "verify" || result.State != "error" || len(result.Checks) != 2 ||
		result.Checks["docker"] != "pass" || result.Checks["runtime"] != "fail" {
		t.Fatalf("unexpected result: %s", raw)
	}
}

func TestMaintenanceCleanRequiresSourceBeforeConfirmation(t *testing.T) {
	root := t.TempDir()
	if maintenanceSourceAvailable(root) {
		t.Fatal("empty root must not be a source installation")
	}
	const id = "0123456789abcdef0123456789abcdef"
	runMaintenance(root, "unused", id, "clean")
	raw, err := os.ReadFile(filepath.Join(root, ".aide-data/storage/data/local-mounts/maintenance-result.json"))
	if err != nil || !bytes.Contains(raw, []byte(`"state": "error"`)) {
		t.Fatalf("source-only clean was not rejected: %s, %v", raw, err)
	}
	for _, name := range []string{"go.mod", "Dockerfile"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !maintenanceSourceAvailable(root) {
		t.Fatal("source package not detected")
	}
}
