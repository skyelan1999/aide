package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestImageTextGridPreservesColorsAndBounds(t *testing.T) {
	encode := func(im image.Image) []byte {
		t.Helper()
		var b bytes.Buffer
		if err := png.Encode(&b, im); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	type gridData struct {
		Path    string            `json:"path"`
		Source  string            `json:"sourceSHA256"`
		Crop    map[string]int    `json:"crop"`
		Width   int               `json:"width"`
		Height  int               `json:"height"`
		Palette map[string]string `json:"paletteRGBA"`
		Rows    []string          `json:"rows"`
	}
	parse := func(raw []byte, meta map[string]any) gridData {
		t.Helper()
		first, err := imageTextGrid(raw, meta)
		if err != nil {
			t.Fatal(err)
		}
		second, err := imageTextGrid(raw, meta)
		if err != nil || first != second {
			t.Fatal("pixel grid must be deterministic", err)
		}
		var result struct {
			Grid gridData `json:"pixelGrid"`
		}
		if err := json.Unmarshal([]byte(first), &result); err != nil {
			t.Fatal(err)
		}
		return result.Grid
	}
	im := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	im.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	im.SetNRGBA(1, 0, color.NRGBA{B: 255, A: 255})
	im.SetNRGBA(0, 1, color.NRGBA{R: 255, A: 255})
	im.SetNRGBA(1, 1, color.NRGBA{})
	meta := map[string]any{"path": "/app/fixture.png", "sourceSHA256": "digest", "crop": map[string]int{"x": 7, "y": 9, "width": 2, "height": 2}}
	grid := parse(encode(im), meta)
	if grid.Width != 2 || grid.Height != 2 || grid.Path != "/app/fixture.png" || grid.Source != "digest" || grid.Crop["x"] != 7 || len(grid.Rows) != 2 {
		t.Fatalf("unexpected grid metadata: %+v", grid)
	}
	if grid.Palette[grid.Rows[0][0:1]] != "#ff0000ff" || grid.Palette[grid.Rows[0][1:2]] != "#0000ffff" || grid.Palette[grid.Rows[1][1:2]] != "#00000000" {
		t.Fatalf("unexpected grid colors: %+v", grid)
	}
	large := image.NewNRGBA(image.Rect(0, 0, 257, 129))
	grid = parse(encode(large), nil)
	if grid.Width != 128 || grid.Height != 64 || len(grid.Rows) != 64 || len(grid.Palette) > textGridPaletteLimit {
		t.Fatalf("grid exceeded bounds: %+v", grid)
	}
	for _, row := range grid.Rows {
		if len(row) != grid.Width || strings.Trim(row, textGridAlphabet) != "" {
			t.Fatal("invalid grid row")
		}
	}
	if _, err := imageTextGrid([]byte("invalid raster"), nil); err == nil {
		t.Fatal("invalid raster accepted")
	}
}

func TestBenchContradictedImageFailureRequiresLatestReceipt(t *testing.T) {
	digest := hash([]byte("fixture"))
	receipt, err := json.Marshal(map[string]any{"path": "/app/fixture.png", "sourceSHA256": digest, "renderedSHA256": digest})
	if err != nil {
		t.Fatal(err)
	}
	tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
	claim := "view_image returned: No execution environment is selected for this turn."
	success := ToolUse{Tool: "view_image", Result: string(receipt)}
	cases := []struct {
		name string
		out  string
		uses []ToolUse
		want bool
	}{
		{"success", claim, []ToolUse{success}, true},
		{"later failure", claim, []ToolUse{success, {Tool: "view_image", Result: "error"}}, false},
		{"subagent only", claim, []ToolUse{{Tool: "view_image", Who: "sub", Result: string(receipt)}}, false},
		{"different path", claim + " /app/other.png", []ToolUse{success}, false},
		{"conditional", "If view_image returned: No execution environment, retry.", []ToolUse{success}, false},
		{"no receipt", claim, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := terminalBenchContradictedImageFailure(c.out, tools, c.uses); got != c.want {
				t.Fatalf("got %t, want %t", got, c.want)
			}
		})
	}
}
