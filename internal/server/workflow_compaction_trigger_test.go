package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// P0-4.1：压缩触发点前移的判定规则。三条性质必须同时成立：
//  1. 未接近预算的普通会话不触发（行为不变）；
//  2. 剩余预算不足窗口 20% 时，即使历史估算未过旧 55% 阈值，也在本轮结束前压缩；
//  3. 失败才退避，同一轮内只压一次。
func TestCompactionTriggerDecision(t *testing.T) {
	cases := []struct {
		name    string
		budget  compactionBudget
		trigger bool
	}{
		{
			name:    "healthy_budget_does_not_trigger",
			budget:  compactionBudget{Window: 200000, PromptTokens: 30000, ReplyReserve: 8192, HistoryTokens: 24000, Calibrated: true},
			trigger: false,
		},
		{
			name:    "remaining_budget_low_triggers",
			budget:  compactionBudget{Window: 16000, PromptTokens: 14200, ReplyReserve: 1024, HistoryTokens: 7000, Calibrated: true},
			trigger: true,
		},
		{
			name:    "legacy_threshold_still_triggers",
			budget:  compactionBudget{Window: 200000, PromptTokens: 40000, ReplyReserve: 8192, HistoryTokens: 115000},
			trigger: true,
		},
		{
			name:    "uncalibrated_estimate_uses_allowance",
			budget:  compactionBudget{Window: 16000, PromptTokens: 7000 + compactRequestAllowance, ReplyReserve: 1024, HistoryTokens: 7000},
			trigger: true,
		},
		{
			name:    "zero_window_never_triggers",
			budget:  compactionBudget{Window: 0, PromptTokens: 1, HistoryTokens: 1},
			trigger: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := compactionTrigger(tc.budget)
			if got != tc.trigger {
				t.Fatalf("trigger = %t (%s), want %t", got, reason, tc.trigger)
			}
			if got && reason == "" {
				t.Fatal("trigger must explain itself")
			}
		})
	}
}

// 大窗口 + 中等历史：旧规则（55% 窗口）不触发，剩余预算充足，也不该触发。
func TestCompactionBudgetLeavesSmallSessionsAlone(t *testing.T) {
	a := testApp(t)
	s := createSession(t, a)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		parallelReply(w, `{"goal":"unused","constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`)
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 200000}}}
	a.mu.Lock()
	s = a.sessions[s.ID]
	for i := 0; i < 4; i++ {
		s.Messages = append(s.Messages,
			Message{Role: "user", Content: strings.Repeat("user context ", 300)},
			Message{Role: "assistant", Content: strings.Repeat("assistant context ", 300)},
		)
	}
	s.Runs = append(s.Runs, &Task{ID: "run-1", Model: "test", ContextAnchor: &ContextUsageAnchor{
		ContextWindow: 200000,
		Usage:         TokenUsage{Prompt: 30000, Completion: 500, Model: "test"},
	}})
	if err := a.save(s); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.settings = cfg
	a.mu.Unlock()

	a.maybeAutoCompact(context.Background(), s, cfg, "small-session-run")
	if got := calls.Load(); got != 0 {
		t.Fatalf("healthy session must not call the summarizer, calls=%d", got)
	}
	a.mu.Lock()
	folded := s.CompactedMessages
	a.mu.Unlock()
	if folded != 0 {
		t.Fatalf("healthy session was compacted: folded=%d", folded)
	}
}

// 工具 schema 很重的窗口：历史只有 ~7k（远低于 16k 的 55% 阈值 = 8800），
// 但实测 prompt 已占 14.2k，剩余不足 5%。旧规则会等到超限后补救，新规则本轮就压。
func TestAutoCompactionFiresBeforeWindowIsExhausted(t *testing.T) {
	a := testApp(t)
	s := createSession(t, a)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		parallelReply(w, `{"goal":"keep continuity","constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`)
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 16000}}}
	a.mu.Lock()
	s = a.sessions[s.ID]
	for i := 0; i < 10; i++ {
		s.Messages = append(s.Messages,
			Message{Role: "user", Content: strings.Repeat("user context ", 100)},
			Message{Role: "assistant", Content: strings.Repeat("assistant context ", 100)},
		)
	}
	s.Runs = append(s.Runs, &Task{ID: "run-1", Model: "test", ContextAnchor: &ContextUsageAnchor{
		ContextWindow: 16000,
		Usage:         TokenUsage{Prompt: 14200, Completion: 300, Model: "test"},
	}})
	if err := a.save(s); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.settings = cfg
	history := sessionContextTokens(s)
	a.mu.Unlock()

	// 前提校验：该会话在旧阈值下不会触发，只有剩余预算规则能解释这次压缩。
	if history > autoCompactThreshold(16000) {
		t.Fatalf("fixture must stay under the legacy threshold: %d > %d", history, autoCompactThreshold(16000))
	}
	if history <= compactKeepTokens {
		t.Fatalf("fixture must exceed the keep budget so a fold exists: %d <= %d", history, compactKeepTokens)
	}

	a.maybeAutoCompact(context.Background(), s, cfg, "pre-budget-run")
	if got := calls.Load(); got == 0 {
		t.Fatal("low remaining budget did not trigger compaction before the window was exhausted")
	}
	a.mu.Lock()
	folded, compact := s.CompactedMessages, s.Compact
	a.mu.Unlock()
	if folded == 0 || compact == "" {
		t.Fatalf("compaction did not fold history: folded=%d compact=%q", folded, compact)
	}
}

