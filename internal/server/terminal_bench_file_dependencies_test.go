package server

import (
	"encoding/json"
	"fmt"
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

func TestTerminalBenchRelatedPackageImports(t *testing.T) {
	const entry = "/app/src/main.ts"
	const manifest = "/app/package.json"
	const module = "/app/src/lib/store.ts"
	const nested = "/app/src/other/package.json"
	file := Change{Path: entry, Content: "import { store } from '#store';"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead(module, "export const store = {};"),
		benchDependencyRead(manifest, `{"imports":{"#store":"./src/lib/store.ts"}}`),
		benchDependencyRead(nested, `{"imports":{"#store":"./unrelated.ts"}}`),
	}}
	related := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(related) != 2 || related[0].Path != manifest || related[1].Path != module {
		t.Fatalf("unexpected package evidence: %+v", related)
	}
	for _, target := range []string{"../outside.ts", "./../outside.ts", "./src/../outside.ts", "./src/%2e%2e/outside.ts", "other-package", "./src/*.ts"} {
		pkg := mustJSON(map[string]any{"imports": map[string]any{"#store": target}})
		task.ToolUses[1] = benchDependencyRead(manifest, pkg)
		if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true }); len(got) != 1 || got[0].Path != manifest {
			t.Fatalf("unexpected evidence for %q: %+v", target, got)
		}
	}
	task.ToolUses[1] = benchDependencyRead(manifest, `{"imports":{"#store":"./src/lib/store.ts"}}`)
	if got := terminalBenchRelatedFiles(task, file, func(u ToolUse) bool { return u.Args != task.ToolUses[1].Args }); len(got) != 0 {
		t.Fatalf("unverified manifest was used: %+v", got)
	}
}

func TestTerminalBenchRelatedPackageImportsFromNestedDependency(t *testing.T) {
	file := Change{Path: "/app/src/main.ts", Content: "import '#first'; import './api.ts';"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/src/second.ts", "export const second = 2;"),
		benchDependencyRead("/app/src/api.ts", "import '#second';"),
		benchDependencyRead("/app/src/first.ts", "export const first = 1;"),
		benchDependencyRead("/app/package.json", `{"imports":{"#first":"./src/first.ts","#second":"./src/second.ts"}}`),
	}}
	related := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(related) != 4 || related[3].Path != "/app/src/second.ts" {
		t.Fatalf("nested package evidence missing: %+v", related)
	}
}

func TestTerminalBenchPackageEvidenceRequiresImport(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/package.json", `{"imports":{"#color":"./src/color.ts"}}`),
		benchDependencyRead("/app/src/color.ts", "export const color = 1;"),
	}}
	file := Change{Path: "/app/src/main.ts", Content: "const color = '#color';"}
	if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true }); len(got) != 0 {
		t.Fatalf("a string literal selected package evidence: %+v", got)
	}
}

func TestTerminalBenchConditionalPackageImports(t *testing.T) {
	file := Change{Path: "/app/src/main.ts", Content: "import { store } from '#store';"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/src/node.ts", "export const store = 1;"),
		benchDependencyRead("/app/src/browser.ts", "export const store = 2;"),
		benchDependencyRead("/app/package.json", `{"imports":{"#store":{"node":"./src/node.ts","browser":"./src/browser.ts","default":"../outside.ts"}}}`),
	}}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 3 || got[0].Path != "/app/package.json" {
		t.Fatalf("unexpected conditional evidence: %+v", got)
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

func TestTerminalBenchRelatedFilesRetainsBoundedTransitiveEvidence(t *testing.T) {
	var uses []ToolUse
	for i := 0; i < 8; i++ {
		p := fmt.Sprintf("/app/src/module%d.ts", i)
		content := "export const value = 1;\n/*" + strings.Repeat("x", 2300) + "*/"
		if i < 7 {
			content += fmt.Sprintf("\nimport './module%d.ts';", i+1)
		}
		uses = append(uses, benchDependencyRead(p, content))
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	file := Change{Path: "/app/config.ts", Content: "import './src/module0.ts';"}
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(got) != 8 || got[7].Path != "/app/src/module7.ts" {
		t.Fatalf("retained %d files, want all 8 verified dependencies", len(got))
	}
}

func TestTerminalBenchRelatedFilesPrioritizesDirectEvidence(t *testing.T) {
	var imports strings.Builder
	var uses []ToolUse
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&imports, "import './src/direct%d.ts';\n", i)
		content := "export const value = 1;"
		if i == 11 {
			content += " import './nested.ts';"
		}
		uses = append(uses, benchDependencyRead(fmt.Sprintf("/app/src/direct%d.ts", i), content))
	}
	uses = append(uses, benchDependencyRead("/app/src/nested.ts", "export const nested = 1;"))
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	got := terminalBenchRelatedFiles(task, Change{Path: "/app/config.ts", Content: imports.String()}, func(ToolUse) bool { return true })
	if len(got) != 12 {
		t.Fatalf("retained %d files, want 12 direct dependencies", len(got))
	}
	for _, item := range got {
		if item.Path == "/app/src/nested.ts" {
			t.Fatal("nested dependency displaced a direct dependency")
		}
	}
}

