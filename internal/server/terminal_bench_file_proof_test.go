package server

import (
	"encoding/json"
	"testing"
)

func TestTerminalBenchFileReviewEvidence(t *testing.T) {
	file := Change{Path: "/app/example.txt", Before: "original", Content: "updated", BaseHash: approvalFingerprint("original"), NoSymlinks: true}
	proof := terminalBenchFileReviewSnapshot{path: file.Path, snapshot: benchFileSnapshot{
		Exists: true, Regular: true, LinkCount: 1, PathGuard: "openat2-no-xdev",
		Version: "version-one", Hash: file.BaseHash, Content: file.Before,
	}}
	evidence, ok := terminalBenchFileReviewEvidence(file, proof)
	if !ok || evidence["mountBoundaryVerified"] != true || evidence["state"] != "single-link regular UTF-8 file" || evidence["snapshotVersionHash"] != approvalFingerprint(proof.snapshot.Version) {
		t.Fatalf("unexpected evidence: %+v, %v", evidence, ok)
	}
	for _, mutate := range []func(*terminalBenchFileReviewSnapshot){
		func(p *terminalBenchFileReviewSnapshot) { p.path = "/app/other.txt" },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.Regular = false },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.LinkCount = 2 },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.Hash = "wrong" },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.Content = "wrong" },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.Version = "" },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.RangeKind = "bytes" },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.Error = "read failed" },
		func(p *terminalBenchFileReviewSnapshot) { p.snapshot.PathGuard = "unknown" },
	} {
		changed := proof
		mutate(&changed)
		if _, ok := terminalBenchFileReviewEvidence(file, changed); ok {
			t.Fatalf("accepted invalid proof: %+v", changed)
		}
	}
	unguarded := file
	unguarded.NoSymlinks = false
	if _, ok := terminalBenchFileReviewEvidence(unguarded, proof); ok {
		t.Fatal("accepted proposal without symlink protection")
	}
	device := proof
	device.snapshot.PathGuard = "device-id"
	if e, ok := terminalBenchFileReviewEvidence(file, device); !ok || e["mountBoundaryVerified"] != false {
		t.Fatalf("device-only fallback must not claim mount isolation: %+v", e)
	}
	missing := terminalBenchFileReviewSnapshot{path: file.Path, snapshot: benchFileSnapshot{Version: "missing", PathGuard: "mount-id"}}
	newFile := Change{Path: file.Path, Content: "new", NoSymlinks: true}
	if e, ok := terminalBenchFileReviewEvidence(newFile, missing); !ok || e["state"] != "absent" {
		t.Fatalf("missing file evidence: %+v, %v", e, ok)
	}
	missing.snapshot.Version = "unexpected"
	if _, ok := terminalBenchFileReviewEvidence(newFile, missing); ok {
		t.Fatal("accepted invalid missing-file version")
	}
	for _, mode := range []string{"local", "terminal-bench-container"} {
		batches, err := fileReviewBatches("update file", "/app", "workspace-write", mode, nil, []Change{file}, proof)
		if err != nil || len(batches) != 1 {
			t.Fatalf("review batches: %v", err)
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal([]byte(batches[0]), &payload); err != nil {
			t.Fatal(err)
		}
		_, present := payload["trialFileBridgeEvidence"]
		if present != (mode == "terminal-bench-container") {
			t.Fatalf("unexpected evidence scope in %s", mode)
		}
	}
}
