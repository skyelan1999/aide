package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func evidenceFixture(t *testing.T) (*App, *Session, *Task) {
	t.Helper()
	a := testApp(t)
	task := &Task{ID: newID(), WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(), Mode: "chat"}
	session := &Session{ID: newID(), Runs: []*Task{task}}
	a.sessions[session.ID] = session
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(task, session, nil)
	a.mu.Unlock()
	return a, session, task
}

func captureEvidenceFixture(t *testing.T, a *App, task *Task, input []Message) []byte {
	t.Helper()
	body, err := json.Marshal(buildChatBody(Settings{Model: "fixture"}, input, ProfileParams{}, nil, true))
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.captureRequestEvidenceLocked(task, input, body, "fixture")
	a.mu.Unlock()
	return body
}

func TestExecutionEvidenceOptInAndCheckpointPersistence(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "")
	a, session, task := evidenceFixture(t)
	if task.ExecutionEvidence != nil {
		t.Fatal("legacy task changed while opt-in disabled")
	}
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(task, session, nil)
	a.mu.Unlock()
	captureEvidenceFixture(t, a, task, []Message{{Role: "user", Content: "request"}})
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	var restored Session
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "")
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(restored.Runs[0], &restored, nil)
	a.mu.Unlock()
	if !executionEvidenceEnabled(restored.Runs[0]) || len(restored.Runs[0].ExecutionEvidence.Requests) != 1 {
		t.Fatal("restart lost enabled flag or request receipt")
	}
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	legacy := &Task{CheckpointMessages: []Message{{Role: "user", Content: "old preassembled input"}}}
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(legacy, nil, nil)
	a.mu.Unlock()
	if legacy.ExecutionEvidence.OpaqueReason != "legacy_checkpoint_without_provenance" {
		t.Fatalf("legacy restore silently trusted: %+v", legacy.ExecutionEvidence)
	}
}

