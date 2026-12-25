package server

import (
	"encoding/json"
	"path"
	"sort"
	"strings"

	"aide/internal/shellcmd"
)

// Recognize a literal test command for evidence ordering. The actual package
// script, configuration and side effects still require independent review.
func terminalBenchTestReviewArguments(command string) ([]string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 {
		return nil, false
	}
	words := commands[0]
	if len(words) < 1 || len(words) > 32 {
		return nil, false
	}
	switch path.Base(words[0]) {
	case "npm", "pnpm", "yarn", "bun":
		if len(words) >= 2 && words[1] == "test" {
			return words[2:], true
		}
		if len(words) >= 3 && (words[1] == "run" || words[1] == "run-script") && words[2] == "test" {
			return words[3:], true
		}
	case "vitest":
		return words[1:], true
	case "node":
		if len(words) >= 2 && path.Base(words[1]) == "vitest.mjs" &&
			(strings.HasPrefix(words[1], "node_modules/vitest/") ||
				strings.Contains(words[1], "/node_modules/vitest/")) {
			return words[2:], true
		}
	}
	return nil, false
}

func terminalBenchTestReviewEntries(command string) []string {
	args, ok := terminalBenchTestReviewArguments(command)
	if !ok {
		return nil
	}
	var entries []string
	seen := map[string]bool{}
	for _, word := range args {
		if strings.HasPrefix(word, "-") || strings.ContainsAny(word, "\\\x00\r\n*?[]{}$") {
			continue
		}
		word = strings.TrimPrefix(word, "./")
		if !terminalBenchTestFileName.MatchString(path.Base(word)) {
			continue
		}
		p, err := benchPath(word)
		if err != nil || benchPathRoot(p) != "/app" || seen[p] {
			continue
		}
		seen[p] = true
		entries = append(entries, p)
		if len(entries) == 4 {
			break
		}
	}
	return entries
}

// For an unfiltered package test command, observed test files are useful
// review candidates when the observed script invokes Vitest. This does not
// establish that any file will run or authorize the command.
func terminalBenchDefaultVitestEntries(command string, sources map[string]string) []string {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) == 0 {
		return nil
	}
	switch path.Base(commands[0][0]) {
	case "npm", "pnpm", "yarn":
	default:
		return nil
	}
	args, ok := terminalBenchTestReviewArguments(command)
	if !ok {
		return nil
	}
	for _, arg := range args {
		switch arg {
		case "--", "--no-cache", "--no-file-parallelism", "--run":
		default:
			return nil
		}
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal([]byte(sources["/app/package.json"]), &pkg) != nil {
		return nil
	}
	scripts, joins, ok := shellcmd.LiteralCommands(pkg.Scripts["test"])
	if !ok || len(scripts) != 1 || len(joins) != 0 ||
		(len(scripts[0]) != 1 && len(scripts[0]) != 2) || scripts[0][0] != "vitest" ||
		(len(scripts[0]) == 2 && scripts[0][1] != "run") {
		return nil
	}
	var entries []string
	for p := range sources {
		if benchPathRoot(p) == "/app" && !strings.Contains(p, "/node_modules/") &&
			terminalBenchTestFileName.MatchString(path.Base(p)) {
			entries = append(entries, p)
		}
	}
	sort.Strings(entries)
	if len(entries) > 4 {
		entries = entries[:4]
	}
	return entries
}

// Follow only literal relative imports in previously observed source. The
// result changes evidence ordering only. The caller still revalidates historical
// receipts, and the independent reviewer decides whether execution is allowed.
func terminalBenchTestReviewDependencies(command string, sources map[string]string) map[string]int {
	found := map[string]int{}
	if _, ok := terminalBenchTestReviewArguments(command); !ok {
		return found
	}
	var frontier []string
	entries := terminalBenchTestReviewEntries(command)
	if len(entries) == 0 {
		entries = terminalBenchDefaultVitestEntries(command, sources)
	}
	for _, p := range entries {
		if _, ok := sources[p]; ok {
			found[p] = 0
			frontier = append(frontier, p)
		}
	}
	// A root Vite configuration can import application code too. Include
	// observed candidates without assuming the runner loaded any particular one.
	var configs []string
	for p := range sources {
		if path.Dir(p) == "/app" && terminalBenchViteConfigName.MatchString(path.Base(p)) {
			configs = append(configs, p)
		}
	}
	sort.Strings(configs)
	for _, p := range configs {
		if len(frontier) >= 8 {
			break
		}
		found[p] = 0
		frontier = append(frontier, p)
	}
	for depth := 1; depth <= 4 && len(frontier) > 0 && len(found) < terminalBenchRelatedMaxFiles; depth++ {
		var next []string
		for _, parent := range frontier {
			candidates := map[string]bool{}
			for _, ref := range terminalBenchNodeReference.FindAllStringSubmatch(sources[parent], 64) {
				base := path.Join(path.Dir(parent), ref[3])
				terminalBenchAddModuleCandidates(candidates, base, "/app")
			}
			paths := make([]string, 0, len(candidates))
			for p := range candidates {
				if _, ok := sources[p]; ok && !strings.Contains(p, "/node_modules/") {
					paths = append(paths, p)
				}
			}
			sort.Strings(paths)
			for _, p := range paths {
				if _, ok := found[p]; ok {
					continue
				}
				if len(found) == terminalBenchRelatedMaxFiles {
					break
				}
				found[p] = depth
				next = append(next, p)
			}
		}
		frontier = next
	}
	return found
}
