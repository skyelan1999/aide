package server

import (
	"path"
	"regexp"
	"strings"
)

// Recovery is limited to a single, explicitly named image that a successful
// shell result identified as a regular file. The ordinary image tool still
// validates the path, bridge capability, image bytes and permissions.
var benchImagePathMention = regexp.MustCompile(`(?i)/(?:app|output|workspace|results)/[a-z0-9_./-]+\.(?:png|jpe?g)`)

func benchImagePathChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
		c >= '0' && c <= '9' || strings.ContainsRune("_./-", rune(c))
}

func terminalBenchImageRecoveryPath(out string, tools []any, uses []ToolUse) string {
	if unobservedBenchToolFailure(out, tools, uses) != "view_image" {
		return ""
	}
	var candidate string
	for _, match := range benchImagePathMention.FindAllStringIndex(out, -1) {
		if match[0] > 0 && benchImagePathChar(out[match[0]-1]) ||
			match[1] < len(out) && benchImagePathChar(out[match[1]]) {
			return ""
		}
		p := out[match[0]:match[1]]
		if clean, err := benchPath(p); err != nil || clean != p ||
			!strings.EqualFold(path.Ext(p), ".png") && !strings.EqualFold(path.Ext(p), ".jpg") && !strings.EqualFold(path.Ext(p), ".jpeg") {
			return ""
		}
		if candidate != "" && candidate != p {
			return ""
		}
		candidate = p
	}
	if candidate == "" {
		return ""
	}
	for i := len(uses) - 1; i >= 0; i-- {
		use := uses[i]
		if use.Tool != "run_shell" || use.Who == "sub" || !strings.HasPrefix(use.Result, "exit code: 0\n") {
			continue
		}
		for _, line := range strings.Split(use.Result, "\n")[1:] {
			fields := strings.Fields(line)
			if len(fields) >= 3 && fields[len(fields)-1] == candidate &&
				(strings.Contains(line, "regular file") || strings.HasPrefix(fields[0], "-")) {
				return candidate
			}
		}
	}
	return ""
}
