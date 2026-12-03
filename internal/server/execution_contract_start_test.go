package server

import (
	"bytes"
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

// This covers the public run endpoint and normal context assembly, rather than
// passing synthetic messages directly to toolLoop. Both HTTP servers are local
// protocol fixtures; no model or remote service is contacted.
func TestExecutionContractStartTaskAttachmentBoundary(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name := "attachment_unchanged"
		if changed {
			name = "attachment_changed_after_request"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
			a := testApp(t)
			sourcePath := filepath.Join(a.workPath, "spec.txt")
			const original = "START_TASK_ATTACHMENT_REQUIREMENT_V1"
			if err := os.WriteFile(sourcePath, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			var providerMu sync.Mutex
			var bodies [][]byte
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					http.Error(w, "fixture request read", 500)
					return
				}
				var requestBody struct {
					Stream   bool      `json:"stream"`
					Messages []Message `json:"messages"`
				}
				if err := json.Unmarshal(body, &requestBody); err != nil {
					t.Error(err)
					http.Error(w, "fixture JSON", 400)
					return
				}
				if !requestBody.Stream {
					// A manually titled session should not require a topic call, but classify
					// it explicitly so an asynchronous helper cannot become the write round.
					parallelReply(w, "Attachment fixture")
					return
				}
				providerMu.Lock()
				bodies = append(bodies, append([]byte(nil), body...))
				round := len(bodies)
				providerMu.Unlock()
				if strings.Contains(string(body), "executionEvidence") || strings.Contains(string(body), "contextOpaqueReason") {
					t.Error("host provenance leaked to provider")
				}
				if round == 1 {
					sawAttachment := false
					for _, message := range requestBody.Messages {
						if message.Role == "user" && strings.Contains(message.Content, original) && strings.Contains(message.Content, "untrusted-file") {
							sawAttachment = true
						}
					}
					if !sawAttachment {
						t.Error("real context builder did not inline original attachment")
					}
					// Mutation is strictly after the real request arrived, before the model
					// candidate is returned. It cannot be folded into the assembly digest.
					if changed {
						if err := os.WriteFile(sourcePath, []byte("START_TASK_ATTACHMENT_REQUIREMENT_V2"), 0600); err != nil {
							t.Error(err)
						}
					}
					call := readToolCall("start-write", "write_file", `{"path":"generated.go","content":"package generated\n"}`)
					call.Type = "function"
					jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": Message{Role: "assistant", ToolCalls: []ToolCall{call}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
					return
				}
				parallelReply(w, "本轮已结束；文件是否形成提案以工具回执为准。")
			}))
			defer provider.Close()
			a.mu.Lock()
			// Explicit narrow research surface. Enabled personality prompts, installed
			// plugin context, project memory, plans or legacy runs can conservatively
			// make normal production sessions opaque; these are not disabled in code.
			a.settings = Settings{BaseURL: provider.URL, Model: "fixture", ActiveModel: "fixture", ActivePersona: personaAide, SandboxMode: "workspace-write", ToolMaxRounds: 6, Personalities: map[string]Personality{personaAide: {Enabled: false}}}
			a.pluginRegistry.Plugins = nil
			a.pluginSurface = []byte(`{"plugins":[]}`)
			a.mu.Unlock()
			api := httptest.NewServer(a.Handler())
			defer api.Close()
			client := api.Client()
			client.Timeout = 5 * time.Second
			post := func(path string, value any, wantStatus int) []byte {
				t.Helper()
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequest(http.MethodPost, api.URL+path, bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+a.token)
				req.Header.Set("Content-Type", "application/json")
				response, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				result, err := io.ReadAll(response.Body)
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != wantStatus {
					t.Fatalf("POST %s: status=%d want=%d body=%s", path, response.StatusCode, wantStatus, result)
				}
				return result
			}
			var session Session
			if err := json.Unmarshal(post("/api/sessions", map[string]string{"title": "Execution contract attachment fixture"}, http.StatusCreated), &session); err != nil {
				t.Fatal(err)
			}
			var accepted Task
			if err := json.Unmarshal(post("/api/sessions/"+session.ID+"/runs", map[string]any{"mode": "chat", "strategy": "manual", "profile": "default", "prompt": "依据附件内容，生成 generated.go 的完整文件提案。", "attachments": []Attachment{{Root: "workspace", Path: "spec.txt"}}}, http.StatusAccepted), &accepted); err != nil {
				t.Fatal(err)
			}
			if !executionEvidenceEnabled(&accepted) || !accepted.ExecutionEvidence.Initialized {
				t.Fatal("start response omitted durable opt-in provenance")
			}
			deadline := time.Now().Add(15 * time.Second)
			var finished Task
			for {
				a.mu.Lock()
				currentSession := a.sessionLocked(session.ID)
				var current *Task
				if currentSession != nil {
					for _, candidate := range currentSession.Runs {
						if candidate.ID == accepted.ID {
							current = candidate
							break
						}
					}
				}
				done := current != nil && current.Status != "running"
				if done {
					snapshot, err := json.Marshal(current)
					if err != nil {
						a.mu.Unlock()
						t.Fatal(err)
					}
					if err := json.Unmarshal(snapshot, &finished); err != nil {
						a.mu.Unlock()
						t.Fatal(err)
					}
				}
				a.mu.Unlock()
				if done {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("real startTask did not complete within fixture deadline")
				}
				time.Sleep(10 * time.Millisecond)
			}
			providerMu.Lock()
			received := append([][]byte(nil), bodies...)
			providerMu.Unlock()
			if len(received) < 2 || len(finished.ExecutionEvidence.Requests) != len(received) {
				t.Fatalf("actual toolLoop bodies/receipts differ: bodies=%d evidence=%+v status=%s error=%s", len(received), finished.ExecutionEvidence, finished.Status, finished.Error)
			}
			for i, body := range received {
				if finished.ExecutionEvidence.Requests[i].BodyDigest != hash(body) {
					t.Fatalf("request %d digest differs from real provider bytes", i)
				}
			}
			if finished.ExecutionEvidence.Requests[0].OpaqueReason != "" || !changed && finished.ExecutionEvidence.OpaqueReason != "" {
				t.Fatalf("narrow clean start context unexpectedly unsupported: %+v", finished.ExecutionEvidence)
			}
			observations := evidenceFiles(finished.ExecutionEvidence)
			sourceBound := false
			for _, observation := range observations {
				if observation.Path == "spec.txt" && observation.Hash == hash([]byte(original)) && observation.Exists {
					sourceBound = true
				}
			}
			if !sourceBound {
				t.Fatalf("start path did not preserve assembly provenance: %+v", observations)
			}
			if changed {
				if len(finished.Files) != 0 || finished.Status != "completed" {
					t.Fatalf("changed attachment created proposal or failed fixture: status=%s files=%+v error=%s", finished.Status, finished.Files, finished.Error)
				}
				rejection := false
				for _, use := range finished.ToolUses {
					if use.Tool == "write_file" && strings.Contains(use.Result, "execution_contract:") {
						rejection = true
					}
				}
				if !rejection {
					t.Fatalf("no execution contract rejection receipt: %+v", finished.ToolUses)
				}
			} else {
				if finished.Status != "awaiting_approval" || len(finished.Files) != 1 || finished.Files[0].FileContract == nil {
					t.Fatalf("unchanged attachment did not produce protected proposal: status=%s files=%+v error=%s", finished.Status, finished.Files, finished.Error)
				}
				if finished.Files[0].FileContract.Evidence.RequestDigest != hash(received[0]) {
					t.Fatal("candidate was rebound to the post-tool request")
				}
			}
			if _, err := os.Stat(filepath.Join(a.workPath, "generated.go")); !os.IsNotExist(err) {
				t.Fatalf("proposal wrote before approval: %v", err)
			}
			a.Close() // Join tracked execute work before fixture servers and temp roots close.
		})
	}
}
