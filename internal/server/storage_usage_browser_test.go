package server

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestStorageUsageBrowser(t *testing.T) {
	if os.Getenv("AIDE_STORAGE_USAGE_BROWSER") != "1" {
		t.Skip("opt-in browser regression")
	}
	app := testApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()
	script, err := filepath.Abs("../../scripts/browser-storage-snapshot.cjs")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("node", script)
	command.Env = append(os.Environ(), "AIDE_TEST_URL="+server.URL, "AIDE_TEST_TOKEN="+app.token)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("storage usage browser: %v\n%s", err, output)
	}
	t.Log(string(output))
}