// 同一轮内的第二个触发点必须合并：已经压过就不再折叠，也不再请求模型。
func TestAutoCompactionMergesTriggersWithinOneRun(t *testing.T) {
	a := testApp(t)
	s := createSession(t, a)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		parallelReply(w, `{"goal":"keep continuity","constraints":[],"decisions":[],"files":[],"facts":[],"evidence":[],"pending":[]}`)
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 16000}}}
	a.mu.Lock()
	s = a.sessions[s.ID]
	for i := 0; i < 10; i++ {
		s.Messages = append(s.Messages,
			Message{Role: "user", Content: strings.Repeat("user context ", 100)},
			Message{Role: "assistant", Content: strings.Repeat("assistant context ", 100)},
		)
	}
	s.Runs = append(s.Runs, &Task{ID: "run-1", Model: "test", ContextAnchor: &ContextUsageAnchor{
		ContextWindow: 16000,
		Usage:         TokenUsage{Prompt: 14200, Completion: 300, Model: "test"},
	}})
	if err := a.save(s); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.settings = cfg
	a.mu.Unlock()

	a.maybeAutoCompact(context.Background(), s, cfg, "one-run")
	first := calls.Load()
	a.mu.Lock()
	foldedFirst := s.CompactedMessages
	a.mu.Unlock()
	if first == 0 || foldedFirst == 0 {
		t.Fatalf("first trigger did not compact: calls=%d folded=%d", first, foldedFirst)
	}

	a.maybeAutoCompact(context.Background(), s, cfg, "one-run")
	if got := calls.Load(); got != first {
		t.Fatalf("second trigger in the same run re-ran the summarizer: calls=%d want %d", got, first)
	}
	a.mu.Lock()
	foldedSecond := s.CompactedMessages
	a.mu.Unlock()
	if foldedSecond != foldedFirst {
		t.Fatalf("second trigger folded again: %d -> %d", foldedFirst, foldedSecond)
	}
}

// 退避只在真实失败后生效：失败一次后同会话同模型的自动触发被冷却挡住，
// 且不会因为另一次触发点（新的 taskID）而提前重试。
func TestAutoCompactionBacksOffOnlyAfterRealFailure(t *testing.T) {
	a := testApp(t)
	s := createSession(t, a)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "fixture-secret-provider-detail", http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "test", Models: []ModelRef{{ID: "test", ContextWindow: 16000}}}
	a.mu.Lock()
	s = a.sessions[s.ID]
	for i := 0; i < 4; i++ {
		s.Messages = append(s.Messages,
			Message{Role: "user", Content: strings.Repeat("user context ", 900)},
			Message{Role: "assistant", Content: strings.Repeat("assistant context ", 900)},
		)
	}
	if err := a.save(s); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.settings = cfg
	original := cloneCompactMessages(s.Messages)
	a.mu.Unlock()

	a.maybeAutoCompact(context.Background(), s, cfg, "failing-run")
	if got := calls.Load(); got != compactionMaxAttempts {
		t.Fatalf("failed attempt calls=%d, want bounded %d", got, compactionMaxAttempts)
	}
	a.mu.Lock()
	state := a.contextCompactionCircuits[compactionCircuitKey{sessionID: s.ID, model: cfg.Model}]
	cooledMessages := cloneCompactMessages(s.Messages)
	a.mu.Unlock()
	if state.failures != 1 || !state.retryAfter.After(time.Now()) {
		t.Fatalf("failure did not open a cooldown: %+v", state)
	}
	if !compactSnapshotMatches(cooledMessages, original) {
		t.Fatal("failed compaction changed the source history")
	}

	// 新的 taskID 也只是同一轮之外的另一次入口；冷却期内不得重试。
	a.maybeAutoCompact(context.Background(), s, cfg, "another-run")
	if got := calls.Load(); got != compactionMaxAttempts {
		t.Fatalf("cooldown allowed an immediate retry: calls=%d", got)
	}

	// 冷却到期后允许半开探测：清掉退避时间再触发，应真的再次请求。
	a.mu.Lock()
	state.retryAfter = time.Now().Add(-time.Second)
	a.contextCompactionCircuits[compactionCircuitKey{sessionID: s.ID, model: cfg.Model}] = state
	a.mu.Unlock()
	a.maybeAutoCompact(context.Background(), s, cfg, "probe-run")
	if got := calls.Load(); got <= compactionMaxAttempts {
		t.Fatalf("half-open probe did not retry: calls=%d", got)
	}
}
