package server

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const terminalBenchDeliveryScopeGuidance = "请核对交付范围。若原题要求原位修复，优先修改已有模块。临时验证优先使用内存或题目允许的临时目录，避免在交付目录遗留未要求的测试、缓存和新依赖。题目明确要求新增测试时按要求交付。交付前核对新增文件和导入是否符合原题约束，未能清理的内容须如实报告。"

// The ordinary file proposal list does not contain Harbor writes. Keep a
// bounded history of verified bridge receipts for the model's final review.
// A missing earlier read is a possible new file, not proof of creation.
func terminalBenchCompletionFileLedger(task *Task) string {
	if task == nil || !task.TerminalBenchBridgeRequired {
		return ""
	}
	reads := make(map[string]string)
	written := make(map[string]bool)
	var lines []string
	omitted := 0
	for _, use := range task.ToolUses {
		if use.Tool != "read_file" && use.Tool != "write_file" {
			continue
		}
		var args struct {
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			continue
		}
		p, err := benchPath(args.Path)
		if err != nil {
			continue
		}
		if use.Tool == "read_file" {
			if strings.HasPrefix(use.Result, "Harbor file "+p+" SHA256 ") ||
				strings.HasPrefix(use.Result, "Harbor file "+p+" rangeSHA256=") {
				reads[p] = "首次写入前有读取回执"
			} else if use.Result == "Harbor file missing: "+p+" (write_file can propose creation)" {
				reads[p] = "首次写入前读取显示文件不存在"
			}
			continue
		}
		digest, ok := strings.CutPrefix(use.Result, "Harbor file verified "+p+" SHA256 ")
		if !ok || len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil || written[p] {
			continue
		}
		written[p] = true
		if len(lines) >= 32 {
			omitted++
			continue
		}
		state := reads[p]
		if state == "" {
			state = "首次写入前未见读取，可能为新增或由其他操作生成"
		}
		lines = append(lines, fmt.Sprintf("- %q（%s）", p, state))
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nHarbor 已核对写入的历史回执如下。文件随后可能变化，shell 写入不在清单内。\n")
	b.WriteString(strings.Join(lines, "\n") + "\n")
	if omitted > 0 {
		fmt.Fprintf(&b, "另有 %d 个文件写入记录省略。\n", omitted)
	}
	b.WriteString(terminalBenchDeliveryScopeGuidance + "\n")
	b.WriteString("若修改了可执行代码，请在最后一次修改后运行适用的测试。可用独立构造的边界样例核对行为。无法运行时说明原因和未验证范围，避免留下未要求的文件。\n")
	return b.String()
}
