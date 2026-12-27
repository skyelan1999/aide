package server

import (
	"image/color"
	"sort"
)

// These regions describe connected grid cells, not recognized objects. The most
// common palette color is used as an estimated background.
const textGridRegionLimit = 24
const textGridRegionDistance = 80

type textGridRegionColor struct {
	Symbol string `json:"symbol"`
	Cells  int    `json:"cells"`
}

type textGridRegion struct {
	X      int                   `json:"x"`
	Y      int                   `json:"y"`
	Width  int                   `json:"width"`
	Height int                   `json:"height"`
	Cells  int                   `json:"cells"`
	Colors []textGridRegionColor `json:"colors"`
}

type textGridRegionSummary struct {
	Coordinates    string           `json:"coordinates"`
	Background     string           `json:"backgroundSymbol"`
	MinDistance    int              `json:"minRGBADistance"`
	Connectivity   int              `json:"connectivity"`
	Regions        []textGridRegion `json:"regions"`
	OmittedRegions int              `json:"omittedRegions"`
}

func summarizeTextGridRegions(rows []string, colors []color.NRGBA) textGridRegionSummary {
	summary := textGridRegionSummary{
		Coordinates:  "grid cells, zero-based, origin top-left",
		MinDistance:  textGridRegionDistance,
		Connectivity: 8,
		Regions:      []textGridRegion{},
	}
	if len(rows) == 0 || len(rows[0]) == 0 || len(colors) == 0 {
		return summary
	}
	w, h := len(rows[0]), len(rows)
	summary.Background = string(textGridAlphabet[0])
	var index [256]int
	var foreground [256]bool
	for i, c := range colors {
		symbol := textGridAlphabet[i]
		index[symbol] = i
		foreground[symbol] = textGridDistance(c, colors[0]) >= textGridRegionDistance*textGridRegionDistance
	}
	seen := make([]bool, w*h)
	queue := make([]int, 0, w*h)
	for start := 0; start < w*h; start++ {
		if seen[start] || !foreground[rows[start/w][start%w]] {
			continue
		}
		queue = append(queue[:0], start)
		seen[start] = true
		minX, maxX, minY, maxY := start%w, start%w, start/w, start/w
		var counts [textGridPaletteLimit]int
		for head := 0; head < len(queue); head++ {
			p := queue[head]
			x, y := p%w, p/w
			minX, maxX, minY, maxY = min(minX, x), max(maxX, x), min(minY, y), max(maxY, y)
			counts[index[rows[y][x]]]++
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					n := ny*w + nx
					if !seen[n] && foreground[rows[ny][nx]] {
						seen[n] = true
						queue = append(queue, n)
					}
				}
			}
		}
		region := textGridRegion{X: minX, Y: minY, Width: maxX - minX + 1, Height: maxY - minY + 1, Cells: len(queue)}
		for n := 0; n < 3; n++ {
			best := -1
			for i := range colors {
				if counts[i] > 0 && (best < 0 || counts[i] > counts[best]) {
					best = i
				}
			}
			if best < 0 {
				break
			}
			region.Colors = append(region.Colors, textGridRegionColor{Symbol: string(textGridAlphabet[best]), Cells: counts[best]})
			counts[best] = 0
		}
		summary.Regions = append(summary.Regions, region)
	}
	sort.Slice(summary.Regions, func(i, j int) bool {
		a, b := summary.Regions[i], summary.Regions[j]
		if a.Cells != b.Cells {
			return a.Cells > b.Cells
		}
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		return a.X < b.X
	})
	if len(summary.Regions) > textGridRegionLimit {
		summary.OmittedRegions = len(summary.Regions) - textGridRegionLimit
		summary.Regions = summary.Regions[:textGridRegionLimit]
	}
	return summary
}
