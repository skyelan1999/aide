package server

import (
	"encoding/json"
	"path"
	"regexp"
	"sort"
	"strings"

	"aide/internal/shellcmd"
)

// terminalBenchDiagnosticPrefix observes only complete literal diagnostic
// commands before unsupported shell syntax. It never interprets a conditional,
// expansion, wrapper, pipe, or directory change as a diagnostic command.
// The returned commands are candidates for metadata, not execution approval.
func terminalBenchDiagnosticPrefix(command string) [][]string {
	if len(command) > 16000 || strings.ContainsAny(command, "\x00\n\r") {
		return nil
	}
	valid := func(commands [][]string, joins []string) bool {
		for _, join := range joins {
			if join != ";" && join != "&&" && join != "||" {
				return false
			}
		}
		for _, words := range commands {
			if len(words) == 0 {
				return false
			}
			name := words[0]
			if name != path.Clean(name) || (name != path.Base(name) && path.Dir(name) != "/bin" && path.Dir(name) != "/usr/bin" && path.Dir(name) != "/usr/local/bin") {
				return false
			}
			switch path.Base(name) {
			case "pwd", "stat", "sha256sum", "sha512sum", "ls", "readlink", "file", "test", "true", "false":
			default:
				return false
			}
		}
		return len(commands) > 0
	}
	var prefix [][]string
	// Parsing each candidate prefix also checks quoting. Bound the number of
	// attempts so an adversarial command cannot cause unbounded work.
	attempts := 0
	for i := 0; i < len(command) && attempts < 64; i++ {
		if command[i] != ';' {
			continue
		}
		attempts++
		commands, joins, ok := shellcmd.LiteralCommands(strings.TrimSpace(command[:i]))
		if !ok {
			continue
		}
		if !valid(commands, joins) {
			return prefix
		}
		prefix = commands
	}
	if commands, joins, ok := shellcmd.LiteralCommands(command); ok && valid(commands, joins) {
		prefix = commands
	}
	return prefix
}

// These exact assignments only disable optional Node behavior. Unknown
// assignments can change command resolution or startup and must remain opaque.
// This helper selects evidence candidates only and never authorizes execution.
func terminalBenchEvidenceCommandWords(words []string) []string {
	for len(words) > 0 {
		switch words[0] {
		case "NODE_DISABLE_COMPILE_CACHE=1", "NEXT_TELEMETRY_DISABLED=1":
			words = words[1:]
		default:
			if strings.Contains(words[0], "=") {
				return nil
			}
			return words
		}
	}
	return nil
}

// terminalBenchReviewPaths extracts path-shaped literal arguments from a
// simple command in the trial's default working directory. These are candidates
// only, without knowledge of the command's behavior or implicit outputs.
func terminalBenchReviewPaths(command string) []string {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) < 2 {
		// For compound diagnostics, inspect only explicit absolute paths in
		// the literal prefix. Do not infer a working directory or interpret
		// the remainder of the shell program.
		var paths []string
		seen := make(map[string]bool)
		for _, words := range terminalBenchDiagnosticPrefix(command) {
			switch path.Base(words[0]) {
			case "stat", "sha256sum", "sha512sum", "ls", "readlink", "file":
			default:
				continue
			}
			for _, word := range words[1:] {
				if !path.IsAbs(word) || strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./+-") != "" {
					continue
				}
				p, err := benchPath(word)
				if err != nil || seen[p] {
					continue
				}
				seen[p] = true
				paths = append(paths, p)
				if len(paths) == 16 {
					return paths
				}
			}
		}
		return paths
	}
	words := terminalBenchEvidenceCommandWords(commands[0])
	if len(words) == 0 {
		// A recognized literal Python invocation may have data assignments.
		// The Python parser rejects environment overrides that affect execution.
		// These words select metadata candidates only and never approve the command.
		if _, _, ok := terminalBenchPythonReviewTarget(command); ok {
			words = commands[0]
			for len(words) > 0 {
				if _, _, assignment := strings.Cut(words[0], "="); !assignment {
					break
				}
				words = words[1:]
			}
		}
	}
	if len(words) < 2 {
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

// terminalBenchLocalExecutablePaths identifies an explicit workspace-local
// executable and its parents for bounded metadata inspection. Bare names,
// shell expressions and compound commands are deliberately not resolved.
func terminalBenchLocalExecutablePaths(command string) []string {
	if len(command) > 16000 || strings.ContainsAny(command, "\x00\r\n") {
		return nil
	}
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) == 0 {
		return nil
	}
	name := commands[0][0]
	if !strings.Contains(name, "/") {
		return nil
	}
	name = strings.TrimPrefix(name, "./")
	if strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./+-") != "" {
		return nil
	}
	p, err := benchPath(name)
	if err != nil {
		return nil
	}
	return terminalBenchMetadataChain(p)
}

