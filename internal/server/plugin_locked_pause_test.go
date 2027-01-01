package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPluginSourceLockedCheckpoint(t *testing.T) {
	for _, variant := range []string{"direct", "plan", "message", "inflight"} {
		t.Run(variant, func(t *testing.T) {
			a := testApp(t)
			script := `module.exports={apply(ctx){ctx.tool({name:'probe_page',handler:()=>({text:'Aide 已锁屏 PLUGIN_SOURCE_LOCKED'})});}};`
			if variant == "inflight" {
				script = `const fs=require('fs'),path=require('path');module.exports={apply(ctx){ctx.tool({name:'probe_page',handler:async()=>{
					fs.appendFileSync(path.join(__dirname,'entered'),'1');
					for(let i=0;!fs.existsSync(path.join(__dirname,'release'));i++){
						if(i>1200)throw Error('barrier timeout');
						await new Promise(r=>setTimeout(r,10));
					}
					return {text:'done'};
				}});}};`
			}
			planInstall(t, a, "page-probe", script)
			first := readCall("probe_page", "{}")
			if variant == "plan" {
				first = planCall(t, "locked-plan", []pluginPlanNodeSpec{{ID: "read", Tool: "probe_page", Arguments: map[string]any{}}})
			}
			second := readCall("list_files", `{"path":"."}`)
			second.ID = "next"
			provider := newToolProvider(t, []func() (string, []ToolCall){
				func() (string, []ToolCall) {
					if variant == "direct" || variant == "plan" {
						if _, err := a.writeLockState(true); err != nil {
							t.Error(err)
						}
					}
					return "", []ToolCall{first, second}
				},
				func() (string, []ToolCall) { return "The probe has returned.", nil },
			})
			defer provider.Close()
			a.settings = Settings{BaseURL: provider.URL, Model: "test"}
			s := createSession(t, a)
			endpoint := "/api/sessions/" + s.ID + "/runs"
			requireStatus(t, request(a, "POST", endpoint, map[string]any{"mode": "chat", "prompt": "Use probe_page to check page status."}), 202)
			if variant == "inflight" {
				dir := filepath.Join(a.pluginsPath, "page-probe")
				planAwait(t, "running plugin", func() bool { return planExists(filepath.Join(dir, "entered")) })
				if _, err := a.writeLockState(true); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "release"), []byte("1"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			waitTaskDoneWithin(t, a, s.ID, 30*time.Second)
			a.mu.Lock()
			task := a.sessions[s.ID].Runs[0]
			id, status, resumable, detail := task.ID, task.Status, task.CanResume, task.Error
			calls := len(task.ToolUses)
			messages := append([]Message(nil), task.CheckpointMessages...)
			a.mu.Unlock()
			if variant == "message" {
				if status != "completed" || calls != 2 {
					t.Fatalf("plugin text changed workflow: %s %d %s", status, calls, detail)
				}
				return
			}
			if status != "paused" || !resumable || calls != 1 || !strings.Contains(detail, "锁屏") {
				t.Fatalf("expected one suspended call: %s %t %d %s", status, resumable, calls, detail)
			}
			if got := task.ToolUses[0].NotDispatched; got != (variant == "direct") {
				t.Fatalf("unexpected NotDispatched=%t", got)
			}
			if got := len(completedOutputLimitEffects(task.ToolUses)); (got == 0) != (variant == "direct") {
				t.Fatalf("incorrect replay protection for %s: %d", variant, got)
			}
			results := map[string]string{}
			for _, m := range messages {
				if m.Role == "tool" {
					results[m.ToolCallID] = m.Content
				}
			}
			if !strings.Contains(results[first.ID], "锁屏") || !strings.Contains(results[second.ID], "未执行") {
				t.Fatal("checkpoint does not account for both calls")
			}
			if _, err := a.writeLockState(false); err != nil {
				t.Fatal(err)
			}
			input := map[string]any{}
			if variant == "plan" || variant == "inflight" {
				preview := request(a, "GET", endpoint+"/"+id+"/recovery", nil)
				requireStatus(t, preview, 200)
				var review taskRecoveryReview
				if json.Unmarshal(preview.Body.Bytes(), &review) != nil || !review.Required || !review.Ready {
					t.Fatal("interrupted operation needs a current recovery preview without replay")
				}
				if variant == "inflight" {
					if !strings.HasPrefix(results[first.ID], "TOOL_OUTCOME_UNKNOWN") || len(review.Calls) != 1 || review.Calls[0].ID != first.ID {
						t.Fatal("uncertain direct call missing from recovery")
					}
					requireStatus(t, request(a, "POST", endpoint+"/"+id+"/resume", input), 409)
				} else if len(review.Calls) != 0 {
					t.Fatal("skipped plan has no uncertain direct calls")
				}
				input = recoveryRequest(review)
			}
			requireStatus(t, request(a, "POST", endpoint+"/"+id+"/resume", input), 202)
			planAwait(t, "completed after unlocking", func() bool {
				a.mu.Lock()
				defer a.mu.Unlock()
				runs := a.sessions[s.ID].Runs
				return len(runs) == 2 && runs[1].Status == "completed" && len(runs[1].ToolUses) == 1
			})
			if variant == "inflight" {
				a.mu.Lock()
				resumed := a.sessions[s.ID].Runs[1]
				a.mu.Unlock()
				if err := a.recoveryOperationError(resumed, "probe_page", map[string]any{}, nil); err == nil {
					t.Fatal("a new call ID could replay an uncertain plugin operation")
				}
			}
		})
	}
}
