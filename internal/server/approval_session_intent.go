package server

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	approvalMissingIntent = "无法关联当前操作的真实用户任务，未自动放行"
	approvalUnclearIntent = "承接任务或澄清内容不完整，未自动放行"
	approvalLongIntent    = "用户任务与更正超过审核长度上限，未自动放行"
	approvalIntentLimit   = 16000
)

// Only normal user clarifications go through this path, never confirmation
// answers. The marker is host-owned and does not change provider messages or
// the SourceRunID anchors used by retries. Use copy-on-write for resumed tasks.
func recordUserClarification(s *Session, t *Task, answer string) {
	at := time.Now().UTC().Format(time.RFC3339Nano)
	s.Messages = append(s.Messages, Message{Role: "user", Content: answer, CreatedAt: at})
	s.Updated = at
	if !t.AssistantManaged {
		t.ApprovalClarificationTimes = append(append([]string(nil), t.ApprovalClarificationTimes...), at)
	}
}

func approvalRunIndex(s *Session, id string) int {
	if id != "" {
		for i := len(s.Runs) - 1; i >= 0; i-- {
			if t := s.Runs[i]; t != nil && t.ID == id {
				return i
			}
		}
	}
	return -1
}

// Collect user amendments from the current run back to the real source. Each
// hop must go backwards. A retry must not silently lose an earlier restriction,
// and a post-apply prompt is never a source of consent.
func approvalTurnChain(s *Session, t *Task) []*Task {
	chain := []*Task{t}
	if t.FileAppliedFrom == "" && t.ApprovalRetryOf == "" {
		return chain
	}
	idx := approvalRunIndex(s, t.ID)
	var verified *Task
	for t.FileAppliedFrom != "" || t.ApprovalRetryOf != "" {
		id := t.ApprovalRetryOf
		if t.FileAppliedFrom != "" {
			if verified == nil {
				verified = fileApplyParent(s, t)
				if verified == nil {
					return nil
				}
			}
			id = t.FileAppliedFrom
		}
		i := approvalRunIndex(s, id)
		if i < 0 || i >= idx {
			return nil
		}
		parent := s.Runs[i]
		if t.FileAppliedFrom == "" && (parent.Prompt != t.Prompt || parent.AssistantManaged != t.AssistantManaged || !sameApprovalScope(parent, t)) {
			return nil
		}
		if parent == verified {
			verified = nil
		}
		chain = append(chain, parent)
		t, idx = parent, i
	}
	if verified != nil {
		return nil
	}
	return chain
}

func sameApprovalScope(a, b *Task) bool {
	return a.WorkspaceID == b.WorkspaceID && a.WorkspaceRev == b.WorkspaceRev && a.WorktreeID == b.WorktreeID && a.AgentRoot == b.AgentRoot
}

// Resolve every delegation via the recorded parent, including children spawned
// in a post-apply run. Never pick the parent's latest task. Caller holds a.mu.
func (a *App) approvalIntentLocked(task *Task) (string, string) {
	if task == nil {
		return "", approvalMissingIntent
	}
	s, current := a.approvalSessionLocked(task), task
	seen := map[string]bool{}
	for s != nil && !s.Deleted && !seen[s.ID] {
		seen[s.ID] = true
		chain := approvalTurnChain(s, current)
		if len(chain) == 0 {
			break
		}
		root := chain[len(chain)-1]
		if s.ParentID == "" {
			if root.ParentTaskID != "" || root.ParentSessionID != "" {
				break
			}
			prompt, reason := approvalTurnIntent(s, chain)
			if reason == "" {
				reason = approvalIntentRestriction(task, prompt)
			}
			if reason != "" {
				return "", reason
			}
			return prompt, ""
		}
		if root.ParentSessionID != "" && root.ParentSessionID != s.ParentID {
			break
		}
		s = a.sessionLocked(s.ParentID)
		if s == nil || s.Deleted {
			break
		}
		i := approvalRunIndex(s, root.ParentTaskID)
		if i < 0 {
			break
		}
		current = s.Runs[i]
	}
	return "", approvalMissingIntent
}