// Return the verified path syntax and its ancestors up to the trial root.
// The file bridge checks types and links without reading file content.
func terminalBenchMetadataChain(p string) []string {
	root := benchPathRoot(p)
	var paths []string
	for len(paths) < 16 && p != "/" {
		if p != root {
			if _, err := benchPath(p); err != nil {
				return nil
			}
		}
		paths = append(paths, p)
		if p == root {
			return paths
		}
		p = path.Dir(p)
	}
	return nil
}

// The task may name output files below a literal output directory passed to
// the command. Inspect only those named files as metadata candidates. The
// observations do not establish what the command will write or authorize it.
func terminalBenchPromptOutputPaths(prompt, command string, paths []string) []string {
	if prompt == "" || len(paths) >= 16 {
		return paths
	}
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 {
		return paths
	}
	words := commands[0]
	named := terminalBenchPromptFiles(prompt)
	var dirs, files []string
	for i := 1; i < len(words); i++ {
		if words[i] == "--" {
			break
		}
		switch words[i] {
		case "--output", "--output-dir", "--outdir", "--output-directory", "-o":
			if i+1 >= len(words) {
				continue
			}
			flag := words[i]
			i++
			raw := words[i]
			if raw == "" || strings.HasPrefix(raw, "-") || strings.ContainsAny(raw, "\\\x00\r\n") {
				continue
			}
			if dir, err := benchPath(raw); err == nil && !terminalBenchReadOnlyPath(dir) {
				dirs = append(dirs, dir)
				if (flag == "--output" || flag == "-o") && named[dir] {
					files = append(files, dir)
				}
			}
		}
	}
	if len(dirs) == 0 {
		return paths
	}
	candidates := make([]string, 0, len(named))
	for p := range named {
		for _, dir := range dirs {
			if strings.HasPrefix(p, dir+"/") && !terminalBenchReadOnlyPath(p) {
				candidates = append(candidates, p)
				break
			}
		}
	}
	sort.Strings(candidates)
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		seen[p] = true
	}
	// A literal output file can already be present in the argument list.
	// Include its containing directories as one bounded metadata request.
	for _, file := range files {
		var missing []string
		for _, p := range terminalBenchMetadataChain(file) {
			if !seen[p] {
				missing = append(missing, p)
			}
		}
		if len(paths)+len(missing) > 16 {
			continue
		}
		for _, p := range missing {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for _, p := range candidates {
		if !seen[p] && len(paths) < 16 {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	return paths
}

// A Python entry may name a directory and a basename separately. Match
// only paths explicitly named by the task. These are candidates for metadata,
// never a claim that the script writes a particular path.
func terminalBenchScriptOutputPaths(task *Task, command string, paths []string, verify func(ToolUse) bool) []string {
	if task == nil || !task.TerminalBenchBridgeRequired || verify == nil || len(paths) >= 16 {
		return paths
	}
	_, entry, ok := terminalBenchPythonReviewTarget(command)
	if !ok {
		source, inline := terminalBenchPythonInlineSource(command, true)
		if !inline {
			return paths
		}
		return terminalBenchAppendOutputPaths(paths, terminalBenchOutputCandidates(task.Prompt, source, ""))
	}
	use, source := terminalBenchScriptReceipt(entry, task.ToolUses)
	var rangesVerified bool
	if source == "" && use.Tool == "read_file" {
		latest, ok := terminalBenchRelatedByteRange(use, entry)
		if !ok {
			return paths
		}
		source, rangesVerified = terminalBenchRelatedRangeFile(task.ToolUses, entry, terminalBenchRelatedMaxBytes, func(part ToolUse) bool {
			return part.Who != "sub" && terminalBenchRangeMetadata(part.Result, entry)["snapshotID"] == latest.version && verify(part)
		})
	}
	if source == "" {
		return paths
	}
	candidates := terminalBenchOutputCandidates(task.Prompt, source, entry)
	if len(candidates) == 0 || (!rangesVerified && !verify(use)) {
		return paths
	}
	return terminalBenchAppendOutputPaths(paths, candidates)
}

// A pathlib root can be assigned once and reused in a literal expression
// such as root / "out/file". Only an output assignment or named output flag
// is considered. Input paths do not consume the limited metadata budget.
var terminalBenchOutputRoot = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)[ 	]*=[ 	]*(?:pathlib\.)?Path\([ 	]*(['"])(/app|/output|/workspace|/results)(['"])[ 	]*\)[ 	]*$`)
var terminalBenchOutputAssignment = regexp.MustCompile(`^[ 	]*([A-Za-z_][A-Za-z0-9_]*)[ 	]*=`)
var terminalBenchOutputJoin = regexp.MustCompile(`^[ \t]*(?:out|output|out_path|output_path|output_file|destination|dest)[ \t]*=[ \t]*([A-Za-z_][A-Za-z0-9_]*)[ \t]*/[ \t]*(['"])([A-Za-z0-9_][A-Za-z0-9_./-]*)(['"])[ \t]*$`)
var terminalBenchOutputArgument = regexp.MustCompile(`\.add_argument\([ \t]*(['"])(?:--output|--out|--output-file|--output-dir|--output-directory|--outdir|-o)(['"])[ \t]*,`)
var terminalBenchOutputDefault = regexp.MustCompile(`[, \t]default[ \t]*=[ \t]*([A-Za-z_][A-Za-z0-9_]*)[ \t]*/[ \t]*(['"])([A-Za-z0-9_][A-Za-z0-9_./-]*)(['"])[ \t]*[,)]`)

func terminalBenchRootedOutputPaths(source string) map[string]bool {
	roots := map[string]string{}
	assigned := map[string]bool{}
	var lines []string
	for _, raw := range strings.Split(source, "\n") {
		// Ignore comments and unsupported quoting. Scope is restricted to
		// literal top-level assignments and the original, unexpanded text.
		line, ok := terminalBenchPythonInlineStatements(raw)
		if !ok || strings.Contains(line, "\n") {
			continue
		}
		line = strings.TrimRight(line, " \t\r")
		lines = append(lines, line)
		match := terminalBenchOutputAssignment.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		name := match[1]
		if assigned[name] {
			delete(roots, name)
			continue
		}
		assigned[name] = true
		root := terminalBenchOutputRoot.FindStringSubmatch(line)
		if root != nil && root[2] == root[4] {
			roots[name] = root[3]
		}
	}
	if len(roots) == 0 {
		return nil
	}
	paths := map[string]bool{}
	for _, line := range lines {
		match := terminalBenchOutputJoin.FindStringSubmatch(line)
		if match == nil {
			arg := terminalBenchOutputArgument.FindStringSubmatch(line)
			if arg == nil || arg[1] != arg[2] {
				continue
			}
			match = terminalBenchOutputDefault.FindStringSubmatch(line)
		}
		if match == nil || match[2] != match[4] {
			continue
		}
		root := roots[match[1]]
		if root == "" {
			continue
		}
		candidate := root + "/" + match[3]
		if p, err := benchPath(candidate); err == nil && p == candidate && benchPathRoot(p) == root {
			paths[p] = true
		}
	}
	return paths
}

func terminalBenchOutputCandidates(prompt, source, entry string) []string {
	literal := func(value string) bool {
		return strings.Contains(source, "'"+value+"'") || strings.Contains(source, `"`+value+`"`)
	}
	var candidates []string
	rooted := terminalBenchRootedOutputPaths(source)
	for p := range terminalBenchPromptFiles(prompt) {
		if p == entry || terminalBenchReadOnlyPath(p) || path.Dir(p) == benchPathRoot(p) {
			continue
		}
		dir := path.Dir(p)
		if rooted[p] || literal(p) || (literal(dir) || literal(dir+"/")) && literal(path.Base(p)) {
			candidates = append(candidates, p)
		}
	}
	sort.Strings(candidates)
	return candidates
}

func terminalBenchAppendOutputPaths(paths, candidates []string) []string {
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		seen[p] = true
	}
	for _, p := range candidates {
		if seen[p] {
			continue
		}
		dir := path.Dir(p)
		if !seen[dir] {
			if len(paths) > 14 {
				break
			}
			paths = append(paths, dir)
			seen[dir] = true
		}
		paths = append(paths, p)
		seen[p] = true
		if len(paths) == 16 {
			break
		}
	}
	return paths
}

// terminalBenchReviewPathsWithDiagnostics refreshes paths from successful
// literal diagnostics when the same Python entry was previously refused.
// These are bounded metadata candidates only; the current command still
// requires independent approval and the bridge never follows links.
func terminalBenchReviewPathsWithDiagnostics(task *Task, command string) []string {
	paths := terminalBenchReviewPaths(command)
	if task != nil && task.TerminalBenchBridgeRequired {
		paths = terminalBenchPromptOutputPaths(task.Prompt, command, paths)
		local := terminalBenchLocalExecutablePaths(command)
		if len(local) > 0 {
			seen := make(map[string]bool, len(local)+len(paths))
			merged := make([]string, 0, 16)
			for _, p := range append(local, paths...) {
				if !seen[p] && len(merged) < 16 {
					seen[p] = true
					merged = append(merged, p)
				}
			}
			paths = merged
		}
	}
	if task == nil || !task.TerminalBenchBridgeRequired || len(paths) >= 16 {
		return paths
	}
	// Next's default build directory is implicit. This is a metadata-only
	// candidate, and the bridge accepts it only alongside the exact CLI path.
	if terminalBenchNextBuild(command) {
		paths = append(paths, "/app/.next")
		return paths
	}
	_, entry, ok := terminalBenchPythonReviewTarget(command)
	if !ok {
		return paths
	}
	start := len(task.ToolUses) - 48
	if start < 0 {
		start = 0
	}
	refused := false
	for i := len(task.ToolUses) - 1; i >= start; i-- {
		u := task.ToolUses[i]
		if u.Tool != "run_shell" || !strings.HasPrefix(u.Result, assistedShellDenied) {
			continue
		}
		var args struct{ Command string }
		if json.Unmarshal([]byte(u.Args), &args) != nil {
			continue
		}
		_, previous, valid := terminalBenchPythonReviewTarget(args.Command)
		if valid && previous == entry {
			refused = true
			break
		}
	}
	if !refused {
		return paths
	}
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		seen[p] = true
	}
	add := func(p string) {
		if len(paths) >= 16 || !path.IsAbs(p) ||
			strings.Trim(p, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./+-") != "" {
			return
		}
		for p != "/" && len(paths) < 16 {
			clean, err := benchPath(p)
			if err != nil || clean != p {
				return
			}
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
			p = path.Dir(p)
		}
	}
	for i := len(task.ToolUses) - 1; i >= start && len(paths) < 16; i-- {
		u := task.ToolUses[i]
		if u.Tool != "run_shell" || !strings.HasPrefix(u.Result, "exit code: 0\n") {
			continue
		}
		var args struct{ Command string }
		if json.Unmarshal([]byte(u.Args), &args) != nil {
			continue
		}
		// A successful shell call may contain a literal diagnostic prefix
		// followed by conditionals. Only the parsed stat/readlink words are
		// candidates; never interpret the unparsed remainder of the command.
		for _, words := range terminalBenchDiagnosticPrefix(args.Command) {
			if len(words) < 2 {
				continue
			}
			switch path.Base(words[0]) {
			case "stat", "readlink":
			default:
				continue
			}
			for _, word := range words[1:] {
				add(word)
			}
		}
	}
	return paths
}
