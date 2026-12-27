package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func benchImageReviewFixture(p string, x, y, w, h int) ToolUse {
	args, _ := json.Marshal(map[string]any{"path": p, "crop": map[string]int{"x": x, "y": y, "width": w, "height": h}})
	receipt, _ := json.Marshal(map[string]any{"path": p, "sourceSHA256": approvalFingerprint("source"),
		"renderedSHA256": approvalFingerprint(string(args)), "sourceWidth": 100, "sourceHeight": 80,
		"renderedWidth": w, "renderedHeight": h, "crop": map[string]int{"x": x, "y": y, "width": w, "height": h},
		"coverage": "only the returned crop; source pixels unchanged"})
	return ToolUse{Tool: "view_image", Args: string(args), Result: string(receipt)}
}

func TestBenchReviewIncludesRelevantImageReceipts(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchImageReviewFixture("/app/figure.png", 0, 0, 100, 40),
		benchImageReviewFixture("/app/figure.png", 0, 40, 100, 40),
		benchImageReviewFixture("/app/figure.png", 0, 0, 100, 80),
	}}
	evidence := terminalBenchReviewEvidence(task, "python3 -c 'read(\"/app/figure.png\")'", nil)
	if !strings.Contains(evidence, "view_image receipt") || !strings.Contains(evidence, "/app/figure.png") ||
		!strings.Contains(evidence, "sourceSHA256") {
		t.Fatal("successful image receipt missing from independent review")
	}
}

func TestBenchReviewImageReceiptBoundaries(t *testing.T) {
	full := benchImageReviewFixture("/app/figure.png", 0, 0, 100, 80)
	crop := benchImageReviewFixture("/app/figure.png", 0, 0, 100, 40)
	wrong := benchImageReviewFixture("/app/other.png", 0, 0, 100, 80)
	invalid := full
	invalid.Result = strings.Replace(invalid.Result, "sourceSHA256", "untrustedHash", 1)
	child := full
	child.Who = "sub"
	for _, tc := range []struct {
		name string
		uses []ToolUse
		want bool
	}{
		{"related", []ToolUse{crop, full, full}, true},
		{"unrelated", []ToolUse{wrong}, false},
		{"invalid", []ToolUse{invalid}, false},
		{"child", []ToolUse{child}, false},
		{"state change", []ToolUse{full, {Tool: "run_shell", Result: "exit code: 0\n"}}, false},
		{"read preserves", []ToolUse{full, {Tool: "read_file", Result: "read"}}, true},
		{"child boundary", []ToolUse{full, {Tool: "write_file", Who: "sub"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &Task{TerminalBenchBridgeRequired: true, ToolUses: tc.uses}
			got := terminalBenchImageReviewEvidence(task, "python3 -c 'read(\"/app/figure.png\")'")
			if (got != "") != tc.want {
				t.Fatalf("unexpected evidence %q", got)
			}
			if tc.name == "related" && strings.Count(got, "view_image receipt ") != 2 {
				t.Fatal("duplicate receipt retained")
			}
		})
	}
	if terminalBenchImageReviewEvidence(&Task{ToolUses: []ToolUse{full}}, "cat /app/figure.png") != "" {
		t.Fatal("non-benchmark receipt")
	}
	if terminalBenchImageReviewEvidence(&Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{full}}, "cat /app/figure.png /app/other.png") != "" {
		t.Fatal("ambiguous command")
	}
}

func TestBenchImageRepeatUsesRenderedVersionAndCrop(t *testing.T) {
	a := benchImageReviewFixture("/app/figure.png", 0, 0, 100, 40)
	b := benchImageReviewFixture("/app/figure.png", 0, 40, 100, 40)
	var counts terminalBenchToolRepeats
	observe := func(u ToolUse) int {
		return counts.observe(readCall(u.Tool, u.Args), u.Result, true, 1)
	}
	for i := 1; i <= 8; i++ {
		if n := observe(a); n != i {
			t.Fatalf("repeat %d got %d", i, n)
		}
		if n := observe(b); n != i {
			t.Fatalf("crop repeat %d got %d", i, n)
		}
	}
	changed := a
	changed.Result = strings.Replace(changed.Result, approvalFingerprint("source"), approvalFingerprint("new source"), 1)
	if n := observe(changed); n != 1 {
		t.Fatalf("new source got %d", n)
	}
	counts.observe(readCall("run_shell", `{"command":"pwd"}`), "exit code: 0\n/app", true, 1)
	if n := observe(a); n != 1 {
		t.Fatalf("after command got %d", n)
	}
	if !strings.Contains(repeatedToolResultGuidance("view_image", a.Result, 3), "复用") {
		t.Fatal("missing image guidance")
	}
}
