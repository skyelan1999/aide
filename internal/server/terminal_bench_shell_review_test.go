package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		{"compiler", "coqc -q -vok -noglob -native-compiler no -Q . Top Main.v", true, false},
		{"diagnostic-prefix", "pwd; stat /app/fixture/data.txt; sha256sum /app/fixture/data.txt; if [ -e /app/fixture/optional.txt ]; then true; fi", true, false},
		{"execute-only", executable + " --help", false, true},
		{"edited-entry", "/usr/bin/python3.12 -I -S -B /app/fixture.py --check", false, false},
		{"stale-entry", "/usr/bin/python3.12 -I -S -B /app/fixture.py --check", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "review-run", Prompt: "Inspect the fixture in the isolated trial.", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(), Model: "test"}
			session := &Session{ID: "review-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[session.ID] = session
			const entry = "/app/fixture.py"
			const source = "label = 'fixture'\nprint(label, 42)\n"
			edited := tc.name == "edited-entry" || tc.name == "stale-entry"
			if edited {
				task.ToolUses = []ToolUse{
					{Tool: "read_file", Args: `{"path":"/app/fixture.py"}`, Result: "Harbor file " + entry + " SHA256 " + approvalFingerprint("old") + "\nold"},
					{Tool: "write_file", Args: mustJSON(map[string]any{"path": entry, "snapshotID": approvalFingerprint("range:v1"), "oldText": "41", "content": "42"}), Result: "Harbor file verified " + entry + " SHA256 " + approvalFingerprint(source)},
				}
			}
			a.benchBridges = make(map[string]terminalBenchBridge)
			var shells, pathReads, reviews atomic.Int32
			trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Op, SessionID, RunID string
					Names, Paths         []string
					Path                 string
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.SessionID != session.ID || req.RunID != task.ID || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("invalid trial binding")
					http.Error(w, "invalid", http.StatusForbidden)
					return
				}
				switch req.Op {
				case "read":
					if !edited || req.Path != entry {
						t.Error("unexpected read path")
					}
					content := source
					if tc.name == "stale-entry" {
						content += "changed\n"
					}
					jsonOut(w, 200, benchFileSnapshot{Exists: true, Regular: true, LinkCount: 1, Version: "v2", Content: content, Hash: approvalFingerprint(content)})
				case "python_runtime_metadata":
					jsonOut(w, 200, map[string]any{"Error": "fixture metadata unavailable"})
				case "executable_metadata":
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
						if strings.Contains(evidence, source) != (tc.name == "edited-entry") || strings.Contains(evidence, "changed") {
							t.Errorf("edited entry evidence does not match the verified final file (bytes=%d)", len(evidence))
						}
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
			if tc.pathMetadata && pathReads.Load() != 1 {
				t.Errorf("path metadata calls = %d, want 1", pathReads.Load())
			}
		})
	}
}