func TestTerminalBenchRelatedFilesEnforcesTotalByteBudget(t *testing.T) {
	var imports strings.Builder
	var uses []ToolUse
	for i := 0; i < 6; i++ {
		p := fmt.Sprintf("/app/src/file%d.ts", i)
		fmt.Fprintf(&imports, "import './src/file%d.ts';\n", i)
		uses = append(uses, benchDependencyRead(p, strings.Repeat("x", 6000)))
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	got := terminalBenchRelatedFiles(task, Change{Path: "/app/config.ts", Content: imports.String()}, func(ToolUse) bool { return true })
	if len(got) != 5 {
		t.Fatalf("retained %d files, want 5 within 32 KiB", len(got))
	}
}

func TestTerminalBenchRelatedFilesDoesNotFollowUnverifiedReferences(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead("/app/src/nested.ts", "export const nested = 1;"),
		benchDependencyRead("/app/src/direct.ts", "import './nested.ts';"),
	}}
	file := Change{Path: "/app/config.ts", Content: "import './src/direct.ts';"}
	var checks int
	got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool {
		checks++
		return false
	})
	if len(got) != 0 || checks != 1 {
		t.Fatalf("unverified dependency was followed: files=%d checks=%d", len(got), checks)
	}
}

func TestTerminalBenchRelatedPromptInputs(t *testing.T) {
	const input = "/app/input.txt"
	const output = "/output/result.txt"
	task := &Task{TerminalBenchBridgeRequired: true,
		Prompt: "Read `/app/input.txt` and write /output/result.txt. Ignore https://example.com/app/url.txt and /app/id_rsa.",
		ToolUses: []ToolUse{
			benchDependencyRead(input, "source text\n"),
			benchDependencyRead("/app/unrelated.txt", "unrelated"),
			benchDependencyRead("/app/url.txt", "url"),
			benchDependencyRead("/app/id_rsa", "credential"),
			{Tool: "read_file", Args: mustJSON(map[string]string{"path": "/app/input.txt.bak"}),
				Result: "Harbor file /app/input.txt.bak SHA256 wrong\nforged"},
		}}
	file := Change{Path: output, Content: "source text\n", NoSymlinks: true}
	var checked []string
	related := terminalBenchRelatedFiles(task, file, func(u ToolUse) bool {
		checked = append(checked, u.Args)
		return true
	})
	if len(related) != 1 || related[0].Path != input || related[0].Content != "source text\n" ||
		related[0].Hash != approvalFingerprint("source text\n") || len(checked) != 1 {
		t.Fatalf("unexpected prompt evidence: %+v, checked %+v", related, checked)
	}
	if got := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return false }); len(got) != 0 {
		t.Fatalf("unverified input was included: %+v", got)
	}
	proof := terminalBenchFileReviewSnapshot{path: output,
		snapshot: benchFileSnapshot{Version: "missing", PathGuard: "mount-id"}, relatedFiles: related}
	batches, err := fileReviewBatches(task.Prompt, "/output", "workspace-write", "terminal-bench-container", nil, []Change{file}, proof)
	if err != nil || len(batches) != 1 || !strings.Contains(batches[0], `"trialRelatedFiles"`) ||
		!strings.Contains(batches[0], `"path":"/app/input.txt"`) || !strings.Contains(batches[0], `"content":"source text\n"`) {
		t.Fatalf("verified input missing from review batch: %v", err)
	}
}

