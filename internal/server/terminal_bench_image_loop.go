package server

import "strings"

const terminalBenchImageNeededPrefix = "AIDE_NEEDS_IMAGE:"

const terminalBenchImageRecoveryInstruction = "【AIDE 执行控制】同一图像回执已重复返回。下一轮暂不提供 view_image。请复用最近的 pixelGrid 和 regionSummary，推进实际操作或核验。网格是近似数据，不能证明已理解图像。若确实需要不同的图像区域，只回复 AIDE_NEEDS_IMAGE: 后接包含 path 和 crop 的 JSON，下一轮会恢复工具。不要用 shell 绕过图像或文件桥接。"

const terminalBenchImageRestoredInstruction = "【AIDE 执行控制】view_image 已恢复。若需更多证据，请请求不同的具体裁剪。复用已有回执并继续实际操作或核验。"

func terminalBenchShouldRecoverImage(task *Task, call ToolCall, result string, repeats int, textOnly bool) bool {
	if task == nil || !task.TerminalBenchBridgeRequired || !textOnly || repeats != 3 || call.Function.Name != "view_image" {
		return false
	}
	_, valid := terminalBenchParseImageReceipt(ToolUse{Tool: "view_image", Args: call.Function.Arguments, Result: result})
	return valid
}

// Only the next model request omits the image tool. The original tool list and
// all permission checks remain in force when the tool is restored.
func withoutTerminalBenchImageTool(tools []any) ([]any, bool) {
	filtered := make([]any, 0, len(tools))
	found := false
	for _, tool := range tools {
		definition, _ := tool.(map[string]any)
		function, _ := definition["function"].(map[string]any)
		if function["name"] == "view_image" {
			found = true
			continue
		}
		filtered = append(filtered, tool)
	}
	return filtered, found && len(filtered) > 0
}

func terminalBenchRequestsImageAfterRecovery(out string) bool {
	return strings.HasPrefix(strings.TrimSpace(out), terminalBenchImageNeededPrefix)
}
