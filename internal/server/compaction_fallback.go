package server

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// A provider that cannot return a schema-valid ledger three times must not end
// the whole run: context compaction is maintenance, not the task itself. The
// fallback below extracts entries verbatim from history and labels the result
// as deterministic so it can never be mistaken for a verified model summary.
const (
	deterministicLedgerOrigin   = "确定性摘录：模型摘要三次不可用，条目按规则从历史原文截取，未经模型提炼"
	deterministicLedgerLimit    = 5
	deterministicLedgerClipRune = 80
)

var deterministicLedgerPath = regexp.MustCompile(`(?:[A-Za-z0-9._@+-]+/)+[A-Za-z0-9._@+-]+\.[A-Za-z0-9][A-Za-z0-9._+-]*`)

type deterministicLedger struct {
	Goal        string   `json:"goal"`
	Constraints []string `json:"constraints"`
	Decisions   []string `json:"decisions"`
	Files       []string `json:"files"`
	Facts       []string `json:"facts"`
	Evidence    []string `json:"evidence"`
	Pending     []string `json:"pending"`
}

// hasToolEvidence reports whether the folded history carries at least one tool
// result. Only then does a deterministic ledger retain real evidence; otherwise
// summarizing would silently discard the only substantive content.
func hasToolEvidence(messages []Message) bool {
	for _, m := range messages {
		if m.Role == "tool" {
			return true
		}
	}
	return false
}

func deterministicCompactLedger(messages []Message, pinnedGoal string) (string, error) {
	if len(messages) == 0 {
		return "", errors.New("没有可摘录的历史")
	}
	goal := singleLine(pinnedGoal, 320)
	if goal == "" {
		for _, m := range messages {
			if m.Role == "user" {
				if line := singleLine(m.Content, 320); line != "" {
					goal = line
				}
			}
		}
	}
	if goal == "" {
		goal = "继续当前任务（历史目标原文不可用）"
	}
	ledger := deterministicLedger{
		Goal:        goal,
		Constraints: []string{},
		Decisions:   []string{},
		Files:       []string{},
		Facts:       []string{},
		Evidence:    []string{deterministicLedgerOrigin},
		Pending:     []string{},
	}
	seenFiles := map[string]bool{}
	for _, match := range deterministicLedgerPath.FindAllString(goal, -1) {
		entry := singleLine(match, deterministicLedgerClipRune)
		if entry != "" {
			seenFiles[entry] = true
			ledger.Files = append(ledger.Files, entry)
		}
	}
	seenFacts := map[string]bool{}
	for _, m := range messages {
		for _, match := range deterministicLedgerPath.FindAllString(m.Content, -1) {
			entry := singleLine(match, deterministicLedgerClipRune)
			if entry == "" || seenFiles[entry] || len(ledger.Files) >= deterministicLedgerLimit {
				continue
			}
			seenFiles[entry] = true
			ledger.Files = append(ledger.Files, entry)
		}
		// Only tool/provider output can supply extracted facts; assistant prose
		// is planning and must not be presented as confirmed history.
		if m.Role != "tool" {
			continue
		}
		for _, line := range strings.Split(m.Content, "\n") {
			entry := singleLine(line, deterministicLedgerClipRune)
			if entry == "" || seenFacts[entry] || len(ledger.Facts) >= deterministicLedgerLimit {
				continue
			}
			seenFacts[entry] = true
			ledger.Facts = append(ledger.Facts, entry)
		}
	}
	encoded, err := json.Marshal(ledger)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// singleLine keeps the first non-empty physical line, so a fallback entry can
// never smuggle multi-line instructions or Markdown structure into the ledger.
func singleLine(text string, limit int) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return clip(trimmed, limit)
		}
	}
	return ""
}
