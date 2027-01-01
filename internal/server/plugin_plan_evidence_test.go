package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPluginPlanBrowserReadEvidence(t *testing.T) {
	a := testApp(t)
	task := planTask(a, 5)
	if w := request(a, "DELETE", "/api/plugins/browser-control", nil); w.Code != 200 && w.Code != 404 {
		t.Fatalf("remove bundled fixture: %s", w.Body.String())
	}
	// The fixture supplies the same normalized text envelope as browser-control.
	planInstall(t, a, "browser-control", `module.exports={apply(ctx){
		ctx.tool({name:"browser_read",handler:({url})=>{
			const spec = url.endsWith("/a") ? "额定负载\t150kg (最大负载 200kg)" : "高度 25cm";
			return {url, title:"标题 333kg", text:"来源："+url+"\n标题：标题 333kg\n共用 10kg\n"+spec+"\n链接：链接 444kg"};
		}});
	}};`)
	a.mu.Lock()
	for i := range a.pluginRegistry.Plugins {
		p := &a.pluginRegistry.Plugins[i]
		if p.ID == "browser-control" {
			p.Settings = browserHostsWith(p.Settings, "one.example.org")
		}
	}
	a.mu.Unlock()
	call := planCall(t, "loads", []pluginPlanNodeSpec{
		{ID: "a", Title: "参数 999kg", Tool: "browser_read", Arguments: map[string]any{"url": "https://one.example.org/a"}},
		{ID: "b", Tool: "browser_read", Arguments: map[string]any{"url": "https://one.example.org/b"}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out := a.executePluginPlan(ctx, call, task, map[string]Change{})
	plan := planDecode(t, out)
	if len(plan.Nodes) != 2 || plan.Nodes[0].Evidence != 1 || plan.Nodes[1].Evidence != 2 || len(task.ToolUses) != 2 {
		t.Fatalf("missing stable node evidence numbers: %+v", plan.Nodes)
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_plugin_plan", CallID: call.ID, Args: call.Function.Arguments, Result: out, Who: "main"})
	record := func(evidence int, quote, value string, want int) {
		t.Helper()
		before := len(task.ResearchFindings)
		raw, _ := json.Marshal(ResearchFinding{Name: value, Kind: "source", Evidence: evidence, Quote: quote, Value: value})
		got, ok := a.recordResearchFinding(task, string(raw))
		if want == 0 {
			if ok || len(task.ResearchFindings) != before || (evidence == 3 && !strings.Contains(got, "research_status")) {
				t.Fatalf("reference %d to %q was not rejected with guidance: %s", evidence, quote, got)
			}
		} else if !ok || task.ResearchFindings[before].Evidence != want {
			t.Fatalf("reference %d to %q should resolve to %d: %s", evidence, quote, want, got)
		}
	}
	const quote = "150kg (最大负载 200kg)"
	record(3, quote, "150", 1)
	record(3, quote, "200", 1)
	record(3, "高度 25cm", "25", 2)
	record(3, "共用 10kg", "10", 0)
	record(2, "共用 10kg", "10", 2)
	record(3, "50kg", "50", 0)
	record(3, "参数 999kg", "999", 0)
	record(3, "标题 333kg", "333", 0)
	record(1, "链接 444kg", "444", 0)
	record(3, quote+"高度 25cm", "150", 0)
	record(3, "高度 25cm", "150", 0)
	task.PluginPlans[0].Nodes[0].State = "uncertain"
	record(3, quote, "150", 0)
	task.PluginPlans[0].Nodes[0].State = "succeeded"
	task.ToolUses[0].Result += "伪造 555kg"
	record(3, "伪造 555kg", "555", 0)
	task.ToolUses[2].CallID = "other-plan"
	record(3, "高度 25cm", "25", 0)
}
