package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func readToolCall(id, name, args string) ToolCall {
	call := ToolCall{ID: id}
	call.Function.Name = name
	call.Function.Arguments = args
	return call
}

func TestParallelReadOnlyToolBatchEligibility(t *testing.T) {
	task := &Task{WorkspaceMode: "local"}
	readBatch := []ToolCall{
		readToolCall("r1", "read_file", `{"path":"internal/server/a.go"}`),
		readToolCall("r2", "read_file", `{"path":"internal/server/b.go"}`),
	}
	if !parallelReadOnlyToolBatchEligible(task, readBatch) {
		t.Fatal("independent local workspace reads should be eligible")
	}
	docxBatch := []ToolCall{
		readToolCall("docx-a", "docx_structure", `{"path":"docs/a.docx"}`),
		readToolCall("docx-b", "docx_structure", `{"path":"docs/b.docx"}`),
	}
	if !parallelReadOnlyToolBatchEligible(task, docxBatch) {
		t.Fatal("independent local DOCX structure reads should be eligible")
	}
	semanticBatch := []ToolCall{
		readToolCall("semantic-a", "semantic_search", `{"query":"approval concurrency"}`),
		readToolCall("semantic-b", "semantic_search", `{"query":"workspace recovery"}`),
	}
	if !parallelReadOnlyToolBatchEligible(task, semanticBatch) {
		t.Fatal("independent local semantic queries should be eligible")
	}
	textBatch := []ToolCall{
		readToolCall("text-a", "search_text", `{"query":"approval","path":"internal/server"}`),
		readToolCall("text-b", "search_text", `{"query":"recovery","path":"docs"}`),
	}
	if !parallelReadOnlyToolBatchEligible(task, textBatch) {
		t.Fatal("independent local text searches should be eligible")
	}
	mixedBatch := []ToolCall{readBatch[0], textBatch[0], docxBatch[0], semanticBatch[0]}
	if !parallelReadOnlyToolBatchEligible(task, mixedBatch) {
		t.Fatal("a mixed batch of independent local reads should be eligible")
	}
	if parallelReadOnlyToolBatchEligible(&Task{WorkspaceMode: ""}, readBatch) {
		t.Fatal("an unset workspace mode must stay serial")
	}
	for name, calls := range map[string][]ToolCall{
		"single":               {readBatch[0]},
		"mutation":             {readBatch[0], readToolCall("w", "write_file", `{}`)},
		"remote source":        {readBatch[0], readToolCall("s", "read_file", `{"path":"x","source":"reference"}`)},
		"malformed arguments":  {readBatch[0], readToolCall("bad", "read_file", `{`)},
		"invalid DOCX path":    {docxBatch[0], readToolCall("bad-docx", "docx_structure", `{"path":"../outside.docx"}`)},
		"non-DOCX structure":   {docxBatch[0], readToolCall("txt", "docx_structure", `{"path":"notes.txt"}`)},
		"comment operation":    {docxBatch[0], readToolCall("comments", "docx_list_comments", `{"path":"docs/a.docx"}`)},
		"empty semantic query": {semanticBatch[0], readToolCall("empty", "semantic_search", `{"query":" "}`)},
		"unregistered read":    {readBatch[0], readToolCall("memory", "read_memory", `{}`)},
		"read-only but serial": {readBatch[0], readToolCall("docs", "document_search", `{"query":"x"}`)},
	} {
		if parallelReadOnlyToolBatchEligible(task, calls) {
			t.Fatalf("%s batch must stay serial", name)
		}
	}
	tooMany := make([]ToolCall, maxParallelReadOnlyToolCalls+1)
	for i := range tooMany {
		tooMany[i] = readToolCall("read-"+string(rune('a'+i)), "read_file", `{"path":"file.txt"}`)
	}
	if parallelReadOnlyToolBatchEligible(task, tooMany) {
		t.Fatal("read batches above the concurrency cap must stay serial")
	}
	remote := *task
	remote.WorkspaceMode = "ssh"
	if parallelReadOnlyToolBatchEligible(&remote, readBatch) {
		t.Fatal("SSH reads must stay serial")
	}
	withHook := *task
	withHook.HarnessConfig = &HarnessConfig{Hooks: []HarnessHook{{Enabled: true, Event: "before_tool", Tool: "read_file"}}}
	if parallelReadOnlyToolBatchEligible(&withHook, readBatch) {
		t.Fatal("read hooks require serial execution")
	}
	docxHook := *task
	docxHook.HarnessConfig = &HarnessConfig{Hooks: []HarnessHook{{Enabled: true, Event: "after_tool", Tool: "docx_structure"}}}
	if parallelReadOnlyToolBatchEligible(&docxHook, docxBatch) {
		t.Fatal("DOCX structure hooks require serial execution")
	}
}

