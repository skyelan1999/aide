package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSizedFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestScanStorageUsageGroupsDataAndSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	writeSizedFile(t, filepath.Join(root, "sessions", "active", "one.json"), 11)
	writeSizedFile(t, filepath.Join(root, "stats", "network.json"), 22)
	writeSizedFile(t, filepath.Join(root, "root.json"), 5)
	outside := filepath.Join(t.TempDir(), "outside.bin")
	writeSizedFile(t, outside, 999)
	if err := os.Symlink(outside, filepath.Join(root, "sessions", "link.bin")); err != nil {
		t.Fatal(err)
	}

	writeSizedFile(t, filepath.Join(root, ".aide-data", "storage", "duplicate.bin"), 1000)
	got, err := scanStorageUsage(context.Background(), root, true, ".aide-data")
	if err != nil {
		t.Fatal(err)
	}
	if got.LogicalBytes != 38 || got.Files != 3 {
		t.Fatalf("total = %+v", got)
	}
	if len(got.Children) != 3 {
		t.Fatalf("children = %+v", got.Children)
	}
	byID := map[string]StorageUsage{}
	for _, child := range got.Children {
		byID[child.ID] = child
	}
	if byID["stats"].LogicalBytes != 22 || byID["sessions"].LogicalBytes != 11 || byID["_root"].LogicalBytes != 5 {
		t.Fatalf("groups = %+v", byID)
	}
}

type storageTestResponse struct {
	Snapshot            *storageSnapshot
	Scan                storageScanProgress
	SnapshotUnavailable bool
	DataDirectory       string
}

func readStorageForTest(t *testing.T, a *App) storageTestResponse {
	t.Helper()
	response := request(a, "GET", "/api/storage-usage", nil)
	requireStatus(t, response, 200)
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("storage response must not enter browser or proxy cache")
	}
	var body storageTestResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.DataDirectory != a.dataPath || strings.Contains(response.Body.String(), a.workPath) {
		t.Fatalf("storage response path scope = %q", body.DataDirectory)
	}
	return body
}

func waitStorageForTest(t *testing.T, a *App) storageTestResponse {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		result := readStorageForTest(t, a)
		if result.Scan.State != "running" {
			return result
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("storage scan did not finish")
	return storageTestResponse{}
}

func requireStorageDataScope(t *testing.T, snapshot *storageSnapshot) {
	t.Helper()
	if snapshot == nil || snapshot.Workspace.LogicalBytes != 0 {
		t.Fatalf("unexpected storage scope: %+v", snapshot)
	}
	var bytes, files, sessionBytes int64
	for _, child := range snapshot.Data.Children {
		if child.ID == storageSnapshotsDir {
			t.Fatal("snapshot bookkeeping must be excluded from data usage")
		}
		bytes += child.LogicalBytes
		files += child.Files
		if child.ID == "sessions" {
			sessionBytes = child.LogicalBytes
		}
	}
	// New creates configuration, keys and caches in the data directory.
	// Their sizes may vary, so check the measured groups and the fixture.
	var activeBytes int64
	for _, child := range snapshot.ChatStorage.Children {
		if child.ID == "active" {
			activeBytes = child.LogicalBytes
		}
	}
	if activeBytes != 33 || sessionBytes != snapshot.ChatStorage.LogicalBytes || bytes != snapshot.Data.LogicalBytes || files != snapshot.Data.Files {
		t.Fatalf("inconsistent data groups: %+v", snapshot.Data)
	}
}

func TestStorageUsageStartIsAuthenticatedAndSameOrigin(t *testing.T) {
	a := testApp(t)
	for _, tc := range []struct {
		token, origin string
		status        int
	}{{"", "", 401}, {a.token, "https://untrusted.example", 403}} {
		r := httptest.NewRequest("POST", "/api/storage-usage", nil)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, r)
		requireStatus(t, w, tc.status)
	}
	if got := readStorageForTest(t, a); got.Scan.State != "idle" || got.Snapshot != nil {
		t.Fatalf("unauthorized request initiated scan: %+v", got)
	}
}

