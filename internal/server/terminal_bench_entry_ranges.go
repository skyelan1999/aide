package server

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

const terminalBenchVerifiedEntryPriority = -20

type terminalBenchEntryRangeSelection struct {
	keep, drop map[ToolUse]bool
}

// terminalBenchRedundantEntryRanges removes overlapping reads only when a
// smaller set covers the entire same-version entry and every retained range
// has been revalidated against the live file. Original receipts remain intact.
func terminalBenchRedundantEntryRanges(entry string, uses []ToolUse, verify func(ToolUse) bool) *terminalBenchEntryRangeSelection {
	if verify == nil {
		return nil
	}
	type span struct {
		use        ToolUse
		start, end int64
	}
	type group struct {
		size  int64
		spans []span
	}
	groups := map[string]*group{}
	var order []string
	for _, use := range uses {
		if use.Tool != "read_file" || use.Who == "sub" {
			continue
		}
		var args map[string]any
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			continue
		}
		name, _ := args["path"].(string)
		normalized, err := benchPath(name)
		if err != nil || normalized != entry {
			continue
		}
		meta := terminalBenchRangeMetadata(use.Result, entry)
		_, body, ok := strings.Cut(use.Result, "\n")
		if !ok || meta["range"] != "bytes" || !validOutputLimitHash(meta["snapshotID"]) ||
			meta["rangeSHA256"] != approvalFingerprint(body) {
			continue
		}
		ranges, err := terminalBenchServedReadRanges(use.Result, entry, map[string]any{
			"byteOffset": args["byteOffset"], "byteLimit": args["byteLimit"],
		})
		if err != nil {
			continue
		}
		start, valid := benchInteger(ranges["byteOffset"])
		end, e1 := strconv.ParseInt(meta["nextByteOffset"], 10, 64)
		size, e2 := strconv.ParseInt(meta["size"], 10, 64)
		if !valid || e1 != nil || e2 != nil || start < 0 || end <= start ||
			end-start != int64(len(body)) || end > size || size > maxBenchInspectableFile {
			continue
		}
		key := meta["snapshotID"] + ":" + meta["size"]
		g := groups[key]
		if g == nil {
			g = &group{size: size}
			groups[key] = g
			order = append(order, key)
		}
		g.spans = append(g.spans, span{use, start, end})
	}
	for _, key := range order {
		g := groups[key]
		sort.SliceStable(g.spans, func(i, j int) bool {
			if g.spans[i].start != g.spans[j].start {
				return g.spans[i].start < g.spans[j].start
			}
			return g.spans[i].end > g.spans[j].end
		})
		selected := map[ToolUse]bool{}
		var selectedOrder []ToolUse
		cursor, index := int64(0), 0
		for cursor < g.size {
			best := -1
			for index < len(g.spans) && g.spans[index].start <= cursor {
				if g.spans[index].end > cursor && (best < 0 || (g.spans[index].end > g.spans[best].end || (g.spans[index].end == g.spans[best].end && g.spans[index].start > g.spans[best].start))) {
					best = index
				}
				index++
			}
			if best < 0 {
				break
			}
			selected[g.spans[best].use] = true
			selectedOrder = append(selectedOrder, g.spans[best].use)
			cursor = g.spans[best].end
		}
		if cursor != g.size || len(selected) > terminalBenchReviewEvidenceMaxItems {
			continue
		}
		valid := true
		for _, use := range selectedOrder {
			if !verify(use) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		// Only ranges from this verified snapshot can be superseded. Keep
		// other versions subject to the existing evidence handling.
		drop := map[ToolUse]bool{}
		for _, span := range g.spans {
			if !selected[span.use] {
				drop[span.use] = true
			}
		}
		return &terminalBenchEntryRangeSelection{keep: selected, drop: drop}
	}
	return nil
}