func TestExecutionEvidenceAttachmentUsesAssemblyDigest(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a := testApp(t)
	p := filepath.Join(a.workPath, "attached.txt")
	if err := os.WriteFile(p, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	attachments := []Attachment{{Root: "workspace", Path: "attached.txt"}}
	_, _, versions, err := a.attachmentContext(attachments)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	task := &Task{WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, Attachments: attachments}
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(task, nil, versions)
	a.mu.Unlock()
	observations := evidenceFiles(task.ExecutionEvidence)
	if len(observations) != 1 || observations[0].Hash != hash([]byte("before")) || task.ExecutionEvidence.OpaqueReason != "" {
		t.Fatalf("attachment was rebound after assembly: %+v", task.ExecutionEvidence)
	}
}

func TestExecutionEvidenceReadFilePartialAndNegative(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a, _, task := evidenceFixture(t)
	content := []byte("first\nsecond\nthird\n")
	if err := os.WriteFile(filepath.Join(a.workPath, "source.txt"), content, 0600); err != nil {
		t.Fatal(err)
	}
	call := ToolCall{ID: "evidence-read", Type: "function"}
	call.Function.Name = "read_file"
	call.Function.Arguments = `{"path":"source.txt","offset":0,"limit":1}`
	out := a.executeToolCall(context.Background(), call, task, map[string]Change{})
	if !strings.Contains(out, "first") {
		t.Fatalf("read failed: %s", out)
	}
	observations := evidenceFiles(task.ExecutionEvidence)
	if len(observations) != 1 || observations[0].Hash != hash(content) || !observations[0].Exists {
		t.Fatalf("partial read lost full-file evidence: %+v", observations)
	}
	call.ID = "evidence-negative"
	call.Function.Arguments = `{"path":"missing.txt"}`
	a.executeToolCall(context.Background(), call, task, map[string]Change{})
	observations = evidenceFiles(task.ExecutionEvidence)
	if len(observations) != 2 || observations[0].Path != "missing.txt" || observations[0].Exists || observations[0].Hash != "" {
		t.Fatalf("absence was not captured: %+v", observations)
	}
}

func TestExecutionEvidenceRequestFreezesDependencies(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a, _, task := evidenceFixture(t)
	a.rememberExecutionRead(task, "source.txt", hash([]byte("v1")), true)
	body := captureEvidenceFixture(t, a, task, []Message{{Role: "user", Content: "request"}})
	original := taskCandidateEvidenceLocked(task)
	if original.RequestDigest != hash(body) || original.OpaqueReason != "" {
		t.Fatalf("missing actual request: %+v", original)
	}
	original.Observations[0].Hash = "mutation of returned copy"
	if task.ExecutionEvidence.Active.Observations[0].Hash != hash([]byte("v1")) {
		t.Fatal("candidate aliases active provenance")
	}
	a.rememberExecutionRead(task, "new-source.txt", hash([]byte("extra")), true)
	if got := taskCandidateEvidenceLocked(task); got.OpaqueReason != "post_request_observation_requires_model_round" {
		t.Fatalf("same response ignored newly read dependency: %+v", got)
	}
	captureEvidenceFixture(t, a, task, []Message{{Role: "tool", Content: "extra"}, {Role: "user", Content: "continue"}})
	if got := taskCandidateEvidenceLocked(task); got.OpaqueReason != "" || len(got.Observations) != 2 {
		t.Fatalf("next request did not inherit dependency: %+v", got)
	}
	a.rememberExecutionRead(task, "source.txt", hash([]byte("v2")), true)
	if got := taskCandidateEvidenceLocked(task); got.OpaqueReason != "conflicting_observation_versions" {
		t.Fatalf("reread erased earlier derivation: %+v", got)
	}
}

func TestExecutionEvidenceBoundedReceiptsAndWireRoles(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a, _, task := evidenceFixture(t)
	for i := 0; i < executionEvidenceMaxRequests+2; i++ {
		body := []byte(fmt.Sprintf(`{"model":"fixture","messages":[{"role":"system","content":"%d"}],"tools":[{"name":"fixture"}]}`, i))
		a.mu.Lock()
		// Deliberately unlike the wire message: the receipt must describe actual bytes.
		a.captureRequestEvidenceLocked(task, []Message{{Role: "user", Content: "different"}}, body, "fixture")
		a.mu.Unlock()
	}
	e := task.ExecutionEvidence
	if len(e.Requests) != executionEvidenceMaxRequests || e.DroppedRequests != 2 {
		t.Fatalf("unbounded or unreported audit truncation: %d/%d", len(e.Requests), e.DroppedRequests)
	}
	last := e.Requests[len(e.Requests)-1]
	if last.Roles["system"] != 1 || last.Roles["user"] != 0 || last.ToolsDigest != hash([]byte(`[{"name":"fixture"}]`)) {
		t.Fatalf("receipt does not reflect wire body: %+v", last)
	}
	if task.RequestSnapshots != nil {
		t.Fatal("hash receipts used full-body snapshot storage")
	}
}

func TestExecutionEvidenceSummaryAndSessionUnion(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a, session, task := evidenceFixture(t)
	a.rememberExecutionRead(task, "source.txt", hash([]byte("v1")), true)
	session.Messages = []Message{{Role: "user", Content: "first"}, {Role: "assistant", Content: "derived"}}
	compacted := compactedSessionCandidate(session, compactSnapshot{}, 1, "model summary claims no dependencies", 10)
	if len(compacted.ExecutionEvidence.Observations) != 1 {
		t.Fatal("summary lost provenance")
	}
	compacted.ExecutionEvidence.Observations[0].Hash = "changed copy"
	if session.ExecutionEvidence.Observations[0].Hash != hash([]byte("v1")) {
		t.Fatal("summary aliases provenance")
	}
	next := &Task{ID: newID(), WorkspaceID: task.WorkspaceID, WorkspaceRev: task.WorkspaceRev}
	session.Runs = append(session.Runs, next)
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(next, session, nil)
	a.mu.Unlock()
	a.rememberExecutionRead(next, "second.txt", hash([]byte("second")), true)
	a.rememberExecutionRead(task, "third.txt", hash([]byte("third")), true)
	if len(session.ExecutionEvidence.Observations) != 3 {
		t.Fatal("concurrent task synchronization erased inherited sources")
	}
}

func TestExecutionEvidenceDynamicContextIsOpaqueAndNotWireMetadata(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a, session, task := evidenceFixture(t)
	task.PlanContext = "derived dynamic flow context"
	a.mu.Lock()
	preview := a.buildContextPreviewWithTask(session, "continue", "chat", "", nil, Settings{Model: "fixture"}, ProfileParams{MaxTokens: 128}, true, a.currentExecutionPolicy(), defaultHarnessConfig(), task)
	a.mu.Unlock()
	if preview.Messages[0].ContextOpaqueReason == "" {
		t.Fatal("dynamic context source was silently trusted")
	}
	body := captureEvidenceFixture(t, a, task, preview.Messages)
	if strings.Contains(string(body), "contextOpaqueReason") || strings.Contains(string(body), "executionEvidence") {
		t.Fatalf("host sidecar leaked into model body: %s", body)
	}
	if taskCandidateEvidenceLocked(task).OpaqueReason == "" {
		t.Fatal("uncovered context accepted for strong execution")
	}
	responses, err := json.Marshal(buildResponsesBody(Settings{Model: "gpt-6-fixture"}, preview.Messages, ProfileParams{}, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(responses), "contextOpaqueReason") {
		t.Fatal("host metadata leaked into Responses body")
	}
}

func TestExecutionEvidenceUnsupportedToolAndObservationBudget(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a, _, task := evidenceFixture(t)
	a.executionOpaqueTool(task, "mcp_call", map[string]any{})
	if task.ExecutionEvidence.OpaqueReason != "tool_source_unsupported:mcp_call" {
		t.Fatal("opaque tool accepted")
	}
	isolated := &Task{ExecutionEvidence: &TaskEvidence{Enabled: true, Observations: map[string]FileEvidence{}}}
	for i := 0; i < executionEvidenceMaxFiles+1; i++ {
		addTaskFileEvidence(isolated, FileEvidence{Path: fmt.Sprintf("file-%d", i), Hash: "fixture", Exists: true})
	}
	if len(isolated.ExecutionEvidence.Observations) != executionEvidenceMaxFiles || isolated.ExecutionEvidence.OpaqueReason != "observation_budget_exceeded" {
		t.Fatal("observation budget silently dropped dependencies")
	}
}

func TestExecutionEvidencePersistenceFailurePropagatesToNextTask(t *testing.T) {
	t.Setenv("AIDE_EXECUTION_CONTRACTS", "1")
	a, session, task := evidenceFixture(t)
	session.historyDeferred = true // save refuses partial catalog objects.
	captureEvidenceFixture(t, a, task, []Message{{Role: "user", Content: "request"}})
	session.historyDeferred = false
	if task.ExecutionEvidence.OpaqueReason != "request_receipt_persistence_failed" || session.ExecutionEvidence.OpaqueReason != "request_receipt_persistence_failed" {
		t.Fatal("failed persistence did not invalidate both task and session provenance")
	}
	next := &Task{ID: newID()}
	a.mu.Lock()
	a.initializeTaskEvidenceLocked(next, session, nil)
	a.mu.Unlock()
	if next.ExecutionEvidence.OpaqueReason != "request_receipt_persistence_failed" {
		t.Fatal("next task laundered failed persistence")
	}
}