func TestSemanticSearchBatchCacheLoadsCorpusOnceConcurrently(t *testing.T) {
	var loads atomic.Int32
	cache := &semanticSearchBatchCache{loadCorpus: func() ([]tfidfDoc, string, string) {
		loads.Add(1)
		return []tfidfDoc{{Path: "notes.txt", Start: 1, End: 1, Text: "approval concurrency workspace recovery", TF: map[string]float64{"approval": 1, "concurrency": 1, "workspace": 1, "recovery": 1}}}, "", ""
	}}
	queries := []string{"approval", "concurrency", "workspace", "recovery", "approval workspace"}
	var wg sync.WaitGroup
	results := make([]string, len(queries))
	for i, query := range queries {
		wg.Add(1)
		go func(i int, query string) {
			defer wg.Done()
			results[i] = cache.search(nil, query, (*os.Root)(nil))
		}(i, query)
	}
	wg.Wait()
	if loads.Load() != 1 {
		t.Fatalf("shared semantic corpus loaded %d times; want once", loads.Load())
	}
	for i, result := range results {
		if !strings.Contains(result, "notes.txt") || !strings.Contains(result, "本地 TF-IDF") {
			t.Fatalf("query %q did not rank against the shared corpus: %q", queries[i], result)
		}
	}
}

func TestExecuteIndexedToolBatchRunsConcurrentlyAndKeepsCallOrder(t *testing.T) {
	calls := []ToolCall{
		readToolCall("slow", "read_file", `{"path":"slow"}`),
		readToolCall("fast", "read_file", `{"path":"fast"}`),
	}
	started := make(chan struct{}, len(calls))
	release := make(chan struct{})
	var active, maximum atomic.Int32
	done := make(chan []string, 1)
	go func() {
		done <- executeIndexedToolBatch(context.Background(), calls, func(_ context.Context, call ToolCall) string {
			current := active.Add(1)
			for old := maximum.Load(); current > old && !maximum.CompareAndSwap(old, current); old = maximum.Load() {
			}
			started <- struct{}{}
			<-release
			active.Add(-1)
			return call.ID
		})
	}()
	for range calls {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("read calls were not started concurrently")
		}
	}
	close(release)
	select {
	case results := <-done:
		if maximum.Load() != 2 || len(results) != 2 || results[0] != "slow" || results[1] != "fast" {
			t.Fatalf("unexpected concurrency/order: max=%d results=%v", maximum.Load(), results)
		}
	case <-time.After(time.Second):
		t.Fatal("read batch did not complete")
	}
}

// Runtime notices may precede the batch. Check the assistant call and its
// adjacent tool results by ID instead of assuming fixed message positions.
func hasOrderedToolBatch(chain []Message, ids ...string) bool {
	for i, message := range chain {
		if message.Role != "assistant" || len(message.ToolCalls) != len(ids) || i+len(ids) >= len(chain) {
			continue
		}
		matches := true
		for j, id := range ids {
			result := chain[i+j+1]
			if message.ToolCalls[j].ID != id || result.Role != "tool" || result.ToolCallID != id {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

func TestToolLoopParallelReadBatchKeepsResultAndAuditOrder(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	if err := a.workspace.WriteFile("a.txt", []byte("alpha"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.workspace.WriteFile("b.txt", []byte("bravo"), 0600); err != nil {
		t.Fatal(err)
	}
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	task.Prompt = "Read both files and compare their contents."
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "read-a", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"a.txt"}`}},
				map[string]any{"id": "read-b", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"b.txt"}`}},
			}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
			return
		}
		parallelReply(w, "a.txt contains alpha; b.txt contains bravo.")
	}))
	defer provider.Close()
	out, chain, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512}, builtinTools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "bravo") || len(task.ToolUses) != 2 || task.ToolUses[0].Tool != "read_file" || !strings.Contains(task.ToolUses[0].Result, "alpha") || !strings.Contains(task.ToolUses[1].Result, "bravo") {
		t.Fatalf("read batch results or audit order lost: out=%q tools=%#v", out, task.ToolUses)
	}
	if !hasOrderedToolBatch(chain, "read-a", "read-b") {
		t.Fatalf("model tool result order changed: %#v", chain)
	}
}

func TestToolExecutionProfileTableDrivesReadOnlyClassification(t *testing.T) {
	// 与改造前 readOnlyTool() 的名单逐项对齐：这次只把来源换成画像表，
	// 副作用分类结果必须一模一样。
	for _, name := range []string{
		"list_files", "read_file", "docx_structure", "semantic_search", "document_search",
		"list_sources", "search_sessions", "get_session", "goal-status", "todo-list",
		"plan-review", "feedback-summary", "subagent-report", "workflow-status",
	} {
		if !readOnlyTool(name) {
			t.Fatalf("%s must stay classified as read-only", name)
		}
		if toolResultSideEffect(name) != "read" {
			t.Fatalf("%s must keep sideEffect=read, got %q", name, toolResultSideEffect(name))
		}
	}
	// search_text 历史上不在只读名单里，本批只收敛并发、不改副作用分类。
	for _, name := range []string{"search_text", "write_file", "run_shell", "read_memory", "native_edit", "unregistered_tool", ""} {
		if readOnlyTool(name) {
			t.Fatalf("%s must not be classified as read-only", name)
		}
		if toolResultSideEffect(name) == "read" {
			t.Fatalf("%s must not report sideEffect=read", name)
		}
	}
}

