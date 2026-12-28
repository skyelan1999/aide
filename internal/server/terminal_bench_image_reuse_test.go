package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBenchTextImageReusesRepeatedVerifiedView(t *testing.T) {
	a := testApp(t)
	raw := imageViewFixturePNG(t, 12, 8)
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Op, Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "image" || req.Path != "/app/fixture.png" {
			http.Error(w, "invalid fixture", http.StatusBadRequest)
			return
		}
		jsonOut(w, http.StatusOK, map[string]any{"image": base64.StdEncoding.EncodeToString(raw), "hash": hash(raw), "exists": true})
	}))
	defer trial.Close()
	task := &Task{ID: newID(), Status: "running", TerminalBenchBridgeRequired: true}
	session := &Session{ID: "fixture-" + task.ID, ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.mu.Lock()
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: "fixture"}}
	a.mu.Unlock()

	view := func(args map[string]any, textOnly bool) (string, *pluginImageSink) {
		t.Helper()
		sink := &pluginImageSink{textOnly: textOnly}
		result, err := a.viewBenchImage(context.WithValue(context.Background(), pluginImageKey{}, sink), task, args)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(args)
		task.ToolUses = append(task.ToolUses, ToolUse{Tool: "view_image", Args: string(encoded), Result: result, Who: "main"})
		return result, sink
	}
	args := map[string]any{"path": "/app/fixture.png"}
	for i := 0; i < 3; i++ {
		_, sink := view(args, true)
		if len(sink.benchPixelGrids) != 1 {
			t.Fatalf("view %d missing grid", i)
		}
	}
	result, sink := view(args, true)
	if !strings.HasPrefix(result, "Harbor 图像重复查看已抑制") || len(sink.images) != 0 || len(sink.benchPixelGrids) != 0 {
		t.Fatalf("repeated view was not reused: %q", result)
	}
	_, sink = view(map[string]any{"path": "/app/fixture.png", "crop": map[string]any{"x": 0.0, "y": 0.0, "width": 6.0, "height": 4.0}}, true)
	if len(sink.benchPixelGrids) != 1 {
		t.Fatal("different crop was suppressed")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "run_shell", Result: "exit code: 0"})
	_, sink = view(args, true)
	if len(sink.benchPixelGrids) != 1 {
		t.Fatal("view after shell was suppressed")
	}
	_, sink = view(args, false)
	if len(sink.images) != 1 {
		t.Fatal("vision view was suppressed")
	}
}

func TestBenchRepeatedImageReceiptBoundaries(t *testing.T) {
	full := benchImageReviewFixture("/app/fixture.png", 0, 0, 100, 80)
	var args map[string]any
	if err := json.Unmarshal([]byte(full.Args), &args); err != nil {
		t.Fatal(err)
	}
	uses := []ToolUse{full, full, full}
	for _, tc := range []struct {
		name     string
		required bool
		uses     []ToolUse
		hash     string
		want     bool
	}{
		{"same", true, uses, approvalFingerprint("source"), true},
		{"new source", true, uses, approvalFingerprint("changed"), false},
		{"ordinary", false, uses, approvalFingerprint("source"), false},
		{"shell boundary", true, append(append([]ToolUse{}, uses...), ToolUse{Tool: "run_shell", Result: "exit code: 1"}), approvalFingerprint("source"), false},
		{"write boundary", true, append(append([]ToolUse{}, uses...), ToolUse{Tool: "write_file"}), approvalFingerprint("source"), false},
		{"child boundary", true, append(append([]ToolUse{}, uses...), ToolUse{Tool: "view_image", Who: "sub"}), approvalFingerprint("source"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got := terminalBenchRepeatedImageReceipt(&Task{TerminalBenchBridgeRequired: tc.required, ToolUses: tc.uses}, args, tc.hash)
			if got != tc.want {
				t.Fatalf("reused=%v want %v", got, tc.want)
			}
		})
	}
}
