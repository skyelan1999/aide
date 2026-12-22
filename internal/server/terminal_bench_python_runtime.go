package server

import (
	"path"
	"regexp"
	"strings"

	"aide/internal/shellcmd"
)

var terminalBenchPythonName = regexp.MustCompile(`^python3(?:\.[0-9]{1,2})?$`)

// Only a single literal script invocation is eligible for additional static
// evidence. This does not change the command or authorize its execution.
func terminalBenchPythonReviewTarget(command string) (string, string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) < 2 || len(commands[0]) > 32 {
		return "", "", false
	}
	words := commands[0]
	executable := words[0]
	if !terminalBenchPythonName.MatchString(path.Base(executable)) ||
		(path.IsAbs(executable) && path.Dir(executable) != "/usr/local/bin" && path.Dir(executable) != "/usr/bin") ||
		(!path.IsAbs(executable) && executable != path.Base(executable)) {
		return "", "", false
	}
	i := 1
	// Match the isolated standard-library probe recommended by Harbor, as
	// well as the existing bytecode-only option. Other flags remain ineligible.
	if len(words) >= 4 && words[1] == "-I" && words[2] == "-S" && words[3] == "-B" {
		i = 4
	} else if words[i] == "-B" {
		i++
	}
	if i >= len(words) || strings.HasPrefix(words[i], "-") || !strings.HasSuffix(words[i], ".py") {
		return "", "", false
	}
	entry := words[i]
	if strings.HasPrefix(entry, "./") {
		entry = strings.TrimPrefix(entry, "./")
	}
	entry, err := benchPath(entry)
	if err != nil || !strings.HasPrefix(entry, "/app/") {
		return "", "", false
	}
	return executable, entry, true
}
