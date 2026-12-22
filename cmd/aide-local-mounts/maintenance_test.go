package main

import (
	"aide/internal/localmounts"
	"os"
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
	for _, action := range []string{"stop", "docker-clean", "clean-cache"} {
		if message, ok := maintenanceMessage(action); !ok || message == "" {
			t.Fatalf("missing confirmation for %q", action)
		}
	}
}
