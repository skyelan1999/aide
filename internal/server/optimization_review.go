package server

import (
	"regexp"
	"strings"
)

var optimizationRequest = regexp.MustCompile(`(?i)\b(?:minimi[sz]e|maximi[sz]e|optimi[sz]e|(?:cost|score) optimi[sz]ation)\b|最小化|最大化|优化|最优`)
var optimizationRequestExcluded = regexp.MustCompile(`(?i)\b(?:do not|don't|never|without)\s+(?:minimi[sz]e|maximi[sz]e|optimi[sz]e)\b|(?:不要|无需|不用|别)(?:最小化|最大化|优化)|^\s*(?:please\s+)?(?:explain|describe|discuss|review|assess|analy[sz]e)\b|^\s*(?:请)?(?:解释|说明|分析|评估|审查)`)

// Offer one evidence-focused correction for an executed optimization request.
// A successful command or a claim of optimality alone does not verify the
// objective and its constraints.
func optimizationObjectiveNeedsReview(task *Task, out string, tools []any) bool {
	if task == nil || taskExecutionPolicy(task).CompletionReviews == 0 || strings.TrimSpace(out) == "" {
		return false
	}
	prompt := task.Prompt
	if task.TerminalBenchBridgeRequired {
		if _, original, ok := strings.Cut(prompt, "\n\n原始任务\n"); ok {
			prompt = original
		}
	}
	if !optimizationRequest.MatchString(prompt) || optimizationRequestExcluded.MatchString(prompt) {
		return false
	}
	executed := false
	for _, use := range task.ToolUses {
		if optimizationExecutionTool(use.Tool) {
			executed = true
			break
		}
	}
	if !executed {
		return false
	}
	for _, tool := range tools {
		definition, _ := tool.(map[string]any)
		fn, _ := definition["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if optimizationExecutionTool(name) {
			return true
		}
	}
	return false
}

func optimizationExecutionTool(name string) bool {
	switch name {
	case "run_shell", "write_file", "edit_file", "apply_patch":
		return true
	}
	return false
}

const optimizationObjectiveCorrection = `[Objective evidence check] Recheck the final artifact against the original optimization objective and stated constraints using available authorized tools. Independently measure the objective and relevant constraints, including units and boundaries; a successful command or a generator's own claim is insufficient. Compare feasible candidates when practical, retain the best validated result, and report the measured value and any remaining limitation. Follow the normal approval path. A proof of global optimality is unnecessary unless the user requested one.`
