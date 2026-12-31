package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkbenchPresenceLocal(t *testing.T) {
	a, key := fileAccessFixture(t)
	for _, name := range []string{"a.pp", "b.pp"} {
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var win struct {
		URL    string
		Bridge struct{ InstanceID string }
	}
	opened := request(a, "POST", "/api/plugins/file-access/workbench/open", map[string]any{})
	requireStatus(t, opened, 200)
	json.Unmarshal(opened.Body.Bytes(), &win)
	requireStatus(t, workbenchRequest(a, "GET", win.URL, false), 200)
	other := win.Bridge.InstanceID
	args := map[string]any{"path": "a.pp", "source": "workspace", "seq": 1, "hint": presenceHint{View: "tasks", Item: "1", Label: "任务名称", Typing: true, Preview: "live"}}
	bridge := a.pluginWorkbenchBridges[key]
	bridge.Busy = true
	first := fileAccessResult(t, a, key, "r1", "file.presence", args)
	if len(first["peers"].([]any)) != 0 || !bridge.Busy || len(bridge.Seen) != 0 {
		t.Fatal("interfered with document lane")
	}
	bridge.Busy = false
	requireStatus(t, fileAccessCall(a, key, "r1", "file.presence", args), 403)
	peers := fileAccessResult(t, a, other, "r1", "file.presence", args)["peers"].([]any)
	if len(peers) != 1 || peers[0].(map[string]any)["hint"].(map[string]any)["preview"] != "live" {
		t.Fatal("missing peer")
	}
	args["seq"] = 2
	args["path"] = "b.pp"
	if len(fileAccessResult(t, a, other, "r2", "file.presence", args)["peers"].([]any)) != 0 {
		t.Fatal("cross-file leak")
	}
	args["seq"] = 3
	args["path"] = "a.pp"
	args["hint"] = nil
	fileAccessResult(t, a, key, "r3", "file.presence", args)
	if len(fileAccessResult(t, a, other, "r3", "file.presence", args)["peers"].([]any)) != 0 {
		t.Fatal("leave")
	}
	args["account"] = "forged"
	requireStatus(t, fileAccessCall(a, key, "r4", "file.presence", args), 400)
	delete(args, "account")
	args["seq"] = 4
	args["path"] = "../a.pp"
	requireStatus(t, fileAccessCall(a, key, "r5", "file.presence", args), 400)
	if data, err := os.ReadFile(filepath.Join(a.workPath, "a.pp")); err != nil || string(data) != "original" || bridge.Document != nil {
		t.Fatal("mutated document")
	}
}

func TestWorkbenchPresencePP365(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, token, grant, rev := newID(), newID()+newID(), "v1."+strings.Repeat("A", 124), newID()
	var enabled, denied atomic.Bool
	var published atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" && r.Header.Get("Authorization") == "Bearer "+grant {
			json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Name: "demo.pp", Permission: "read", Expires: time.Now().Unix() + 900})
			return
		}
		if denied.Load() || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(403)
			return
		}
		if r.Method == "HEAD" && r.URL.Path == "/v1/documents/"+doc+"/download" {
			if enabled.Load() {
				w.Header().Set("X-PP365-Presence", "1")
				w.Header().Set("X-PP365-Presence-Names", "1")
			}
			servePP365Fixture(w, r, rev, []byte("test"), false)
			return
		}
		if r.Method == "POST" && r.URL.Path == "/v1/documents/"+doc+"/presence" {
			var in struct {
				Client      string
				DisplayName string
				Hint        presenceHint
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Client) != 32 || in.DisplayName != "测试账户" || in.Hint.Typing || in.Hint.Item != "1" {
				t.Error("invalid posted hint")
			}
			published.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"peers": []presencePeer{{Account: "林工", Hint: presenceHint{View: "design", Label: "模块", Typing: true, Preview: "输入"}}}})
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	a, key := fileAccessConfiguredFixture(t, func(a *App) {
		a.settings.UserName = "测试账户"
		src := Source{ID: "ref", Type: "pp365", Enabled: true}
		link := fmt.Sprintf("%s/share/%s#access=%s&cert=%x", srv.URL, doc, grant, sha256.Sum256(srv.Certificate().Raw))
		requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}}}), 200)
	})
	args := map[string]any{"path": "demo.pp", "source": "source:ref", "seq": 1, "hint": presenceHint{View: "tasks", Label: "任务", Item: "1"}}
	if result := fileAccessResult(t, a, key, "r1", "file.presence", args); result["scope"] != "local" || published.Load() != 0 {
		t.Fatal("sent hint to unsupported server")
	}
	enabled.Store(true)
	args["seq"] = 2
	v := fileAccessResult(t, a, key, "r2", "file.presence", args)
	if v["scope"] != "remote" || len(v["peers"].([]any)) != 1 || published.Load() != 1 {
		t.Fatal("missing remote input", v)
	}
	args["seq"] = 3
	args["hint"] = presenceHint{View: "tasks", Label: "任务", Item: "1", Typing: true, Preview: "secret"}
	requireStatus(t, fileAccessCall(a, key, "r3", "file.presence", args), 403)
	if published.Load() != 1 {
		t.Fatal("read-only grant published input")
	}
	denied.Store(true)
	args["seq"] = 4
	args["hint"] = nil
	requireStatus(t, fileAccessCall(a, key, "r4", "file.presence", args), 409)
}