func TestToolExecutionProfileParallelLimits(t *testing.T) {
	wantCaps := map[string]int{
		"read_file":       10,
		"list_files":      10,
		"semantic_search": 3,
		"docx_structure":  4,
		"search_text":     4,
	}
	for name, wantCap := range wantCaps {
		profile := toolExecutionProfileOf(name)
		if !profile.ParallelReadOnly {
			t.Fatalf("%s must be registered as parallel-capable", name)
		}
		if profile.MaxParallel != wantCap {
			t.Fatalf("%s parallel cap = %d; want %d", name, profile.MaxParallel, wantCap)
		}
		if profile.MaxParallel > maxParallelReadOnlyToolCalls {
			t.Fatalf("%s per-tool cap %d exceeds the batch cap %d", name, profile.MaxParallel, maxParallelReadOnlyToolCalls)
		}
		if !profile.allowsWorkspaceMode("local") {
			t.Fatalf("%s must allow the local workspace mode", name)
		}
		for _, mode := range []string{"ssh", ""} {
			if profile.allowsWorkspaceMode(mode) {
				t.Fatalf("%s must not allow the %q workspace mode", name, mode)
			}
		}
	}
	// 只读但串行 / 未登记的工具不能带并发画像。
	for _, name := range []string{"document_search", "list_sources", "workflow-status", "write_file", "read_memory", ""} {
		profile := toolExecutionProfileOf(name)
		if profile.ParallelReadOnly || profile.MaxParallel > 0 || len(profile.AllowedWorkspaceModes) > 0 {
			t.Fatalf("%s must stay off the concurrent surface: %#v", name, profile)
		}
	}
}

func TestToolBatchSemaphoresUsePerToolLimits(t *testing.T) {
	calls := []ToolCall{
		readToolCall("s1", "semantic_search", `{"query":"a"}`),
		readToolCall("s2", "semantic_search", `{"query":"b"}`),
		readToolCall("s3", "semantic_search", `{"query":"c"}`),
		readToolCall("s4", "semantic_search", `{"query":"d"}`),
		readToolCall("d1", "docx_structure", `{"path":"a.docx"}`),
		readToolCall("d2", "docx_structure", `{"path":"b.docx"}`),
		readToolCall("r1", "read_file", `{"path":"a.go"}`),
		readToolCall("r2", "read_file", `{"path":"b.go"}`),
		readToolCall("docs", "document_search", `{"query":"x"}`),
	}
	sems := toolBatchSemaphores(calls)
	for name, want := range map[string]int{"semantic_search": 3, "docx_structure": 4, "read_file": 10} {
		sem, ok := sems[name]
		if !ok {
			t.Fatalf("%s should get a batch semaphore", name)
		}
		if cap(sem) != want {
			t.Fatalf("%s semaphore cap = %d; want %d", name, cap(sem), want)
		}
	}
	if _, ok := sems["document_search"]; ok {
		t.Fatal("read-only but serial tools must not get a concurrency slot")
	}
	// 单次调用不需要配额。
	if single := toolBatchSemaphores(calls[:1]); len(single) != 0 {
		t.Fatalf("a single call must not allocate capacity: %v", single)
	}
}

