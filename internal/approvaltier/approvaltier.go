// Package approvaltier classifies shell commands into coarse, deterministic
// risk tiers for the approval pipeline: proven read-only, reviewable, or
// always-human protected.
//
// The analysis never widens the sandbox: a read-only command still runs under
// the same sandbox policy. Product-specific checks (for example the assistant
// private zone) are injected through Policy so this package stays free of App
// state and filesystem layout.
package approvaltier

import (
	"strings"

	"aide/internal/shellcmd"
)

// Tier is the risk class of a shell command.
type Tier int

const (
	// ReadOnly is proven to have no write, network or process side effects by
	// the literal shell lexer (or by the hardened git profile).
	ReadOnly Tier = iota
	// Review may change files or external state and is decided by the session
	// policy: human, assisted reviewer, or full-auto.
	Review
	// Protected is destructive, networked or crosses the assistant zone. A
	// human must confirm it in every session mode, including full-auto.
	Protected
)

func (t Tier) String() string {
	switch t {
	case ReadOnly:
		return "read-only"
	case Protected:
		return "protected"
	default:
		return "review"
	}
}

// Policy carries product-specific checks that run before the generic tier
// analysis. The zero value is valid and skips them.
type Policy struct {
	// AssistantZone reports a violation when a command reaches a product
	// private area that sandboxed commands must never see.
	AssistantZone func(command string) (reason string, protected bool)
}

// Classify returns the tier and a short, user-facing reason used in receipts
// and tests.
func (p Policy) Classify(command string) (Tier, string) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return Review, "空命令"
	}
	if reason, protected := p.ProtectedByRule(trimmed); protected {
		return Protected, reason
	}
	// Whole-command proof first: the literal lexer already handles pipelines.
	if shellcmd.ReadOnlyAllowed(trimmed) {
		return ReadOnly, "字面只读命令"
	}
	if _, ok := GitReadOnlyCommand(trimmed); ok {
		return ReadOnly, "git 只读硬化命令"
	}
	// Then per-segment protection so a destructive segment inside an otherwise
	// unparsable pipeline is still promoted to a human decision.
	if words, _, ok := shellcmd.LiteralCommands(trimmed); ok {
		best, bestReason := ReadOnly, ""
		for _, segment := range words {
			tier, reason := segmentProtection(segment)
			if tier == Protected {
				return tier, reason
			}
			if tier == Review && best == ReadOnly {
				best, bestReason = tier, reason
			}
		}
		if best != ReadOnly {
			return best, bestReason
		}
	}
	return Review, "可能写入、联网或无法静态判定"
}

// ProtectedByRule reports the product rules that forbid remembering or
// auto-approving a command: the assistant private zone and destructive patterns.
// Callers that only need this narrow guard (remembered approvals, receipts) use
// it directly; Classify additionally promotes protected segments inside
// pipelines, so Classify's Protected is a superset of this result.
func (p Policy) ProtectedByRule(command string) (string, bool) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return "", false
	}
	if p.AssistantZone != nil {
		if _, protected := p.AssistantZone(trimmed); protected {
			return "触及助手私有目录", true
		}
	}
	if reason, blocked := DestructiveReason(trimmed); blocked {
		return reason, true
	}
	return "", false
}

// ProvenReadOnly reports whether the analysis proves the command has no side
// effects. Sandbox read-only mode uses the same proof.
func (p Policy) ProvenReadOnly(command string) bool {
	tier, _ := p.Classify(command)
	return tier == ReadOnly
}

// protectedCommandWords are tokens that must never be auto-approved by a
// session mode. The list is about intent, not completeness: unknown commands
// stay in Review, which still requires a decision.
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

func segmentProtection(segment []string) (Tier, string) {
	if len(segment) == 0 {
		return ReadOnly, ""
	}
	name := strings.ToLower(segment[0])
	for _, word := range protectedCommandWords {
		if name == word {
			return Protected, "受保护命令：" + word
		}
	}
	for _, manager := range protectedPackageManagers {
		if name == manager && len(segment) > 1 {
			switch segment[1] {
			case "install", "add", "i", "update", "upgrade", "uninstall", "remove", "rm", "publish", "exec", "run", "dlx":
				return Protected, "包管理器变更：" + manager + " " + segment[1]
			}
		}
	}
	if name == "git" && len(segment) > 1 {
		for _, sub := range protectedGitSubcommands {
			if segment[1] == sub {
				return Protected, "受保护的 git 子命令：" + sub
			}
		}
	}
	if strings.HasPrefix(segment[0], "/") || strings.HasPrefix(segment[0], "./") || strings.HasPrefix(segment[0], "../") {
		// Executing a path is never auto-approved unless the literal lexer
		// already proved it read-only, which it cannot for arbitrary binaries.
		return Review, "显式路径可执行文件"
	}
	return ReadOnly, ""
}

