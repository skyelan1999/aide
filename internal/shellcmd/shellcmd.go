// Package shellcmd is the deterministic literal-shell analyzer used by the
// approval pipeline. It never executes anything: it parses a command string
// into simple-command segments and classifies whether the whole command is
// proven read-only.
//
// The grammar is deliberately a literal subset, not a general shell parser.
// Expansion, redirection, globbing, subshells and command substitution all make
// a command "unknown", which the approval layer treats as requiring a
// decision. Unknown syntax must never be best-effort executed.
package shellcmd

import (
	"regexp"
	"strings"
)

// Segment is a deterministic approval/audit description of one literal simple
// command. It never authorizes a command by itself.
type Segment struct {
	Index        int      `json:"index"`
	JoinBefore   string   `json:"joinBefore,omitempty"`
	Command      string   `json:"command"`
	Words        []string `json:"words"`
	ReadOnly     bool     `json:"readOnly"`
	ManualReason string   `json:"manualReason,omitempty"`
}

// Analysis is the parse result for a whole command line.
type Analysis struct {
	ParseStatus      string    `json:"parseStatus"`
	RequiresApproval bool      `json:"requiresApproval"`
	Segments         []Segment `json:"segments,omitempty"`
}

// ReadOnlyAllowed reports whether the literal analyzer proves the whole
// command has no write, network or process side effects.
func ReadOnlyAllowed(command string) bool {
	analysis := Analyze(command)
	return analysis.ParseStatus == "literal" && !analysis.RequiresApproval
}

// Analyze parses and classifies a command line.
func Analyze(command string) Analysis {
	commands, joins, discardStderr, ok := parseLiteralShellCommands(command, true)
	if !ok {
		return Analysis{ParseStatus: "unknown", RequiresApproval: true}
	}
	analysis := Analysis{ParseStatus: "literal", Segments: make([]Segment, 0, len(commands))}
	for i, words := range commands {
		segment := Segment{Index: i, Command: strings.Join(words, " "), Words: append([]string(nil), words...)}
		if i > 0 && i-1 < len(joins) {
			segment.JoinBefore = joins[i-1]
		}
		if words[0] == "cd" {
			segment.ReadOnly = len(words) == 2 && !strings.HasPrefix(words[1], "-") && words[1] != "" && i < len(joins) && joins[i] == "&&"
		} else {
			segment.ReadOnly = literalReadOnlyCommand(words)
		}
		if !segment.ReadOnly {
			analysis.RequiresApproval = true
		}
		if discardStderr[i] {
			// Never use the exception to normalize a write-capable command.
			switch words[0] {
			case "ls", "find", "head", "tail", "cat", "stat", "wc", "grep":
				if !segment.ReadOnly {
					return Analysis{ParseStatus: "unknown", RequiresApproval: true}
				}
			default:
				return Analysis{ParseStatus: "unknown", RequiresApproval: true}
			}
			segment.Command += " 2>/dev/null"
		}
		analysis.Segments = append(analysis.Segments, segment)
	}
	return analysis
}

// LiteralCommands returns the parsed simple commands and their join operators.
// It uses the strict grammar (no stderr-discard exception).
func LiteralCommands(command string) ([][]string, []string, bool) {
	commands, joins, _, ok := parseLiteralShellCommands(command, false)
	return commands, joins, ok
}

