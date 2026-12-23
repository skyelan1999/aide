package server

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"aide/internal/shellcmd"
)

var terminalBenchNodeReference = regexp.MustCompile(`\b(require[ \t]*\([ \t]*|import[ \t]*(\([ \t]*)?|from[ \t]*)["'](\.{1,2}/[A-Za-z0-9_./-]+)["']`)

type terminalBenchNodeSource struct {
	content string
	use     ToolUse
}

// A literal Node entry identifies candidates for evidence ordering only.
// Independent command review remains responsible for execution authorization.
func terminalBenchNodeReviewTarget(command string) (string, bool) {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 {
		return "", false
	}
	words := commands[0]
	if len(words) > 32 {
		return "", false
	}
	if len(words) > 0 && words[0] == "NODE_DISABLE_COMPILE_CACHE=1" {
		words = words[1:]
	}
	if len(words) < 2 {
		return "", false
	}
	switch words[0] {
	case "node", "/usr/local/bin/node", "/usr/bin/node", "/bin/node":
	default:
		return "", false
	}
	entry := strings.TrimPrefix(words[1], "./")
	if entry == "" || strings.HasPrefix(entry, "-") {
		return "", false
	}
	p, err := benchPath(entry)
	return p, err == nil && benchPathRoot(p) == "/app" && terminalBenchNodeSourcePath(p)
}

func terminalBenchNodeSourcePath(p string) bool {
	if benchPathRoot(p) != "/app" {
		return false
	}
	switch strings.ToLower(path.Ext(p)) {
	case "", ".js", ".cjs", ".mjs":
		return true
	default:
		return false
	}
}

// Follow only relative literal imports in previously observed source. A live
// receipt check is required for each source before it can influence ordering.
func terminalBenchNodeReviewDependencies(entry string, sources map[string]terminalBenchNodeSource, verify func(ToolUse) bool) map[string]int {
	found := map[string]int{}
	if verify == nil {
		return found
	}
	root, ok := sources[entry]
	if !ok || !verify(root.use) {
		return found
	}
	seen := map[string]bool{entry: true}
	checked := 1
	frontier := []string{entry}
	for depth := 0; depth < 4 && len(frontier) > 0 && checked < terminalBenchRelatedMaxFiles; depth++ {
		var next []string
		for _, parent := range frontier {
			candidates := map[string]bool{}
			for _, ref := range terminalBenchNodeReference.FindAllStringSubmatch(sources[parent].content, 64) {
				base := path.Join(path.Dir(parent), ref[3])
				for _, name := range []string{base, base + ".js", base + ".cjs", base + ".mjs", path.Join(base, "index.js")} {
					p, err := benchPath(name)
					if err == nil && terminalBenchNodeSourcePath(p) && !seen[p] {
						if _, observed := sources[p]; observed {
							candidates[p] = true
						}
					}
				}
			}
			paths := make([]string, 0, len(candidates))
			for p := range candidates {
				paths = append(paths, p)
			}
			sort.Strings(paths)
			for _, p := range paths {
				if checked >= terminalBenchRelatedMaxFiles {
					break
				}
				seen[p] = true
				checked++
				if !verify(sources[p].use) {
					continue
				}
				found[p] = depth + 1
				next = append(next, p)
			}
		}
		frontier = next
	}
	return found
}
