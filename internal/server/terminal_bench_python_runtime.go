package server

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"aide/internal/shellcmd"
)

var terminalBenchPythonName = regexp.MustCompile(`^python3(?:\.[0-9]{1,2})?$`)

func terminalBenchPythonExecutable(executable string) bool {
	return terminalBenchPythonName.MatchString(path.Base(executable)) &&
		((path.IsAbs(executable) && path.Clean(executable) == executable && (path.Dir(executable) == "/usr/local/bin" || path.Dir(executable) == "/usr/bin")) ||
			(!path.IsAbs(executable) && executable == path.Base(executable)))
}

// Only the exact isolated literal form is eligible for static evidence. The
// source remains untrusted and the command still requires independent review.
func terminalBenchPythonInlineReviewTarget(command string) (string, string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) != 6 {
		return "", "", false
	}
	w := commands[0]
	if !terminalBenchPythonExecutable(w[0]) || w[1] != "-I" || w[2] != "-S" || w[3] != "-B" || w[4] != "-c" ||
		len(w[5]) == 0 || len(w[5]) > 8<<10 || !utf8.ValidString(w[5]) || strings.ContainsAny(w[5], "\x00\r\n") {
		return "", "", false
	}
	return w[0], w[5], true
}

func terminalBenchPythonMetadataRequest(command string) map[string]any {
	if executable, entry, ok := terminalBenchPythonReviewTarget(command); ok {
		return map[string]any{"op": "python_runtime_metadata", "executable": executable, "path": entry}
	}
	if executable, source, ok := terminalBenchPythonInlineReviewTarget(command); ok {
		return map[string]any{"op": "python_inline_runtime_metadata", "executable": executable, "source": source}
	}
	return nil
}

// Only a single literal script invocation is eligible for additional static
// evidence. This does not change the command or authorize its execution.
func terminalBenchPythonReviewTarget(command string) (string, string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) < 2 || len(commands[0]) > 32 {
		return "", "", false
	}
	words := commands[0]
	executable := words[0]
	if !terminalBenchPythonExecutable(executable) {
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