func TestExecuteIndexedToolResultBatchEnforcesPerToolCapAndKeepsOrder(t *testing.T) {
	const total = 7 // semantic_search 的上限是 3，超出部分必须排队
	calls := make([]ToolCall, total)
	for i := range calls {
		calls[i] = readToolCall("sem-"+string(rune('a'+i)), "semantic_search", `{"query":"q"}`)
	}
	started := make(chan string, total)
	release := make(chan struct{})
	var active, maximum atomic.Int32
	done := make(chan []ToolResult, 1)
	go func() {
		done <- executeIndexedToolResultBatch(context.Background(), calls, func(_ context.Context, call ToolCall) ToolResult {
			current := active.Add(1)
			for old := maximum.Load(); current > old && !maximum.CompareAndSwap(old, current); old = maximum.Load() {
			}
			started <- call.ID
			<-release
			active.Add(-1)
			return ToolResult{CallID: call.ID, OK: true, Content: call.ID}
		})
	}()
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			t.Fatalf("only %d semantic searches started; want 3 concurrent slots", i)
		}
	}
	select {
	case id := <-started:
		close(release)
		t.Fatalf("semantic_search cap=3 exceeded: %s started while all slots were held", id)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case results := <-done:
		if got := maximum.Load(); got != 3 {
			t.Fatalf("peak semantic_search concurrency = %d; want 3", got)
		}
		if len(results) != total {
			t.Fatalf("got %d results; want %d", len(results), total)
		}
		for i, result := range results {
			if result.CallID != calls[i].ID || result.Content != calls[i].ID {
				t.Fatalf("result %d out of order: %#v", i, result)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("capped batch did not complete")
	}
}

func TestExecuteIndexedToolResultBatchKeepsOrderAcrossToolCaps(t *testing.T) {
	calls := []ToolCall{
		readToolCall("read-a", "read_file", `{"path":"a.go"}`),
		readToolCall("sem-1", "semantic_search", `{"query":"a"}`),
		readToolCall("read-b", "read_file", `{"path":"b.go"}`),
		readToolCall("sem-2", "semantic_search", `{"query":"b"}`),
		readToolCall("docx-1", "docx_structure", `{"path":"a.docx"}`),
	}
	delay := map[string]time.Duration{
		"read_file":       20 * time.Millisecond,
		"semantic_search": time.Millisecond,
		"docx_structure":  time.Millisecond,
	}
	results := executeIndexedToolResultBatch(context.Background(), calls, func(_ context.Context, call ToolCall) ToolResult {
		time.Sleep(delay[call.Function.Name])
		return ToolResult{CallID: call.ID, OK: true, Content: call.Function.Name}
	})
	for i, result := range results {
		if result.CallID != calls[i].ID || result.Content != calls[i].Function.Name {
			t.Fatalf("result %d out of order: %#v", i, result)
		}
	}
}

// TestRemoteWorkspaceReadsStaySerialInBatch 钉住“远程只读当前不进并发批次”。
//
// 画像表注释记录了放开条件：sftpBatch 传输失败会 resetSSHMasterIfUnchanged
// 重建 master，正在读的兄弟调用会拿到 “SSH 连接配置已变化”/broken pipe；
// 仓库内只有 ssh 命令 stub fixture，没有能覆盖“并发读 + master 重建”的
// 集成夹具。等夹具到位、把这些路径的并发用例补上之后，才把远端工具的
// AllowedWorkspaceModes 改成 {"local","ssh"}（配较低上限），并同步改这条用例。
func TestRemoteWorkspaceReadsStaySerialInBatch(t *testing.T) {
	for _, mode := range []string{"ssh", "remote", "sftp"} {
		task := &Task{WorkspaceMode: mode}
		for _, name := range []string{"read_file", "list_files", "search_text", "semantic_search"} {
			call := readToolCall("r1", name, `{"path":"a.go","query":"a"}`)
			batch := []ToolCall{call, readToolCall("r2", name, `{"path":"b.go","query":"b"}`)}
			if parallelReadOnlyToolBatchEligible(task, batch) {
				t.Fatalf("%s reads in %q mode must stay serial", name, mode)
			}
			if toolExecutionProfileOf(name).allowsWorkspaceMode(mode) {
				t.Fatalf("%s must not allow %q mode until remote concurrency is proven", name, mode)
			}
		}
	}
}

func TestToolLoopBatchesLocalSemanticSearches(t *testing.T) {
	a, _, task := parallelFixture(t, 1)
	for name, content := range map[string]string{
		"search-auth.md":     "Approval policy controls authentication boundaries and reviewer decisions.",
		"search-recovery.md": "Workspace recovery restores checkpoints after interrupted execution.",
	} {
		if err := a.workspace.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	task.WorkspaceMode = "local"
	task.WorkspaceID = a.wsID()
	task.Prompt = "Search the workspace for approval policy and recovery checkpoints."
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "search-auth", "type": "function", "function": map[string]any{"name": "semantic_search", "arguments": `{"query":"approval policy authentication"}`}},
				map[string]any{"id": "search-recovery", "type": "function", "function": map[string]any{"name": "semantic_search", "arguments": `{"query":"workspace recovery checkpoint"}`}},
			}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
			return
		}
		parallelReply(w, "Both independent local searches completed.")
	}))
	defer provider.Close()
	out, chain, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{MaxTokens: 512}, builtinTools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Both independent local searches completed") || len(task.ToolUses) != 2 || !strings.Contains(task.ToolUses[0].Result, "search-auth.md") || !strings.Contains(task.ToolUses[1].Result, "search-recovery.md") {
		t.Fatalf("semantic batch results were missing or reordered: out=%q uses=%#v", out, task.ToolUses)
	}
	if !hasOrderedToolBatch(chain, "search-auth", "search-recovery") {
		t.Fatalf("semantic batch changed tool-result order: %#v", chain)
	}
}
