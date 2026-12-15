package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestQwenOutputLimitRecoveryDisablesThinkingWithoutBudgetChange(t *testing.T) {
	cfg := Settings{
		BaseURL:         "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1",
		Model:           "qwen4-max",
		ReasoningEffort: "high",
	}
	if !qwenOutputLimitRecoveryNeedsNonThinking(cfg) {
		t.Fatal("Qwen high-thinking output-limit recovery should use one non-thinking request")
	}
	params := ProfileParams{MaxTokens: 8192}
	tools := []any{map[string]any{"type": "function"}}
	for _, attempt := range []int{1, 2} {
		body := buildChatBody(qwenOutputLimitRequest(cfg, attempt), []Message{{Role: "user", Content: "continue"}}, params, tools, true)
		if enabled, ok := body["enable_thinking"].(bool); !ok || enabled != (attempt == 2) {
			t.Fatalf("attempt %d enable_thinking = %#v", attempt, body["enable_thinking"])
		}
		if attempt == 2 && body["reasoning_effort"] != "low" {
			t.Fatalf("second attempt must use low reasoning: %#v", body["reasoning_effort"])
		}
		if body["max_tokens"] != 8192 || len(body["tools"].([]any)) != 1 {
			t.Fatalf("attempt %d changed max_tokens or tools", attempt)
		}
	}
	upgraded := outputLimitInstruction([]Message{{Role: "user", Content: qwenOutputLimitNudge}})
	if len(upgraded) != 1 || upgraded[0].Content != outputLimitNudge {
		t.Fatalf("legacy checkpoint nudge not restored to tool-capable mode: %+v", upgraded)
	}
	ordinary := buildChatBody(cfg, []Message{{Role: "user", Content: "continue"}}, params, []any{map[string]any{"type": "function"}}, true)
	if enabled, ok := ordinary["enable_thinking"].(bool); !ok || !enabled || ordinary["reasoning_effort"] != "high" {
		t.Fatalf("ordinary Qwen reasoning selection changed: %#v", ordinary)
	}
	if tools, ok := ordinary["tools"].([]any); !ok || len(tools) != 1 {
		t.Fatalf("ordinary Qwen tools were not restored: %#v", ordinary["tools"])
	}
	cfg.Model = "deepseek-flash"
	if qwenOutputLimitRecoveryNeedsNonThinking(cfg) {
		t.Fatal("non-Qwen recovery must retain its existing reasoning behavior")
	}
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

func TestQwenEmptyLengthContinuesToolsAcrossTwoStalls(t *testing.T) {
	var requests atomic.Int32
	var run = []struct {
		effort string
		event  string
	}{
		{"high", "length"},
		{"off", "unnamed"},
		{"low", "prose"},
		{"high", "read"},
		{"high", "length"},
		{"off", "list"},
		{"high", "done"},
		{"high", "done"}, // Ordinary completion review.
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model          string    `json:"model"`
			Thinking       bool      `json:"enable_thinking"`
			Effort         string    `json:"reasoning_effort"`
			ThinkingBudget int       `json:"thinking_budget"`
			MaxTokens      int       `json:"max_tokens"`
			Tools          []any     `json:"tools"`
			Messages       []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		n := int(requests.Add(1))
		if n > len(run) {
			t.Errorf("unexpected request %d", n)
			w.WriteHeader(500)
			return
		}
		step := run[n-1]
		effort := body.Effort
		if !body.Thinking {
			effort = "off"
		} else if effort == "" {
			effort = "high"
			if body.ThinkingBudget > 0 && body.ThinkingBudget <= 4096 {
				effort = "low"
			}
		}
		if body.Model != "qwen4-max" || effort != step.effort || len(body.Tools) == 0 || body.MaxTokens != 32768 {
			t.Errorf("request %d model=%s effort=%s tools=%d max=%d", n, body.Model, effort, len(body.Tools), body.MaxTokens)
		}
		if n == 5 || n == 6 {
			found := false
			for _, m := range body.Messages {
				found = found || m.Role == "tool" && m.ToolCallID == "read-proof"
			}
			if !found {
				t.Errorf("request %d lost the completed read receipt", n)
			}
		}
		switch step.event {
		case "length":
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"reasoning_content":"fixture"}}]}`, `{"choices":[{"delta":{},"finish_reason":"length"}]}`})
		case "unnamed":
			call := readCall("", `{}`)
			call.ID = "invalid"
			outputLimitSSECalls(w, []ToolCall{call})
		case "prose":
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"下一步读取资料。"},"finish_reason":"stop"}]}`})
		case "read", "list":
			call := readCall("read_file", `{"path":"fixture.md"}`)
			call.ID = "read-proof"
			if step.event == "list" {
				call = readCall("list_files", `{"path":"."}`)
				call.ID = "list-proof"
			}
			outputLimitSSECalls(w, []ToolCall{call})
		case "done":
			sseSeq(w, w.(http.Flusher), []string{`{"choices":[{"delta":{"content":"已核对资料。"},"finish_reason":"stop"}]}`})
		}
	}))
	defer srv.Close()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	base := http.DefaultTransport
	http.DefaultTransport = responsesTestTransport{target, base}
	t.Cleanup(func() { http.DefaultTransport = base })
	a := testApp(t)
	a.settings.Models = []ModelRef{{ID: "qwen4-max", ContextWindow: 1_000_000}}
	if err := os.WriteFile(filepath.Join(a.workPath, "fixture.md"), []byte("evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	task := &Task{ID: newID(), Mode: "chat", Profile: "default", Status: "running", Prompt: "核对资料", Steer: make(chan string, 4), Steps: []Step{{Name: "chat", Status: "running"}}}
	registerHarnessFixtureTask(t, a, task)
	cfg := Settings{BaseURL: "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", Model: "qwen4-max", ReasoningEffort: "high"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _, err := a.toolLoop(ctx, cfg, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 8192}, builtinTools, task, nil, 0)
	if err != nil || out != "已核对资料。" || requests.Load() != int32(len(run)) || len(task.ToolUses) != 2 {
		t.Fatalf("requests=%d tool receipts=%d out=%q err=%v", requests.Load(), len(task.ToolUses), out, err)
	}
}

func TestBailianFlashRecoveryOutputBudget(t *testing.T) {
	const endpoint = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	input := []Message{{Role: "user", Content: "fixture"}, {Role: "user", Content: outputLimitNudge}}
	for _, tc := range []struct {
		name, base, model, profile string
		budget, remaining, want    int
	}{
		{"default", endpoint, "deepseek-v4.1-flash-1017", "default", 8192, 40000, 32768},
		{"context cap", endpoint, "deepseek-v4.1-flash-1017", "default", 8192, 9000, 9000},
		{"no room to expand", endpoint, "deepseek-v4.1-flash-1017", "default", 8192, 8192, 8192},
		{"custom", endpoint, "deepseek-v4.1-flash-1017", "custom", 8192, 40000, 8192},
		{"explicit budget", endpoint, "deepseek-v4.1-flash-1017", "default", 16384, 40000, 16384},
		{"different provider", "https://proxy.example/v1", "deepseek-v4.1-flash-1017", "default", 8192, 40000, 8192},
		{"different model", endpoint, "mimo-v2.6-flash", "default", 8192, 40000, 8192},
		{"qwen4 max", endpoint, "qwen4-max", "default", 8192, 40000, 32768},
		{"qwen4 max context cap", endpoint, "qwen4-max", "default", 8192, 20000, 20000},
		{"qwen4 max custom", endpoint, "qwen4-max", "custom", 8192, 40000, 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Settings{BaseURL: tc.base, Model: tc.model}
			window := estimateProviderRequestPromptTokens(cfg, input, nil) + tc.remaining
			if got := recoveryMaxTokens(cfg, tc.profile, tc.budget, window, input, nil); got != tc.want {
				t.Fatalf("max_tokens=%d, want %d", got, tc.want)
			}
		})
	}
}

