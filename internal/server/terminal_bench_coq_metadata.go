package server

import (
	"path"
	"strings"
)

// coqReviewSource limits evidence collection to one literal, local input.
// Unknown flags, explicit output overrides and ambiguous commands are omitted.
func coqReviewSource(words []string) string {
	if len(words) < 2 || len(words) > 20 || path.Base(words[0]) != "coqc" {
		return ""
	}
	var source string
	for i := 1; i < len(words); i++ {
		word := words[i]
		if source != "" {
			return ""
		}
		switch word {
		case "-q", "-quiet", "-silent", "-vok", "-vos", "-noglob":
			continue
		case "-native-compiler":
			if i+1 >= len(words) || words[i+1] != "no" {
				return ""
			}
			i++
		case "-Q", "-R":
			if i+2 >= len(words) {
				return ""
			}
			dir, logical := words[i+1], words[i+2]
			// The literal /app root is the same working directory as ".".
			// Its role here is a directory argument, never a file target.
			if dir != "." && dir != "/app" {
				if _, err := benchPath(dir); err != nil {
					return ""
				}
			}
			if !coqLogicalName(logical) {
				return ""
			}
			i += 2
		default:
			if strings.HasPrefix(word, "-") || !strings.HasSuffix(word, ".v") {
				return ""
			}
			p, err := benchPath(strings.TrimPrefix(word, "./"))
			if err != nil || !coqSourceStem(strings.TrimSuffix(path.Base(p), ".v")) {
				return ""
			}
			source = p
		}
	}
	return source
}

// These paths are candidates for read-only metadata, not proof of a write.
func coqReviewOutputPaths(words []string) []string {
	source := coqReviewSource(words)
	if source == "" {
		return nil
	}
	stem := strings.TrimSuffix(source, ".v")
	return []string{stem + ".vo", stem + ".vos", stem + ".vok", stem + ".glob",
		path.Join(path.Dir(source), "."+path.Base(stem)+".aux"),
		"/app/.lia.cache", "/app/.nia.cache"}
}

func coqSourceStem(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && (r >= '0' && r <= '9' || r == '_')) {
			return false
		}
	}
	return true
}

func coqLogicalName(s string) bool {
	if len(s) == 0 || len(s) > 256 {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if !coqSourceStem(part) {
			return false
		}
	}
	return true
}
