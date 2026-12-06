package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeterministicCompactLedgerKeepsRunAliveOnSummarizerFailure(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "修复 sglang/python/sglang/srt/function_call/base_format_detector.py 的流式顺序"},
		{Role: "assistant", Content: "先读文件，再跑 runner"},
		{Role: "tool", Content: "12/12 passed\nreplay ok"},
	}
	out, err := deterministicCompactLedger(messages, "")
	if err != nil {
		t.Fatalf("fallback ledger error: %v", err)
	}
	var ledger map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &ledger); err != nil {
		t.Fatalf("fallback ledger is not JSON: %v (%s)", err, out)
	}
	for _, key := range []string{"goal", "constraints", "decisions", "files", "facts", "evidence", "pending"} {
		if _, ok := ledger[key]; !ok {
			t.Fatalf("missing field %q in %s", key, out)
		}
	}
	var parsed deterministicLedger
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(parsed.Goal, "base_format_detector.py") {
		t.Fatalf("goal should keep the pinned request, got %q", parsed.Goal)
	}
	if len(parsed.Files) != 1 || !strings.Contains(parsed.Files[0], "base_format_detector.py") {
		t.Fatalf("files extraction wrong: %v", parsed.Files)
	}
	if len(parsed.Facts) != 2 {
		t.Fatalf("facts must come from tool output lines only, got %v", parsed.Facts)
	}
	if len(parsed.Evidence) != 1 || !strings.Contains(parsed.Evidence[0], "确定性摘录") {
		t.Fatalf("evidence must label the fallback origin, got %v", parsed.Evidence)
	}
}

func TestDeterministicCompactLedgerUsesPinnedGoalAndRejectsEmptyHistory(t *testing.T) {
	if _, err := deterministicCompactLedger(nil, ""); err == nil {
		t.Fatal("empty history must not produce a ledger")
	}
	out, err := deterministicCompactLedger([]Message{{Role: "assistant", Content: "闲聊"}}, "写测试报告到 /tmp/report.md")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var parsed deterministicLedger
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if parsed.Goal != "写测试报告到 /tmp/report.md" {
		t.Fatalf("pinned goal must win, got %q", parsed.Goal)
	}
	if len(parsed.Files) != 1 {
		t.Fatalf("path extraction from goal failed: %v", parsed.Files)
	}
}

func TestLenientCompactionSummaryFallsBackInsteadOfFailing(t *testing.T) {
	a := testApp(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "not json"}}}})
	}))
	defer provider.Close()
	source := []Message{{Role: "user", Content: "修复 sglang/python/sglang/srt/function_call/base_format_detector.py"}, {Role: "tool", Content: "0/12 passed"}}
	out, err := a.buildCompactionSummaryLenient(context.Background(), source, Settings{BaseURL: provider.URL, Model: "test"}, "", "")
	if err != nil {
		t.Fatalf("lenient compaction must not fail the run: %v", err)
	}
	var ledger deterministicLedger
	if err := json.Unmarshal([]byte(out), &ledger); err != nil {
		t.Fatalf("fallback must be a ledger JSON: %v", err)
	}
	if len(ledger.Evidence) == 0 || !strings.Contains(ledger.Evidence[0], "确定性摘录") {
		t.Fatalf("fallback must label its origin, got %v", ledger.Evidence)
	}
}

func TestStrictCompactionStillRejectsMalformedSummary(t *testing.T) {
	a := testApp(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "not json"}}}})
	}))
	defer provider.Close()
	source := []Message{{Role: "user", Content: "keep this history"}}
	if _, err := a.buildCompactionSummary(context.Background(), source, Settings{BaseURL: provider.URL, Model: "test"}, ""); err == nil {
		t.Fatal("explicit compaction must keep rejecting malformed summaries")
	}
}
