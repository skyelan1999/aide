package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMCPPPExplicitScope(t *testing.T) {
	a := testApp(t)
	a.mu.Lock()
	a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins, PluginManifest{ID: mcpPPPlugin, Enabled: true, ManagedLicenseCore: true, PackageSHA256: strings.Repeat("e", 64)})
	a.pluginSurface = []byte(`{"plugins":[{"id":"professional-project","tools":[{"name":"pp_open","parameters":{"properties":{"referenceRequest":{}}}},{"name":"pp_update","parameters":{"properties":{"referenceRequest":{}}}}]}]}`)
	for _, id := range []string{"one", "two", "hidden"} {
		src := Source{ID: id, Type: "pp365", Enabled: true, RW: id != "two", Config: SourceConfig{URL: "https://example.invalid/share/" + id, PPFile: id + ".pp", PPWrite: true}}
		if id == "hidden" {
			src.AIHiddenWorkspaces = []string{a.wsID()}
		}
		a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, src)
		if err := a.storePP365Locked(id, &pp365Registration{grant: pp365Grant{URL: src.Config.URL, Token: "test-only", CanWrite: true}}); err != nil {
			t.Fatal(err)
		}
	}
	ws := a.wsID()
	a.mu.Unlock()
	send := func(path, secret string, p any, want int) map[string]any {
		encoded, _ := json.Marshal(p)
		r := mcpTestRequest(a, http.MethodPost, path, "127.0.0.1:49111", "localhost:8098", "http://localhost:8098", secret, string(encoded))
		if r.Code != want {
			t.Fatalf("want %d got %d: %s", want, r.Code, r.Body.String())
		}
		var result map[string]any
		json.Unmarshal(r.Body.Bytes(), &result)
		return result
	}
	admin := func(p map[string]any, status int) map[string]any { return send(localMCPAdminPath, a.token, p, status) }
	admin(map[string]any{"action": "enable", "consent": true}, 200)
	tools := []string{"pp_list_references", "pp_open", "pp_verify"}
	issue := map[string]any{"action": "token", "tools": tools, "workspaceId": ws}
	admin(issue, 400)
	issue["ppReferences"] = []string{"source:one"}
	admin(issue, 400)
	issue["consent"] = true
	for _, id := range []string{"workspace", "source:hidden", "one", "source:missing"} {
		issue["ppReferences"] = []string{id}
		admin(issue, 400)
	}
	issue["ppReferences"] = []string{"source:one"}
	issue["tools"] = append(tools, "pp_save")
	admin(issue, 400)
	admin(map[string]any{"action": "set_mode", "mode": "read-write", "consent": true}, 200)
	issue["ppReferences"] = []string{"source:two"}
	admin(issue, 400)
	issue["ppReferences"] = []string{"source:one"}
	token := admin(issue, 200)["token"].(string)
	rpc := func(name string, args any, want int) string {
		out := send(localMCPPath, token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}, want)
		b, _ := json.Marshal(out)
		return string(b)
	}
	result := rpc("pp_list_references", map[string]any{}, 200)
	if !strings.Contains(result, "one.pp") || strings.Contains(result, "two.pp") || strings.Contains(result, "test-only") || strings.Contains(result, "example.invalid") {
		t.Fatal(result)
	}
	for _, arg := range []map[string]any{{"referenceId": "source:two"}, {"referenceId": "source:one", "path": "other.pp"}, {"referenceId": "workspace"}} {
		if got := rpc("pp_open", arg, 200); !strings.Contains(got, "isError") {
			t.Fatal(got)
		}
	}
	if got := rpc("pp_save", map[string]any{"referenceId": "source:one", "expectedVersion": "old", "draftId": "missing"}, 200); !strings.Contains(got, "isError") {
		t.Fatal(got)
	}
	// Changing a selected source, the installed plugin or its policy invalidates
	// delivery, even when the client has a previously valid opaque reference ID.
	a.mu.Lock()
	var src *Source
	for i := range a.sourceRegistry.Sources {
		if a.sourceRegistry.Sources[i].ID == "one" {
			src = &a.sourceRegistry.Sources[i]
		}
	}
	src.RW = false
	a.mu.Unlock()
	rpc("pp_list_references", map[string]any{}, 401)
	a.mu.Lock()
	src.RW = true
	var plugin *PluginManifest
	for i := range a.pluginRegistry.Plugins {
		if a.pluginRegistry.Plugins[i].ID == mcpPPPlugin {
			plugin = &a.pluginRegistry.Plugins[i]
		}
	}
	plugin.PackageSHA256 = strings.Repeat("a", 64)
	a.mu.Unlock()
	rpc("pp_list_references", map[string]any{}, 401)
	a.mu.Lock()
	plugin.PackageSHA256 = strings.Repeat("e", 64)
	a.mu.Unlock()
	issue["tools"] = tools
	token = admin(issue, 200)["token"].(string)
	result = rpc("pp_list_references", map[string]any{}, 200)
	if !strings.Contains(result, `"writable":false`) {
		t.Fatal("read grant must not declare writable capability", result)
	}
	a.mu.Lock()
	a.wsRevision++
	a.mu.Unlock()
	rpc("pp_list_references", map[string]any{}, 401)
	admin(map[string]any{"action": "revoke"}, 200)
	rpc("pp_list_references", map[string]any{}, 401)
	// Rebuild a permanent grant after clearing all in-memory state, then
	// make sure even a same-name replacement with new credentials is rejected.
	issue["permanent"], issue["software"], issue["name"] = true, "QA", "PP scope"
	token = admin(issue, 200)["token"].(string)
	clearRuntime := func() {
		a.localMCP.mu.Lock()
		a.cancelLocalMCPConnectionsLocked()
		a.localMCP.mu.Unlock()
	}
	clearRuntime()
	result = rpc("pp_list_references", map[string]any{}, 200)
	if !strings.Contains(result, "one.pp") || strings.Contains(result, "two.pp") {
		t.Fatal("scope changed on restore")
	}
	clearRuntime()
	a.mu.Lock()
	err := a.storePP365Locked("one", &pp365Registration{grant: pp365Grant{URL: src.Config.URL, Token: "replacement-test-only", CanWrite: true}})
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	rpc("pp_list_references", map[string]any{}, 401)

}
func TestMCPPPArgsAndProposalBinding(t *testing.T) {
	tool := mcpPPDefinition("pp_update_scheme")
	args := map[string]any{"referenceId": "source:synthetic", "schemeId": "s1", "expectedVersion": "v1", "expectedRevision": 1, "reason": "test", "operations": []any{map[string]any{"action": "setMarkdown", "nodeId": "architecture", "markdown": strings.Repeat("x", 18000)}}}
	encoded, _ := json.Marshal(args)
	if _, err := tool.arguments(encoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"project", "savePath", "fileSource", "saveSource", "command", "path", "unsafe"} {
		args[key] = "override"
		encoded, _ = json.Marshal(args)
		if _, err := tool.arguments(encoded); err == nil {
			t.Fatal(key)
		}
		delete(args, key)
	}
	a := testApp(t)
	g := &localMCPGrant{ctx: context.Background(), tools: map[string]bool{"pp_open": true}}
	if a.localMCPGrantToolAvailable(g, "pp_open") {
		t.Fatal("legacy token received PP scope")
	}
}

