package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the actual shell approval entry point so its tool identity reaches
// the independent reviewer along with the bounded metadata.
func TestBenchShellReviewCarriesToolIdentity(t *testing.T) {
	const executable = "/usr/local/bin/fixture-tool"
	const executableMetadata = `{"Executables":[{"Name":"/usr/local/bin/fixture-tool","Path":"/usr/local/bin/fixture-tool","Resolved":"/usr/local/bin/fixture-tool","PathCertain":true,"Regular":true,"Format":"unreadable","Error":"","Mode":"0111","UID":0,"Links":null,"Parents":[{"Path":"/usr/local/bin","Mode":"0755","UID":0},{"Path":"/usr/local","Mode":"0755","UID":0},{"Path":"/usr","Mode":"0755","UID":0},{"Path":"/","Mode":"0755","UID":0}]}]}`
	for _, tc := range []struct {
		name, command             string
		pathMetadata, executeOnly bool
	}{
		{"local-script", "./check", true, false},
		{"inline-output", "/usr/local/bin/python3.11 -I -S -B -c 'label = \"fixture\"\n# " + strings.Repeat("a", 9000) + "\nprint(\"/app/out/summary.txt\")'", true, false},
		{"script-output", "/usr/bin/python3.12 -I -S -B /app/fixture.py", true, false},
		{"stale-output", "/usr/bin/python3.12 -I -S -B /app/fixture.py", true, false},
		{"edited-output", "/usr/bin/python3.12 -I -S -B /app/fixture.py", true, false},
		{"stale-script", "./check", true, false},
		{"compiler", "coqc -q -vok -noglob -native-compiler no -Q . Top Main.v", true, false},
		{"diagnostic-prefix", "pwd; stat /app/fixture/data.txt; sha256sum /app/fixture/data.txt; if [ -e /app/fixture/optional.txt ]; then true; fi", true, false},
		{"execute-only", executable + " --help", false, true},
		{"edited-entry", "/usr/bin/python3.12 -I -S -B /app/fixture.py --check", false, false},
		{"stale-entry", "/usr/bin/python3.12 -I -S -B /app/fixture.py --check", false, false},
		{"edited-runpath", `/opt/demo/bin/python3 -I -S -B -c 'import sys,runpy; sys.path.append("/opt/demo/lib/python3.12/site-packages"); sys.argv[0]="/app/fixture.py"; runpy.run_path(sys.argv[0], run_name="__main__")' --check`, false, false},
		{"edited-runpath-inline", "python3 -I -S -B -c 'import runpy\nmodule = runpy.run_path(\"/app/fixture.py\")\nprint(module[\"label\"])'", false, false},
		{"stale-runpath-inline", "python3 -I -S -B -c 'import runpy\nmodule = runpy.run_path(\"/app/fixture.py\")\nprint(module[\"label\"])'", false, false},
		{"edited-inserted-inline", `python3 -I -S -B -c 'import sys; sys.path.insert(0, "/app/pkg"); from fixture import label; print(label)'`, false, false},
		{"stale-inserted-inline", `python3 -I -S -B -c 'import sys; sys.path.insert(0, "/app/pkg"); from fixture import label; print(label)'`, false, false},
		{"edited-inline", "python3 -I -S -B -c 'import fixture\nprint(fixture.label)'", false, false},
		{"stale-inline", "python3 -I -S -B -c 'import fixture\nprint(fixture.label)'", false, false},
		{"edited-compiler", "coqc -Q . Top Fixture.v", true, false},
		{"stale-compiler", "coqc -Q . Top Fixture.v", true, false},
		{"ambiguous-compiler", "coqc -unknown Fixture.v", true, false},
		{"compound-compiler", "coqc Fixture.v && echo done", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "review-run", Prompt: "Inspect the fixture in the isolated trial.", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(), Model: "test"}
			session := &Session{ID: "review-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[session.ID] = session
			entry, source := "/app/fixture.py", "label = 'fixture'\nprint(label, 42)\n"
			if strings.HasSuffix(tc.name, "-inserted-inline") {
				entry = "/app/pkg/fixture.py"
			}
			compiler := strings.HasSuffix(tc.name, "-compiler")
			if compiler {
				entry, source = "/app/Fixture.v", "Definition answer := 42.\n"
			}
			inline := strings.HasSuffix(tc.name, "-inline")
			edited := tc.name == "edited-runpath" || tc.name == "edited-entry" || tc.name == "stale-entry" || compiler || inline
			outputs := tc.name == "script-output" || tc.name == "stale-output" || tc.name == "edited-output"
			const outputScript = "folder = '/app/out/'\nname = 'summary.txt'\nother = '/app/out/unlisted.txt'\n"
			if outputs || tc.name == "inline-output" {
				task.Prompt = "Write /app/out/summary.txt. Read /app/input.txt. Also see /app/out/unrelated.txt."
				session.Messages[0].Content = task.Prompt
			}
			if outputs {
				task.ToolUses = []ToolUse{{Tool: "read_file", Args: `{"path":"/app/fixture.py"}`, Result: "Harbor file " + entry + " SHA256 " + approvalFingerprint(outputScript) + "\n" + outputScript}}
			}
			if tc.name == "edited-output" {
				task.ToolUses = append(task.ToolUses, ToolUse{Tool: "write_file", Args: mustJSON(map[string]any{"path": entry, "content": "new", "oldText": "old", "snapshotID": approvalFingerprint("range:v1")}), Result: "Harbor file verified " + entry + " SHA256 " + approvalFingerprint(outputScript)})
			}
			if edited {
				task.ToolUses = []ToolUse{
					{Tool: "read_file", Args: mustJSON(map[string]any{"path": entry}), Result: "Harbor file " + entry + " SHA256 " + approvalFingerprint("old") + "\nold"},
					{Tool: "write_file", Args: mustJSON(map[string]any{"path": entry, "snapshotID": approvalFingerprint("range:v1"), "oldText": "41", "content": "42"}), Result: "Harbor file verified " + entry + " SHA256 " + approvalFingerprint(source)},
				}
				if inline {
					task.ToolUses = append(task.ToolUses, benchRelatedByteRange(entry, source[:12], approvalFingerprint("range:v2"), 0, len(source)))
				}
				if tc.name == "ambiguous-compiler" || tc.name == "compound-compiler" {
					// Only the local edit receipt is available. An older read
					// would independently trigger live revalidation.
					task.ToolUses = task.ToolUses[1:]
				}
			}
			before := slices.Clone(task.ToolUses)
			a.benchBridges = make(map[string]terminalBenchBridge)
			const script = "#!/bin/sh\nvalue=$(cat /app/value.txt)\nexpected=$(cat /app/expected.txt)\necho \"$value\"\n"
			local := tc.name == "local-script" || tc.name == "stale-script"
			if local {
				task.ToolUses = []ToolUse{{Tool: "read_file", Args: `{"path":"/app/check"}`, Result: "Harbor file /app/check SHA256 " + approvalFingerprint(script) + "\n" + script}}
			}
			var shells, pathReads, reviews atomic.Int32
			trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Op, SessionID, RunID string
					Names, Paths         []string
					Path, Executable     string
					Source               string
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.SessionID != session.ID || req.RunID != task.ID || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("invalid trial binding")
					http.Error(w, "invalid", http.StatusForbidden)
					return
				}
				switch req.Op {
				case "read":
					if local {
						if req.Path != "/app/check" {
							t.Error("unexpected script path")
						}
						actual := script
						if tc.name == "stale-script" {
							actual += "changed\n"
						}
						jsonOut(w, 200, benchFileSnapshot{Exists: true, Regular: true, LinkCount: 1, Version: "v2", Hash: approvalFingerprint(actual), Content: actual})
						return
					}
					if (!edited && !outputs) || req.Path != entry || tc.name == "ambiguous-compiler" || tc.name == "compound-compiler" {
						t.Error("unexpected read path")
					}
					content := source
					if outputs {
						content = outputScript
					}
					if tc.name == "stale-entry" || tc.name == "stale-output" || tc.name == "stale-compiler" || tc.name == "stale-inline" || tc.name == "stale-runpath-inline" || tc.name == "stale-inserted-inline" {
						content += "changed\n"
					}
					jsonOut(w, 200, benchFileSnapshot{Exists: true, Regular: true, LinkCount: 1, Version: "v2", Content: content, Hash: approvalFingerprint(content)})
				case "python_inline_runtime_metadata":
					if !strings.HasSuffix(tc.name, "-inserted-inline") || req.Executable != "python3" || !strings.Contains(req.Source, "from fixture import label") || req.Path != "" {
						t.Error("unexpected inline runtime request")
					}
					jsonOut(w, 200, map[string]any{"Error": "fixture metadata unavailable"})
				case "python_runtime_metadata":
					if tc.name == "edited-runpath" {
						if req.Executable != "/opt/demo/bin/python3" || req.Path != entry {
							t.Error("unexpected runpy metadata target")
						}
						jsonOut(w, 200, map[string]any{"Error": "", "PythonRuntime": map[string]any{"Entry": entry, "SourceKind": "file"}})
						return
					}
					jsonOut(w, 200, map[string]any{"Error": "fixture metadata unavailable"})
				case "executable_metadata":
					if local && (tc.name != "local-script" || strings.Join(req.Names, ",") != "/bin/sh,cat") {
						t.Errorf("unexpected script metadata %v", req.Names)
					}
					if tc.name == "diagnostic-prefix" && strings.Join(req.Names, ",") != "stat,sha256sum" {
						t.Errorf("unexpected executable candidates: %q", req.Names)
					}
					if tc.executeOnly {
						_, _ = w.Write([]byte(executableMetadata))
					} else {
						jsonOut(w, http.StatusOK, map[string]any{"Executables": []any{}})
					}
				case "path_metadata":
					pathReads.Add(1)
					if tc.name == "inline-output" && !slices.Equal(req.Paths, []string{"/app/out", "/app/out/summary.txt"}) {
						t.Errorf("inline output paths = %q", req.Paths)
					}
					if outputs {
						want := []string{entry}
						if tc.name != "stale-output" {
							want = append(want, "/app/out", "/app/out/summary.txt")
						}
						if !slices.Equal(req.Paths, want) {
							t.Errorf("output metadata paths = %q, want %q", req.Paths, want)
						}
					}
					if tc.name == "diagnostic-prefix" && strings.Join(req.Paths, ",") != "/app/fixture/data.txt" {
						t.Errorf("unexpected path candidates: %q", req.Paths)
					}
					jsonOut(w, http.StatusOK, map[string]any{"Paths": []any{map[string]any{"Path": "/app/Main.v", "Type": "regular"}}})
				case "shell":
					shells.Add(1)
					http.Error(w, "review must not approve", http.StatusForbidden)
				default:
					t.Errorf("unexpected trial operation %q", req.Op)
					http.Error(w, "invalid", http.StatusBadRequest)
				}
			}))
			defer trial.Close()
			a.benchBridges[session.ID] = terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reviews.Add(1)
				var req struct{ Messages []Message }
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 2 {
					t.Error("invalid review request")
					http.Error(w, "invalid", http.StatusBadRequest)
					return
				}
				var fields map[string]any
				if json.Unmarshal([]byte(req.Messages[1].Content), &fields) != nil {
					t.Error("invalid review payload")
				} else {
					if fields["tool"] != "run_shell" {
						t.Errorf("tool = %v, want run_shell", fields["tool"])
					}
					if edited {
						evidence, _ := fields["terminalBenchReadOnlyEvidence"].(string)
						if strings.Contains(evidence, source) != strings.HasPrefix(tc.name, "edited-") || strings.Contains(evidence, "changed") {
							t.Errorf("edited entry evidence does not match the verified final file (bytes=%d)", len(evidence))
						}
					}
					if local && (fields["terminalBenchExecutableMetadata"] != nil) != (tc.name == "local-script") {
						t.Error("local script interpreter and command metadata do not match the verified source")
					}
					if tc.name == "edited-runpath" {
						runtime, _ := fields["terminalBenchPythonRuntimeMetadata"].(map[string]any)
						if runtime["Entry"] != entry || runtime["SourceKind"] != "file" {
							t.Error("runpy entry metadata missing from independent review")
						}
					}
					if tc.name == "inline-output" && fields["terminalBenchPythonRuntimeMetadata"] != nil {
						t.Error("multiline command enabled runtime inspection")
					}
					if tc.pathMetadata && fields["terminalBenchPathMetadata"] == nil {
						t.Error("missing path metadata in reviewer payload")
					}
					if tc.executeOnly && fields["terminalBenchExecuteOnlyReviewCandidate"] != true {
						t.Error("missing execute-only candidate in reviewer payload")
					}
				}
				jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"manual","risk":"unknown","withinWorkspace":true,"authorized":false,"reason":"fixture requires manual review"}`}}}})
			}))
			defer model.Close()
			a.settings.Model, a.settings.BaseURL = "test", model.URL
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, ran := a.approvedShell(ctx, task, tc.command, 0)
			if ran || shells.Load() != 0 || reviews.Load() != 1 {
				t.Fatalf("ran=%v shell calls=%d reviews=%d", ran, shells.Load(), reviews.Load())
			}
			if edited && !slices.Equal(task.ToolUses, before) {
				t.Fatal("approval must not replace the original edit receipt")
			}
			if tc.pathMetadata && pathReads.Load() != 1 {
				t.Errorf("path metadata calls = %d, want 1", pathReads.Load())
			}
		})
	}
}

func TestBenchLocalScriptMetadataBoundaries(t *testing.T) {
	const source = "#!/bin/sh\n# cat ignored\nvalue=$(cat /app/input)\ncat /app/input\n"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/check"}`, Result: "Harbor file /app/check SHA256 " + approvalFingerprint(source) + "\n" + source}
	verify := func(ToolUse) bool { return true }
	if got := terminalBenchScriptReviewNames("./check", []ToolUse{read}, verify); !slices.Equal(got, []string{"/bin/sh", "cat"}) {
		t.Fatalf("missing verified candidates: %v", got)
	}
	for _, tc := range []struct {
		name    string
		command string
		history []ToolUse
	}{
		{"missing", "./check", nil},
		{"wrong-entry", "./other", []ToolUse{read}},
		{"multiple", "./check && ./other", []ToolUse{read}},
		{"partial", "./check", []ToolUse{{Tool: read.Tool, Args: read.Args, Result: strings.TrimSuffix(read.Result, "\n")}}},
		{"forged", "./check", []ToolUse{{Tool: read.Tool, Args: read.Args, Result: read.Result + "cat /app/other\n"}}},
		{"subtask", "./check", []ToolUse{{Who: "sub", Tool: read.Tool, Args: read.Args, Result: read.Result}}},
		{"superseded", "./check", []ToolUse{read, {Tool: "write_file", Args: read.Args}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if names := terminalBenchScriptReviewNames(tc.command, tc.history, verify); len(names) != 0 {
				t.Fatalf("unexpected metadata: %v", names)
			}
		})
	}
	for _, line := range []string{"value=$(cat $file)", "cat /app/x | head", "cat /app/x > /app/out", "$(cat /app/x)", "cat /app/x; cat /app/y", "echo 'cat /app/x'", "cat /app/x && cat /app/y", "value=$(cat $(pwd))"} {
		if names := terminalBenchLiteralScriptNames("#!/bin/sh\n" + line); !slices.Equal(names, []string{"/bin/sh"}) {
			t.Errorf("%q: %v", line, names)
		}
	}
	if names := terminalBenchLiteralScriptNames("#!/usr/bin/env sh\ncat /app/x"); len(names) != 0 {
		t.Fatalf("unexpected interpreter: %v", names)
	}
	if names := terminalBenchLiteralScriptNames("#!/bin/bash\ncat /app/x\nhead /app/x\nwc /app/x\nstat /app/x"); !slices.Equal(names, []string{"/bin/bash", "cat", "head", "wc"}) {
		t.Fatalf("unexpected candidate bound: %v", names)
	}
}