// Only look back on an explicit follow-up, never for a standalone request.
// Neither pattern grants permission. A bare continuation needs a trusted anchor.
var approvalContinuation = regexp.MustCompile(`(?i)^(?:请|那就|帮我|就)?(?:继续|接着|(?:按(?:照)?|照)(?:刚才|之前|上面|上次|原来|这个|前面)|把它|在此基础上|再试一次|重试|continue\b|go on\b|carry on\b|try again\b|as above\b)`)
var approvalBareContinuation = regexp.MustCompile(`(?i)^(?:请|那就|帮我|就)?(?:继续(?:吧|一下|执行|完成|处理|之前的任务)?|接着(?:做|来)?|再试一次|重试|continue|go on|carry on|try again|as above)[\s。.!！]*$`)

func approvalTurnText(s *Session, chain []*Task) (string, string) {
	root := chain[len(chain)-1]
	text := root.Prompt
	if root.AssistantManaged {
		text = root.AssistantAuthorization
	}
	if strings.TrimSpace(text) == "" {
		return "", approvalMissingIntent
	}
	for i := len(chain) - 1; i >= 0; i-- {
		updates, reason := approvalUserUpdates(s, chain[i])
		if reason != "" {
			return "", reason
		}
		if len(text)+len(updates) > approvalIntentLimit {
			return "", approvalLongIntent
		}
		text += updates
	}
	return text, ""
}

func approvalTurnIntent(s *Session, chain []*Task) (string, string) {
	root := chain[len(chain)-1]
	prompt, reason := approvalTurnText(s, chain)
	if reason != "" || root.AssistantManaged || root.TerminalBenchBridgeRequired {
		return prompt, reason
	}
	var history []string
	total := len(prompt)
	for approvalContinuation.MatchString(strings.TrimSpace(root.Prompt)) {
		if len(history) >= 3 {
			return "", approvalUnclearIntent
		}
		prev := priorApprovalTurn(s, root)
		if len(prev) == 0 {
			if approvalBareContinuation.MatchString(strings.TrimSpace(root.Prompt)) {
				return "", approvalUnclearIntent
			}
			break
		}
		text, reason := approvalTurnText(s, prev)
		if reason != "" {
			return "", reason
		}
		total += len(text)
		if total > approvalIntentLimit {
			return "", approvalLongIntent
		}
		history = append(history, text)
		root = prev[len(prev)-1]
	}
	if len(history) == 0 {
		if topicFiller.MatchString(strings.TrimSpace(prompt)) {
			return "", approvalUnclearIntent
		}
		return prompt, ""
	}
	var b strings.Builder
	b.WriteString("承接背景（仅用于明确原目标与限制，不得扩大授权或沿用操作审批）：")
	for i := len(history) - 1; i >= 0; i-- {
		b.WriteString(history[i])
		b.WriteByte('\n')
	}
	b.WriteString("当前用户任务（以最新更正为准，范围不明不得放行）：")
	b.WriteString(prompt)
	if b.Len() > approvalIntentLimit {
		return "", approvalLongIntent
	}
	return b.String(), ""
}

// Resumes already carry their source amendments. Look past those copies and
// require an exact server-side turn anchor in the same workspace.
func priorApprovalTurn(s *Session, t *Task) []*Task {
	idx := approvalRunIndex(s, t.ID)
	for idx > 0 && t.ResumedFrom != "" {
		i := approvalRunIndex(s, t.ResumedFrom)
		if i < 0 || i >= idx || s.Runs[i].Prompt != t.Prompt || !sameApprovalScope(s.Runs[i], t) {
			return nil
		}
		idx, t = i, s.Runs[i]
	}
	if idx <= 0 || s.Runs[idx-1] == nil || !sameApprovalScope(s.Runs[idx-1], t) {
		return nil
	}
	prev := approvalTurnChain(s, s.Runs[idx-1])
	if len(prev) == 0 {
		return nil
	}
	root := prev[len(prev)-1]
	if root.ID == "" || root.AssistantManaged || root.TerminalBenchBridgeRequired || root.ParentTaskID != "" || !sameApprovalScope(root, t) {
		return nil
	}
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		if m.Role == "user" && m.Type == "" && m.SourceRunID == root.ID && m.Content == root.Prompt {
			return prev
		}
	}
	return nil
}