func TestStorageUsageHandlerSnapshotsPersistAndReadNeverScans(t *testing.T) {
	a := testApp(t)
	writeSizedFile(t, filepath.Join(a.dataPath, "sessions", "active", "usage-fixture.json"), 33)
	fixture := filepath.Join(a.workPath, "workspace-usage-fixture.bin")
	writeSizedFile(t, fixture, 44)
	empty := readStorageForTest(t, a)
	if empty.Snapshot != nil || empty.Scan.State != "idle" {
		t.Fatalf("GET should not initiate a scan: %+v", empty)
	}
	requireStatus(t, request(a, "POST", "/api/storage-usage", nil), 202)
	actual := waitStorageForTest(t, a).Snapshot
	if actual == nil || actual.Version != 3 || actual.Measurement != "logical-file-bytes" ||
		len(actual.Disks) != 1 || actual.WorkspaceAudit["included"] != false {
		t.Fatalf("storage snapshot = %+v", actual)
	}
	requireStorageDataScope(t, actual)
	writeSizedFile(t, filepath.Join(a.dataPath, storageSnapshotsDir, "ignored-fixture.bin"), 4096)
	writeSizedFile(t, fixture, 80)
	// Drop runtime state to exercise the persisted result, as after a restart.
	a.storageScan = storageScanManager{}
	cached := readStorageForTest(t, a).Snapshot
	if cached == nil || !cached.GeneratedAt.Equal(actual.GeneratedAt) || cached.Workspace.LogicalBytes != 0 {
		t.Fatalf("GET did not reuse the last completed snapshot: %+v", cached)
	}
	requireStatus(t, request(a, "POST", "/api/storage-usage", nil), 202)
	fresh := waitStorageForTest(t, a).Snapshot
	if fresh == nil || fresh.Workspace.LogicalBytes != 0 || !fresh.GeneratedAt.After(actual.GeneratedAt) {
		t.Fatalf("explicit rescan did not replace snapshot: %+v", fresh)
	}
	requireStorageDataScope(t, fresh)
}

func TestStorageUsageProgressAndFailureKeepSnapshot(t *testing.T) {
	a := testApp(t)
	requireStatus(t, request(a, "POST", "/api/storage-usage", nil), 202)
	previous := waitStorageForTest(t, a).Snapshot
	if previous == nil {
		t.Fatal("initial scan did not produce snapshot")
	}
	scope := a.storageScanScope()
	a.storageScan.mu.Lock()
	a.storageScan.key, a.storageScan.active = scope.key, true
	a.storageScan.progress = storageScanProgress{State: "running", Phase: "worktrees", Files: 321, LogicalBytes: 9812}
	a.storageScan.mu.Unlock()
	requireStatus(t, request(a, "POST", "/api/storage-usage", nil), 202)
	running := readStorageForTest(t, a)
	if running.Snapshot == nil || !running.Snapshot.GeneratedAt.Equal(previous.GeneratedAt) ||
		running.Scan.State != "running" || running.Scan.Phase != "worktrees" || running.Scan.Files != 321 {
		t.Fatalf("scan progress replaced or hid snapshot: %+v", running)
	}
	// A data root that disappears during scan must retain the prior snapshot.
	scope.dataPath = filepath.Join(scope.dataPath, "missing-root")
	a.storageScan.scan(context.Background(), scope)
	failed := readStorageForTest(t, a)
	if failed.Snapshot == nil || !failed.Snapshot.GeneratedAt.Equal(previous.GeneratedAt) || failed.Scan.State != "failed" {
		t.Fatalf("failed rescan overwrote or hid snapshot: %+v", failed)
	}
}

func TestStorageUsageHandlerExcludesWorkspaceAndScopesDeviceData(t *testing.T) {
	a := testApp(t)
	writeSizedFile(t, filepath.Join(a.dataPath, "sessions", "active", "usage-fixture.json"), 33)
	writeSizedFile(t, filepath.Join(a.workPath, "local-file-that-is-not-the-ssh-workspace.bin"), 4096)
	requireStatus(t, request(a, "POST", "/api/storage-usage", nil), 202)
	local := waitStorageForTest(t, a).Snapshot
	requireStorageDataScope(t, local)
	a.mu.Lock()
	a.wsConfig.Workspace.Mode = "ssh"
	a.wsConfig.Workspace.Host = "example.test"
	a.wsConfig.Workspace.Username = "one"
	a.mu.Unlock()
	if got := readStorageForTest(t, a); got.Snapshot == nil || !got.Snapshot.GeneratedAt.Equal(local.GeneratedAt) || got.Scan.State != "idle" {
		t.Fatalf("device data snapshot changed with workspace mode: %+v", got)
	}
	requireStatus(t, request(a, "POST", "/api/storage-usage", nil), 202)
	body := waitStorageForTest(t, a).Snapshot
	if body == nil || body.Workspace.Files != 0 {
		t.Fatalf("workspace was counted or no device snapshot: %+v", body)
	}
	requireStorageDataScope(t, body)
	if body.WorkspaceAudit["included"] != false || body.WorkspaceAudit["reason"] != "not-included" {
		t.Fatalf("workspace audit = %+v", body.WorkspaceAudit)
	}
	if len(body.Disks) != 1 || body.Disks[0].ID != "aide-data" {
		t.Fatalf("SSH capacities = %+v / %+v", body.Disks, body.Capacity)
	}
	a.mu.Lock()
	a.wsConfig.Workspace.Username = "two"
	a.mu.Unlock()
	if got := readStorageForTest(t, a); got.Snapshot == nil || !got.Snapshot.GeneratedAt.Equal(body.GeneratedAt) {
		t.Fatalf("device snapshot changed with SSH account metadata: %+v", got)
	}
}
