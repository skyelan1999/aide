package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func outputLimitSSECalls(w http.ResponseWriter, calls []ToolCall) {
	var items []map[string]any
	for i, c := range calls {
		items = append(items, map[string]any{"index": i, "id": c.ID, "type": "function", "function": c.Function})
	}
	data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": items}, "finish_reason": "tool_calls"}}})
	sseSeq(w, w.(http.Flusher), []string{string(data)})
}

func TestEmptyLengthCheckpointResumeRealEndpoint(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string    `json:"model"`
			Stream   bool      `json:"stream"`
			Messages []Message `json:"messages"`
			Tools    []any     `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if !body.Stream {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "fixture title"}}}})
			return
		}
		if body.Model != "mimo-v2.6-flash" {
			t.Error("unexpected provider model", body.Model)
		}
		n := requests.Add(1)
		hasNudge := false
		reads := 0
		reused := false
		for _, m := range body.Messages {
			if m.Content == outputLimitNudge {
				hasNudge = true
			}
			if m.Role == "tool" {
				if strings.HasPrefix(m.ToolCallID, "original-read-") {
					reads++
				}
				reused = reused || strings.Contains(m.Content, "RECOVERY_ALREADY_RECORDED")
			}
			if strings.Contains(m.Content, "不要再调用工具") {
				t.Error("forced premature summary")
			}
		}
		if (n >= 4 && n <= 7) && (!hasNudge || len(body.Tools) == 0 || reads != 10) {
			t.Errorf("request %d lost checkpoint evidence/nudge/tools: %v %d %d", n, hasNudge, len(body.Tools), reads)
		}
		switch n {
		case 1:
			call := readCall("write_file", `{"path":"draft.md","content":"draft"}`)
			call.ID = "original-draft"
			outputLimitSSECalls(w, []ToolCall{call})
		case 2:
			calls := make([]ToolCall, 0, 10)
			for i := 0; i < 10; i++ {
				call := readCall("read_file", fmt.Sprintf(`{"path":"read-%d.md"}`, i))
				call.ID = fmt.Sprintf("original-read-%d", i)
				calls = append(calls, call)
			}
			outputLimitSSECalls(w, calls)
		case 3, 4:
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"reasoning_content":"fixture reasoning only"}}]}`, `{"choices":[{"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":50,"completion_tokens":8,"total_tokens":58}}`})
		case 5:
			duplicate := readCall("write_file", `{ "content": "draft", "path": "draft.md" }`)
			duplicate.ID = "repeated-draft"
			newWrite := readCall("write_file", `{"path":"read-0.md","content":"new proposal"}`)
			newWrite.ID = "new-write"
			outputLimitSSECalls(w, []ToolCall{duplicate, newWrite})
		case 6, 7: // Final output and the ordinary post-write completion review.
			if !reused {
				t.Error("no reused tool receipt returned to model")
			}
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"两份修改提案已生成，尚未写入磁盘，等待审批。"},"finish_reason":"stop"}]}`})
		default:
			t.Errorf("unexpected provider request %d", n)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	a := testApp(t)
	a.settings.BaseURL, a.settings.Model = srv.URL, "mimo-v2.6-flash"
	a.settings.Models = nil
	a.settings.ModelProviders = nil
	a.approvalPolicy.Enabled = false
	for i := 0; i < 10; i++ {
		p := filepath.Join(a.workPath, fmt.Sprintf("read-%d.md", i))
		if err := os.WriteFile(p, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	session := &Session{ID: "output-limit-session"}
	task := &Task{ID: "output-limit-run", Mode: "chat", Prompt: "用读取证据准备两份修改提案", Status: "running", Model: "mimo-v2.6-flash", Strategy: "manual", Profile: "default", WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: "local", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 4)}
	session.Runs = []*Task{task}
	a.sessions[session.ID] = session
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg, _ := settingsForSelectedModel(a.settings, task.Model)
	a.execute(ctx, session, task, cfg, []Message{{Role: "user", Content: task.Prompt}}, nil, map[string]Change{}, ProfileParams{})
	if task.Status != "paused" || !task.CanResume || task.CheckpointStep != "chat" || task.OutputLimitRecovery != outputLimitPaused || requests.Load() != 4 {
		t.Fatalf("not a bounded recoverable pause: %s %v %s %s requests=%d error=%s", task.Status, task.CanResume, task.CheckpointStep, task.OutputLimitRecovery, requests.Load(), task.Error)
	}
	if len(task.ToolUses) != 11 || len(task.Files) != 1 || task.Files[0].Applied || len(task.OutputLimitReads) != 10 {
		t.Fatal("lost completed reads or pending draft")
	}
	if task.Usage.Total < 116 {
		t.Fatal("provider's real empty-response usage was discarded")
	}
	raw, err := os.ReadFile(SessionPath(a.dataPath, session.ID, "active"))
	var persisted Session
	if err != nil || json.Unmarshal(raw, &persisted) != nil || len(persisted.Runs) != 1 || persisted.Runs[0].OutputLimitRecovery != outputLimitPaused || len(persisted.Runs[0].CheckpointMessages) < 12 {
		t.Fatalf("pause and evidence not durable: %v", err)
	}
	endpoint := "/api/sessions/" + session.ID + "/runs/" + task.ID + "/resume"
	a.settings.BaseURL = "http://127.0.0.1:1"
	requireStatus(t, request(a, "POST", endpoint, map[string]any{}), 409)
	if requests.Load() != 4 {
		t.Fatal("provider drift was allowed to make a model request")
	}
	a.settings.BaseURL = srv.URL
	w := request(a, "POST", endpoint, map[string]any{})
	requireStatus(t, w, 202)
	var resumed Task
	if err := json.Unmarshal(w.Body.Bytes(), &resumed); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		cur := session.Runs[len(session.Runs)-1]
		data, _ := json.Marshal(cur)
		status := cur.Status
		a.mu.Unlock()
		if status == "running" {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		_ = json.Unmarshal(data, &resumed)
		break
	}
	if resumed.Status != "awaiting_approval" || resumed.ResumedFrom != task.ID || len(resumed.Files) != 2 || len(resumed.ToolUses) != 12 || requests.Load() != 7 {
		t.Fatalf("unexpected resume: status=%q files=%d tools=%d calls=%d error=%s", resumed.Status, len(resumed.Files), len(resumed.ToolUses), requests.Load(), resumed.Error)
	}
	if resumed.Files[1].BaseHash != hash([]byte("original")) || resumed.Files[0].Applied || resumed.Files[1].Applied {
		t.Fatal("draft or revalidated read/approval boundary lost")
	}
	if b, _ := os.ReadFile(filepath.Join(a.workPath, "read-0.md")); string(b) != "original" {
		t.Fatal("resumed proposal was applied without approval")
	}
	if _, err := os.Stat(filepath.Join(a.workPath, "draft.md")); !os.IsNotExist(err) {
		t.Fatal("previous pending file was created")
	}
}

func TestEmptyLengthRestoredReadRequiresUnchangedFileAndRoot(t *testing.T) {
	a := testApp(t)
	p := "changed.md"
	target := filepath.Join(a.workPath, p)
	if err := os.WriteFile(target, []byte("snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	task := &Task{WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, OutputLimitReads: map[string]outputLimitReadEvidence{p: {p, hash([]byte("snapshot"))}}}
	a.mu.Lock()
	a.restoreOutputLimitReadsLocked(task)
	a.mu.Unlock()
	if _, ok, err := a.proposalBase(task, p, nil); err != nil || !ok {
		t.Fatalf("unchanged read could not resume: %v", err)
	}
	task.WorkspaceRev++
	if _, ok, err := a.proposalBase(task, p, nil); err == nil || ok {
		t.Fatal("workspace revision drift admitted persisted evidence")
	}
	task.WorkspaceRev--
	task.AgentRoot.ContainerAbs = "/some-independent-child-root"
	if _, ok, err := a.proposalBase(task, p, nil); err == nil || ok {
		t.Fatal("wrong root admitted persisted evidence")
	}
	task.AgentRoot.ContainerAbs = ""
	otherPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherPath, p), []byte("snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	otherRoot, err := os.OpenRoot(otherPath)
	if err != nil {
		t.Fatal(err)
	}
	defer otherRoot.Close()
	if _, ok, err := a.proposalBase(task, p, nil, otherRoot); err == nil || ok {
		t.Fatal("hash match under a different root admitted persisted evidence")
	}
	if err := os.WriteFile(target, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.proposalBase(task, p, nil); err == nil || ok {
		t.Fatal("stale evidence admitted a changed file")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.proposalBase(task, p, nil); err == nil || ok {
		t.Fatal("stale evidence admitted a deleted file as a new file")
	}
	a.rememberWorkspaceRead(task, p, []byte("fresh read"))
	if v, ok, err := a.proposalBase(task, p, nil); err != nil || !ok || v.BaseHash != hash([]byte("fresh read")) {
		t.Fatal("real fresh read did not supersede checkpoint")
	}
}

func TestEmptyLengthRecoveryDoesNotBlindRetryDifferentProviderError(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !body.Stream {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "fixture title"}}}})
			return
		}
		if requests.Add(1) == 1 {
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{},"finish_reason":"length"}]}`})
			return
		}
		http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	cfg := Settings{BaseURL: srv.URL, Model: "mimo-v2.6-flash"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, chain, err := a.toolLoop(ctx, cfg, []Message{{Role: "user", Content: "fixture"}}, ProfileParams{}, nil, task, nil, 0)
	if reqs := requests.Load(); reqs != 2 || out != "" || !errors.Is(err, errDeliveryIncomplete) || !strings.Contains(err.Error(), "503") {
		t.Fatalf("requests=%d out=%q error=%v", reqs, out, err)
	}
	if task.OutputLimitRecovery != outputLimitPaused || len(task.CheckpointMessages) == 0 || len(chain) == 0 || chain[len(chain)-1].Content != outputLimitNudge {
		t.Fatalf("lost recoverable context: status=%s messages=%d", task.OutputLimitRecovery, len(task.CheckpointMessages))
	}
}

