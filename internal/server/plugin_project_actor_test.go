package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestProjectActorScopes(t *testing.T) {
	a := testApp(t)
	call := func(ctx context.Context, plugin, tool string, code int) map[string]string {
		t.Helper()
		socket, closeSocket, _, err := a.startPluginSources(ctx, plugin, tool)
		if err != nil {
			t.Fatal(err)
		}
		defer closeSocket()
		client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}}
		defer client.CloseIdleConnections()
		res, err := client.Post("http://localhost/", "application/json", strings.NewReader("{\"operation\":\"project-actor\"}"))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != code {
			t.Fatalf("unexpected status %d: %s", res.StatusCode, body)
		}
		var reply map[string]string
		if code == 200 {
			if json.Unmarshal(body, &reply) != nil {
				t.Fatal("invalid actor")
			}
		}
		return reply
	}
	ctx := t.Context()
	call(ctx, "other", "pp_open", 403)
	call(ctx, mcpPPPlugin, "pp_inventory", 403)
	first := call(ctx, mcpPPPlugin, "pp_status", 200)
	a.mu.Lock()
	a.settings.UserName = "测试一"
	a.mu.Unlock()
	mcp := context.WithValue(ctx, mcpPPSourceKey{}, mcpPPReference{})
	second := call(mcp, mcpPPPlugin, "pp_update", 200)
	if first["id"] == "" || second["id"] != first["id"] || second["name"] != "测试一" || second["channel"] != "mcp" || len(second) != 3 {
		t.Fatal("expected stable actor with current label")
	}
	other, err := testApp(t).projectActor()
	if err != nil || other["id"] == first["id"] {
		t.Fatal("shared account across installations")
	}
	if projectDisplayName("a\nb") != "" {
		t.Fatal("control characters accepted")
	}
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	call(ctx, mcpPPPlugin, "pp_status", 409)
}
