package server

import (
	"encoding/json"
	"strings"
)

const terminalBenchImageNeededPrefix = "AIDE_NEEDS_IMAGE:"

const terminalBenchImageSuppressedPrefix = "Harbor 图像重复查看已抑制：本次未重新发送图像。复用最近的 pixelGrid 和 regionSummary，继续实际操作或核验。需要其他区域时指定不同 crop。已核验的既有回执 "

const terminalBenchImageRecoveryInstruction = "【AIDE 执行控制】同一图像回执已重复返回。下一轮暂不提供 view_image。请复用最近的 pixelGrid 和 regionSummary，推进实际操作或核验。网格是近似数据，不能证明已理解图像。若确实需要不同的图像区域，只回复 AIDE_NEEDS_IMAGE: 后接包含 path 和 crop 的 JSON，下一轮会恢复工具。不要用 shell 绕过图像或文件桥接。"

const terminalBenchImageRestoredInstruction = "【AIDE 执行控制】view_image 已恢复。若需更多证据，请请求不同的具体裁剪。复用已有回执并继续实际操作或核验。"

// Reuse only an exact, repeatedly returned raster from the current source
// version. A potentially mutating tool ends the evidence window. The caller
// has just verified the source hash through the normal image bridge.
func terminalBenchRepeatedImageReceipt(task *Task, args map[string]any, sourceHash string) (terminalBenchImageReceipt, bool) {
	var receipt terminalBenchImageReceipt
	if task == nil || !task.TerminalBenchBridgeRequired || !validOutputLimitHash(sourceHash) {
		return receipt, false
	}
	wanted, err := json.Marshal(args)
	if err != nil {
		return receipt, false
	}
	count := 0
	for i, n := len(task.ToolUses)-1, 0; i >= 0 && n < 32; i, n = i-1, n+1 {
		use := task.ToolUses[i]
		if use.Who == "sub" {
			break
		}
		switch use.Tool {
		case "read_file", "search_text", "update_plan":
			continue
		case "view_image":
		default:
			return receipt, false
		}
		prior, valid := terminalBenchParseImageReceipt(use)
		if !valid {
			continue
		}
		var previous map[string]any
		if json.Unmarshal([]byte(use.Args), &previous) != nil {
			continue
		}
		if previous["path"] != args["path"] {
			continue
		}
		if prior.SourceSHA256 != sourceHash {
			break
		}
		encoded, err := json.Marshal(previous)
		if err != nil || string(encoded) != string(wanted) {
			continue
		}
		receipt = prior
		count++
		if count >= 3 {
			return receipt, true
		}
	}
	return receipt, false
}

func terminalBenchShouldRecoverImage(task *Task, call ToolCall, result string, repeats int, textOnly bool) bool {
	if task == nil || !task.TerminalBenchBridgeRequired || !textOnly || call.Function.Name != "view_image" {
		return false
	}
	// Suppressed views contain a verified prior receipt rather than a fresh
	// raster. Give the model a tool-free recovery turn even when other crops
	// interrupted the exact-repeat count.
	if receipt, suppressed := strings.CutPrefix(result, terminalBenchImageSuppressedPrefix); suppressed {
		_, valid := terminalBenchParseImageReceipt(ToolUse{Tool: "view_image", Args: call.Function.Arguments, Result: receipt})
		return valid
	}
	if repeats != 3 {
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