// GitReadOnlyCommand returns a hardened, equivalent command for repository
// reads, or ok=false when the command is not a plain git read.
//
// Git can execute helpers through configuration (pagers, fsmonitor, external
// diff/textconv, protocol extensions). The hardened profile disables all of
// them, so reading history cannot become code execution.
func GitReadOnlyCommand(command string) (string, bool) {
	commands, _, ok := shellcmd.LiteralCommands(command)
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

// DestructiveReason reports the destructive pattern hit by a command.
func DestructiveReason(command string) (string, bool) {
	low := strings.ToLower(command)
	patterns := []string{
		"rm" + " -rf", "rm" + " -r/", "rm" + " --",
		"su" + "do", "su" + " -c",
		"git " + "push", "git " + "reset --hard", "git " + "clean -fdx",
		"mk" + "fs", "dd " + "if=", "fd" + "isk",
		"ki" + "llall", "ki" + "ll -9", "pki" + "ll",
		"chm" + "od -R 777", "ch" + "own -R",
		" > /dev/" + "sd", " > /dev/" + "hd",
		" | " + "sh", " | " + "bas" + "h", " | " + "zsh",
		":()", // fork bomb
	}
	for _, pat := range patterns {
		if strings.Contains(low, pat) {
			return "检测到破坏性操作模式（" + strings.TrimSpace(pat) + "）", true
		}
	}
	if powerControlCommandPresent(command) {
		return "检测到关机或重启命令", true
	}
	// 新增：更精确的危险模式，命中时返回可解释的具体原因
	if strings.Contains(low, "--no-preserve-root") {
		return "检测到极端删除模式（--no-preserve-root，绕过根目录保护）", true
	}
	if shellBuiltinCommandPresent(command, "eval") {
		return "检测到 eval 动态执行（可能被注入任意命令）", true
	}
	if shellBuiltinCommandPresent(command, "exec") {
		return "检测到 exec 危险用法（替换当前 shell 进程）", true
	}
	// 远程脚本执行：curl/wget/fetch 下载内容直接管道给 shell
	if strings.Contains(low, "curl") || strings.Contains(low, "wget") || strings.Contains(low, "fetch") {
		for _, sh := range []string{"|bash", "| bash", "|sh", "| sh", "|zsh", "| zsh", "|ash", "| ash", "|ksh", "| ksh", "|fish", "| fish"} {
			if strings.Contains(low, sh) {
				return "检测到远程脚本执行模式（curl/wget 管道给 " + strings.TrimSpace(sh) + "，未经校验直接执行下载内容）", true
			}
		}
	}
	// 环境变量泄露：env/printenv 配合管道或网络外传
	if (IsShellWord(low, "env") || IsShellWord(low, "printenv")) &&
		(strings.Contains(low, "http://") || strings.Contains(low, "https://") ||
			strings.Contains(low, "|curl") || strings.Contains(low, "| curl") ||
			strings.Contains(low, "|wget") || strings.Contains(low, "| wget") ||
			strings.Contains(low, "|nc") || strings.Contains(low, "| nc") ||
			strings.Contains(low, "/dev/tcp/")) {
		return "检测到环境变量泄露外传模式（env/printenv 经管道或网络输出）", true
	}
	return "", false
}

// Only exempt a single literal echo or printf. Unknown shell syntax and
// wrappers remain conservative, including nested commands and expansions.
func powerControlCommandPresent(command string) bool {
	commands, _, ok := shellcmd.LiteralCommands(command)
	if ok && len(commands) == 1 && len(commands[0]) > 0 &&
		(commands[0][0] == "echo" || commands[0][0] == "printf") {
		return false
	}
	containsPowerControl := func(s string) bool {
		low := strings.ToLower(s)
		for _, word := range []string{"shutdown", "reboot", "halt", "poweroff"} {
			if strings.Contains(low, word) {
				return true
			}
		}
		return false
	}
	if containsPowerControl(command) {
		return true
	}
	// Literal quoting can split a command name in the original input.
	for _, words := range commands {
		for _, word := range words {
			if containsPowerControl(word) {
				return true
			}
		}
	}
	return false
}

// shellBuiltinCommandPresent distinguishes a shell builtin in command
// position from the same word used as an argument to another program (for
// example, `python dbgw.py exec ...`). Literal commands are parsed with the
// same restricted lexer used by the approval pipeline. If the syntax is not
// understood, retain the conservative word check so dynamic shell code still
// requires manual confirmation.
func shellBuiltinCommandPresent(command, builtin string) bool {
	commands, _, ok := shellcmd.LiteralCommands(command)
	if !ok {
		// A path glob makes the strict lexer return unknown. For a narrowly
		// recognized diagnostic, inspect command positions without treating
		// quoted grep patterns as shell code. This never proves read-only.
		if globCommands, parsed := literalCommandsWithPathGlobs(command); parsed {
			for _, words := range globCommands {
				if shellSegmentInvokesBuiltin(words, builtin) {
					return true
				}
			}
			if literalDiagnosticCommands(globCommands) {
				return false
			}
		}
		return IsShellWord(strings.ToLower(command), builtin)
	}
	for _, words := range commands {
		if shellSegmentInvokesBuiltin(words, builtin) {
			return true
		}
	}
	return false
}

// literalCommandsWithPathGlobs substitutes only unquoted stars in absolute
// path words for command-position inspection. Other shell syntax must still
// pass the strict lexer. Its result must never be used to authorize execution.
func literalCommandsWithPathGlobs(command string) ([][]string, bool) {
	if len(command) > 16000 {
		return nil, false
	}
	var normalized strings.Builder
	var quote byte
	wordStart, absolute, changed := true, false, false
	for i := 0; i < len(command); i++ {
		c := command[i]
		if quote != 0 {
			normalized.WriteByte(c)
			if c == quote {
				quote = 0
			} else if quote == '"' && c == '\\' && i+1 < len(command) {
				i++
				normalized.WriteByte(command[i])
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote, wordStart, absolute = c, false, false
			normalized.WriteByte(c)
			continue
		}
		if c == '\\' && i+1 < len(command) {
			wordStart, absolute = false, false
			normalized.WriteByte(c)
			i++
			normalized.WriteByte(command[i])
			continue
		}
		if strings.ContainsRune(" \t|&;", rune(c)) {
			wordStart, absolute = true, false
			normalized.WriteByte(c)
			continue
		}
		if wordStart {
			absolute, wordStart = c == '/', false
		}
		if c == '*' {
			if !absolute {
				return nil, false
			}
			normalized.WriteByte('x')
			changed = true
			continue
		}
		normalized.WriteByte(c)
	}
	if !changed {
		return nil, false
	}
	commands, _, ok := shellcmd.LiteralCommands(normalized.String())
	return commands, ok
}

// Restrict the exception to simple diagnostic commands and conditional
// keywords. Unknown commands and wrappers retain the conservative guard.
func literalDiagnosticCommands(commands [][]string) bool {
	for _, words := range commands {
		if len(words) == 0 {
			return false
		}
		i := 0
		switch words[i] {
		case "if", "then", "else", "elif":
			i++
		case "fi":
			if len(words) != 1 {
				return false
			}
			continue
		}
		if i >= len(words) {
			return false
		}
		switch words[i] {
		case "grep", "stat", "ls", "echo", "true", "false":
		default:
			return false
		}
	}
	return len(commands) > 0
}

func shellSegmentInvokesBuiltin(words []string, builtin string) bool {
	i := 0
	for i < len(words) {
		if shellAssignmentWord(words[i]) {
			i++
			continue
		}
		switch words[i] {
		case "!", "builtin", "if", "then", "else", "elif", "while", "until", "do":
			i++
			continue
		case "command":
			i++
			for i < len(words) && (words[i] == "--" || words[i] == "-p" || words[i] == "-v" || words[i] == "-V") {
				i++
			}
			continue
		case "time":
			i++
			if i < len(words) && words[i] == "-p" {
				i++
			}
			continue
		default:
			return words[i] == builtin
		}
	}
	return false
}

func shellAssignmentWord(word string) bool {
	eq := strings.IndexByte(word, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := word[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// IsShellWord reports whether w appears in low as a standalone shell keyword
// (surrounded by non-word characters or string boundaries). It keeps
// eval/exec detection from matching filenames such as execute.py or evaluate.
func IsShellWord(low, w string) bool {
	n := len(w)
	isWord := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	isJoinedHyphen := func(i int) bool {
		return i > 0 && i+1 < len(low) && low[i] == '-' && isWord(low[i-1]) && isWord(low[i+1])
	}
	for i := 0; i+n <= len(low); i++ {
		if low[i:i+n] != w {
			continue
		}
		leftOK := i == 0 || (!isWord(low[i-1]) && !isJoinedHyphen(i-1))
		rightOK := i+n >= len(low) || (!isWord(low[i+n]) && !isJoinedHyphen(i+n))
		if leftOK && rightOK {
			return true
		}
	}
	return false
}
