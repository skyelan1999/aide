package server

import (
	"path"
	"regexp"
	"strings"
)

var terminalBenchViteConfigName = regexp.MustCompile(`^(vite|vitest)\.config\.[cm]?[jt]s$`)
var terminalBenchTestConfigObject = regexp.MustCompile(`\btest\s*:\s*\{`)
var terminalBenchTestIncludeList = regexp.MustCompile(`^include\s*:\s*\[([^\]]*)\]`)
var terminalBenchTestIncludeLiteral = regexp.MustCompile(`['"]([^'"\r\n]+)['"]`)
var terminalBenchTestFileName = regexp.MustCompile(`\.(test|spec)\.[cm]?[jt]sx?$`)

// Skip strings and comments while inspecting a bounded JavaScript object.
func terminalBenchJSNonCodeEnd(s string, i int) (int, bool) {
	switch s[i] {
	case '\'', '"', '`':
		quote := s[i]
		for j := i + 1; j < len(s); j++ {
			if s[j] == '\\' {
				j++
			} else if s[j] == quote {
				return j + 1, true
			}
		}
		return len(s), true
	case '/':
		if i+1 < len(s) && s[i+1] == '/' {
			if n := strings.IndexByte(s[i+2:], '\n'); n >= 0 {
				return i + n + 3, true
			}
			return len(s), true
		}
		if i+1 < len(s) && s[i+1] == '*' {
			if n := strings.Index(s[i+2:], "*/"); n >= 0 {
				return i + n + 4, true
			}
			return len(s), true
		}
	}
	return i, false
}

// Return the end of a literal object, ignoring braces in strings and comments.
// This is a bounded evidence selector, not a JavaScript parser.
func terminalBenchObjectEnd(s string, start int) (int, bool) {
	depth := 0
	for i := start; i < len(s); i++ {
		if end, skipped := terminalBenchJSNonCodeEnd(s, i); skipped {
			i = end - 1
			continue
		}
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// Select explicit test files from Vite and Vitest configuration. Only prior
// verified file receipts can supply their contents to the reviewer.
func terminalBenchAddTestIncludes(wanted map[string]bool, config, content string) {
	if !terminalBenchViteConfigName.MatchString(path.Base(config)) || len(content) > 32<<10 {
		return
	}
	root := benchPathRoot(config)
	if root == "" {
		return
	}
	for _, match := range terminalBenchTestConfigObject.FindAllStringIndex(content, 8) {
		start := match[1] - 1
		end, ok := terminalBenchObjectEnd(content, start)
		if !ok {
			continue
		}
		depth := 1
		for i := start + 1; i < end; i++ {
			if next, skipped := terminalBenchJSNonCodeEnd(content, i); skipped {
				i = next - 1
				continue
			}
			if depth == 1 && (i == start+1 || strings.ContainsRune(" \t\r\n,", rune(content[i-1]))) {
				list := terminalBenchTestIncludeList.FindStringSubmatch(content[i : end+1])
				if len(list) == 2 {
					for _, literal := range terminalBenchTestIncludeLiteral.FindAllStringSubmatch(list[1], 64) {
						rel := strings.TrimPrefix(literal[1], "./")
						if rel == "" || rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) || rel != path.Clean(rel) ||
							strings.ContainsAny(rel, "\\\x00\r\n*?[]{}!#%:") || !terminalBenchTestFileName.MatchString(path.Base(rel)) {
							continue
						}
						p, err := benchPath(path.Join(path.Dir(config), rel))
						if err == nil && benchPathRoot(p) == root {
							wanted[p] = true
						}
					}
				}
			}
			switch content[i] {
			case '{', '[', '(':
				depth++
			case '}', ']', ')':
				depth--
			}
		}
	}
}
