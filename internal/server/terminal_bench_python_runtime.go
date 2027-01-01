package server

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"aide/internal/shellcmd"
)

// An unversioned alias is only a candidate. The bridge must resolve it to a verified versioned Python 3 ELF.
// An explicit virtual environment path is only a candidate for static inspection.
var terminalBenchPythonVenvPath = regexp.MustCompile(`^/opt/[A-Za-z0-9][A-Za-z0-9_-]{0,63}/bin/python(?:3(?:\.[0-9]{1,2})?)?$`)

func terminalBenchPythonVenvExecutable(executable string) bool {
	return terminalBenchPythonVenvPath.MatchString(executable)
}

var terminalBenchPythonName = regexp.MustCompile(`^python(3(\.[0-9]{1,2})?)?$`)
var terminalBenchPythonExportName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func terminalBenchPythonExecutable(executable string) bool {
	return terminalBenchPythonVenvExecutable(executable) || terminalBenchPythonName.MatchString(path.Base(executable)) &&
		((path.IsAbs(executable) && path.Clean(executable) == executable && (path.Dir(executable) == "/usr/local/bin" || path.Dir(executable) == "/usr/bin")) ||
			(!path.IsAbs(executable) && executable == path.Base(executable)))
}

// Only the exact isolated literal form is eligible for static evidence. The
// source remains untrusted and the command still requires independent review.
func terminalBenchPythonInlineReviewTarget(command string) (string, string, bool) {
	executable, source, ok := terminalBenchPythonInlineArgument(command)
	if !ok || len(source) > 8<<10 {
		return "", "", false
	}
	return executable, source, true
}

func terminalBenchPythonInlineArgument(command string) (string, string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) != 6 {
		return "", "", false
	}
	w := commands[0]
	if !terminalBenchPythonExecutable(w[0]) || w[1] != "-I" || w[2] != "-S" || w[3] != "-B" || w[4] != "-c" ||
		len(w[5]) == 0 || !utf8.ValidString(w[5]) || strings.ContainsAny(w[5], "\x00\r\n") {
		return "", "", false
	}
	return w[0], w[5], true
}

// Multiline literals may select previously read sources for review. Keep
// the runtime metadata request and shell approval grammar separate and strict.
func terminalBenchPythonInlineEvidenceSource(command string) (string, bool) {
	source, ok := terminalBenchPythonInlineSource(command, false)
	return source, ok && len(source) <= 8<<10
}

// Path candidates can use the full shell review limit. This does not extend
// the smaller source budget for runtime inspection or imported file evidence.
func terminalBenchPythonInlineSource(command string, pathMetadataOnly bool) (string, bool) {
	if !strings.Contains(command, "\n") {
		_, source, ok := terminalBenchPythonInlineArgument(command)
		return source, ok
	}
	if len(command) > 16000 || strings.ContainsAny(command, "\x00\r") || !utf8.ValidString(command) {
		return "", false
	}
	prefix, quoted, found := strings.Cut(strings.Trim(command, " \t"), "'")
	if !found || !strings.HasSuffix(quoted, "'") || !strings.HasSuffix(prefix, " ") {
		return "", false
	}
	commands, joins, ok := shellcmd.LiteralCommands(prefix)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) != 5 {
		return "", false
	}
	words := commands[0]
	if !terminalBenchPythonExecutable(words[0]) || words[1] != "-I" || words[2] != "-S" || words[3] != "-B" || words[4] != "-c" {
		return "", false
	}
	// Only literal apostrophes can interrupt the quoted argument.
	body := strings.TrimSuffix(quoted, "'")
	const escapedQuote = "'\\''"
	if pathMetadataOnly {
		// Some serializers close the single-quoted word, quote one apostrophe
		// with double quotes, then reopen the single-quoted word.
		body = strings.ReplaceAll(body, `'"'"'`, escapedQuote)
	}
	if strings.Contains(strings.ReplaceAll(body, escapedQuote, ""), "'") {
		return "", false
	}
	source := strings.ReplaceAll(body, escapedQuote, "'")
	return source, len(source) > 0
}

func terminalBenchPythonMetadataRequest(command string) map[string]any {
	if executable, entry, ok := terminalBenchPythonReviewTarget(command); ok {
		return map[string]any{"op": "python_runtime_metadata", "executable": executable, "path": entry}
	}
	if executable, entry, ok := terminalBenchPythonSequenceReviewTarget(command); ok {
		return map[string]any{"op": "python_runtime_metadata", "executable": executable, "path": entry}
	}
	if executable, source, ok := terminalBenchPythonInlineReviewTarget(command); ok {
		return map[string]any{"op": "python_inline_runtime_metadata", "executable": executable, "source": source}
	}
	return nil
}

// A literal runpy wrapper may identify a script for the existing static
// review. Never evaluate Python, search for paths, or accept other statements.
var terminalBenchPythonRunPath = regexp.MustCompile(
	`^import[ \t]+sys,[ \t]*runpy;[ \t]*` +
		`sys\.path\.append\((['"])(/opt/[A-Za-z0-9_-]+/lib/python(3\.[0-9]{1,2})/site-packages)(['"])\);[ \t]*` +
		`sys\.argv\[0\][ \t]*=[ \t]*(['"])(/app/[A-Za-z0-9_./-]+\.py)(['"]);[ \t]*` +
		`runpy\.run_path\(sys\.argv\[0\],[ \t]*run_name[ \t]*=[ \t]*(['"])__main__(['"])\)$`)

