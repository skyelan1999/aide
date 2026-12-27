package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

func terminalBenchSearchSchema() map[string]any {
	return map[string]any{"type": "function", "function": map[string]any{"name": "search_text", "description": "Locate literal text in one UTF-8 trial file. Scans the first 192 KiB, returns up to 12 matches with byte offsets and 1-based lines. Use read_file to inspect before editing.", "parameters": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"path", "query"}, "properties": map[string]any{
		"path":  map[string]any{"type": "string", "description": "Trial file under /app, /workspace, /results or /output."},
		"query": map[string]any{"type": "string", "description": "Nonempty literal, at most 256 UTF-8 bytes."},
	}}}}
}

func benchSearchArgs(args map[string]any) (string, string, error) {
	path, _ := args["path"].(string)
	query, _ := args["query"].(string)
	if len(args) != 2 || path == "" || query == "" || len(query) > 256 || strings.ContainsRune(query, 0) || !utf8.ValidString(query) {
		return "", "", errors.New("Harbor 检索需要文件 path 和 1–256 字节的字面量 query")
	}
	p, err := benchPath(path)
	return p, query, err
}

// Operations on the same path can advance the read cursor or affect an edit
// precondition. Leave these, mutations and all non-file tools in order.
func terminalBenchReadBatch(t *Task, calls []ToolCall) bool {
	if t.BenchReadParallelism < 2 || t.BenchReadParallelism > maxParallelReadOnlyToolCalls || taskToolDenied(t, "read_file") {
		return false
	}
	seen := make(map[string]bool)
	for _, call := range calls {
		name := call.Function.Name
		var args map[string]any
		if taskToolDenied(t, name) || json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
			return false
		}
		delete(args, approvalPurposeField)
		raw, _ := args["path"].(string)
		p, err := benchPath(raw)
		if err != nil || raw == "" || seen[p] {
			return false
		}
		seen[p] = true
		switch name {
		case "read_file":
			_, err = terminalBenchReadRanges(name, args)
		case "search_text":
			_, _, err = benchSearchArgs(args)
		default:
			return false
		}
		if err != nil {
			return false
		}
	}
	return true
}

func (a *App) searchTerminalBench(ctx context.Context, t *Task, args map[string]any) (string, error) {
	b, bound := a.terminalBenchBridgeForTask(t)
	if !bound || b.SessionID == "" || a.toolDenied("read_file") || taskToolDenied(t, "search_text") || taskToolDenied(t, "read_file") {
		return "", errors.New("Harbor 试次未授权文件检索")
	}
	p, query, err := benchSearchArgs(args)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var data strings.Builder
	var version string
	var size int64
	// Reuse the ordinary path, link, range and content guards. Do not populate
	// benchVersions or synthesize a read receipt for editing from search results.
	for i := 0; i < 16; i++ {
		chunk, err := a.benchSnapshot(ctx, t, b, p, "", "", map[string]any{"byteOffset": int64(data.Len()), "byteLimit": int64(maxBenchRangeBytes)})
		if err != nil {
			return "", err
		}
		if !chunk.Exists {
			return "", errors.New("Harbor 检索文件不存在")
		}
		if i == 0 {
			version, size = chunk.Version, chunk.FileSize
		}
		if chunk.Version != version || chunk.FileSize != size || chunk.NextByteOffset != int64(data.Len()+len(chunk.Content)) || chunk.More != (chunk.NextByteOffset < size) || chunk.More && chunk.Content == "" {
			return "", errors.New("Harbor 检索文件版本或分段游标已变化，请重新读取")
		}
		data.WriteString(chunk.Content)
		if !chunk.More {
			break
		}
	}
	type match struct {
		Line    int    `json:"line"`
		Offset  int    `json:"byteOffset"`
		Excerpt string `json:"excerpt"`
	}
	text := data.String()
	matches := make([]match, 0, 12)
	truncated := int64(data.Len()) < size
	line := 1
	for at := 0; at < len(text); {
		i := strings.Index(text[at:], query)
		if i < 0 {
			break
		}
		if len(matches) == cap(matches) {
			truncated = true
			break
		}
		i += at
		line += strings.Count(text[at:i], "\n")
		start, end := max(0, i-64), min(len(text), i+len(query)+80)
		for start < i && !utf8.RuneStart(text[start]) {
			start++
		}
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		matches = append(matches, match{line, i, text[start:end]})
		at = i + len(query)
		line += strings.Count(query, "\n")
	}
	out, err := json.Marshal(map[string]any{"path": p, "snapshotID": approvalFingerprint(version), "scannedBytes": data.Len(), "fileSize": size, "truncated": truncated, "matches": matches})
	return string(out), err
}
