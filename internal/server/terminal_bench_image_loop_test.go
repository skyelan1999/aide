package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestBenchTextImageRepeatGivesModelAnotherAction(t *testing.T) {
	a := testApp(t)
	raw := imageViewFixturePNG(t, 12, 8)
	var imageCalls, modelCalls atomic.Int32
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
	task := &Task{ID: newID(), Mode: "chat", Prompt: "Inspect the fixture and finish.", Status: "running",
		TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1),
		AgentToolsSet: true, AgentTools: []string{"view_image", "write_file"}}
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
		var body struct {
			Tools    []any     `json:"tools"`
			Messages []Message `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		if len(body.Tools) == 0 {
			jsonOut(w, http.StatusOK, map[string]any{"choices": []map[string]any{{"message": Message{Role: "assistant", Content: `{"revised_hypothesis":"fixture","next_action":"continue","success_check":"fixture"}`}, "finish_reason": "stop"}}})
			return
		}
		n := modelCalls.Add(1)
		msg := Message{Role: "assistant"}
		switch {
		case n <= 3:
			call := readCall("view_image", `{"path":"/app/fixture.png"}`)
			call.ID = fmt.Sprintf("image-%d", n)
			msg.ToolCalls = []ToolCall{call}
		case n == 4:
			if declaredToolNames(body.Tools)["view_image"] {
				t.Error("repeated image tool remains available during recovery")
			}
			all := new(bytes.Buffer)
			for _, m := range body.Messages {
				all.WriteString(m.Content)
			}
			if !bytes.Contains(all.Bytes(), []byte("pixelGrid")) || !bytes.Contains(all.Bytes(), []byte("AIDE_NEEDS_IMAGE:")) {
				t.Error("recovery lacks the latest grid or instructions")
			}
			msg.Content = `AIDE_NEEDS_IMAGE: {"path":"/app/fixture.png","crop":{"x":0,"y":0,"width":6,"height":4}}`
		case n == 5:
			if !declaredToolNames(body.Tools)["view_image"] {
				t.Error("image tool was not restored")
			}
			// The recovery marker describes an intended crop. The restored
			// request must make the same region explicit to the next model turn.
			restored := body.Messages[len(body.Messages)-1].Content
			if !bytes.Contains([]byte(restored), []byte(`"crop":{"x":0,"y":0,"width":6,"height":4}`)) {
				t.Errorf("restored view_image request lost the requested crop: %q", restored)
			}
			call := readCall("view_image", `{"path":"/app/fixture.png","crop":{"x":0,"y":0,"width":6,"height":4}}`)
			call.ID = "different-crop"
			msg.ToolCalls = []ToolCall{call}
		default:
			msg.Content = "Fixture inspection complete."
		}
		finish := "stop"
		if len(msg.ToolCalls) > 0 {
			finish = "tool_calls"
		}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []map[string]any{{"message": msg, "finish_reason": finish}}})
	}))
	defer model.Close()
	cfg := Settings{BaseURL: model.URL, Model: "fixture-text",
		Models: []ModelRef{{ID: "fixture-text", Capabilities: map[string]string{"vision": "unsupported"}}}}
	_, _, err := a.toolLoop(context.Background(), cfg, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || imageCalls.Load() != 4 || modelCalls.Load() < 6 {
		t.Fatalf("err=%v image calls=%d model calls=%d", err, imageCalls.Load(), modelCalls.Load())
	}
}

func TestBenchSuppressedImageGivesModelAnotherAction(t *testing.T) {
	a := testApp(t)
	raw := imageViewFixturePNG(t, 12, 8)
	var imageCalls, modelCalls atomic.Int32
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
	task := &Task{ID: newID(), Mode: "chat", Prompt: "Inspect the fixture and finish.", Status: "running",
		TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1),
		AgentToolsSet: true, AgentTools: []string{"view_image", "write_file"}}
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
		var body struct {
			Tools    []any     `json:"tools"`
			Messages []Message `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		if len(body.Tools) == 0 {
			jsonOut(w, http.StatusOK, map[string]any{"choices": []map[string]any{{"message": Message{Role: "assistant", Content: `{"revised_hypothesis":"fixture","next_action":"continue","success_check":"fixture"}`}, "finish_reason": "stop"}}})
			return
		}
		n := modelCalls.Add(1)
		msg := Message{Role: "assistant"}
		switch {
		case n <= 3:
			call := readCall("view_image", `{"path":"/app/fixture.png"}`)
			call.ID = fmt.Sprintf("image-%d", n)
			msg.ToolCalls = []ToolCall{call}
		case n == 4:
			if declaredToolNames(body.Tools)["view_image"] {
				t.Error("repeated image tool remains available during recovery")
			}
			all := new(bytes.Buffer)
			for _, m := range body.Messages {
				all.WriteString(m.Content)
			}
			if !bytes.Contains(all.Bytes(), []byte("pixelGrid")) || !bytes.Contains(all.Bytes(), []byte("AIDE_NEEDS_IMAGE:")) {
				t.Error("recovery lacks the latest grid or instructions")
			}
			msg.Content = `AIDE_NEEDS_IMAGE: {"path":"/app/fixture.png","crop":{"x":0,"y":0,"width":6,"height":4}}`
		case n == 5:
			if !declaredToolNames(body.Tools)["view_image"] {
				t.Error("image tool was not restored")
			}
			call := readCall("view_image", `{"path":"/app/fixture.png"}`)
			call.ID = "suppressed-full-view"
			msg.ToolCalls = []ToolCall{call}
		case n == 6:
			if declaredToolNames(body.Tools)["view_image"] {
				t.Error("suppressed image tool remains available during recovery")
			}
			msg.Content = "Fixture inspection complete."
		default:
			msg.Content = "Fixture inspection complete."
		}
		finish := "stop"
		if len(msg.ToolCalls) > 0 {
			finish = "tool_calls"
		}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []map[string]any{{"message": msg, "finish_reason": finish}}})
	}))
	defer model.Close()
	cfg := Settings{BaseURL: model.URL, Model: "fixture-text",
		Models: []ModelRef{{ID: "fixture-text", Capabilities: map[string]string{"vision": "unsupported"}}}}
	_, _, err := a.toolLoop(context.Background(), cfg, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || imageCalls.Load() != 4 || modelCalls.Load() < 6 {
		t.Fatalf("err=%v image calls=%d model calls=%d", err, imageCalls.Load(), modelCalls.Load())
	}
}

