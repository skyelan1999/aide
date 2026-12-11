package server

import (
	"strings"
	"unicode/utf8"
)

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// containsFold reports whether lower(haystack) contains lowerNeedle, without
// allocating a lowercased copy of the haystack for pure-ASCII text (the common
// case when search_text scans source files).
//
// The fallback is the exact previous semantics: strings.ToLower applies full
// Unicode simple case mapping, so any non-ASCII byte switches to it. A match
// found entirely inside an ASCII prefix is still valid and returns early.
func containsFold(haystack, lowerNeedle string) bool {
	if lowerNeedle == "" {
		return true
	}
	n := len(lowerNeedle)
	first := lowerNeedle[0]
	for i := 0; i+n <= len(haystack); i++ {
		c := haystack[i]
		if c >= utf8.RuneSelf {
			return strings.Contains(strings.ToLower(haystack), lowerNeedle)
		}
		if lowerASCII(c) != first {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			cj := haystack[i+j]
			if cj >= utf8.RuneSelf {
				return strings.Contains(strings.ToLower(haystack), lowerNeedle)
			}
			if lowerASCII(cj) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
