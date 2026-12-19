package server

import (
	"path"
	"strings"

	"aide/internal/shellcmd"
)

// terminalBenchReviewPaths extracts path-shaped literal arguments from a
// simple command in the trial's default working directory. These are candidates
// only, without knowledge of the command's behavior or implicit outputs.
func terminalBenchReviewPaths(command string) []string {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) < 2 {
		return nil
	}
	words := commands[0]
	if strings.Contains(words[0], "=") {
		return nil
	}
	switch path.Base(words[0]) {
	case "cd", "pushd", "popd", "env", "sudo", "setpriv", "runuser", "sh", "bash", "zsh", "dash", "fish":
		return nil
	}
	for _, word := range words[1:] {
		if strings.HasPrefix(word, "-C") || strings.HasPrefix(word, "--chdir") || strings.HasPrefix(word, "--directory") {
			return nil
		}
	}
	var paths []string
	seen := make(map[string]bool)
	for i, word := range words[1:] {
		explicitOutput := i > 0 && (words[i] == "-o" || words[i] == "--output")
		if word == "" || strings.HasPrefix(word, "-") || (!explicitOutput && !strings.ContainsAny(word, "/.")) ||
			strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./+-") != "" {
			continue
		}
		// Do not normalize traversal or hidden components into an allowed path.
		if strings.HasPrefix(word, "./") {
			word = strings.TrimPrefix(word, "./")
		}
		if path.Clean(word) != word {
			continue
		}
		p, err := benchPath(word)
		if err != nil || seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
		if len(paths) == 16 {
			break
		}
	}
	// Some compilers derive output names from the input. Observe only the
	// bounded candidates for recognized invocations, without assuming that
	// the command will write them or that they are safe to overwrite.
	for _, p := range coqReviewOutputPaths(words) {
		if !seen[p] && len(paths) < 16 {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	return paths
}