// Accept only a trailing literal stderr discard in the read-only analyser.
// Other consumers use the original even stricter literal grammar.
func parseLiteralShellCommands(command string, allowStderrDiscard bool) ([][]string, []string, []bool, bool) {
	// Bound parser resource use by bytes, not by an arbitrary number of simple
	// commands. A 16 KiB command remains finite while supporting long pipelines.
	if len(command) > 16000 || strings.ContainsAny(command, "\x00\n\r") {
		return nil, nil, nil, false
	}
	var commands [][]string
	var joins, words []string
	var stderrDiscards []bool
	stderrDiscarded := false
	const stderrDiscard = "2>/dev/null"
	var word strings.Builder
	started := false
	var quote byte
	flushWord := func() {
		if started {
			words = append(words, word.String())
			word.Reset()
			started = false
		}
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		if stderrDiscarded && !strings.ContainsRune(" \t|&;", rune(c)) {
			return nil, nil, nil, false
		}
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		if c == '$' || c == '`' {
			return nil, nil, nil, false
		}
		if c == '\\' {
			if i+1 >= len(command) {
				return nil, nil, nil, false
			}
			next := command[i+1]
			// Inside a double-quoted word, a backslash before regex punctuation
			// (grep BRE alternation such as "a\|b") is a literal character, not a
			// shell escape. Keep rejecting expansion characters regardless.
			if quote == '"' && next != '$' && next != '`' && strings.ContainsRune("|.*+?()[]{}^-/", rune(next)) {
				word.WriteByte(next)
				started = true
				i++
				continue
			}
			if next != ' ' && next != '\t' && next != '\'' && next != '"' && next != '\\' {
				return nil, nil, nil, false
			}
			word.WriteByte(next)
			started = true
			i++
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		if allowStderrDiscard && !stderrDiscarded && !started && len(words) > 0 &&
			strings.HasPrefix(command[i:], stderrDiscard) {
			next := i + len(stderrDiscard)
			if next == len(command) || strings.ContainsRune(" \t|&;", rune(command[next])) {
				stderrDiscarded = true
				i = next - 1
				continue
			}
		}
		switch c {
		case '\'', '"':
			quote = c
			started = true
		case ' ', '\t':
			flushWord()
		case '|', '&', ';':
			flushWord()
			if len(words) == 0 {
				return nil, nil, nil, false
			}
			join := string(c)
			if c == '&' {
				if i+1 >= len(command) || command[i+1] != '&' {
					return nil, nil, nil, false
				}
				join = "&&"
				i++
			} else if c == '|' && i+1 < len(command) && command[i+1] == '|' {
				join = "||"
				i++
			}
			commands = append(commands, words)
			stderrDiscards = append(stderrDiscards, stderrDiscarded)
			stderrDiscarded = false
			words = nil
			joins = append(joins, join)
		case '<', '>', '(', ')', '{', '}', '*', '?', '[', ']', '~', '#':
			return nil, nil, nil, false
		default:
			word.WriteByte(c)
			started = true
		}
	}
	if quote != 0 {
		return nil, nil, nil, false
	}
	flushWord()
	if len(words) == 0 {
		return nil, nil, nil, false
	}
	return append(commands, words), joins, append(stderrDiscards, stderrDiscarded), true
}

var readOnlySedSelection = regexp.MustCompile(`^[0-9]+(,[0-9]+|,\$)?p$`)

func literalReadOnlyCommand(words []string) bool {
	name := words[0]
	// No executable paths, env assignments, interpreters or arbitrary scripts.
	switch name {
	case "ls", "cat", "head", "tail", "wc", "stat", "pwd", "echo", "which", "type", "true", "false", "test", "du", "df", "grep", "tr":
		return true
	case "find", "rg", "file":
		for _, w := range words[1:] {
			option := strings.SplitN(w, "=", 2)[0]
			if name == "find" {
				switch option {
				case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls":
					return false
				}
			}
			if name == "rg" && len(option) > 2 && strings.HasPrefix(option, "--") && strings.HasPrefix("--pre", option) {
				return false
			}
			if name == "file" && ((len(option) > 2 && strings.HasPrefix(option, "--") && strings.HasPrefix("--compile", option)) || (strings.HasPrefix(option, "-") && !strings.HasPrefix(option, "--") && strings.Contains(option, "C"))) {
				return false
			}
		}
		return true
	case "sed":
		// Only numeric print selections; never -i, w/e commands or arbitrary scripts.
		return len(words) >= 3 && words[1] == "-n" && readOnlySedSelection.MatchString(words[2]) && sedReadOperands(words[3:])
	case "git":
		// Repository-local Git configuration can execute helpers even for
		// commands such as status/diff. Until Git runs through a fully
		// controlled config wrapper, use the normal per-command approval path.
		return false
	}
	return LegacyReadOnlyAllowed(strings.Join(words, " "))
}

func sedReadOperands(words []string) bool {
	for _, w := range words {
		if strings.HasPrefix(w, "-") {
			return false
		}
	}
	return true
}

// LegacyReadOnlyAllowed is the pre-literal allowlist retained for command
// names the segment classifier does not model itself. It is intentionally
// conservative and treats any expansion or redirection syntax as unknown.
func LegacyReadOnlyAllowed(command string) bool {
	low := strings.TrimSpace(strings.ToLower(command))
	// 任何可触发 shell 求值、链式执行、重定向、模式展开或后台运行的语法，
	// 都不能靠命令名前缀证明只读（例如 cat $(touch x)）。保守地转入逐条确认。
	if strings.ContainsAny(low, ">&|<>;$`(){}*?[]\\\n\r\"'") {
		return false
	}
	// A read-only program name is insufficient: these options write files or
	// execute helper programs. Ambiguous commands go through normal approval.
	words := strings.Fields(low)
	if len(words) == 0 {
		return false
	}
	for _, word := range words[1:] {
		option := strings.SplitN(word, "=", 2)[0]
		if words[0] == "find" {
			switch option {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls":
				return false
			}
		}
		if words[0] == "rg" && option == "--pre" {
			return false
		}
		if words[0] == "file" && (option == "-c" || option == "--compile") {
			return false
		}
	}
	if strings.HasPrefix(low, "git branch") {
		return low == "git branch" || low == "git branch -a" || low == "git branch -r" || low == "git branch --list" || low == "git branch --show-current"
	}
	if strings.HasPrefix(low, "git remote") {
		return low == "git remote" || low == "git remote -v" || low == "git remote --verbose"
	}
	if strings.HasPrefix(low, "go env") {
		for _, word := range words[2:] {
			if strings.HasPrefix(word, "-") && word != "-json" {
				return false
			}
		}
	}
	allowed := []string{
		"ls", "cat", "head", "tail", "wc", "stat", "file", "find", "grep", "rg",
		"pwd", "echo", "which", "type", "true", "false", "test", "du", "df",
		"git status", "git diff", "git log", "git show", "git blame", "git branch",
		"git remote", "git config --get", "git rev-parse", "git ls-files",
		"go env", "go version", "go list", "go doc",
		"python3 --version", "python --version", "pip --version",
		"node --version", "npm --version", "yarn --version",
	}
	for _, a := range allowed {
		if low == a || strings.HasPrefix(low, a+" ") {
			return true
		}
	}
	return false
}