func TestTerminalBenchImageRecoveryScope(t *testing.T) {
	fixture := benchImageReviewFixture("/app/fixture.png", 0, 0, 100, 80)
	call := readCall("view_image", fixture.Args)
	task := &Task{TerminalBenchBridgeRequired: true}
	for _, tc := range []struct {
		name     string
		task     *Task
		call     ToolCall
		result   string
		repeats  int
		textOnly bool
		want     bool
	}{
		{"verified", task, call, fixture.Result, 3, true, true},
		{"first", task, call, fixture.Result, 1, true, false},
		{"suppressed receipt", task, call, terminalBenchImageSuppressedPrefix + fixture.Result, 1, true, true},
		{"invalid suppressed receipt", task, call, terminalBenchImageSuppressedPrefix + "invalid", 1, true, false},
		{"vision suppressed", task, call, terminalBenchImageSuppressedPrefix + fixture.Result, 1, false, false},
		{"later", task, call, fixture.Result, 4, true, false},
		{"vision", task, call, fixture.Result, 3, false, false},
		{"ordinary", &Task{}, call, fixture.Result, 3, true, false},
		{"invalid receipt", task, call, "not a receipt", 3, true, false},
		{"different path", task, readCall("view_image", `{"path":"/app/other.png"}`), fixture.Result, 3, true, false},
		{"other tool", task, readCall("read_file", fixture.Args), fixture.Result, 3, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, got := terminalBenchImageForRecovery(tc.task, tc.call, tc.result, tc.repeats, tc.textOnly); got != tc.want {
				t.Fatalf("recovery=%t want %t", got, tc.want)
			}
		})
	}
	tools := []any{imageViewTool, writeFileTool}
	filtered, ok := withoutTerminalBenchImageTool(tools)
	if !ok || declaredToolNames(filtered)["view_image"] || !declaredToolNames(filtered)["write_file"] ||
		!declaredToolNames(tools)["view_image"] {
		t.Fatal("request-local filtering changed the original tools or removed another tool")
	}
	if _, ok := withoutTerminalBenchImageTool([]any{imageViewTool}); ok {
		t.Fatal("cannot remove the only available tool")
	}
}

func TestBenchImageRestorationUsesOnlyVerifiedSourceBounds(t *testing.T) {
	fixture := benchImageReviewFixture("/app/fixture.png", 0, 0, 100, 80)
	receipt, ok := terminalBenchParseImageReceipt(fixture)
	if !ok {
		t.Fatal("invalid image fixture")
	}
	for _, raw := range []string{
		`{"path":"/app/other.png","crop":{"x":0,"y":0,"width":6,"height":4}}`,
		`{"path":"/app/fixture.png","crop":{"x":0,"y":0,"width":100,"height":80}}`,
		`{"path":"/app/fixture.png","crop":{"x":99,"y":0,"width":6,"height":4}}`,
		`{"path":"/app/fixture.png","crop":{"x":0,"y":0,"width":6,"height":0}}`,
		`{"path":"/app/fixture.png","crop":{"x":0,"y":0,"width":6,"height":4,"extra":1}}`,
		`{"path":"/app/fixture.png","crop":{"x":0,"y":0,"width":6,"height":4}} trailing`,
	} {
		if got := terminalBenchImageRestoration(terminalBenchImageNeededPrefix+raw, receipt); got != terminalBenchImageRestoredInstruction {
			t.Errorf("unexpected crop hint for %q", raw)
		}
	}
}
