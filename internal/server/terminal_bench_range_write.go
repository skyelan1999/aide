package server

import (
	"encoding/json"
	"strconv"
	"strings"
)

// A bounded read uses a whole-file identity instead of the content hash used
// by a full read. Require complete coverage of one identity and match every
// returned chunk against the current full text before considering a write.
func terminalBenchCompleteRangeRead(uses []ToolUse, p, version string, full benchFileSnapshot) (ToolUse, bool) {
	if !full.Exists || !strings.HasPrefix(version, "range:") || len(full.Content) == 0 || len(full.Content) > 32<<10 {
		return ToolUse{}, false
	}
	covered := make([]bool, len(full.Content))
	remaining := len(covered)
	var proof ToolUse
	for _, use := range uses {
		if use.Tool != "read_file" || use.Who == "sub" {
			continue
		}
		var args map[string]any
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			continue
		}
		name, _ := args["path"].(string)
		path, err := benchPath(name)
		if err != nil || path != p {
			continue
		}
		meta := terminalBenchRangeMetadata(use.Result, p)
		size, err := strconv.ParseInt(meta["size"], 10, 64)
		if err != nil || size != int64(len(full.Content)) || meta["snapshotID"] != approvalFingerprint(version) {
			continue
		}
		ranges, err := terminalBenchReadRanges("read_file", args)
		if err != nil {
			continue
		}
		if len(ranges) == 0 && meta["range"] == "bytes" {
			ranges = map[string]any{"byteOffset": int64(0), "byteLimit": int64(maxBenchRangeBytes)}
		}
		ranges, err = terminalBenchServedReadRanges(use.Result, p, ranges)
		if err != nil {
			continue
		}
		var start, end int64
		switch meta["range"] {
		case "bytes":
			start, _ = benchInteger(ranges["byteOffset"])
			limit, ok := benchInteger(ranges["byteLimit"])
			end, err = strconv.ParseInt(meta["nextByteOffset"], 10, 64)
			if !ok || err != nil || limit < 1 || end <= start || end-start > limit {
				continue
			}
		case "lines":
			first, okFirst := benchInteger(ranges["offset"])
			limit, okLimit := benchInteger(ranges["limit"])
			next, nextErr := strconv.ParseInt(meta["nextOffset"], 10, 64)
			if !okFirst || !okLimit || nextErr != nil || next <= first || next-first > limit {
				continue
			}
			var okStart, okEnd bool
			start, okStart = terminalBenchLineByteOffset(full.Content, first)
			end, okEnd = terminalBenchLineByteOffset(full.Content, next)
			if !okStart || !okEnd {
				continue
			}
		default:
			continue
		}
		if start < 0 || end <= start || end > size || meta["more"] != strconv.FormatBool(end < size) {
			continue
		}
		chunk := full.Content[start:end]
		snapshot := benchFileSnapshot{Exists: true, Version: version, RangeKind: meta["range"], Content: chunk, Hash: approvalFingerprint(chunk)}
		if !terminalBenchReviewSnapshotMatches(use, p, snapshot) {
			continue
		}
		for i := start; i < end; i++ {
			if !covered[i] {
				covered[i] = true
				remaining--
			}
		}
		proof = use
		if remaining == 0 {
			return proof, true
		}
	}
	return ToolUse{}, false
}

func terminalBenchLineByteOffset(text string, line int64) (int64, bool) {
	if line < 0 {
		return 0, false
	}
	if line == 0 {
		return 0, true
	}
	var count int64
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			count++
			if count == line {
				return int64(i + 1), true
			}
		}
	}
	if len(text) > 0 && text[len(text)-1] != '\n' && count+1 == line {
		return int64(len(text)), true
	}
	return 0, false
}
