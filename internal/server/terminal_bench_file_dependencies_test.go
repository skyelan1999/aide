package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func benchDependencyRead(p, content string) ToolUse {
	return ToolUse{Tool: "read_file", Args: mustJSON(map[string]string{"path": p}),
		Result: "Harbor file " + p + " SHA256 " + approvalFingerprint(content) + "\n" + content}
}

func TestTerminalBenchRelatedFiles(t *testing.T) {
	const entry = "/app/vite.config.ts"
	const api = "/app/src/lib/leadApi.ts"
	const dependency = "/app/src/lib/submitLead.ts"
	const unrelated = "/app/src/unrelated.ts"
	apiContent := "import { submitLead } from './submitLead.js';"
	depContent := "export function submitLead() {}"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead(dependency, depContent),
		benchDependencyRead(api, apiContent),
		benchDependencyRead(unrelated, "unrelated"),
	}}
	file := Change{Path: entry, Content: "import { api } from './src/lib/leadApi.ts';"}
	var checked []string
	related := terminalBenchRelatedFiles(task, file, func(u ToolUse) bool {
		checked = append(checked, u.Args)
		return true
	})
	if len(related) != 2 || related[0].Path != api || related[1].Path != dependency || len(checked) != 2 {
		t.Fatalf("unexpected related files: %+v, checked %+v", related, checked)
	}
	if related[0].Hash != approvalFingerprint(apiContent) || related[1].Content != depContent {
		t.Fatal("related file content was not bound to its hash")
	}
	rejected := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return false })
	if len(rejected) != 0 {
		t.Fatal("unverified files were included")
	}
	task.TerminalBenchBridgeRequired = false
	if len(terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })) != 0 {
		t.Fatal("evidence crossed the trial boundary")
	}
}

func TestTerminalBenchRelatedFilesRejectsUnboundAndOutsidePaths(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/src/bad.ts", "bad"),
		benchDependencyRead("/output/other.ts", "other"),
		{Tool: "read_file", Args: mustJSON(map[string]string{"path": "/app/src/invalid.ts"}), Result: "Harbor file /app/src/invalid.ts SHA256 wrong\ninvalid"},
	}}
	file := Change{Path: "/app/config.ts", Content: "import './src/invalid.ts'; import '../output/other.ts';"}
	if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true }); len(got) != 0 {
		t.Fatalf("unexpected evidence: %+v", got)
	}
}

func TestTerminalBenchFileReviewIncludesRelatedEvidence(t *testing.T) {
	file := Change{Path: "/app/config.ts", Content: "import './src/api.ts';", NoSymlinks: true}
	proof := terminalBenchFileReviewSnapshot{path: file.Path,
		snapshot:     benchFileSnapshot{Version: "missing", PathGuard: "mount-id"},
		relatedFiles: []terminalBenchRelatedFile{{Path: "/app/src/api.ts", Hash: approvalFingerprint("api"), Content: "api"}},
	}
	for _, mode := range []string{"local", "terminal-bench-container"} {
		batches, err := fileReviewBatches("Create the app config", "/app", "workspace-write", mode, nil, []Change{file}, proof)
		if err != nil || len(batches) != 1 {
			t.Fatalf("review batches: %v", err)
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal([]byte(batches[0]), &payload); err != nil {
			t.Fatal(err)
		}
		_, present := payload["trialRelatedFiles"]
		if present != (mode == "terminal-bench-container") {
			t.Fatalf("unexpected evidence scope %s", mode)
		}
		if mode == "terminal-bench-container" && !strings.Contains(string(payload["documentDestination"]), "验证器") {
			t.Fatal("review must protect the verifier")
		}
	}
}