func TestFlashHighRecoveryOutputBudget(t *testing.T) {
	cfg := Settings{Model: "deepseek-flash", ReasoningEffort: "high"}
	input := []Message{{Role: "user", Content: "test"}}
	n := estimateProviderPromptTokens(input, nil)
	for _, tc := range []struct {
		profile             string
		budget, space, want int
	}{
		{"default", 8192, 60000, 32768}, {"default", 8192, 10000, 10000}, {"default", 8192, 8192, 8192},
		{"precise", 8192, 60000, 8192}, {"custom", 8192, 60000, 8192}, {"default", 4096, 60000, 4096},
	} {
		if got := recoveryMaxTokens(cfg, tc.profile, tc.budget, n+tc.space, input, nil); got != tc.want {
			t.Fatalf("profile=%s budget=%d space=%d got=%d want=%d", tc.profile, tc.budget, tc.space, got, tc.want)
		}
	}
	cfg.ReasoningEffort = "off"
	if got := recoveryMaxTokens(cfg, "default", 8192, 65536, input, nil); got != 8192 {
		t.Fatal(got)
	}
}

func TestFlashHighRecoveryAccountsForReplayedReasoning(t *testing.T) {
	cfg := Settings{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-flash", ReasoningEffort: "high"}
	reason := &deepSeekReasoning{Model: cfg.Model, Text: strings.Repeat("synthetic reasoning ", 1400)}
	input := []Message{{Role: "user", Content: "fixture"}, {Role: "assistant", Content: "earlier result", DeepSeekReasoning: reason}, {Role: "user", Content: outputLimitNudge}}
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "fixture"}}}
	base := estimateProviderPromptTokens(input, tools)
	const remaining = 9000
	window := base + deepSeekReasoningTokens(reason) + remaining
	got := recoveryMaxTokens(cfg, "default", maxTokensDefault, window, input, tools)
	wire, err := json.Marshal(buildChatBody(cfg, input, ProfileParams{MaxTokens: got}, tools, true))
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		MaxTokens int `json:"max_tokens"`
		Messages  []struct {
			Reasoning string `json:"reasoning_content"`
		}
	}
	if err := json.Unmarshal(wire, &request); err != nil {
		t.Fatal(err)
	}
	if len(request.Messages) != len(input) || request.Messages[1].Reasoning != reason.Text || request.MaxTokens != remaining {
		t.Fatalf("recovery request max_tokens=%d, want %d with retained reasoning on wire", request.MaxTokens, remaining)
	}
	if got := recoveryMaxTokens(cfg, "custom", maxTokensDefault, window, input, tools); got != maxTokensDefault {
		t.Fatalf("custom request max_tokens=%d, want %d", got, maxTokensDefault)
	}
	cfg.BaseURL = "https://proxy.example/v1"
	want := min(4*maxTokensDefault, window-base)
	if got := recoveryMaxTokens(cfg, "default", maxTokensDefault, window, input, tools); got != want {
		t.Fatalf("proxy does not replay reasoning: max_tokens=%d, want %d", got, want)
	}
}

