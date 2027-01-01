package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPluginPlanBrowserReadApproval(t *testing.T) {
	a := testApp(t)
	task := planTask(a, 5)
	if w := request(a, "DELETE", "/api/plugins/browser-control", nil); w.Code != 200 && w.Code != 404 {
		t.Fatalf("remove bundled fixture: %s", w.Body.String())
	}
	// No network access. The fixture reports only the hosts seen by this handler.
	planInstall(t, a, "browser-control", `module.exports={apply(ctx){
		ctx.tool({name:"browser_read",handler:()=>({text:JSON.stringify(ctx.settings.allowedHosts||[])})});
	}};`)
	const first = "https://one.example.org/first"
	const denied = "https://one.example.org/other"
	const last = "https://two.example.org/page"
	call := planCall(t, "site-reads", []pluginPlanNodeSpec{
		{ID: "first", Tool: "browser_read", Arguments: map[string]any{"url": first}},
		{ID: "denied", Tool: "browser_read", Arguments: map[string]any{"url": denied}},
		{ID: "last", Tool: "browser_read", Arguments: map[string]any{"url": last}},
		{ID: "private", Tool: "browser_read", Arguments: map[string]any{"url": "https://localhost/"}},
		{ID: "dependent", Tool: "browser_read", Arguments: map[string]any{"url": first}, DependsOn: []string{"denied"}},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan string, 1)
	go func() { done <- a.executeToolCall(ctx, call, task, map[string]Change{}) }()
	for _, tc := range []struct{ url, answer string }{
		{first, "确认"}, {denied, "拒绝"}, {last, "确认"},
	} {
		planAwait(t, "site approval for "+tc.url, func() bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			var q struct{ ApprovalKind, URL string }
			return task.Status == "awaiting_clarification" && json.Unmarshal(task.PendingQuestion, &q) == nil &&
				q.ApprovalKind == "browser-site" && q.URL == tc.url
		})
		requireStatus(t, request(a, "POST", "/api/sessions/plan-session/runs/"+task.ID+"/answer", boundQuestionAnswerForTest(t, a, task, tc.answer)), 200)
	}
	select {
	case result := <-done:
		p := planDecode(t, result)
		if len(p.Nodes) != 5 || p.Nodes[0].State != "succeeded" || p.Nodes[2].State != "succeeded" ||
			p.Nodes[0].Result != `["one.example.org"]` || p.Nodes[2].Result != `["two.example.org"]` {
			t.Fatalf("node-specific hosts not isolated: %+v", p.Nodes)
		}
		if p.Nodes[1].State != "skipped" || !strings.Contains(p.Nodes[1].Error, "未授权") ||
			p.Nodes[3].State != "skipped" || p.Nodes[4].State != "skipped" || len(task.ToolUses) != 2 {
			t.Fatalf("denial or dependency handling: %+v", p.Nodes)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("site approval graph did not finish")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == "browser-control" && (browserHostAllowed("one.example.org", p.Settings) || browserHostAllowed("two.example.org", p.Settings)) {
			t.Fatal("one-time site approval leaked to registry")
		}
	}
}
