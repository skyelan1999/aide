package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestImageTextGridSummarizesConnectedRegions(t *testing.T) {
	type region struct {
		X, Y, Width, Height, Cells int
	}
	type summary struct {
		Background string   `json:"backgroundSymbol"`
		Regions    []region `json:"regions"`
		Omitted    int      `json:"omittedRegions"`
	}
	render := func(w, h int, points func(*image.NRGBA)) summary {
		t.Helper()
		im := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				im.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 255})
			}
		}
		points(im)
		var buf bytes.Buffer
		if err := png.Encode(&buf, im); err != nil {
			t.Fatal(err)
		}
		raw, err := imageTextGrid(buf.Bytes(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var data struct {
			Grid struct {
				Regions summary `json:"regionSummary"`
			} `json:"pixelGrid"`
		}
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			t.Fatal(err)
		}
		return data.Grid.Regions
	}
	got := render(12, 10, func(im *image.NRGBA) {
		for y := 2; y < 4; y++ {
			for x := 1; x < 4; x++ {
				im.SetNRGBA(x, y, color.NRGBA{255, 0, 0, 255})
			}
		}
		for y := 5; y < 8; y++ {
			for x := 8; x < 10; x++ {
				im.SetNRGBA(x, y, color.NRGBA{0, 0, 255, 255})
			}
		}
	})
	if got.Background == "" || got.Omitted != 0 || len(got.Regions) != 2 {
		t.Fatalf("expected two bounded regions, got %+v", got)
	}
	if got.Regions[0] != (region{1, 2, 3, 2, 6}) || got.Regions[1] != (region{8, 5, 2, 3, 6}) {
		t.Fatalf("unexpected region coordinates: %+v", got.Regions)
	}
	got = render(20, 16, func(im *image.NRGBA) {
		for y := 1; y < 16; y += 3 {
			for x := 1; x < 20; x += 3 {
				im.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
			}
		}
	})
	if len(got.Regions) != 24 || got.Omitted != 11 {
		t.Fatalf("expected bounded regions and omission count, got %+v", got)
	}
}

func TestTextGridRegionsUseContrastAndDiagonalConnectivity(t *testing.T) {
	colors := []color.NRGBA{
		{255, 255, 255, 255},
		{0, 0, 0, 255},
		{255, 0, 0, 255},
		{230, 230, 230, 255},
	}
	got := summarizeTextGridRegions([]string{"1003", "0100", "0020", "0000"}, colors)
	if got.Background != "0" || got.Connectivity != 8 || got.MinDistance != textGridRegionDistance || len(got.Regions) != 1 || got.OmittedRegions != 0 {
		t.Fatalf("unexpected contrast summary: %+v", got)
	}
	r := got.Regions[0]
	if r.X != 0 || r.Y != 0 || r.Width != 3 || r.Height != 3 || r.Cells != 3 || len(r.Colors) != 2 || r.Colors[0].Symbol != "1" || r.Colors[0].Cells != 2 {
		t.Fatalf("unexpected connected region: %+v", r)
	}
	blank := summarizeTextGridRegions([]string{"000", "000"}, colors)
	if len(blank.Regions) != 0 || blank.OmittedRegions != 0 {
		t.Fatalf("uniform image has regions: %+v", blank)
	}
}
