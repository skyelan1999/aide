package server

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
)

// This is the workbench's progress label. It carries no arguments or call IDs.
const toolNoticePrefix = "工具调用中："

var toolNoticeNames = regexp.MustCompile(`^[a-zA-Z0-9_-]+(?:, *[a-zA-Z0-9_-]+)*$`)

func splitUnissuedToolNotice(text string) (string, []string) {
	end := strings.TrimRight(text, " \t\r\n")
	line := strings.LastIndexByte(end, '\n') + 1
	names, found := strings.CutPrefix(end[line:], toolNoticePrefix)
	if !found || !toolNoticeNames.MatchString(names) {
		return text, nil
	}
	// A quoted example, code block, or list continuation is ordinary Markdown.
	last := parser.New().Parse([]byte(end)).LastChild()
	if last == nil || last.Kind() != ast.KindParagraph {
		return text, nil
	}
	return strings.TrimRight(end[:line], " \t\r\n"), strings.Split(strings.ReplaceAll(names, " ", ""), ",")
}

func quotedToolNotice(prompt, text string) bool {
	prompt = strings.ToLower(prompt)
	line := strings.TrimSpace(text)
	if i := strings.LastIndexByte(line, '\n'); i >= 0 {
		line = line[i+1:]
	}
	if !strings.Contains(prompt, strings.ToLower(line)) && !strings.Contains(prompt, "工具调用") && !strings.Contains(prompt, "tool call") {
		return false
	}
	for _, intent := range []string{"引用", "原样", "照读", "复述", "原文输出", "只输出", "只回答", "示例", "举例", "格式说明", "quote", "verbatim", "example", "exactly"} {
		if strings.Contains(prompt, intent) {
			return true
		}
	}
	return false
}

func toolCallFinish(finish string) bool {
	return finish == "tool_calls" || finish == "function_call"
}

// Require an actual tool-capable response and an offered name. A malformed
// provider finish_reason can independently declare a call that never arrived.
func toolResponseProse(prompt, out, finish string, tools []any, calls []ToolCall, err error) (string, bool) {
	if err != nil || len(calls) > 0 || len(tools) == 0 || finish == "length" {
		return out, false
	}
	prose, names := splitUnissuedToolNotice(out)
	if len(names) > 0 && !quotedToolNotice(prompt, out) {
		offered := requestToolNames(tools)
		for _, name := range names {
			if offered[name] {
				return prose, true
			}
		}
	}
	return out, toolCallFinish(finish)
}

const unissuedToolCorrection = "【工具协议纠正】上一次响应没有提供结构化工具调用，进度文字没有执行任何工具。若完成当前任务仍需工具，请通过本次请求提供的 tools 返回 tool_calls 和真实参数；依据实际工具结果继续。若无需工具，可以直接回答。"

// A second correction can clarify the structured call after a repeated claim.
// Further repetition without a new recorded call stops, and the run-wide
// limit also applies when real calls occur between corrections.
const maxUnobservedBenchToolCorrections = 3
const maxConsecutiveUnobservedBenchToolCorrections = 2

// An explicit tool-result claim must have a corresponding call in the run.
// Keep the matcher narrow so examples and descriptions of possible failures
// remain ordinary prose.
var benchToolResultClaim = regexp.MustCompile(`(?i)\b([a-z][a-z0-9_]*)\b(?:[ \t]*\([^()\r\n]{0,512}\))?[\x60'"\s:：，,]*(?:实际)?(?:返回(?:了)?|报错(?:为)?|调用失败|执行失败|failed\b|returned\b|errored\b)`)

// An explicit past call may describe the action between its name and result.
var benchToolExplicitCallResultClaim = regexp.MustCompile(`(?i)(?:实际|已经|刚刚|刚才|已)(?:调用|执行|使用)[ \t\x60'"]*([a-z][a-z0-9_]*)\b[^\r\n。！？!?；;，,]{0,40}?[，,]?[ \t]*(?:返回(?:了)?|报错(?:为)?|调用失败|执行失败)`)
var benchToolFailureDetail = regexp.MustCompile(`(?i)^(?:error\b|failure\b|错误|报错|失败|no execution environment|not available|unavailable|permission denied|access denied|denied\b)`)

func startsWithBenchToolFailure(detail string) bool {
	trim := " \t\r\n`'\"“”‘’：:，,=[]()"
	detail = strings.TrimLeft(detail, trim)
	for {
		before := detail
		for _, prefix := range []string{"an ", "a ", "the ", "with ", "一个", "一条", "的是", "了", "为", "是"} {
			if len(detail) >= len(prefix) && strings.EqualFold(detail[:len(prefix)], prefix) {
				detail = strings.TrimLeft(detail[len(prefix):], trim)
				break
			}
		}
		if before == detail {
			break
		}
	}
	return benchToolFailureDetail.MatchString(detail)
}

func unobservedBenchToolFailure(out string, tools []any, uses []ToolUse) string {
	offered := requestToolNames(tools)
	called := make(map[string]bool)
	for _, use := range uses {
		called[use.Tool] = true
	}
	fenced := false
	lines := strings.Split(out, "\n")
	for lineIndex, line := range lines {
		text := strings.TrimSpace(line)
		if strings.HasPrefix(text, "```") || strings.HasPrefix(text, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(text, ">") {
			continue
		}
		for _, pattern := range []*regexp.Regexp{benchToolResultClaim, benchToolExplicitCallResultClaim} {
			for _, match := range pattern.FindAllStringSubmatchIndex(text, -1) {
				name := text[match[2]:match[3]]
				if !offered[name] || called[name] {
					continue
				}
				prefix := strings.ToLower(text[:match[2]])
				if strings.Contains(prefix, "如果") || strings.Contains(prefix, "假如") ||
					strings.HasSuffix(strings.TrimSpace(prefix), "if") {
					continue
				}
				if pattern == benchToolExplicitCallResultClaim {
					before := strings.TrimSpace(strings.ToLower(text[:match[0]]))
					conditionalOrInstruction := false
					for _, suffix := range []string{"若", "倘若", "假设", "例如", "比如", "请", "需要", "应该", "可以", "可能", "将", "会", "未", "没有", "不曾"} {
						if strings.HasSuffix(before, suffix) {
							conditionalOrInstruction = true
							break
						}
					}
					if conditionalOrInstruction {
						continue
					}
				}
				claim := text[match[2]:match[1]]
				detail := text[match[1]:]
				// Tool results may follow a colon on the next line, sometimes
				// formatted as inline code.
				if strings.ContainsAny(detail, ":：") && strings.Trim(detail, " \t\r\n:：\x60'\"") == "" {
					for next := lineIndex + 1; next < len(lines) && next <= lineIndex+3; next++ {
						candidate := strings.TrimSpace(lines[next])
						if candidate == "" {
							continue
						}
						if !strings.HasPrefix(candidate, ">") && !strings.HasPrefix(candidate, "\x60\x60\x60") && !strings.HasPrefix(candidate, "~~~") {
							detail = candidate
						}
						break
					}
				}
				if strings.HasSuffix(claim, "失败") || strings.HasSuffix(claim, "报错") || strings.HasSuffix(claim, "报错为") ||
					strings.HasSuffix(strings.ToLower(claim), "failed") ||
					strings.HasSuffix(strings.ToLower(claim), "errored") ||
					startsWithBenchToolFailure(detail) {
					return name
				}
			}
		}
	}
	return ""
}
