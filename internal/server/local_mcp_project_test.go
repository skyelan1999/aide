package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalMCPProjectCapabilities(t *testing.T) {
	a := testApp(t)
	const peer, host, origin = "127.0.0.1:8932", "localhost:8098", "http://localhost:8098"
	post := func(token, route, source string, in map[string]any) *httptest.ResponseRecorder {
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		return mcpTestRequest(a, "POST", route, peer, host, source, token, string(b))
	}
	admin := func(in map[string]any) *httptest.ResponseRecorder {
		return post(a.token, localMCPAdminPath, origin, in)
	}
	selectToken := func(tools, files []string, code int) string {
		w := admin(map[string]any{"action": "token", "tools": tools, "readFiles": files})
		requireStatus(t, w, code)
		if code != 200 {
			return ""
		}
		var data struct{ Token string }
		if json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Token) != 64 {
			t.Fatal("token not issued")
		}
		return data.Token
	}
	rpc := func(token, method string, params any) *httptest.ResponseRecorder {
		return post(token, localMCPPath, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	}
	call := func(token, tool string, args map[string]string) *httptest.ResponseRecorder {
		return rpc(token, "tools/call", map[string]any{"name": tool, "arguments": args})
	}
	data := func(w *httptest.ResponseRecorder) map[string]any {
		requireStatus(t, w, 200)
		var out struct {
			Result struct{ StructuredContent map[string]any }
		}
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Result.StructuredContent == nil {
			t.Fatal(w.Body.String())
		}
		return out.Result.StructuredContent
	}
	denied := func(w *httptest.ResponseRecorder) {
		t.Helper()
		requireStatus(t, w, 200)
		if !strings.Contains(w.Body.String(), `"error"`) {
			t.Fatal(w.Body.String())
		}
	}
	put := func(relative, text string) {
		target := filepath.Join(a.workPath, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	content := strings.Repeat("x", localMCPPreviewMax-1) + "界下一页"
	put("project/part.step", content)
	put("project/another.step", "NOT AUTHORIZED")
	put("project/.credentials", "PRIVATE")
	requireStatus(t, admin(map[string]any{"action": "enable", "consent": true}), 200)
	selectToken([]string{localMCPDraftTool}, nil, 400)
	selectToken([]string{localMCPReadTool}, nil, 400)
	selectToken([]string{localMCPReadTool}, []string{"project"}, 400)
	selectToken([]string{localMCPReadTool}, []string{"project/.credentials"}, 400)
	selectToken([]string{localMCPReadTool}, []string{"../outside"}, 400)
	token := selectToken([]string{localMCPReadTool}, []string{"project/part.step"}, 200)
	list := rpc(token, "tools/list", map[string]any{})
	if !strings.Contains(list.Body.String(), localMCPReadTool) || strings.Contains(list.Body.String(), localMCPDraftTool) {
		t.Fatal(list.Body.String())
	}
	denied(call(token, localMCPReadTool, map[string]string{"path": "project/another.step", "mode": "text"}))
	denied(call(token, localMCPDraftTool, map[string]string{"prompt": "must not start"}))
	r := data(call(token, localMCPReadTool, map[string]string{"path": "project/part.step", "mode": "text"}))
	if r["nextOffset"] != float64(localMCPPreviewMax-1) || r["truncated"] != true || strings.Contains(r["text"].(string), "界") {
		t.Fatal("invalid UTF-8 boundary")
	}
	r = data(call(token, localMCPReadTool, map[string]string{"path": "project/part.step", "mode": "text", "offset": "16383"}))
	if r["text"] != "界下一页" || r["truncated"] != false {
		t.Fatal(r)
	}
	r = data(call(token, localMCPReadTool, map[string]string{"path": "project/part.step", "mode": "sha256"}))
	if r["sha256"] != hash([]byte(content)) {
		t.Fatal(r)
	}
	approved := filepath.Join(a.workPath, "project", "part.step")
	if err := os.Remove(approved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("another.step", approved); err == nil {
		denied(call(token, localMCPReadTool, map[string]string{"path": "project/part.step", "mode": "text"}))
		selectToken([]string{localMCPReadTool}, []string{"project/part.step"}, 400)
	}
	put("project/nested/one.md", "SCOPED TEXT")
	put("project/sensitive.pem", "HIDDEN KEY")
	put("project-other/no.md", "DO NOT READ")
	requireStatus(t, admin(map[string]any{"action": "token", "tools": []string{localMCPReadTool}, "readDirs": []string{"/sources/reference"}, "workspaceId": a.wsID(), "consent": true}), 400)
	requireStatus(t, admin(map[string]any{"action": "token", "tools": []string{localMCPReadTool}, "readDirs": []string{"project/nested/../nested"}, "workspaceId": a.wsID(), "consent": true}), 400)
	scope := admin(map[string]any{"action": "token", "tools": []string{localMCPReadTool}, "readDirs": []string{"project"}, "workspaceId": a.wsID(), "consent": true})
	requireStatus(t, scope, 200)
	requireStatus(t, admin(map[string]any{"action": "token", "tools": []string{localMCPReadTool}, "readDirs": []string{"project"}, "workspaceId": "a-different-workspace", "consent": true}), 400)
	requireStatus(t, admin(map[string]any{"action": "token", "tools": []string{localMCPReadTool}, "readDirs": []string{"project"}, "workspaceId": a.wsID()}), 400)
	var dirGrant struct{ Token string }
	if json.Unmarshal(scope.Body.Bytes(), &dirGrant) != nil || len(dirGrant.Token) != 64 {
		t.Fatal("missing directory grant")
	}
	token = dirGrant.Token
	rows := data(call(token, localMCPReadTool, map[string]string{"path": "project", "mode": "list"}))
	packed, _ := json.Marshal(rows)
	if !strings.Contains(string(packed), "project/nested") || strings.Contains(string(packed), ".credentials") || strings.Contains(string(packed), "sensitive.pem") {
		t.Fatal(string(packed))
	}
	if got := data(call(token, localMCPReadTool, map[string]string{"path": "project/nested/one.md", "mode": "text"})); got["text"] != "SCOPED TEXT" {
		t.Fatal(got)
	}
	for _, p := range []string{"project-other/no.md", "project/.credentials", "project/sensitive.pem", "project/../project-other/no.md"} {
		denied(call(token, localMCPReadTool, map[string]string{"path": p, "mode": "text"}))
	}
	denied(call(token, localMCPReadTool, map[string]string{"path": ".", "mode": "list"}))
	if st, err := os.Lstat(approved); err == nil && st.Mode()&os.ModeSymlink != 0 {
		denied(call(token, localMCPReadTool, map[string]string{"path": "project/part.step", "mode": "text"}))
	}
	whole := admin(map[string]any{"action": "token", "tools": []string{localMCPReadTool}, "readDirs": []string{"."}, "workspaceId": a.wsID(), "consent": true})
	requireStatus(t, whole, 200)
	if json.Unmarshal(whole.Body.Bytes(), &dirGrant) != nil || len(dirGrant.Token) != 64 {
		t.Fatal("missing workspace directory grant")
	}
	token = dirGrant.Token
	if got := data(call(token, localMCPReadTool, map[string]string{"path": ".", "mode": "list"})); got["mode"] != "list" {
		t.Fatal(got)
	}
	if got := data(call(token, localMCPReadTool, map[string]string{"path": "project-other/no.md", "mode": "text"})); got["text"] != "DO NOT READ" {
		t.Fatal(got)
	}
	denied(call(token, localMCPReadTool, map[string]string{"path": "project/sensitive.pem", "mode": "text"}))
	requireStatus(t, admin(map[string]any{"action": "set_mode", "mode": "read-write", "consent": true}), 200)
	requireStatus(t, rpc(token, "tools/list", nil), 401)
	token = selectToken([]string{localMCPDraftTool}, nil, 200)
	draft := data(call(token, localMCPDraftTool, map[string]string{"title": "Fixture", "prompt": "Inspect the disposable drawing"}))
	if draft["status"] != "draft_pending" || draft["started"] != false {
		t.Fatal(draft)
	}
	id := draft["sessionId"].(string)
	a.mu.Lock()
	s := a.sessionLocked(id)
	if len(s.Runs) != 0 || len(s.Messages) != 0 || s.PendingPrompt != "Inspect the disposable drawing" || s.MCPDraftWorkspace != a.wsID() {
		a.mu.Unlock()
		t.Fatal("draft unexpectedly started or was not bound")
	}
	a.mu.Unlock()
	p := "/api/sessions/" + id
	requireStatus(t, post(token, p+"/runs", origin, map[string]any{"mode": "chat", "prompt": "bypass", "mcpDraftReviewed": true}), 401)
	requireStatus(t, request(a, "POST", p+"/runs", map[string]any{"mode": "chat", "prompt": "bypass"}), 403)
	view := request(a, "GET", p, nil)
	requireStatus(t, view, 200)
	if !strings.Contains(view.Body.String(), "Inspect the disposable drawing") {
		t.Fatal(view.Body.String())
	}
	// An authenticated normal workbench send may start only after confirmation.
	// It uses a disposable loopback test provider, never a real configured model.
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"fixture accepted"},"finish_reason":"stop"}]}`))
	}))
	defer model.Close()
	a.mu.Lock()
	a.settings.BaseURL, a.settings.Model, a.settings.APIKey = model.URL, "mcp-fixture", "isolated-only"
	a.mu.Unlock()
	requireStatus(t, request(a, "POST", p+"/runs", map[string]any{"mode": "chat", "prompt": "Reviewed fixture", "mcpDraftReviewed": true}), 202)
	a.mu.Lock()
	s = a.sessionLocked(id)
	if len(s.Runs) != 1 || s.Runs[0].Prompt != "Reviewed fixture" || s.PendingPrompt != "" || s.MCPDraftWorkspace != "" {
		a.mu.Unlock()
		t.Fatal("reviewed draft was not consumed by normal start")
	}
	a.mu.Unlock()

	a.mu.Lock()
	a.wsRevision++
	a.mu.Unlock()
	list = rpc(token, "tools/list", nil)
	if strings.Contains(list.Body.String(), localMCPDraftTool) {
		t.Fatal(list.Body.String())
	}
	callResult := call(token, localMCPDraftTool, map[string]string{"prompt": "now stale"})
	requireStatus(t, callResult, 401)
}