func TestFlashHighEmptyLengthRetriesWithLargerBudget(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
			Stream    bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if !body.Stream {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "fixture"}}}})
			return
		}
		round := n.Add(1)
		want := 8192
		if round == 2 {
			want = 32768
		}
		if body.MaxTokens != want {
			t.Errorf("request %d max_tokens=%d want=%d", round, body.MaxTokens, want)
		}
		switch round {
		case 1:
			sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{},"finish_reason":"length"}]}`)
		case 2:
			outputLimitSSECalls(w, []ToolCall{readCall("list_files", `{"path":"."}`)})
		default:
			sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`)
		}
	}))
	defer srv.Close()
	a := testApp(t)
	cfg := Settings{BaseURL: srv.URL, Model: "deepseek-flash", ReasoningEffort: "high"}
	a.settings.Models = []ModelRef{{ID: cfg.Model, ContextWindow: 65536}}
	task := &Task{ID: newID(), Mode: "chat", Profile: "default", Status: "running", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 4)}
	registerHarnessFixtureTask(t, a, task)
	out, _, err := a.toolLoop(context.Background(), cfg, []Message{{Role: "user", Content: "list files"}}, ProfileParams{MaxTokens: 8192}, nil, task, map[string]Change{}, 0)
	if err != nil || out != "done" || n.Load() < 3 {
		t.Fatalf("out=%q requests=%d err=%v", out, n.Load(), err)
	}
}
