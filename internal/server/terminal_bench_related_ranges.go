package server

import (
	"encoding/json"
	"strconv"
	"strings"
)

// A range receipt is useful as a dependency only if every byte was observed
// from the same file version and each exact range is still current in the
// bound trial. Never treat a partial read as a complete file.
type terminalBenchRelatedRange struct {
	use              ToolUse
	content, version string
	start, end, size int64
}

func terminalBenchRelatedByteRange(use ToolUse, p string) (terminalBenchRelatedRange, bool) {
	var result terminalBenchRelatedRange
	if use.Tool != "read_file" {
		return result, false
	}
	var args map[string]any
	if json.Unmarshal([]byte(use.Args), &args) != nil {
		return result, false
	}
	name, _ := args["path"].(string)
	if path, err := benchPath(name); err != nil || path != p {
		return result, false
	}
	ranges, err := terminalBenchReadRanges("read_file", args)
	if err != nil {
		return result, false
	}
	if len(ranges) == 0 {
		// An oversized ordinary read starts with the first byte range.
		ranges = map[string]any{"byteOffset": int64(0), "byteLimit": int64(maxBenchRangeBytes)}
	} else if _, bytes := ranges["byteOffset"]; !bytes {
		return result, false
	}
	ranges, err = terminalBenchServedReadRanges(use.Result, p, ranges)
	if err != nil {
		return result, false
	}
	start, okStart := benchInteger(ranges["byteOffset"])
	limit, okLimit := benchInteger(ranges["byteLimit"])
	meta := terminalBenchRangeMetadata(use.Result, p)
	_, content, okContent := strings.Cut(use.Result, "\n")
	end, errEnd := strconv.ParseInt(meta["nextByteOffset"], 10, 64)
	size, errSize := strconv.ParseInt(meta["size"], 10, 64)
	if !okStart || !okLimit || !okContent || errEnd != nil || errSize != nil ||
		meta["range"] != "bytes" || !validOutputLimitHash(meta["snapshotID"]) ||
		meta["rangeSHA256"] != approvalFingerprint(content) || start < 0 ||
		limit < 1 || limit > maxBenchRangeBytes || len(content) == 0 || int64(len(content)) > limit ||
		size < 1 || size > terminalBenchRelatedMaxBytes || end != start+int64(len(content)) ||
		end > size || meta["more"] != strconv.FormatBool(end < size) {
		return result, false
	}
	return terminalBenchRelatedRange{use: use, content: content, version: meta["snapshotID"],
		start: start, end: end, size: size}, true
}

func terminalBenchRelatedRangeFile(uses []ToolUse, p string, budget int, verify func(ToolUse) bool) (string, bool) {
	var first terminalBenchRelatedRange
	for i := len(uses) - 1; i >= 0; i-- {
		if part, ok := terminalBenchRelatedByteRange(uses[i], p); ok && part.start == 0 {
			first = part
			break
		}
	}
	if first.version == "" || first.size > int64(budget) {
		return "", false
	}
	parts := map[int64]terminalBenchRelatedRange{0: first}
	for i := len(uses) - 1; i >= 0; i-- {
		part, ok := terminalBenchRelatedByteRange(uses[i], p)
		if !ok || part.version != first.version || part.size != first.size {
			continue
		}
		if _, exists := parts[part.start]; !exists {
			parts[part.start] = part
		}
	}
	var content strings.Builder
	var selected []ToolUse
	for offset := int64(0); offset < first.size && len(selected) < 12; {
		part, ok := parts[offset]
		if !ok {
			return "", false
		}
		content.WriteString(part.content)
		selected = append(selected, part.use)
		offset = part.end
	}
	if int64(content.Len()) != first.size {
		return "", false
	}
	for _, use := range selected {
		if !verify(use) {
			return "", false
		}
	}
	return content.String(), true
}

// Full receipts are verified by the caller. Reconstructed ranges have
// already been verified individually before this function returns them.
func terminalBenchRelatedReadContent(use ToolUse, uses []ToolUse, p string, budget int,
	checked map[string]bool, verify func(ToolUse) bool) (string, bool, bool) {
	header, body, ok := strings.Cut(use.Result, "\n")
	if !ok {
		return "", false, false
	}
	if header == "Harbor file "+p+" SHA256 "+approvalFingerprint(body) {
		return body, false, true
	}
	if !strings.HasPrefix(header, "Harbor file "+p+" rangeSHA256=") || checked[p] {
		return "", false, false
	}
	checked[p] = true
	body, ok = terminalBenchRelatedRangeFile(uses, p, budget, verify)
	return body, ok, ok
}
