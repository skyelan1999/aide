package server

import (
	"encoding/json"
	"strings"
)

const terminalBenchReadNeededPrefix = "AIDE_NEEDS_FILE:"

const terminalBenchReadRecoveryInstruction = "【AIDE 执行控制】同一完整文件的读取回执已重复使用。下一轮暂不提供 read_file。请复用已验证内容，执行任务所需的写入或受审验证；已经完成则直接总结。若确实需要另一个文件，只回复 AIDE_NEEDS_FILE: 后接精确路径，下一轮会恢复 read_file。不要用 shell 代替文件桥接读取或写入。"

const terminalBenchReadRestoredInstruction = "【AIDE 执行控制】read_file 已恢复。若需要新输入，请读取刚说明的精确路径；复用已有回执，继续任务并核验实际交付。"

func terminalBenchShouldRecoverRead(task *Task, call ToolCall, result string, repeats int) bool {
	if task == nil || !task.TerminalBenchBridgeRequired || repeats != 3 || !suppressedBenchRead(call, result) {
		return false
	}
	// Match the exact requested path and a complete receipt. A finished byte
	// continuation can recover its verified original range as well.
	var args map[string]any
	if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
		return false
	}
	ranges, err := terminalBenchReadRanges("read_file", args)
	if err != nil {
		return false
	}
	if len(ranges) != 0 {
		_, _, _, ok := terminalBenchCompletedSuppressedRange(call, result)
		return ok
	}
	name, _ := args["path"].(string)
	path, err := benchPath(name)
	if err != nil {
		return false
	}
	header, _, _ := strings.Cut(result, "\n")
	digest, ok := strings.CutPrefix(header, terminalBenchSuppressedReadPrefix+"Harbor file "+path+" SHA256 ")
	if !ok {
		return false
	}
	hash, _, ok := strings.Cut(digest, "）")
	return ok && validOutputLimitHash(hash)
}

// The returned list is a request-local view. The caller retains the original
// tools and validates calls against the same list that was sent to the model.
func withoutTerminalBenchReadTool(tools []any) ([]any, bool) {
	filtered := make([]any, 0, len(tools))
	found := false
	for _, tool := range tools {
		definition, _ := tool.(map[string]any)
		function, _ := definition["function"].(map[string]any)
		if function["name"] == "read_file" {
			found = true
			continue
		}
		filtered = append(filtered, tool)
	}
	if !found || len(filtered) == 0 {
		return tools, false
	}
	return filtered, true
}
