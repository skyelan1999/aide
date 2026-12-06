package server

import "strings"

// ApprovalTier is the risk class of a shell command. It decides whether the
// command can run without a question, whether it may be reviewed by the
// assisted reviewer, or whether a human must decide even when the session is
// set to full-auto.
//
// The tiers are intentionally coarse and deterministic. They never widen the
// sandbox: a read-only command still runs under the same sandbox policy.
type ApprovalTier int

const (
	// ApprovalTierReadOnly is proven to have no write, network or process
	// side effects by the literal shell lexer (or by the hardened git profile).
	ApprovalTierReadOnly ApprovalTier = iota
	// ApprovalTierReview may change files or external state and is decided by
	// the session policy: human, assisted reviewer, or full-auto.
	ApprovalTierReview
	// ApprovalTierProtected is destructive, networked or crosses the assistant
	// zone. A human must confirm it in every session mode, including full-auto.
	ApprovalTierProtected
)

func (t ApprovalTier) String() string {
	switch t {
	case ApprovalTierReadOnly:
		return "read-only"
	case ApprovalTierProtected:
		return "protected"
	default:
		return "review"
	}
}

// protectedCommandWords are tokens that must never be auto-approved by a
// session mode. The list is about intent, not completeness: unknown commands
// stay in ApprovalTierReview, which still requires a decision.
var protectedCommandWords = []string{
	"sudo", "su", "doas",
	"curl", "wget", "ssh", "scp", "sftp", "rsync", "nc", "ncat", "netcat", "socat", "telnet",
	"docker", "podman", "kubectl", "systemctl", "service", "launchctl",
	"crontab", "at", "chmod", "chown", "chgrp", "kill", "pkill", "killall",
	"mount", "umount", "diskutil", "fdisk", "mkfs", "dd",
	"shutdown", "reboot", "halt", "poweroff",
}

var protectedGitSubcommands = []string{
	"push", "reset", "clean", "checkout", "switch", "restore", "rebase", "merge",
	"cherry-pick", "am", "apply", "stash", "submodule", "filter-branch", "gc", "prune",
	"remote", "config", "init", "clone", "fetch", "pull", "commit", "tag", "branch",
	"worktree", "update-ref", "symbolic-ref", "notes", "replace", "credential",
}

// protectedPackageManagers covers installs/uninstalls that run arbitrary
// post-install scripts or modify the user's toolchain.
var protectedPackageManagers = []string{"npm", "pnpm", "yarn", "pip", "pip3", "gem", "brew", "cargo", "go", "apt", "apt-get", "port"}

// shellApprovalTier classifies a command. The second return value is a short,
// user-facing reason used in receipts and tests.
func shellApprovalTier(command string) (ApprovalTier, string) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return ApprovalTierReview, "空命令"
	}
	if _, protected := shellTouchesAssistantZone(trimmed); protected {
		return ApprovalTierProtected, "触及助手私有目录"
	}
	if reason, blocked := shellBlocked(trimmed); blocked {
		return ApprovalTierProtected, reason
	}
	// Whole-command proof first: the literal lexer already handles pipelines.
	if readOnlyAllowed(trimmed) {
		return ApprovalTierReadOnly, "字面只读命令"
	}
	if _, ok := gitReadOnlyCommand(trimmed); ok {
		return ApprovalTierReadOnly, "git 只读硬化命令"
	}
	// Then per-segment protection so a destructive segment inside an otherwise
	// unparsable pipeline is still promoted to a human decision.
	if words, _, ok := literalShellCommands(trimmed); ok {
		best, bestReason := ApprovalTierReadOnly, ""
		for _, segment := range words {
			tier, reason := segmentProtection(segment)
			if tier == ApprovalTierProtected {
				return tier, reason
			}
			if tier == ApprovalTierReview && best == ApprovalTierReadOnly {
				best, bestReason = tier, reason
			}
		}
		if best != ApprovalTierReadOnly {
			return best, bestReason
		}
	}
	return ApprovalTierReview, "可能写入、联网或无法静态判定"
}

