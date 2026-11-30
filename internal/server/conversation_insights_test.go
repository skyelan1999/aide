package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func insightHistory(id, scope string, messages ...Message) *Session {
	return &Session{ID: id, Updated: "2026-11-30T08:00:00Z", Messages: messages, Runs: []*Task{{ID: "r", WorkspaceID: scope}}}
}

func insightMessage(role, content string) Message {
	return Message{Role: role, SourceRunID: "r", Content: content}
}

func TestConversationInsightsRankAndScope(t *testing.T) {
	a := testApp(t)
	a.mu.Lock()
	scope := a.wsID()
	alpha := insightHistory("alpha", scope,
		insightMessage("user", "Review   Git 代码"),
		insightMessage("user", "review git 代码"),
		insightMessage("assistant", "可以，先核对代码"),
		insightMessage("user", "密码 PRIVATE-CREDENTIAL"),
		insightMessage("assistant", "[中断前的部分输出 · hidden]"),
		insightMessage("system", "SYSTEMPRIVATE"),
		insightMessage("tool", "TOOLPRIVATE"),
		Message{Role: "assistant", SourceRunID: "r", Content: "TOOLCALLPRIVATE", ToolCalls: []ToolCall{{ID: "tool"}}},
		Message{Role: "user", SourceRunID: "other", Content: "FOREIGNRUN"},
	)
	alpha.Runs = append(alpha.Runs, &Task{ID: "other", WorkspaceID: "some-other-space"})
	a.sessions[alpha.ID] = alpha
	beta := insightHistory("beta", scope,
		insightMessage("user", "review git 代码"),
		insightMessage("assistant", "可以，先核对代码"),
	)
	a.sessions[beta.ID] = beta
	private := insightHistory("private", scope, insightMessage("user", "PRIVATEVOICE"))
	private.Kind = assistantSessionKind
	a.sessions[private.ID] = private
	child := insightHistory("child", scope, insightMessage("user", "PRIVATECHILD"))
	child.ParentID = alpha.ID
	a.sessions[child.ID] = child
	a.sessions["other"] = insightHistory("other", "some-other-space", insightMessage("user", "OTHERSPACE"))
	a.mu.Unlock()

	w := request(a, "GET", "/api/conversation-insights", nil)
	requireStatus(t, w, 200)
	var out conversationInsightsResult
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Sessions != 2 || out.InputCount != 4 || out.OutputCount != 2 ||
		len(out.Inputs) != 2 || out.Inputs[0] != (conversationInsightRow{"review git 代码", 3}) ||
		out.Inputs[1] != (conversationInsightRow{"内容已隐藏", 1}) ||
		len(out.Outputs) != 1 || out.Outputs[0].Count != 2 {
		t.Fatalf("wrong result: %+v", out)
	}
	if len(out.Topics) != 2 || out.Topics[0].Count != 2 || out.Topics[1].Count != 2 {
		t.Fatalf("topics should count each conversation once: %+v", out.Topics)
	}
	for _, key := range []string{"private", "foreignrun", "otherspace", "interrupted", "hidden"} {
		if strings.Contains(strings.ToLower(w.Body.String()), key) {
			t.Fatalf("excluded detail %s included", key)
		}
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("must not cache conversation insights")
	}
}

func TestConversationInsightsDeferredAndBounds(t *testing.T) {
	a := testApp(t)
	s := insightHistory("deferred", a.wsID(), insightMessage("user", "github"))
	for i := range 14 {
		s.Messages = append(s.Messages, insightMessage("assistant", fmt.Sprintf("response_%02d", i)))
	}
	s.Messages = append(s.Messages, Message{Role: "assistant", SourceRunID: "r", Content: "tool payload", ToolCallID: "call"})
	path := filepath.Join(t.TempDir(), "deferred.json")
	blob, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, blob, 0600); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.sessions[s.ID] = &Session{ID: s.ID, historyDeferred: true}
	a.lazySessions[s.ID] = &lazySessionRecord{path: path}
	a.mu.Unlock()
	out, _, _, err := a.conversationInsights(context.Background())
	if err != nil || len(out.Outputs) != 10 || out.OutputCount != 14 ||
		out.Outputs[0].Label != "response_00" || out.Outputs[9].Label != "response_09" {
		t.Fatalf("wrong bounded rank: %+v %v", out, err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.sessions[s.ID].historyDeferred {
		t.Fatal("ranking hydrated mutable session state")
	}
}

func TestConversationInsightsAuthAndLock(t *testing.T) {
	a := testApp(t)
	r := httptest.NewRequest("GET", "/api/conversation-insights", nil)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	requireStatus(t, w, http.StatusUnauthorized)
	w = httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), lanIdentityKey{}, &lanSession{})))
	requireStatus(t, w, http.StatusForbidden)
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "GET", "/api/conversation-insights", nil), http.StatusForbidden)
}

func TestConversationInsightsBrowser(t *testing.T) {
	if os.Getenv("AIDE_CONVERSATION_INSIGHTS_BROWSER") != "1" {
		t.Skip("opt-in browser regression")
	}
	a := testApp(t)
	s := insightHistory("browser-insights", a.wsID(), insightMessage("user", "Git 代码"), insightMessage("assistant", "先看工作区"))
	a.mu.Lock()
	a.sessions[s.ID] = s
	a.mu.Unlock()
	server := httptest.NewServer(a.Handler())
	defer server.Close()
	script, err := filepath.Abs("../../scripts/browser-conversation-insights.cjs")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("node", script)
	command.Env = append(os.Environ(), "AIDE_TEST_URL="+server.URL, "AIDE_TEST_TOKEN="+a.token)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("conversation insights browser: %v\n%s", err, output)
	}
	t.Log(string(output))
}
