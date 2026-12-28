package server

import (
	"regexp"
	"strings"
	"unicode"

	"aide/internal/shellcmd"
)

// A confirmation records what the user actually saw. It cannot grant a
// permission or release a command. Only the independent reviewer sees it.
type shellConfirmation struct {
	sessionID, runID, command, prompt, sandbox string
	root                                       AgentRoot
	revision, generation, policy               uint64
	round                                      int64
}

type shellConfirmationKey struct{}

var (
	shellConfirmationRequest   = regexp.MustCompile(`(?i)先问我|先.{0,8}确认|确认后|同意后|确认再|同意再|ask me first|confirm (?:with me |it )?before|after (?:my )?(?:confirmation|approval)`)
	shellExecutionRequest      = regexp.MustCompile(`(?i)执行|运行|\b(?:run|execute)\b`)
	shellConfirmationExclusion = regexp.MustCompile(`(?i)取消|拒绝|放弃|跳过|停止|禁止|撤销|解释|讲解|分析|模拟|举例|举个例|(?:仅|只)(?:描述|说明|讨论)|(?:不|别|无需|无须|勿)(?:要|再|允许|同意|准|得|实际|继续)?(?:执行|运行|确认)|\b(?:cancel|decline|refuse|skip|explain|simulate|never|not|don't)\b`)
)

// A single literal must be present in the user's own request and in an
// execution question. A model-supplied paraphrase is not a command binding.
func shellConfirmationCommand(prompt, question string) string {
	parts := strings.Split(prompt, "`")
	if len(parts) != 3 {
		return ""
	}
	cmd := parts[1]
	if cmd == "" || len(cmd) > 512 || cmd != strings.TrimSpace(cmd) || strings.IndexFunc(cmd, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return ""
	}
	request := parts[0] + " " + parts[2]
	if !shellConfirmationRequest.MatchString(request) || !shellExecutionRequest.MatchString(request) || shellConfirmationExclusion.MatchString(request) || approvalNoShell.MatchString(prompt) || approvalNoWrite.MatchString(prompt) {
		return ""
	}
	before, after, ok := strings.Cut(question, "`"+cmd+"`")
	if !ok || strings.Contains(before+after, "`") || !shellExecutionRequest.MatchString(before+after) || shellConfirmationExclusion.MatchString(before+after) {
		return ""
	}
	parsed, _, ok := shellcmd.LiteralCommands(cmd)
	if tier, _ := shellApprovalTier(cmd); !ok || len(parsed) != 1 || tier != ApprovalTierReview || commandManualReason("shell", cmd) != "" {
		return ""
	}
	return cmd
}

// Capture the scope before showing the card. A saved or resumed task cannot
// inherit a confirmation, nor can a delegated or generated prompt supply it.
func (a *App) shellConfirmationQuestion(t *Task, question string) (string, *shellConfirmation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.approvalSessionLocked(t)
	if s == nil || s.Deleted || s.ParentID != "" || s.ApprovalMode != "" || !t.AutoReview || t.StopRequested || t.PauseRequested ||
		t.AssistantManaged || t.TerminalBenchBridgeRequired || t.FileAppliedFrom != "" || t.ApprovalRetryOf != "" || t.ResumedFrom != "" ||
		t.ParentTaskID != "" || t.WorktreeID != "" || a.executionEnvironment != nil || a.workspaceMode() != "local" ||
		t.WorkspaceID != a.wsID() || t.WorkspaceRev != a.wsRevision {
		return question, nil
	}
	prompt, ok := a.approvalAuthorizationLocked(t)
	if !ok || prompt != t.Prompt {
		return question, nil
	}
	cmd := shellConfirmationCommand(prompt, question)
	if cmd == "" {
		return question, nil
	}
	text := "是否同意在当前工作目录执行一次以下命令？确认后仍需独立审核。\n" + cmd
	return text, &shellConfirmation{
		sessionID: s.ID, runID: t.ID, command: cmd, prompt: prompt, sandbox: sandboxMode(a.settings.SandboxMode),
		root: t.AgentRoot, revision: a.wsRevision, generation: t.approvalGeneration, policy: a.approvalPolicy.Revision, round: t.answerRound + 1,
	}
}

// The next tool consumes the confirmation even if it cannot execute. Recheck
// the exact approval round and current scope under a.mu before review.
func (c *shellConfirmation) matches(a *App, s *Session, t *Task, prompt, cmd string) bool {
	return c != nil && s != nil && s.ID == c.sessionID && s.ApprovalMode == "" && t.ID == c.runID &&
		t.answerRound == c.round+1 && t.approvalGeneration == c.generation && !t.PauseRequested && !t.StopRequested &&
		a.approvalPolicy.Revision == c.policy && a.wsRevision == c.revision && t.WorkspaceRev == c.revision &&
		t.AgentRoot == c.root && a.wsID() == t.WorkspaceID && a.workspaceMode() == "local" &&
		sandboxMode(a.settings.SandboxMode) == c.sandbox && c.prompt == prompt && c.command == cmd
}