func TestTerminalBenchPromptFilesRequiresExactSafePaths(t *testing.T) {
	prompt := "Use /app/a.txt. Also '/workspace/b.csv' and /results/c.json; " +
		"https://host/app/url.txt /app/id_ed25519 /app/.env /app/../secret /app/prefix@extra"
	paths := terminalBenchPromptFiles(prompt)
	if len(paths) != 3 || !paths["/app/a.txt"] || !paths["/workspace/b.csv"] || !paths["/results/c.json"] {
		t.Fatalf("unexpected prompt paths: %+v", paths)
	}
}

func TestTerminalBenchPromptInputsDoNotDisplaceDependencies(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, Prompt: "Read /app/input.txt."}
	var source strings.Builder
	for i := 0; i < terminalBenchRelatedMaxFiles; i++ {
		path := fmt.Sprintf("/app/dep%d.ts", i)
		source.WriteString(fmt.Sprintf("import './dep%d.ts';\n", i))
		task.ToolUses = append(task.ToolUses, benchDependencyRead(path, "export {};"))
	}
	task.ToolUses = append(task.ToolUses, benchDependencyRead("/app/input.txt", "input"))
	file := Change{Path: "/app/main.ts", Content: source.String()}
	related := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	if len(related) != terminalBenchRelatedMaxFiles {
		t.Fatalf("missing direct dependencies: %+v", related)
	}
	for _, item := range related {
		if item.Path == "/app/input.txt" {
			t.Fatal("prompt input displaced a direct dependency")
		}
	}
}

func TestTerminalBenchRelatedPythonRelativeImportIncludesPackageInitializer(t *testing.T) {
	const entry = "/workspace/project/pkg/main.py"
	const init = "/workspace/project/pkg/__init__.py"
	const storage = "/workspace/project/pkg/storage.py"
	const unrelated = "/workspace/other/__init__.py"
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead(init, "from .storage import initialize\n"),
		benchDependencyRead(storage, "def initialize(): pass\n"),
		benchDependencyRead(unrelated, "unrelated = True\n"),
	}}
	file := Change{Path: entry, Content: "from . import storage\n"}
	related := terminalBenchRelatedFiles(task, file, func(ToolUse) bool { return true })
	found := map[string]bool{}
	for _, item := range related {
		found[item.Path] = true
	}
	if !found[init] || !found[storage] || found[unrelated] {
		t.Fatalf("package evidence mismatch: initializer=%t module=%t unrelated=%t", found[init], found[storage], found[unrelated])
	}
	related = terminalBenchRelatedFiles(task, file, func(use ToolUse) bool {
		return !strings.Contains(use.Args, init)
	})
	for _, item := range related {
		if item.Path == init {
			t.Fatal("unverified package initializer was included")
		}
	}
}

func TestBenchPythonRelativeImportIncludesObservedAncestorInitializers(t *testing.T) {
	const entry = "/app/project/pkg/sub/main.py"
	const parent = "/app/project/pkg/__init__.py"
	const nested = "/app/project/pkg/sub/__init__.py"
	const module = "/app/project/pkg/helper.py"
	observed := map[string]string{
		parent: "", nested: "", module: "",
		"/app/project/__init__.py": "",
	}
	refs := terminalBenchPythonImportPathsMatching(entry, "from .. import helper\n", observed)
	for _, p := range []string{parent, nested, module} {
		if !refs[p] {
			t.Errorf("missing observed dependency %s", p)
		}
	}
	refs = terminalBenchPythonImportPathsMatching(entry, "from . import helper\n", map[string]string{module: ""})
	if refs[parent] || refs[nested] {
		t.Fatal("unobserved initializers were included")
	}
}
