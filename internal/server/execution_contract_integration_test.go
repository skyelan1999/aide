package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// These fixtures exercise the real provider encoder, HTTP decoder, toolLoop,
// read/write tools, persistence and approval endpoint. The provider is only a
// deterministic loopback protocol fixture: it performs no inference.
func TestExecutionContractToolLoopFaultMatrix(t *testing.T) {
	for _, scenario := range []string{
		"baseline", "basis_changed_during_provider", "target_changed",
		"unrelated_changed", "negative_appeared", "payload_tampered",
		"restart_pending", "restart_stale_basis", "feature_off_compatibility",
		"same_response_read_then_write",
	} {
		t.Run(scenario, func(t *testing.T) {
			enabled := scenario != "feature_off_compatibility"
			if enabled {
				t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
			} else {
				t.Setenv("AIDE_EXECUTION_CONTRACTS", "")
			}
			a := testApp(t)
			put := func(name, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			put("spec.txt", "requirement-v1")
			put("output.txt", "old-output")
			put("unrelated.txt", "old-unrelated")
			task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "读取依据与目标，生成待审批文件提案。", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(), Parallelism: 1, Steps: []Step{{Name: "chat", Status: "running"}}}
			session := &Session{ID: newID(), Runs: []*Task{task}}
			a.sessions[session.ID] = session
			var mu sync.Mutex
			var bodies [][]byte
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					http.Error(w, "fixture read", 500)
					return
				}
				mu.Lock()
				bodies = append(bodies, append([]byte(nil), body...))
				round := len(bodies)
				mu.Unlock()
				if strings.Contains(string(body), "executionEvidence") || strings.Contains(string(body), "contextOpaqueReason") {
					t.Error("trusted host metadata leaked into provider body")
				}
				sendCalls := func(calls ...ToolCall) {
					jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": Message{Role: "assistant", ToolCalls: calls}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
				}
				write := readToolCall("write-output", "write_file", `{"path":"output.txt","content":"new-output"}`)
				write.Type = "function"
				if round == 1 {
					basis := "spec.txt"
					if scenario == "negative_appeared" {
						basis = "missing.txt"
					}
					reads := []ToolCall{readToolCall("read-basis", "read_file", `{"path":"`+basis+`"}`), readToolCall("read-target", "read_file", `{"path":"output.txt"}`)}
					if scenario == "same_response_read_then_write" {
						reads = append(reads, write)
					}
					sendCalls(reads...)
					return
				}
				if round == 2 && scenario != "same_response_read_then_write" {
					if !strings.Contains(string(body), "old-output") {
						t.Error("real file tool result missing from followup request")
					}
					if scenario == "basis_changed_during_provider" {
						if err := os.WriteFile(filepath.Join(a.workPath, "spec.txt"), []byte("requirement-v2"), 0600); err != nil {
							t.Error(err)
						}
					}
					sendCalls(write)
					return
				}
				parallelReply(w, "已生成文件提案，等待审批。")
			}))
			defer provider.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, _, err := a.toolLoop(ctx, Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512}, builtinTools, task, map[string]Change{}, 0)
			if err != nil {
				t.Fatalf("toolLoop: %v", err)
			}
			if scenario == "same_response_read_then_write" || scenario == "basis_changed_during_provider" {
				if len(task.Files) != 0 {
					t.Fatal("invalid request evidence created an executable proposal")
				}
				actual, _ := os.ReadFile(filepath.Join(a.workPath, "output.txt"))
				if string(actual) != "old-output" {
					t.Fatalf("rejected proposal changed disk: %s", actual)
				}
				return
			}
			if len(task.Files) != 1 {
				t.Fatalf("expected one proposal, got %d; tools=%+v evidence=%+v", len(task.Files), task.ToolUses, task.ExecutionEvidence)
			}
			if enabled {
				mu.Lock()
				wireBodies := append([][]byte(nil), bodies...)
				mu.Unlock()
				if len(task.ExecutionEvidence.Requests) != len(wireBodies) || len(wireBodies) < 3 {
					t.Fatalf("wire receipt count=%d actual=%d", len(task.ExecutionEvidence.Requests), len(wireBodies))
				}
				for i, wire := range wireBodies {
					if task.ExecutionEvidence.Requests[i].BodyDigest != hash(wire) {
						t.Fatalf("request %d receipt differs from actual received HTTP body", i)
					}
				}
				if len(task.ExecutionEvidence.Active.Observations) != 2 {
					t.Fatalf("source/target observations missing: %+v", task.ExecutionEvidence)
				}
			}
			task.Status = "awaiting_approval"
			expected := "old-output"
			wantStatus := http.StatusOK
			switch scenario {
			case "basis_changed_during_provider":
				wantStatus = http.StatusConflict
			case "target_changed":
				put("output.txt", "outside-output")
				expected = "outside-output"
				wantStatus = http.StatusConflict
			case "unrelated_changed":
				put("unrelated.txt", "changed-unrelated")
			case "negative_appeared":
				put("missing.txt", "now-present")
				wantStatus = http.StatusConflict
			case "payload_tampered":
				task.Files[0].Content = "unauthorized-output"
				wantStatus = http.StatusConflict
			case "feature_off_compatibility":
				put("spec.txt", "requirement-v2")
			}
			if scenario == "restart_pending" || scenario == "restart_stale_basis" {
				if err := a.save(session); err != nil {
					t.Fatal(err)
				}
				work, ref, data := a.workPath, a.refPath, a.dataPath
				a.Close()
				t.Setenv("AIDE_EXECUTION_CONTRACTS", "")
				a, err = New(work, ref, data)
				if err != nil {
					t.Fatal(err)
				}
				defer a.Close()
				a.mu.Lock()
				session = a.sessionLocked(session.ID)
				if session != nil && len(session.Runs) > 0 {
					task = session.Runs[0]
				}
				a.mu.Unlock()
				if session == nil || !executionEvidenceEnabled(task) {
					t.Fatal("restart lost persisted enforcement")
				}
				if scenario == "restart_stale_basis" {
					put("spec.txt", "requirement-v2")
					wantStatus = http.StatusConflict
				}
			}
			response := request(a, "POST", "/api/sessions/"+session.ID+"/runs/"+task.ID+"/apply", nil)
			if response.Code != wantStatus {
				t.Fatalf("apply=%d want=%d body=%s", response.Code, wantStatus, response.Body.String())
			}
			if wantStatus == http.StatusOK {
				expected = "new-output"
			}
			actual, readErr := os.ReadFile(filepath.Join(a.workPath, "output.txt"))
			if readErr != nil || string(actual) != expected {
				t.Fatalf("independent file oracle: got %q want %q err=%v", actual, expected, readErr)
			}
			if enabled && wantStatus == http.StatusOK {
				raw, err := os.ReadFile(SessionPath(a.dataPath, session.ID, sessionBucketFor(session)))
				if err != nil {
					t.Fatal(err)
				}
				var persisted Session
				if err := json.Unmarshal(raw, &persisted); err != nil {
					t.Fatal(err)
				}
				if len(persisted.Runs) != 1 || !persisted.Runs[0].Applied {
					t.Fatal("applied state not persisted")
				}
			}
		})
	}
}
