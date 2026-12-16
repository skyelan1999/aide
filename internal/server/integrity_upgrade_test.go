//go:build linux

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func integrityUpgradeFixture(t *testing.T) (string, string, string, []byte, *integrityUpgrade) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("image checksum fixtures require root-owned build files (run isolated Docker test)")
	}
	data := t.TempDir()
	if err := EnsureDirs(data); err != nil {
		t.Fatal(err)
	}
	digest, err := currentBinarySHA256()
	if err != nil {
		t.Fatal(err)
	}
	old := baselineManifest{Version: "0.1.0", Commit: strings.Repeat("1", 40), BinarySHA256: strings.Repeat("0", 64), BuiltAt: "old"}
	if err := atomicJSON(baselinePath(data), old); err != nil {
		t.Fatal(err)
	}
	previous, _ := os.ReadFile(baselinePath(data))
	checksum := filepath.Join(t.TempDir(), "aide.sha256")
	if err := os.WriteFile(checksum, []byte(digest+"  /usr/local/bin/aide\n"), 0444); err != nil {
		t.Fatal(err)
	}
	u := prepareIntegrityUpgrade(data, checksum, "0.2.0", strings.Repeat("2", 40), "release", digest, VerifyIntegrity(data))
	if u == nil {
		t.Fatal("verified changed build must prepare a candidate")
	}
	return data, checksum, digest, previous, u
}

