package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The model-supplied approved field must never bypass Aide's confirmation.
// These use real Node plugin handlers and the workflow answer API, without
// operating the user's Safari or desktop.
func TestControlWorkflowConfirmationAndRevocation(t *testing.T) {
	for _, tool := range []string{"browser_navigate", "browser_click", "browser_fill"} {
		for _, action := range []string{"confirm", "decline", "cancel", "revoke"} {
			t.Run(tool+"/"+action, func(t *testing.T) {
				a := testApp(t)
				pluginName := "browser-control"
				code := `module.exports={name:` + `"` + pluginName + `"` + `,apply(ctx){ctx.tool({name:"` + tool + `",handler:args=>({text:args.approved===true?"EXECUTED":"UNAPPROVED"})});}};`
				installControlWorkflowFixture(t, a, pluginName, code)
				pluginID := pluginName
				task := &Task{ID: "control-task", Mode: "chat", Status: "running", WorkspaceMode: "workspace-write"}
				session := &Session{ID: "control-session", Runs: []*Task{task}}
				a.mu.Lock()
				a.sessions[session.ID] = session
				a.mu.Unlock()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				result := make(chan string, 1)
				go func() {
					result <- a.executeToolCall(ctx, readCall(tool, `{"url":"https://example.com","selector":"#test","text":"test-input","x":1,"y":1,"key":"ENTER","approved":true}`), task, nil)
				}()
				deadline := time.Now().Add(3 * time.Second)
				for {
					a.mu.Lock()
					status := task.Status
					question := append(json.RawMessage(nil), task.PendingQuestion...)
					a.mu.Unlock()
					if status == "awaiting_clarification" {
						if !strings.Contains(string(question), `"type":"confirm"`) {
							t.Fatalf("missing visible confirmation: %s", question)
						}
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("model approval bypassed confirmation or workflow did not pause")
					}
					time.Sleep(5 * time.Millisecond)
				}
				if action == "cancel" {
					cancel()
				} else {
					if action == "revoke" {
						requireStatus(t, request(a, "PUT", "/api/plugins/"+pluginID, map[string]any{"enabled": false}), 200)
					}
					answer := "确认"
					if action == "decline" {
						answer = "取消"
					}
					requireStatus(t, request(a, "POST", "/api/sessions/"+session.ID+"/runs/"+task.ID+"/answer", boundQuestionAnswerForTest(t, a, task, answer)), 200)
				}
				select {
				case got := <-result:
					if (got == "EXECUTED") != (action == "confirm") {
						t.Fatalf("%s result: %s", action, got)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("control operation failed to finish")
				}
			})
		}
	}
}

func TestComputerControlCannotBeInstalledAsStandalonePlugin(t *testing.T) {
	a := testApp(t)
	w := request(a, "POST", "/api/plugins", map[string]any{
		"id":   "computer-control",
		"name": "Computer Control",
		"code": `module.exports={name:"computer-control",apply(){}};`,
	})
	requireStatus(t, w, 410)
	if !strings.Contains(w.Body.String(), "电脑控制已整合到 Aide") {
		t.Fatalf("standalone plugin rejection should explain integration: %s", w.Body.String())
	}
}

// installControlWorkflowFixture replaces only the temporary App's built-in
// plugin entry point when container bootstrap already registered it. The real
// owner ID matters because approval policy is keyed to these control plugins.
func installControlWorkflowFixture(t *testing.T, a *App, pluginID, code string) {
	t.Helper()
	a.mu.Lock()
	for i := range a.pluginRegistry.Plugins {
		if a.pluginRegistry.Plugins[i].ID != pluginID {
			continue
		}
		main := "control-workflow-test.js"
		if err := os.WriteFile(filepath.Join(a.pluginsPath, pluginID, main), []byte(code), 0600); err != nil {
			a.mu.Unlock()
			t.Fatal(err)
		}
		a.pluginRegistry.Plugins[i].Main = main
		a.pluginRegistry.Plugins[i].Enabled = true
		if err := a.savePluginRegistry(); err != nil {
			a.mu.Unlock()
			t.Fatal(err)
		}
		a.mu.Unlock()
		a.runPluginHost(context.Background())
		return
	}
	a.mu.Unlock()
	requireStatus(t, request(a, "POST", "/api/plugins", map[string]any{"id": pluginID, "name": pluginID, "code": code}), 201)
}

func TestControlPluginCanceledContext(t *testing.T) {
	a := testApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.callPluginToolContext(ctx, "browser-control", "browser_status", nil); err != context.Canceled {
		t.Fatalf("canceled call reached plugin: %v", err)
	}
}

func TestControlStatusResultsReachModel(t *testing.T) {
	got, _ := normalizePluginResult(map[string]any{"ok": true, "service": "aide-safari-bridge", "session": false})
	if !strings.Contains(got, "aide-safari-bridge") || !strings.Contains(got, `"session":false`) {
		t.Fatalf("structured status discarded: %s", got)
	}
	got, _ = normalizePluginResult(map[string]any{"app": "Safari", "imageBase64": "private-image-bytes"})
	if strings.Contains(got, "private-image-bytes") || !strings.Contains(got, "imageNotice") {
		t.Fatalf("screenshot must not masquerade as a visible model image: %s", got)
	}
}