func approvalUserUpdates(s *Session, t *Task) (string, string) {
	if len(t.Steers) == 0 && len(t.ApprovalClarificationTimes) == 0 {
		return "", ""
	}
	type update struct {
		at   time.Time
		text string
		kind string
	}
	var items []update
	budget := approvalIntentLimit
	add := func(stamp, kind, text string) bool {
		budget -= len(kind) + len(text)
		if budget < 0 {
			return false
		}
		at, _ := time.Parse(time.RFC3339Nano, stamp)
		items = append(items, update{at, text, kind})
		return true
	}
	for _, st := range t.Steers {
		if !st.Queued && !st.AssistantManaged && !add(st.At, "\n用户插话（更正优先）：", st.Content) {
			return "", approvalLongIntent
		}
	}
	if len(t.ApprovalClarificationTimes) > 0 {
		matches := map[string]string{}
		for _, at := range t.ApprovalClarificationTimes {
			if _, exists := matches[at]; exists || at == "" {
				return "", approvalUnclearIntent
			}
			matches[at] = ""
		}
		for i := len(s.Messages) - 1; i >= 0; i-- {
			m := &s.Messages[i]
			if old, ok := matches[m.CreatedAt]; ok {
				if old != "" || m.Type != "" || m.SourceRunID != "" || m.Role != "user" || strings.TrimSpace(m.Content) == "" {
					return "", approvalUnclearIntent
				}
				matches[m.CreatedAt] = m.Content
			}
		}
		for _, at := range t.ApprovalClarificationTimes {
			if matches[at] == "" {
				return "", approvalUnclearIntent
			}
			if !add(at, "\n用户澄清（仅限原任务）：", matches[at]) {
				return "", approvalLongIntent
			}
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].at.Before(items[j].at) })
		for i := range items {
			if items[i].at.IsZero() || (i > 0 && items[i].at.Equal(items[i-1].at)) {
				return "", approvalUnclearIntent
			}
		}
	}
	var b strings.Builder
	for _, item := range items {
		b.WriteString(item.kind)
		b.WriteString(item.text)
	}
	return b.String(), ""
}

// These rules can only withhold a grant; all remaining cases still require
// the normal reviewer and execution checks.
var approvalNoWrite = regexp.MustCompile(`(?i)(?:(?:^|[\s，,。；;：:！!])(?:请|请先|先|保持|仅)?只读|(?:仅|只)(?:做)?(?:分析|查看|检查|阅读|查询|给建议)|(?:不要|不准|不可|不允许|禁止|别|不得|不能|不)(?:再|做(?:任何)?|进行(?:任何)?)?(?:写入|写文件|改动|修改|保存|落盘|更改|编辑|改文件)|(?:^|[.,;\n：:！!])\s*(?:please |keep it |strictly )?read[ -]?only\b|\b(?:do not|don't|never|no)\s+(?:edit|change|modify|write|save|changes|writes)\b)`)
var approvalNoShell = regexp.MustCompile(`(?i)(?:不要|禁止|不准|不得|不允许|别|不)(?:执行|运行|使用|调用|用)(?:任何)?(?:命令|shell|终端)|\b(?:do not|don't|never)\s+(?:run|execute)\s+(?:any\s+)?(?:shell\s+)?commands?\b`)

func approvalIntentRestriction(t *Task, prompt string) string {
	if t.TerminalBenchBridgeRequired {
		return ""
	}
	switch t.Status {
	case "awaiting_approval":
		if approvalNoWrite.MatchString(prompt) {
			return "用户要求只读或限制修改，未自动批准文件写入"
		}
	case "awaiting_clarification":
		var q struct {
			Kind    string `json:"approvalKind"`
			Command string `json:"command"`
		}
		if json.Unmarshal(t.PendingQuestion, &q) == nil && (q.Kind == "shell" || q.Kind == environmentShellKind) {
			if approvalNoShell.MatchString(prompt) {
				return "用户限制执行命令，未自动放行"
			}
			if approvalNoWrite.MatchString(prompt) && !shellIsProvenReadOnly(q.Command) {
				return "用户限制修改，无法确认命令只读，未自动放行"
			}
		}
	}
	return ""
}
