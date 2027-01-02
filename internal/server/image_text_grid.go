package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"sort"
)

// Text-only models cannot receive raster attachments. A bounded grid supplies
// approximate, inspectable color evidence without pretending to perform OCR.
const textGridMaxSide = 128
const textGridPaletteLimit = 48
const textGridAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijkl"

type textGridColorBin struct {
	count      int
	r, g, b, a int
}

func textGridColorKey(c color.NRGBA) uint32 {
	return uint32(c.R>>3)<<14 | uint32(c.G>>3)<<9 | uint32(c.B>>3)<<4 | uint32(c.A>>4)
}

func textGridDistance(a, b color.NRGBA) int {
	r, g, bl, alpha := int(a.R)-int(b.R), int(a.G)-int(b.G), int(a.B)-int(b.B), int(a.A)-int(b.A)
	return r*r + g*g + bl*bl + alpha*alpha
}

// imageTextGrid summarizes the already validated, cropped PNG. The crop in
// metadata is in source coordinates; grid cells are area averages of the
// rendered crop, mapped to a bounded palette. No source bytes are persisted.
func imageTextGrid(encoded []byte, metadata map[string]any) (string, error) {
	im, _, err := image.Decode(bytes.NewReader(encoded))
	if err != nil {
		return "", fmt.Errorf("decode raster for text grid: %w", err)
	}
	bounds := im.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w < 1 || h < 1 || int64(w)*int64(h) > 4_000_000 {
		return "", fmt.Errorf("raster exceeds text grid budget")
	}
	gw, gh := w, h
	if w > textGridMaxSide || h > textGridMaxSide {
		if w >= h {
			gw, gh = textGridMaxSide, max(1, h*textGridMaxSide/w)
		} else {
			gw, gh = max(1, w*textGridMaxSide/h), textGridMaxSide
		}
	}
	cells := make([]color.NRGBA, 0, gw*gh)
	bins := make(map[uint32]*textGridColorBin)
	for y := 0; y < gh; y++ {
		for x := 0; x < gw; x++ {
			x0, x1 := x*w/gw, (x+1)*w/gw
			y0, y1 := y*h/gh, (y+1)*h/gh
			var r, g, b, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					rr, gg, bb, aa := im.At(bounds.Min.X+sx, bounds.Min.Y+sy).RGBA()
					r, g, b, a, n = r+uint64(rr), g+uint64(gg), b+uint64(bb), a+uint64(aa), n+1
				}
			}
			var c color.NRGBA
			if a != 0 {
				c = color.NRGBA{R: uint8(r * 255 / a), G: uint8(g * 255 / a), B: uint8(b * 255 / a), A: uint8(a / n / 257)}
			}
			cells = append(cells, c)
			key := textGridColorKey(c)
			bin := bins[key]
			if bin == nil {
				bin = &textGridColorBin{}
				bins[key] = bin
			}
			bin.count++
			bin.r += int(c.R)
			bin.g += int(c.G)
			bin.b += int(c.B)
			bin.a += int(c.A)
		}
	}
	keys := make([]uint32, 0, len(bins))
	for key := range bins {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if bins[keys[i]].count != bins[keys[j]].count {
			return bins[keys[i]].count > bins[keys[j]].count
		}
		return keys[i] < keys[j]
	})
	if len(keys) > textGridPaletteLimit {
		keys = keys[:textGridPaletteLimit]
	}
	palette := make(map[string]string, len(keys))
	colors := make([]color.NRGBA, len(keys))
	for i, key := range keys {
		bin := bins[key]
		c := color.NRGBA{R: uint8(bin.r / bin.count), G: uint8(bin.g / bin.count), B: uint8(bin.b / bin.count), A: uint8(bin.a / bin.count)}
		colors[i] = c
		palette[string(textGridAlphabet[i])] = fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
	}
	rows := make([]string, gh)
	for y := 0; y < gh; y++ {
		row := make([]byte, gw)
		for x := 0; x < gw; x++ {
			c := cells[y*gw+x]
			best, distance := 0, int(^uint(0)>>1)
			for i, candidate := range colors {
				if d := textGridDistance(c, candidate); d < distance {
					best, distance = i, d
				}
			}
			row[x] = textGridAlphabet[best]
		}
		rows[y] = string(row)
	}
	grid := map[string]any{"pixelGrid": map[string]any{
		"path": metadata["path"], "sourceSHA256": metadata["sourceSHA256"], "crop": metadata["crop"],
		"sourceWidth": metadata["sourceWidth"], "sourceHeight": metadata["sourceHeight"],
		"width": gw, "height": gh, "paletteRGBA": palette,
		"regionSummary": summarizeTextGridRegions(rows, colors), "rows": rows,
	}}
	data, err := json.Marshal(grid)
	return string(data), err
}