func TestVolcengineFlashRecoveryOutputBudget(t *testing.T) {
	const endpoint = "https://ark.cn-beijing.volces.com/api/v3"
	input := []Message{{Role: "user", Content: "fixture"}, {Role: "user", Content: outputLimitNudge}}
	for _, tc := range []struct {
		name, base, model, effort, profile string
		budget, remaining, want            int
	}{
		{"default high", endpoint, volcengineDeepSeekFlashModel, "high", "default", 8192, 40000, 32768},
		{"context cap", endpoint, volcengineDeepSeekFlashModel, "high", "default", 8192, 9000, 9000},
		{"no room to expand", endpoint, volcengineDeepSeekFlashModel, "high", "default", 8192, 8192, 8192},
		{"custom profile", endpoint, volcengineDeepSeekFlashModel, "high", "custom", 8192, 40000, 8192},
		{"explicit budget", endpoint, volcengineDeepSeekFlashModel, "high", "default", 16384, 40000, 16384},
		{"low reasoning", endpoint, volcengineDeepSeekFlashModel, "low", "default", 8192, 40000, 8192},
		{"wrong endpoint", "https://api.deepseek.com/v1", volcengineDeepSeekFlashModel, "high", "default", 8192, 40000, 8192},
		{"wrong path", "https://ark.cn-beijing.volces.com/api/v2", volcengineDeepSeekFlashModel, "high", "default", 8192, 40000, 8192},
		{"wrong model", endpoint, "deepseek-v4-1-flash-economy-261017", "high", "default", 8192, 40000, 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Settings{BaseURL: tc.base, Model: tc.model, ReasoningEffort: tc.effort}
			window := estimateProviderRequestPromptTokens(cfg, input, nil) + tc.remaining
			got := recoveryMaxTokens(cfg, tc.profile, tc.budget, window, input, nil)
			if got != tc.want {
				t.Fatalf("recovery max_tokens=%d, want %d", got, tc.want)
			}
			if tc.name == "default high" {
				body := buildChatBody(cfg, input, ProfileParams{MaxTokens: got}, nil, true)
				thinking, ok := body["thinking"].(map[string]string)
				if body["max_tokens"] != 32768 || body["reasoning_effort"] != "high" || !ok || thinking["type"] != "enabled" {
					t.Fatalf("Ark request body lost high-thinking recovery settings: %#v", body)
				}
			}
		})
	}
}
