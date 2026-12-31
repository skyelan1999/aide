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

func TestTerminalBenchFileReviewIncludesHistoricalShellObservation(t *testing.T) {
	const target = "/app/output/result.csv"
	shell := ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "test ! -e /app/output/result.csv && test ! -e /app/output/other.xlsx"}), Result: "exit code: 0\n"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{shell}}
	observation := terminalBenchPreviousShellObservation(task, target)
	if observation == nil || observation.Command == "" {
		t.Fatal("missing relevant historical shell observation")
	}
	file := Change{Path: target, Content: "result", NoSymlinks: true}
	proof := terminalBenchFileReviewSnapshot{path: target, snapshot: benchFileSnapshot{Version: "missing", PathGuard: "mount-id"}, previousShell: observation}
	for _, mode := range []string{"local", "terminal-bench-container"} {
		batches, err := fileReviewBatches("Create requested outputs", "/app", "workspace-write", mode, nil, []Change{file}, proof)
		if err != nil || len(batches) != 1 {
			t.Fatalf("review batches: %v", err)
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal([]byte(batches[0]), &payload); err != nil {
			t.Fatal(err)
		}
		_, present := payload["priorShellObservation"]
		if present != (mode == "terminal-bench-container") {
			t.Fatalf("unexpected observation scope in %s", mode)
		}
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "write_file"})
	if terminalBenchPreviousShellObservation(task, target) != nil {
		t.Fatal("observation crossed a later write")
	}
	task.ToolUses = []ToolUse{shell, {Tool: "run_shell", Args: mustJSON(map[string]any{"command": "check /app/other"}), Result: "exit code: 0\n"}}
	if terminalBenchPreviousShellObservation(task, target) != nil {
		t.Fatal("unrelated latest command accepted")
	}
	task.ToolUses = []ToolUse{{Tool: "run_shell", Args: shell.Args, Result: "exit code: 1\n"}}
	if terminalBenchPreviousShellObservation(task, target) != nil {
		t.Fatal("failed command accepted")
	}
}

func TestBenchCheckFailureRequiresCurrentReadAndBoundedHistory(t *testing.T) {
	const target = "/app/value.txt"
	current := benchFileSnapshot{Exists: true, Regular: true, LinkCount: 1, Content: "41", Hash: approvalFingerprint("41")}
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/value.txt"}`, Result: "Harbor file " + target + " SHA256 " + current.Hash + "\n41"}
	failed := ToolUse{Tool: "run_shell", Args: `{"command":"./check"}`, Result: "⚠ 命令执行失败（exit code: 1）\n命令: ./check\n\n--- 原始输出 ---\nactual=41\n[stderr]\nexpected=42"}
	denied := ToolUse{Tool: "write_file", Args: read.Args, Result: "独立审核未通过，文件未写入。"}
	unknown := ToolUse{Tool: "run_shell", Args: failed.Args, Result: "command completion may be partial"}
	for _, tc := range []struct {
		name string
		uses []ToolUse
		want bool
	}{
		{"fresh read", []ToolUse{failed, read}, true},
		{"declined edit", []ToolUse{failed, read, denied}, true},
		{"no read", []ToolUse{read, failed}, false},
		{"different version", []ToolUse{failed, {Tool: read.Tool, Args: read.Args, Result: read.Result + "!"}}, false},
		{"later write", []ToolUse{failed, read, {Tool: "write_file", Args: read.Args, Result: "Harbor file verified"}}, false},
		{"unconfirmed command", []ToolUse{failed, unknown, read}, false},
		{"embedded failure", []ToolUse{{Tool: failed.Tool, Args: failed.Args, Result: "exit code: 0\n" + failed.Result}, read}, false},
		{"subagent", []ToolUse{{Tool: failed.Tool, Who: "sub", Args: failed.Args, Result: failed.Result}, read}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: tc.uses}
			got := terminalBenchPreviousCheckFailure(task, target, current)
			if (got != nil) != tc.want || got != nil && got.TargetReadAfterFailureSHA256 != current.Hash {
				t.Errorf("unexpected observation %v", got)
			}
		})
	}
}