// A health probe must return while verification is blocked on disk work.
// Only the subsequent probe should report the freshly verified baseline.
func checkUpgradeHealth(t *testing.T, a *App) {
	t.Helper()
	h := a.Handler()
	probe := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
		return w
	}
	a.integrityWorkMu.Lock()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- probe() }()
	select {
	case first := <-done:
		a.integrityWorkMu.Unlock()
		a.bgWg.Wait()
		if first.Code != 200 || !strings.Contains(first.Body.String(), `"integrity":"degraded"`) {
			t.Fatalf("unexpected initial health: %d %s", first.Code, first.Body.String())
		}
	case <-time.After(3 * time.Second):
		a.integrityWorkMu.Unlock()
		t.Fatal("health probe blocked waiting for background verification")
	}
	w := probe()
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"integrity":"ok"`) {
		t.Fatalf("health after upgrade: %d %s", w.Code, w.Body.String())
	}
}

func TestIntegrityUpgradeReadinessAndDataPreservation(t *testing.T) {
	data, _, _, previous, u := integrityUpgradeFixture(t)
	sentinel := filepath.Join(data, "sessions", "existing-user-data")
	want := []byte("existing project, settings and session bytes")
	if err := os.WriteFile(sentinel, want, 0600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(baselinePath(data))
	if !bytes.Equal(before, previous) {
		t.Fatal("preparation modified baseline before readiness")
	}
	a := &App{dataPath: data, integrityRep: VerifyIntegrity(data), integrityUpgrade: u}
	checkUpgradeHealth(t, a)
	var next baselineManifest
	b, _ := os.ReadFile(baselinePath(data))
	json.Unmarshal(b, &next)
	if next.Version != "0.2.0" || next.BuiltAt == "old" {
		t.Fatalf("baseline not updated: %+v", next)
	}
	backups, _ := filepath.Glob(filepath.Join(IntegrityDir(data), "baseline-before-*.json"))
	if len(backups) != 1 {
		t.Fatalf("backups: %v", backups)
	}
	backup, _ := os.ReadFile(backups[0])
	actual, _ := os.ReadFile(sentinel)
	if !bytes.Equal(backup, previous) || !bytes.Equal(actual, want) {
		t.Fatal("backup or user data changed")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.confirmImageIntegrityUpgrade() }()
	}
	wg.Wait()
	after, _ := os.ReadFile(baselinePath(data))
	if !bytes.Equal(b, after) {
		t.Fatal("repeated readiness rewrote baseline")
	}
}

func TestIntegrityUpgradeRejectsUnverifiedTransitions(t *testing.T) {
	for _, kind := range []string{"same-identity", "wrong-digest", "missing-checksum", "writable-checksum", "symlink-checksum", "runtime-owned-checksum", "unknown-build", "corrupt-data", "startup-errors", "malformed-baseline", "legacy-dirty", "short-source-hash", "dirty-release", "unknown-mode"} {
		t.Run(kind, func(t *testing.T) {
			data, checksum, digest, _, _ := integrityUpgradeFixture(t)
			version, commit := "0.2.0", strings.Repeat("2", 40)
			runtimeMode := "release"
			rep := VerifyIntegrity(data)
			switch kind {
			case "same-identity":
				version, commit = "0.1.0", strings.Repeat("1", 40)
			case "wrong-digest":
				digest = strings.Repeat("f", 64)
			case "missing-checksum":
				os.Remove(checksum)
			case "writable-checksum":
				os.Chmod(checksum, 0666)
			case "symlink-checksum":
				p := checksum + ".link"
				os.Symlink(checksum, p)
				checksum = p
			case "runtime-owned-checksum":
				os.Chown(checksum, 1000, 1000)
			case "legacy-dirty":
				runtimeMode, commit = "source", commit+"-dirty"
			case "short-source-hash":
				runtimeMode, commit = "source", commit+"-dirty."+strings.Repeat("a", 63)
			case "dirty-release":
				commit += "-dirty." + strings.Repeat("a", 64)
			case "unknown-mode":
				runtimeMode, commit = "", commit+"-dirty."+strings.Repeat("a", 64)
			case "unknown-build":
				commit = "unknown"
			case "corrupt-data":
				os.WriteFile(SettingsPath(data), []byte("{bad"), 0600)
				rep = VerifyIntegrity(data)
			case "startup-errors":
				rep.Errors = []string{"failed initialization"}
			case "malformed-baseline":
				os.WriteFile(baselinePath(data), []byte("{bad"), 0600)
			}
			before, _ := os.ReadFile(baselinePath(data))
			if prepareIntegrityUpgrade(data, checksum, version, commit, runtimeMode, digest, rep) != nil {
				t.Fatal("unverified change was accepted")
			}
			after, _ := os.ReadFile(baselinePath(data))
			if !bytes.Equal(before, after) {
				t.Fatal("rejected transition changed baseline")
			}
		})
	}
}

func TestIntegrityUpgradeRechecksAndPreservesOnFailure(t *testing.T) {
	for _, kind := range []string{"baseline-changed", "checksum-changed", "data-corrupted", "backup-conflict"} {
		t.Run(kind, func(t *testing.T) {
			data, checksum, _, previous, u := integrityUpgradeFixture(t)
			switch kind {
			case "baseline-changed":
				os.WriteFile(baselinePath(data), append(previous, ' '), 0600)
			case "checksum-changed":
				os.Chmod(checksum, 0644)
				os.WriteFile(checksum, []byte(strings.Repeat("f", 64)+"  /usr/local/bin/aide"), 0444)
			case "data-corrupted":
				os.WriteFile(SettingsPath(data), []byte("{bad"), 0600)
			case "backup-conflict":
				sum := sha256.Sum256(previous)
				os.WriteFile(filepath.Join(IntegrityDir(data), "baseline-before-"+hex.EncodeToString(sum[:])+".json"), []byte("conflict"), 0600)
			}
			before, _ := os.ReadFile(baselinePath(data))
			if u.commit(data) == nil {
				t.Fatal("expected refusal")
			}
			after, _ := os.ReadFile(baselinePath(data))
			if !bytes.Equal(before, after) {
				t.Fatal("failed update replaced old baseline")
			}
		})
	}
}

func TestIntegrityUpgradeRollbackAndSubsequentTampering(t *testing.T) {
	data, checksum, digest, _, u := integrityUpgradeFixture(t)
	// A verified older build is allowed to restore its own baseline on rollback.
	old := u.next
	old.Version = "0.3.0"
	old.BinarySHA256 = strings.Repeat("3", 64)
	atomicJSON(baselinePath(data), old)
	u = prepareIntegrityUpgrade(data, checksum, "0.2.0", strings.Repeat("2", 40), "release", digest, VerifyIntegrity(data))
	if u == nil {
		t.Fatal("verified rollback rejected")
	}
	if err := u.commit(data); err != nil {
		t.Fatal(err)
	}
	a := &App{dataPath: data, integrityRep: VerifyIntegrity(data)}
	// No candidate remains after confirmation; later unexpected changes are not blessed.
	b, _ := os.ReadFile(baselinePath(data))
	json.Unmarshal(b, &old)
	old.BinarySHA256 = strings.Repeat("e", 64)
	atomicJSON(baselinePath(data), old)
	a.confirmImageIntegrityUpgrade()
	if VerifyIntegrity(data).Status != IntegrityDegraded {
		t.Fatal("later tampering was hidden")
	}
}

func TestIntegritySourceBuildReadinessAndContentIdentity(t *testing.T) {
	data, checksum, digest, _, _ := integrityUpgradeFixture(t)
	commit := strings.Repeat("2", 40)
	old := baselineManifest{Version: "0.2.0", Commit: commit + "-dirty", BinarySHA256: strings.Repeat("0", 64), BuiltAt: "old"}
	if err := atomicJSON(baselinePath(data), old); err != nil {
		t.Fatal(err)
	}
	previous, _ := os.ReadFile(baselinePath(data))
	sentinel := filepath.Join(data, "sessions", "retained-draft")
	want := []byte("unfinished draft and existing user data\n")
	os.WriteFile(sentinel, want, 0600)
	identity := commit + "-dirty." + strings.Repeat("a", 64)
	u := prepareIntegrityUpgrade(data, checksum, "0.2.0", identity, "source", digest, VerifyIntegrity(data))
	if u == nil {
		t.Fatal("content-bound source build was rejected")
	}
	before, _ := os.ReadFile(baselinePath(data))
	if !bytes.Equal(previous, before) {
		t.Fatal("preparation changed the old baseline")
	}
	a := &App{dataPath: data, integrityRep: VerifyIntegrity(data), integrityUpgrade: u}
	checkUpgradeHealth(t, a)
	sum := sha256.Sum256(previous)
	backup, _ := os.ReadFile(filepath.Join(IntegrityDir(data), "baseline-before-"+hex.EncodeToString(sum[:])+".json"))
	actual, _ := os.ReadFile(sentinel)
	if !bytes.Equal(backup, previous) || !bytes.Equal(actual, want) {
		t.Fatal("legacy baseline backup or retained user data changed")
	}
	var next baselineManifest
	b, _ := os.ReadFile(baselinePath(data))
	json.Unmarshal(b, &next)
	if next.Commit != identity || next.BinarySHA256 != digest {
		t.Fatal("baseline did not retain the full source identity")
	}
	// A different binary claiming the same content identity is still rejected.
	next.BinarySHA256 = strings.Repeat("0", 64)
	atomicJSON(baselinePath(data), next)
	if prepareIntegrityUpgrade(data, checksum, "0.2.0", identity, "source", digest, VerifyIntegrity(data)) != nil {
		t.Fatal("same-identity source binary change was accepted")
	}
	// Two real source contents at one Git HEAD have distinguishable identities.
	changed := commit + "-dirty." + strings.Repeat("b", 64)
	if prepareIntegrityUpgrade(data, checksum, "0.2.0", changed, "source", digest, VerifyIntegrity(data)) == nil {
		t.Fatal("different source content identity was rejected")
	}
}

func TestIntegritySourceBuildRejectsUnverifiedImagesAndData(t *testing.T) {
	for _, kind := range []string{"wrong-checksum", "writable-checksum", "corrupt-data", "startup-errors"} {
		t.Run(kind, func(t *testing.T) {
			data, checksum, digest, _, _ := integrityUpgradeFixture(t)
			rep := VerifyIntegrity(data)
			switch kind {
			case "wrong-checksum":
				digest = strings.Repeat("f", 64)
			case "writable-checksum":
				os.Chmod(checksum, 0666)
			case "corrupt-data":
				os.WriteFile(SettingsPath(data), []byte("{bad"), 0600)
				rep = VerifyIntegrity(data)
			case "startup-errors":
				rep.Errors = []string{"failed initialization"}
			}
			before, _ := os.ReadFile(baselinePath(data))
			identity := strings.Repeat("2", 40) + "-dirty." + strings.Repeat("a", 64)
			if prepareIntegrityUpgrade(data, checksum, "0.2.0", identity, "source", digest, rep) != nil {
				t.Fatal("source identity bypassed verification")
			}
			after, _ := os.ReadFile(baselinePath(data))
			if !bytes.Equal(before, after) {
				t.Fatal("rejected source build changed the baseline")
			}
		})
	}
}
