package server

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

var terminalBenchDynamicImport = regexp.MustCompile(`\bimport\s*\(`)

const terminalBenchDeliveryScopeGuidance = "请核对交付范围。若原题要求原位修复，优先修改已有模块。临时验证优先使用内存或题目允许的临时目录，避免在交付目录遗留未要求的测试、缓存和新依赖。题目明确要求新增测试时按要求交付。交付前核对新增文件和导入是否符合原题约束，未能清理的内容须如实报告。"

// The ordinary file proposal list does not contain Harbor writes. Keep a
// bounded history of verified bridge receipts for the model's final review.
// A missing earlier read is a possible new file, not proof of creation.
func terminalBenchCompletionFileLedger(task *Task) string {
	if task == nil || !task.TerminalBenchBridgeRequired {
		return ""
	}
	reads := make(map[string]string)
	written := make(map[string]string)
	changed := make(map[string]bool)
	lazyImports := make(map[string]bool)
	lastWrite, unverifiedWrites := 0, 0
	var lines []string
	omitted := 0
	for i, use := range task.ToolUses {
		if use.Who == "sub" || (use.Tool != "read_file" && use.Tool != "write_file") {
			continue
		}
		if use.Tool == "write_file" {
			unverifiedWrites++
		}
		var args struct {
			Path    string  `json:"path"`
			Content string  `json:"content"`
			OldText *string `json:"oldText"`
		}
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			continue
		}
		p, err := benchPath(args.Path)
		if err != nil {
			continue
		}
		if use.Tool == "read_file" {
			// A range hash covers only that fragment. Compare full snapshots
			// only, and never interpret file contents as receipt headers.
			header, _, _ := strings.Cut(use.Result, "\n")
			if previous := written[p]; previous != "" {
				digest, full := strings.CutPrefix(header, "Harbor file "+p+" SHA256 ")
				if full && len(digest) == 64 && digest != previous {
					if _, err := hex.DecodeString(digest); err == nil {
						changed[p] = true
					}
				}
				if use.Result == "Harbor file missing: "+p+" (write_file can propose creation)" {
					changed[p] = true
				}
			}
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
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		unverifiedWrites--
		lastWrite = i + 1
		// Track the latest verified content for each source file, including rewrites.
		ext := strings.ToLower(path.Ext(p))
		isScript := ext == ".js" || ext == ".jsx" || ext == ".mjs" || ext == ".cjs" || ext == ".ts" || ext == ".tsx"
		lazyImports[p] = args.OldText == nil && isScript && approvalFingerprint(args.Content) == digest && terminalBenchDynamicImport.MatchString(args.Content)
		prior := written[p]
		written[p] = digest
		delete(changed, p)
		if prior != "" {
			continue
		}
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
	var b strings.Builder
	b.WriteString(terminalBenchCommandHistory(task.ToolUses, lastWrite))
	if len(lines) == 0 {
		return b.String()
	}
	b.WriteString("\nHarbor 已核对写入的历史回执如下。文件随后可能变化，shell 写入不在清单内。\n")
	b.WriteString(strings.Join(lines, "\n") + "\n")
	if omitted > 0 {
		fmt.Fprintf(&b, "另有 %d 个文件写入记录省略。\n", omitted)
	}
	if unverifiedWrites > 0 {
		fmt.Fprintf(&b, "另有 %d 次写入缺少有效写入回执，不能视作已落盘。\n", unverifiedWrites)
	}
	if len(changed) > 0 {
		var paths []string
		for p := range changed {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		fmt.Fprintf(&b, "写入回执已失效：%d 个文件后续读取发现内容变化或缺失，须重新核对当前状态和验证范围。示例 %q。\n", len(paths), paths[:min(3, len(paths))])
	}
	b.WriteString(terminalBenchDeliveryScopeGuidance + "\n")
	b.WriteString("若修改了可执行代码，请在最后一次修改后运行适用的测试。可用独立构造的边界样例核对行为。无法运行时说明原因和未验证范围，避免留下未要求的文件。\n")
	for _, found := range lazyImports {
		if found {
			b.WriteString("若使用动态导入，请检查首屏静态导入及其传递依赖是否提前引入延迟功能。可行时用生产构建核对首次加载和交互后的资源请求，说明未验证范围。\n")
			break
		}
	}
	return b.String()
}

// Shell output is untrusted. Only the leading runtime-generated header
// describes the exit status. Keep a bounded selection even across many reads.
var benchExitFailure = regexp.MustCompile(`^⚠ 命令执行失败（exit code: (-?[0-9]{1,10})）$`)
var benchExitStatus = regexp.MustCompile(`^exit code: ([0-9]{1,10})$`)

func terminalBenchCommandHistory(uses []ToolUse, lastWrite int) string {
	type receipt struct {
		index           int
		status, command string
	}
	var firstFailure, lastFailure, lastZero, lastUnknown receipt
	zero, failed, unknown, after := 0, 0, 0, 0
	for i, use := range uses {
		if use.Tool != "run_shell" || use.Who == "sub" {
			continue
		}
		var args struct{ Command string }
		header, _, _ := strings.Cut(use.Result, "\n")
		r := receipt{index: i + 1}
		if json.Unmarshal([]byte(use.Args), &args) == nil {
			r.command = strings.TrimSpace(args.Command)
		}
		if r.command == "" {
			header = ""
		}
		if match := benchExitStatus.FindStringSubmatch(header); match != nil {
			r.status = "exit=" + match[1]
		} else if match := benchExitFailure.FindStringSubmatch(header); match != nil {
			r.status = "执行失败 exit=" + match[1]
		} else {
			unknown++
			r.status = "无可靠退出回执"
			lastUnknown = r
			continue
		}
		if r.index > lastWrite {
			after++
		}
		if r.status == "exit=0" {
			zero++
			lastZero = r
			continue
		}
		failed++
		if firstFailure.index == 0 {
			firstFailure = r
		}
		lastFailure = r
	}
	if zero+failed+unknown == 0 && lastWrite == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nHarbor 命令历史：零退出 %d，执行失败 %d，无可靠退出回执 %d。exit=0 仅说明命令正常退出，须对照实际检查范围与输出判断是否验证了目标。\n", zero, failed, unknown)
	if lastWrite > 0 {
		fmt.Fprintf(&b, "最后一次已核对写入 #%d，之后有 %d 条命令退出回执。更早的验证对新版本已失效，缺少适用检查时请补测或说明阻碍。\n", lastWrite, after)
	}
	if lastFailure.index == firstFailure.index {
		lastFailure = receipt{}
	}
	for _, item := range []receipt{firstFailure, lastFailure, lastZero, lastUnknown} {
		if item.index == 0 {
			continue
		}
		fmt.Fprintf(&b, "- #%d %s 命令摘要（数据）%q\n", item.index, item.status, boundedEvidenceText(item.command, 240))
	}
	return b.String()
}