func terminalBenchPythonRunPathEntry(words []string) (string, bool) {
	if len(words) < 6 || len(words) > 32 || !terminalBenchPythonVenvExecutable(words[0]) ||
		words[1] != "-I" || words[2] != "-S" || words[3] != "-B" || words[4] != "-c" || len(words[5]) > 8<<10 {
		return "", false
	}
	m := terminalBenchPythonRunPath.FindStringSubmatch(words[5])
	if m == nil || m[1] != m[4] || m[5] != m[7] || m[8] != m[9] {
		return "", false
	}
	site, version, entry := m[2], m[3], m[6]
	venv := path.Dir(path.Dir(words[0]))
	if site != venv+"/lib/python"+version+"/site-packages" {
		return "", false
	}
	if name := path.Base(words[0]); name != "python" && name != "python3" && name != "python"+version {
		return "", false
	}
	p, err := benchPath(entry)
	return p, err == nil && p == entry
}

// Only a single literal script invocation is eligible for additional static
// evidence. This does not change the command or authorize its execution.
func terminalBenchPythonReviewTarget(command string) (string, string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 {
		return "", "", false
	}
	words := commands[0]
	if entry, ok := terminalBenchPythonRunPathEntry(words); ok {
		return words[0], entry, true
	}
	// Literal assignments are evidence selectors only. The reviewer still
	// checks every assignment and the complete command independently.
	seen := make(map[string]bool)
	var pythonPath string
	for len(words) > 0 {
		name, value, found := strings.Cut(words[0], "=")
		if !found {
			break
		}
		if len(seen) >= 16 || seen[name] {
			return "", "", false
		}
		if name == "PYTHONPATH" {
			pythonPath = value
		} else if !terminalBenchPythonDataExport(name, value) {
			return "", "", false
		}
		seen[name] = true
		words = words[1:]
	}
	executable, entry, _, ok := terminalBenchPythonReviewWords(words)
	if !ok {
		return "", "", false
	}
	if seen["PYTHONPATH"] {
		// With site initialization disabled, accept only the interpreter's
		// standard local site-packages directory as a literal search path.
		version := regexp.MustCompile(`^/usr/local/bin/python(3\.[0-9]{1,2})$`).FindStringSubmatch(executable)
		if len(version) != 2 || len(words) < 5 || words[1] != "-P" || words[2] != "-S" || words[3] != "-B" ||
			pythonPath != "/usr/local/lib/python"+version[1]+"/site-packages" {
			return "", "", false
		}
	}
	return executable, entry, true
}

// A literal sequence can share static evidence for one Python entry. This
// only selects a candidate for inspection. It does not approve any segment,
// its arguments, exported values, or the sequence's effects.
func terminalBenchPythonSequenceReviewTarget(command string) (string, string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) < 2 || len(commands) > 5 {
		return "", "", false
	}
	for _, join := range joins {
		if join != ";" && join != "&&" {
			return "", "", false
		}
	}
	start := 0
	if commands[0][0] == "export" {
		if len(commands[0]) < 2 || len(commands[0]) > 17 {
			return "", "", false
		}
		for _, assignment := range commands[0][1:] {
			name, value, found := strings.Cut(assignment, "=")
			if !found || !terminalBenchPythonDataExport(name, value) {
				return "", "", false
			}
		}
		start++
	}
	if len(commands)-start > 4 {
		return "", "", false
	}
	var executable, entry, flags string
	for _, words := range commands[start:] {
		exe, p, index, valid := terminalBenchPythonReviewWords(words)
		if !valid {
			return "", "", false
		}
		currentFlags := strings.Join(words[1:index], "\x00")
		if executable == "" {
			executable, entry, flags = exe, p, currentFlags
		} else if executable != exe || entry != p || flags != currentFlags {
			return "", "", false
		}
	}
	return executable, entry, executable != ""
}

func terminalBenchPythonDataExport(name, value string) bool {
	if !terminalBenchPythonExportName.MatchString(name) || len(name) > 128 || len(value) > 1024 {
		return false
	}
	for _, prefix := range []string{"PYTHON", "LD_", "DYLD_", "BASH", "LC_"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	switch name {
	case "PATH", "HOME", "SHELL", "ENV", "IFS", "CDPATH", "VIRTUAL_ENV", "GCONV_PATH", "LOCPATH", "GLIBC_TUNABLES":
		return false
	}
	return true
}

func terminalBenchPythonReviewWords(words []string) (string, string, int, bool) {
	if len(words) < 2 || len(words) > 32 {
		return "", "", 0, false
	}
	executable := words[0]
	if !terminalBenchPythonExecutable(executable) {
		return "", "", 0, false
	}
	i := 1
	// Match the isolated standard-library probe recommended by Harbor, as
	// well as the existing bytecode-only option. Other flags remain ineligible.
	if len(words) >= 4 && words[1] == "-I" && words[2] == "-S" && words[3] == "-B" {
		i = 4
	} else if len(words) >= 4 && words[1] == "-P" && words[2] == "-S" && words[3] == "-B" {
		// Safe-path mode with site disabled can use an explicit standard
		// site-packages path. The caller validates any PYTHONPATH assignment.
		i = 4
	} else if len(words) >= 3 && words[1] == "-I" && words[2] == "-B" {
		// Isolated mode still loads system site configuration. Collect the
		// same static evidence for review without changing execution.
		i = 3
	} else if words[i] == "-B" {
		i++
	}
	if i >= len(words) || strings.HasPrefix(words[i], "-") || !strings.HasSuffix(words[i], ".py") {
		return "", "", 0, false
	}
	entry := words[i]
	if strings.HasPrefix(entry, "./") {
		entry = strings.TrimPrefix(entry, "./")
	}
	entry, err := benchPath(entry)
	if err != nil || !strings.HasPrefix(entry, "/app/") {
		return "", "", 0, false
	}
	return executable, entry, i, true
}
