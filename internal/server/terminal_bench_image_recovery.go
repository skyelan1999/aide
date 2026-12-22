package server

import (
	"encoding/hex"
	"encoding/json"
	"path"
	"regexp"
	"strings"
)

// A successful image receipt is stronger evidence than a later unsupported
// claim that the image tool failed. Only the latest main-agent call qualifies.
func terminalBenchContradictedImageFailure(out string, tools []any, uses []ToolUse) bool {
	otherUses := make([]ToolUse, 0, len(uses))
	var latest *ToolUse
	for i := len(uses) - 1; i >= 0; i-- {
		use := &uses[i]
		if use.Tool == "view_image" {
			if use.Who != "sub" && latest == nil {
				latest = use
			}
			continue
		}
		otherUses = append(otherUses, *use)
	}
	if latest == nil || unobservedBenchToolFailure(out, tools, otherUses) != "view_image" {
		return false
	}
	var receipt struct {
		Path           string `json:"path"`
		SourceSHA256   string `json:"sourceSHA256"`
		RenderedSHA256 string `json:"renderedSHA256"`
	}
	if json.Unmarshal([]byte(latest.Result), &receipt) != nil || receipt.Path == "" {
		return false
	}
	for _, digest := range []string{receipt.SourceSHA256, receipt.RenderedSHA256} {
		b, err := hex.DecodeString(digest)
		if err != nil || len(b) != 32 {
			return false
		}
	}
	claimedPath, valid := benchSingleImageMention(out)
	return valid && (claimedPath == "" || claimedPath == receipt.Path)
}

// The ordinary image tool validates the path, bridge capability, image bytes
// and permissions for every recovery read.
var benchExplicitImageRequest = regexp.MustCompile("(?i)^(?:(?:please[ \\t]+)?(?:use|call|invoke)[ \\t]+|(?:请)?(?:使用|调用|用)[ \\t]*)[\\x60'\"]?view_image\\b")
var benchImagePathMention = regexp.MustCompile(`(?i)/(?:app|output|workspace|results)/[a-z0-9_./-]+\.(?:png|jpe?g)`)
var benchImageAccessDenied = regexp.MustCompile(`(?i)\b(?:permission|access|authorization)(?:\s+\w+){0,4}\s+denied\b|(?:拒绝访问|没有权限|无权访问)`)
var benchConditionalImageStatement = regexp.MustCompile(`(?i)^(?:if\b|when\b|suppose\b|for example\b|如果|假如|若|例如|比如)`)

func benchImagePathChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
		c >= '0' && c <= '9' || strings.ContainsRune("_./-", rune(c))
}

func benchSingleImageMention(text string) (string, bool) {
	var candidate string
	for _, match := range benchImagePathMention.FindAllStringIndex(text, -1) {
		if match[0] > 0 && benchImagePathChar(text[match[0]-1]) {
			return "", false
		}
		if match[1] < len(text) && benchImagePathChar(text[match[1]]) {
			// A sentence-ending period is not part of a path.
			next := match[1] + 1
			if text[match[1]] != '.' || next < len(text) && benchImagePathChar(text[next]) {
				return "", false
			}
		}
		p := text[match[0]:match[1]]
		if clean, err := benchPath(p); err != nil || clean != p ||
			!strings.EqualFold(path.Ext(p), ".png") && !strings.EqualFold(path.Ext(p), ".jpg") && !strings.EqualFold(path.Ext(p), ".jpeg") {
			return "", false
		}
		if candidate != "" && candidate != p {
			return "", false
		}
		candidate = p
	}
	return candidate, true
}

// Accept the exact regular-file form produced by stat's %F %n -> %N,
// as well as ordinary listing output. A quoted name must match in full.
func benchImageFileReceipt(line, candidate string) bool {
	line = strings.TrimSpace(line)
	if line == "regular file "+candidate+" -> '"+candidate+"'" {
		return true
	}
	fields := strings.Fields(line)
	return len(fields) >= 3 && fields[len(fields)-1] == candidate &&
		(strings.HasPrefix(line, "regular file ") || strings.HasPrefix(fields[0], "-"))
}