func segmentProtection(segment []string) (ApprovalTier, string) {
	if len(segment) == 0 {
		return ApprovalTierReadOnly, ""
	}
	name := strings.ToLower(segment[0])
	for _, word := range protectedCommandWords {
		if name == word {
			return ApprovalTierProtected, "受保护命令：" + word
		}
	}
	for _, manager := range protectedPackageManagers {
		if name == manager && len(segment) > 1 {
			switch segment[1] {
			case "install", "add", "i", "update", "upgrade", "uninstall", "remove", "rm", "publish", "exec", "run", "dlx":
				return ApprovalTierProtected, "包管理器变更：" + manager + " " + segment[1]
			}
		}
	}
	if name == "git" && len(segment) > 1 {
		for _, sub := range protectedGitSubcommands {
			if segment[1] == sub {
				return ApprovalTierProtected, "受保护的 git 子命令：" + sub
			}
		}
	}
	if strings.HasPrefix(segment[0], "/") || strings.HasPrefix(segment[0], "./") || strings.HasPrefix(segment[0], "../") {
		// Executing a path is never auto-approved unless the literal lexer
		// already proved it read-only, which it cannot for arbitrary binaries.
		return ApprovalTierReview, "显式路径可执行文件"
	}
	return ApprovalTierReadOnly, ""
}

// gitReadOnlyCommand returns a hardened, equivalent command for repository
// reads, or ok=false when the command is not a plain git read.
//
// Git can execute helpers through configuration (pagers, fsmonitor, external
// diff/textconv, protocol extensions). The hardened profile disables all of
// them, so reading history cannot become code execution.
func gitReadOnlyCommand(command string) (string, bool) {
	commands, _, ok := literalShellCommands(command)
	if !ok || len(commands) != 1 || len(commands[0]) < 2 {
		return "", false
	}
	words := commands[0]
	if words[0] != "git" {
		return "", false
	}
	sub := ""
	rest := make([]string, 0, len(words)-1)
	for i := 1; i < len(words); i++ {
		w := words[i]
		if sub == "" && !strings.HasPrefix(w, "-") {
			sub = w
			continue
		}
		rest = append(rest, w)
	}
	if sub == "" {
		return "", false
	}
	switch sub {
	case "status", "diff", "show", "log", "rev-parse", "ls-files", "cat-file", "describe", "shortlog", "blame", "whatchanged":
	default:
		return "", false
	}
	for _, w := range rest {
		lower := strings.ToLower(w)
		switch {
		case lower == "-c", lower == "--config", strings.HasPrefix(lower, "--config="),
			strings.HasPrefix(lower, "-c="), lower == "--config-env", strings.HasPrefix(lower, "--config-env="):
			return "", false
		case lower == "--exec-path", strings.HasPrefix(lower, "--exec-path="),
			lower == "--upload-pack", strings.HasPrefix(lower, "--upload-pack="),
			lower == "--receive-pack", strings.HasPrefix(lower, "--receive-pack="):
			return "", false
		case lower == "-o", lower == "--open-files-in-pager", strings.HasPrefix(lower, "--open-files-in-pager="),
			lower == "--output", strings.HasPrefix(lower, "--output="):
			return "", false
		case lower == "--ext-diff", lower == "--textconv", lower == "--paginate", lower == "-p" && sub != "diff" && sub != "show" && sub != "log":
			return "", false
		}
	}
	hardened := []string{
		"git", "--no-pager",
		"-c", "core.pager=cat",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.editor=true",
		"-c", "diff.external=",
		"-c", "protocol.ext.allow=never",
		"-c", "gpg.program=/bin/false",
		sub,
	}
	if sub == "diff" || sub == "show" || sub == "log" || sub == "whatchanged" {
		hardened = append(hardened, "--no-ext-diff", "--no-textconv")
	}
	hardened = append(hardened, rest...)
	return strings.Join(hardened, " "), true
}

// shellIsProvenReadOnly reports whether the tier analysis proves the command
// has no side effects. Sandbox read-only mode uses the same proof.
func shellIsProvenReadOnly(command string) bool {
	tier, _ := shellApprovalTier(command)
	return tier == ApprovalTierReadOnly
}
