package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestBenchTextModelRetainsAdjacentCrops(t *testing.T) {
	raw := imageViewFixturePNG(t, 96, 48)
	cfg := Settings{Model: "fixture", Models: []ModelRef{{ID: "fixture", Capabilities: map[string]string{"vision": "unsupported"}}}}
	view := func(input []Message, x int, source string) []Message {
		t.Helper()
		crop := map[string]any{"x": float64(x), "y": float64(0), "width": float64(32), "height": float64(48)}
		encoded, meta, err := imageViewRaster(raw, map[string]any{"crop": crop})
		if err != nil {
			t.Fatal(err)
		}
		meta["path"], meta["sourceSHA256"] = "/app/fixture.png", source
		grid, err := imageTextGrid(encoded, meta)
		if err != nil {
			t.Fatal(err)
		}
		sink := &pluginImageSink{textOnly: true, images: []MessageImage{{DataURL: "fixture"}}, benchPixelGrids: []string{grid}}
		return appendPluginImagesForModel(input, sink, cfg)
	}
	count := func(messages []Message) int {
		t.Helper()
		total := 0
		for _, msg := range messages {
			if len(msg.Images) != 0 {
				t.Fatal("unexpected image attachment")
			}
			total += bytes.Count([]byte(msg.Content), []byte(`"pixelGrid":`))
		}
		return total
	}
	source := hash(raw)
	messages := view(nil, 0, source)
	messages = view(messages, 32, source)
	if got := count(messages); got != 2 {
		t.Fatalf("same source, two distinct crops: expected 2 grids, got %d", got)
	}
	messages = view(messages, 32, source)
	if got := count(messages); got != 2 {
		t.Fatalf("duplicate crop: expected 2 unique grids, got %d", got)
	}
	messages = view(messages, 64, source)
	if got := count(messages); got != 3 {
		t.Fatalf("same source, three distinct crops: expected 3 grids, got %d", got)
	}
	messages = view(messages, 0, hash([]byte("new source")))
	if got := count(messages); got != 1 {
		t.Fatalf("new source version: expected 1 grid, got %d", got)
	}
}

func TestBenchTextModelCropRetentionLimits(t *testing.T) {
	raw := imageViewFixturePNG(t, 128, 128)
	grid := func(x int, path string) string {
		t.Helper()
		meta := map[string]any{
			"path": path, "sourceSHA256": hash(raw), "sourceWidth": 640, "sourceHeight": 128,
			"crop": map[string]int{"x": x, "y": 0, "width": 128, "height": 128},
		}
		content, err := imageTextGrid(raw, meta)
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	const path = "/app/fixture.png"
	previous := []Message{
		{Type: "tool_pixel_evidence", Content: grid(0, path)},
		{Type: "tool_pixel_evidence", Content: grid(128, path)},
		{Type: "tool_pixel_evidence", Content: grid(256, path)},
		{Type: "tool_pixel_evidence", Content: grid(384, "/app/other.png")},
		{Type: "tool_pixel_evidence", Content: "malformed"},
		{Type: "tool_visual_evidence", Content: "unrelated"},
	}
	retainBenchPixelGrids(previous, []string{grid(512, path)})
	count, size := 0, 0
	for i, msg := range previous {
		if strings.Contains(msg.Content, `"pixelGrid":`) {
			if i != 2 {
				t.Fatalf("unexpected retained grid at %d", i)
			}
			count++
			size += len(msg.Content)
		}
	}
	if count != 1 || size > 32<<10 || previous[5].Content != "unrelated" {
		t.Fatalf("retained %d grids, %d bytes", count, size)
	}
	retainBenchPixelGrids(previous, []string{grid(0, path), grid(128, path)})
	if strings.Contains(previous[2].Content, `"pixelGrid":`) {
		t.Fatal("a multi-image result retained an earlier grid")
	}
}

func TestBenchTextModelKeepsVerifiedOverview(t *testing.T) {
	raw := imageViewFixturePNG(t, 96, 48)
	cfg := Settings{Model: "fixture", Models: []ModelRef{{ID: "fixture", Capabilities: map[string]string{"vision": "unsupported"}}}}
	var messages []Message
	for _, x := range []int{-1, 0, 32, 64} {
		args := map[string]any{}
		if x >= 0 {
			args["crop"] = map[string]any{"x": float64(x), "y": float64(0), "width": float64(32), "height": float64(48)}
		}
		encoded, meta, err := imageViewRaster(raw, args)
		if err != nil {
			t.Fatal(err)
		}
		meta["path"], meta["sourceSHA256"] = "/app/fixture.png", hash(raw)
		grid, err := imageTextGrid(encoded, meta)
		if err != nil {
			t.Fatal(err)
		}
		sink := &pluginImageSink{textOnly: true, images: []MessageImage{{DataURL: "fixture"}}, benchPixelGrids: []string{grid}}
		messages = appendPluginImagesForModel(messages, sink, cfg)
	}
	var grids int
	var overview, newest, previous bool
	for _, msg := range messages {
		if len(msg.Images) != 0 {
			t.Fatal("unexpected image attachment")
		}
		if !strings.Contains(msg.Content, `"pixelGrid":`) {
			continue
		}
		grids++
		overview = overview || strings.Contains(msg.Content, `"width":96,"x":0,"y":0`)
		newest = newest || strings.Contains(msg.Content, `"width":32,"x":64,"y":0`)
		previous = previous || strings.Contains(msg.Content, `"width":32,"x":32,"y":0`)
	}
	if grids != 3 || !overview || !newest || !previous {
		t.Fatalf("overview=%t newest=%t previous=%t total=%d", overview, newest, previous, grids)
	}
}
