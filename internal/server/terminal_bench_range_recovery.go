package server

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

const terminalBenchRangeRecoveryInstruction = "【AIDE 执行控制】已附上与当前文件版本一致的原始片段。下一轮暂不提供 read_file。请使用该片段继续写入或受审验证，完成后总结。若确需其他输入，只回复 AIDE_NEEDS_FILE: 后接精确路径，下一轮会恢复 read_file。不要用 shell 代替文件桥接读取或写入。"

// A completed automatic byte continuation can leave the model requesting the
// original range repeatedly. Only consider a well-formed final continuation.
func terminalBenchCompletedSuppressedRange(call ToolCall, result string) (string, map[string]any, string, bool) {
	if !suppressedBenchRead(call, result) {
		return "", nil, "", false
	}
	var args map[string]any
	if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
		return "", nil, "", false
	}
	name, _ := args["path"].(string)
	p, err := benchPath(name)
	if err != nil {
		return "", nil, "", false
	}
	ranges, err := terminalBenchReadRanges("read_file", args)
	if err != nil {
		return "", nil, "", false
	}
	offset, okOffset := benchInteger(ranges["byteOffset"])
	_, okLimit := benchInteger(ranges["byteLimit"])
	header, ok := strings.CutPrefix(result, terminalBenchSuppressedReadPrefix)
	if !ok || !okOffset || !okLimit {
		return "", nil, "", false
	}
	header, _, ok = strings.Cut(header, terminalBenchSuppressedReadSeparator)
	if !ok {
		return "", nil, "", false
	}
	meta := terminalBenchRangeMetadata(header+"\n", p)
	if meta["range"] != "bytes" || meta["continued"] != "true" || meta["more"] != "false" ||
		!validOutputLimitHash(meta["rangeSHA256"]) || !validOutputLimitHash(meta["snapshotID"]) {
		return "", nil, "", false
	}
	if _, err = terminalBenchServedReadRanges(header+"\n", p, ranges); err != nil {
		return "", nil, "", false
	}
	served, e1 := strconv.ParseInt(meta["servedByteOffset"], 10, 64)
	next, e2 := strconv.ParseInt(meta["nextByteOffset"], 10, 64)
	size, e3 := strconv.ParseInt(meta["size"], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || served <= offset || served >= size ||
		next != size || size > maxBenchInspectableFile {
		return "", nil, "", false
	}
	return p, ranges, meta["snapshotID"], true
}

// Re-deliver only the previously requested original chunk, after checking the
// same live bridge snapshot. The normal repeat guard remains in effect.
func (a *App) terminalBenchRecoverRange(ctx context.Context, task *Task, call ToolCall, result string) (string, bool) {
	p, ranges, snapshot, ok := terminalBenchCompletedSuppressedRange(call, result)
	if !ok || task == nil || !task.TerminalBenchBridgeRequired || ctx.Err() != nil {
		return "", false
	}
	bridge, required := a.terminalBenchBridgeForTask(task)
	if !required || bridge.URL == "" {
		return "", false
	}
	a.mu.Lock()
	uses := append([]ToolUse(nil), task.ToolUses...)
	a.mu.Unlock()
	wanted := terminalBenchReadSignature(p, ranges)
	for i := len(uses) - 1; i >= 0; i-- {
		use := uses[i]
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
		priorRanges, err := terminalBenchReadRanges("read_file", args)
		if err != nil || terminalBenchReadSignature(path, priorRanges) != wanted {
			continue
		}
		meta := terminalBenchRangeMetadata(use.Result, p)
		_, content, hasContent := strings.Cut(use.Result, "\n")
		if meta["range"] != "bytes" || meta["continued"] != "" || meta["snapshotID"] != snapshot ||
			!validOutputLimitHash(meta["rangeSHA256"]) || !hasContent || len(content) == 0 ||
			len(content) > maxBenchRangeBytes {
			continue
		}
		if a.revalidateTerminalBenchSnapshot(ctx, task, bridge, use, false) {
			return use.Result, true
		}
		return "", false
	}
	return "", false
}
