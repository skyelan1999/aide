package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveCodexHarborImageRetest(t *testing.T) {
	if os.Getenv("AIDE_LIVE_CODEX_HARBOR") != "1" {
		t.Skip("live Codex acceptance is opt-in")
	}
	url, key, model := os.Getenv("AIDE_LIVE_CODEX_URL"), os.Getenv("AIDE_LIVE_CODEX_KEY"), os.Getenv("AIDE_LIVE_CODEX_MODEL")
	if url == "" || key == "" || model == "" {
		t.Fatal("live bridge configuration required")
	}
	img := image.NewRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			img.SetRGBA(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	raw := data.Bytes()
	var calls atomic.Int32
	const token = "synthetic-image-retest-only"
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path string
			Protocol int
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "image" || req.Path != "/app/fixture/diagram.png" || req.Protocol != 2 || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "invalid request", http.StatusForbidden)
			return
		}
		calls.Add(1)
		jsonOut(w, http.StatusOK, map[string]any{"image": base64.StdEncoding.EncodeToString(raw), "hash": hash(raw), "exists": true})
	}))
	defer trial.Close()
	a := testApp(t)
	task := &Task{ID: newID(), Mode: "chat", Status: "running", Prompt: "Use view_image to inspect /app/fixture/diagram.png. Reply with only the dominant color.", TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: a.workspaceMode(), Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1), AgentToolsSet: true, AgentTools: []string{"view_image"}}
	session := &Session{ID: "fixture-" + task.ID, ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	// The pinned Codex Bridge accepts text messages. Use the existing Harbor
	// pixel-grid fallback when testing image tools through this provider.
	cfg := Settings{BaseURL: url, APIKey: key, Model: model, Protocol: "openai-compatible", Models: []ModelRef{{ID: model, Capabilities: map[string]string{"vision": "unsupported"}}}, ModelProviders: []ModelProvider{{ID: "default", ReasoningEffortFormat: "codex-bridge"}}, ReasoningEffort: "low"}
	params := ProfileParams{MaxTokens: 1024}
	a.mu.Lock()
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: token}}
	err := a.save(session)
	preview := a.buildContextPreviewWithTask(session, task.Prompt, "chat", "", nil, cfg, params, true, a.currentExecutionPolicy(), defaultHarnessConfig(), task)
	tools := a.executionToolsLocked(task, a.contextToolsFor(session))
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !requestToolNames(tools)["view_image"] {
		t.Fatal("production context omitted view_image")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	out, _, err := a.toolLoop(ctx, cfg, preview.Messages, params, tools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatalf("live image tool loop failed (%T)", err)
	}
	recorded := false
	for _, u := range task.ToolUses {
		if u.Tool == "view_image" {
			recorded = true
		}
	}
	answer := strings.ToLower(strings.TrimSpace(out))
	colorOK := strings.Contains(answer, "red") || strings.Contains(answer, "红") || strings.Contains(answer, "紅")
	if !recorded || calls.Load() < 1 || !colorOK {
		if len(answer) > 600 {
			answer = answer[:600]
		}
		t.Fatalf("image evidence missing: recorded=%v calls=%d color=%v response=%q toolUses=%d", recorded, calls.Load(), colorOK, answer, len(task.ToolUses))
	}
	t.Log("PASS real Codex Bridge, Harbor view_image and text pixel evidence")
}
