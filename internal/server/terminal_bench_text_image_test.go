package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A text-only model must receive bounded, truthful raster information after
// a successful Harbor image read, without receiving an image attachment.
func TestBenchTextModelReceivesRasterEvidence(t *testing.T) {
	a := testApp(t)
	raw := imageViewFixturePNG(t, 12, 8)
	var imageCalls, modelCalls atomic.Int32
	var sawGrid, sawRegions, sawImage, sawCorrection atomic.Bool
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "image" || req.Path != "/app/fixture.png" {
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		imageCalls.Add(1)
		jsonOut(w, http.StatusOK, map[string]any{"image": base64.StdEncoding.EncodeToString(raw), "hash": hash(raw), "exists": true})
	}))
	defer trial.Close()
	task := &Task{ID: newID(), Mode: "chat", Prompt: "Inspect the fixture image.", Status: "running",
		TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1),
		AgentToolsSet: true, AgentTools: []string{"view_image"}}
	session := &Session{ID: "fixture-" + task.ID, ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.mu.Lock()
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: "fixture"}}
	if err := a.save(session); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(r.Body)
		msg := Message{Role: "assistant", Content: "Fixture inspection complete."}
		if round := modelCalls.Add(1); round == 1 {
			call := ToolCall{ID: "fixture-call", Type: "function"}
			call.Function.Name, call.Function.Arguments = "view_image", `{"path":"/app/fixture.png"}`
			msg = Message{Role: "assistant", ToolCalls: []ToolCall{call}}
		} else if round == 2 {
			sawGrid.Store(bytes.Contains(body.Bytes(), []byte("pixelGrid")))
			sawRegions.Store(bytes.Contains(body.Bytes(), []byte("regionSummary")))
			sawImage.Store(bytes.Contains(body.Bytes(), []byte("data:image/")))
			msg.Content = "view_image returned: No execution environment is selected for this turn."
		} else {
			sawCorrection.Store(bytes.Contains(body.Bytes(), []byte("latest view_image receipt succeeded")))
		}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": "stop"}}})
	}))
	defer model.Close()
	cfg := Settings{BaseURL: model.URL, Model: "fixture-text",
		Models: []ModelRef{{ID: "fixture-text", Capabilities: map[string]string{"vision": "unsupported"}}}}
	_, _, err := a.toolLoop(context.Background(), cfg, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || imageCalls.Load() != 1 || !sawGrid.Load() || !sawRegions.Load() || sawImage.Load() || !sawCorrection.Load() {
		t.Fatalf("err=%v imageCalls=%d grid=%t image=%t correction=%t", err, imageCalls.Load(), sawGrid.Load(), sawImage.Load(), sawCorrection.Load())
	}
}
