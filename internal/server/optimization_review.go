package server

import (
	"regexp"
	"strings"
)

var optimizationRequest = regexp.MustCompile(`(?i)\b(?:minimi[sz]e|maximi[sz]e|optimi[sz]e|(?:cost|score) optimi[sz]ation)\b|最小化|最大化|优化|最优`)
var optimizationRequestExcluded = regexp.MustCompile(`(?i)\b(?:do not|don't|never|without)\s+(?:minimi[sz]e|maximi[sz]e|optimi[sz]e)\b|(?:不要|无需|不用|别)(?:最小化|最大化|优化)|^\s*(?:please\s+)?(?:explain|describe|discuss|review|assess|analy[sz]e)\b|^\s*(?:请)?(?:解释|说明|分析|评估|审查)`)
var unverifiedOptimization = regexp.MustCompile(`(?i)\b(?:global\s+)?(?:optimality|optimum)\s+(?:(?:is|was|remains)\s+)?(?:not\s+(?:yet\s+)?(?:proven|verified|established|confirmed)|unproven|unverified)\b|(?:全局)?最优(?:性|解)?(?:仍|尚)?未(?:经)?(?:证明|验证|确认|证实)`)

// A model can exhaust general completion reviews while explicitly leaving an
// optimization objective unverified. Offer one evidence-focused correction when
// execution is available. This never authorizes tools or requires a proof of
// global optimality.
func optimizationObjectiveNeedsReview(task *Task, out string, tools []any) bool {
	if taskExecutionPolicy(task).CompletionReviews == 0 || len(task.ToolUses) == 0 ||
		!optimizationRequest.MatchString(task.Prompt) || optimizationRequestExcluded.MatchString(task.Prompt) {
		return false
	}
	tail := []rune(strings.TrimSpace(out))
	if len(tail) > 1200 {
		tail = tail[len(tail)-1200:]
	}
	if !unverifiedOptimization.MatchString(string(tail)) {
		return false
	}
	for _, tool := range tools {
		definition, _ := tool.(map[string]any)
		fn, _ := definition["function"].(map[string]any)
		switch fn["name"] {
		case "run_shell", "write_file", "edit_file", "apply_patch":
			return true
		}
	}
	return false
}

const optimizationObjectiveCorrection = `[Objective evidence check] The optimization objective remains unverified. Recheck the stated constraints and objective using available authorized tools. Compare feasible candidates when practical, retain the best validated result, and report the measured value and any remaining limitation. Follow the normal approval path. A proof of global optimality is unnecessary unless the user requested one.`