func TestMCPPPSchemaBoundsAndReceipts(t *testing.T) {
	for _, raw := range []string{
		`{"referenceId":"source:a","offset":-1}`,
		`{"referenceId":"source:a","limit":51}`,
		`{"referenceId":"source:a","limit":0}`,
		`{"referenceId":"source:a","section":"other"}`,
		`{"referenceId":"source:a","schemeId":" "}`,
		`{"referenceId":"source:a","nodeId":true}`,
	} {
		if _, err := mcpPPDefinition("pp_read_scheme").arguments(json.RawMessage(raw)); err == nil {
			t.Error("accepted", raw)
		}
	}
	a := testApp(t)
	a.mu.Lock()
	defer a.mu.Unlock()
	receipt := &mcpPPState{sessionID: "session", proposalID: "proposal"}
	digest := strings.Repeat("6", 64)
	change := Change{Project: &projectOutput{SHA256: digest}, VerifiedVersion: "published"}
	task := &Task{ID: "proposal", Status: "awaiting_approval", Files: []Change{change}}
	a.sessions[receipt.sessionID] = &Session{ID: receipt.sessionID, Runs: []*Task{task}}
	if ok, pending, _ := a.mcpPPStatusLocked(receipt); ok || !pending {
		t.Fatal("pending proposal treated as committed")
	}
	task.Status = "completed"
	task.Files[0].Applied = true
	if ok, pending, _ := a.mcpPPStatusLocked(receipt); ok || pending {
		t.Fatal("missing digest accepted")
	}
	task.Files[0].VerifiedHash = digest
	if ok, pending, version := a.mcpPPStatusLocked(receipt); !ok || pending || version != "published" {
		t.Fatal("lost approved version")
	}
	a.sessions[receipt.sessionID].Deleted = true
	if ok, pending, _ := a.mcpPPStatusLocked(receipt); ok || pending {
		t.Fatal("deleted proposal verified")
	}
}
