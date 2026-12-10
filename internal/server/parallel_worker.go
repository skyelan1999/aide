package server

import (
	"fmt"
	"strings"
)

// ===== 并行子任务消息与提示（自 conversation_parallel.go 拆出，内容与顺序不变）=====

func parallelWorkerMessages(input []Message, title string) []Message {
	return parallelAnalysisMessages(input, parallelWorkerInstruction(title, false, false), false)
}

func parallelWorkerInstruction(title string, includeOpening, assemblyMode bool) string {
	opening := "Output only this assigned section."
	label, hasLabel := parallelTaskLabel(title)
	if includeOpening {
		opening = "Include the overall title, required opening facts and shared framing requested by the user once at the top, then output only this assigned section. Do not include other assignments or mention other task labels."
		if hasLabel {
			opening += fmt.Sprintf(" Start the assigned section with the exact label %q followed by a space and its title; do not add punctuation to the label.", label)
		}
	} else if assemblyMode {
		opening = "Output only this assigned section; do not repeat an overall title, opening facts or other sections. Do not omit, normalize, or mention other task labels."
		if hasLabel {
			opening += fmt.Sprintf(" Start the first line with the exact label %q followed by a space and its title; do not add punctuation to the label.", label)
		}
	}
	return "[parallel analysis subtask]\n" + title + "\nYou are a read-only analysis worker, not the main executor. Earlier executor instructions to use tools, maintain ledgers or finish other work do not apply to this worker response. Analyze or draft ONLY this subtask using supplied context and general knowledge. Explicitly flag version-sensitive details requiring verification by the main executor. No tools are available: do not claim to read external sources, execute commands or modify files. State evidence, uncertainty and dependencies. " + opening + " Retain the user-requested field names verbatim. Put each requested check recommendation on its own labeled line instead of merging multiple checks into one sentence. Keep output concise and self-contained."
}

func withoutExplicitParallelItems(input []Message, taskPrompt string) []Message {
	if taskPrompt == "" {
		return input
	}
	cleaned := stripExplicitParallelItems(taskPrompt)
	if cleaned == taskPrompt {
		return input
	}
	result := append([]Message(nil), input...)
	for i := len(result) - 1; i >= 0; i-- {
		if result[i].Role != "user" || !strings.HasPrefix(result[i].Content, taskPrompt) {
			continue
		}
		result[i].Content = cleaned + strings.TrimPrefix(result[i].Content, taskPrompt)
		break
	}
	return result
}

func stripExplicitParallelItems(prompt string) string {
	lines := strings.Split(prompt, "\n")
	kept := lines[:0]
	hasLabeledItems := false
	for _, line := range lines {
		if explicitParallelItem.MatchString(strings.TrimSpace(line)) {
			hasLabeledItems = true
			break
		}
	}
	for _, line := range lines {
		isTaskLine := explicitParallelItem.MatchString(strings.TrimSpace(line))
		if !hasLabeledItems {
			isTaskLine = numberedParallelItem.MatchString(strings.TrimSpace(line))
		}
		if isTaskLine {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