// A multi-path stat can exit 1 for a missing optional path while still
// reporting another path as a regular file. Accept only the exact read-only
// command and its matching raw output; other failures are not file evidence.
func benchImagePartialStatReceipt(use ToolUse, candidate string) bool {
	if use.Tool != "run_shell" || use.Who == "sub" ||
		!strings.HasPrefix(use.Result, "⚠ 命令执行失败（exit code: 1）\n") {
		return false
	}
	var args map[string]any
	if json.Unmarshal([]byte(use.Args), &args) != nil {
		return false
	}
	command, _ := args["command"].(string)
	paths, ok := strings.CutPrefix(command, "stat -c '%F %n' -- ")
	if !ok {
		return false
	}
	fields := strings.Fields(paths)
	if len(fields) < 2 || len(fields) > 16 || strings.Join(fields, " ") != paths {
		return false
	}
	listed := make(map[string]bool, len(fields))
	for _, p := range fields {
		if !strings.HasPrefix(p, "/") || path.Clean(p) != p || listed[p] {
			return false
		}
		for i := 0; i < len(p); i++ {
			if !benchImagePathChar(p[i]) {
				return false
			}
		}
		listed[p] = true
	}
	if !listed[candidate] {
		return false
	}
	_, raw, ok := strings.Cut(use.Result, "\n--- 原始输出 ---\n")
	if !ok {
		return false
	}
	regular, missing := false, false
	seen := make(map[string]bool, len(fields))
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if p, ok := strings.CutPrefix(line, "regular file "); ok && listed[p] && !seen[p] {
			seen[p] = true
			regular = regular || p == candidate
			continue
		}
		matched := false
		for _, p := range fields {
			if p != candidate && !seen[p] && line == "stat: cannot statx '"+p+"': No such file or directory" {
				seen[p], missing, matched = true, true, true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return regular && missing && len(seen) == len(fields)
}

// Paths inferred from a model response require a shell file receipt. An
// explicit user request naming the tool and path can also authorize an attempt
// through the ordinary, permission-checked image reader.
func terminalBenchImageRecoveryPath(out, prompt string, tools []any, uses []ToolUse) string {
	if benchImageAccessDenied.MatchString(out) || benchConditionalImageStatement.MatchString(strings.TrimSpace(out)) {
		return ""
	}
	explicitFailure := unobservedBenchToolFailure(out, tools, uses) == "view_image"
	if !explicitFailure {
		// A direct request for one image also covers providers that return a
		// generic answer without issuing the requested tool call.
		text := strings.TrimSpace(out)
		if !requestToolNames(tools)["view_image"] || text == "" || benchImageAccessDenied.MatchString(text) || benchConditionalImageStatement.MatchString(text) {
			return ""
		}
		for _, use := range uses {
			if use.Tool == "view_image" {
				return ""
			}
		}
	}
	candidate, valid := benchSingleImageMention(out)
	if !valid {
		return ""
	}
	for i := len(uses) - 1; explicitFailure && candidate != "" && i >= 0; i-- {
		use := uses[i]
		if benchImagePartialStatReceipt(use, candidate) {
			return candidate
		}
		if use.Tool != "run_shell" || use.Who == "sub" || !strings.HasPrefix(use.Result, "exit code: 0\n") {
			continue
		}
		for _, line := range strings.Split(use.Result, "\n")[1:] {
			if benchImageFileReceipt(line, candidate) {
				return candidate
			}
		}
	}
	// Only a direct instruction on the same line may supply a path without
	// a shell receipt. Examples and quoted instructions do not qualify.
	requested, valid := benchSingleImageMention(prompt)
	if !valid || requested == "" || candidate != "" && candidate != requested {
		return ""
	}
	fenced := false
	for _, line := range strings.Split(prompt, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(line, ">") || !benchExplicitImageRequest.MatchString(line) {
			continue
		}
		if p, ok := benchSingleImageMention(line); ok && p == requested {
			return requested
		}
	}
	return ""
}
