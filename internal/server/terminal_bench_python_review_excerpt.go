package server

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// These excerpts help the independent reviewer inspect named definitions when
// complete files compete for the bounded payload. They never authorize a read
// or execution. The caller still revalidates the original receipt.
const terminalBenchPythonExcerptBytes = 6 << 10

var terminalBenchPythonDefinition = regexp.MustCompile(`^([ \t]*)(?:class|(?:async[ \t]+)?def)[ \t]+([A-Za-z_][A-Za-z0-9_]*)\b`)

func terminalBenchPythonReviewReasons(task *Task) []string {
	var reasons []string
	for i, scanned := len(task.ToolUses)-1, 0; i >= 0 && scanned < 48 && len(reasons) < 8; i, scanned = i-1, scanned+1 {
		use := task.ToolUses[i]
		if use.Tool == "run_shell" && strings.HasPrefix(use.Result, assistedShellDenied) {
			reasons = append(reasons, strings.TrimPrefix(use.Result, assistedShellDenied))
		}
	}
	return reasons
}

// Return a labelled excerpt only for a verified receipt format. The original
// content remains available to the caller for live revalidation.
func terminalBenchPythonReviewExcerpt(p, data, tool, rangeMode string, reasons []string) (string, bool) {
	if path.Ext(p) != ".py" || len(reasons) == 0 {
		return data, false
	}
	header, content, ok := strings.Cut(data, "\n")
	if !ok || len(content) > 32<<10 {
		return data, false
	}
	hash := approvalFingerprint(content)
	switch rangeMode {
	case "":
		prefix := "Harbor file "
		if tool == "write_file" {
			prefix = "Harbor file verified "
		}
		if header != prefix+p+" SHA256 "+hash {
			return data, false
		}
	case "bytes", "lines":
		meta := terminalBenchRangeMetadata(data, p)
		if tool != "read_file" || meta["range"] != rangeMode ||
			!validOutputLimitHash(meta["snapshotID"]) || meta["rangeSHA256"] != hash {
			return data, false
		}
	default:
		return data, false
	}
	lines := strings.SplitAfter(content, "\n")
	type definition struct{ line, indent int }
	var matches []definition
	for i, line := range lines {
		m := terminalBenchPythonDefinition.FindStringSubmatch(line)
		if len(m) != 3 || len(m[2]) < 6 {
			continue
		}
		for _, reason := range reasons {
			if terminalBenchMentionsIdentifier(reason, m[2]) {
				matches = append(matches, definition{i, len(m[1])})
				break
			}
		}
		if len(matches) == 3 {
			break
		}
	}
	if len(matches) == 0 {
		return data, false
	}
	if len(data) <= terminalBenchPythonExcerptBytes {
		return data, true
	}

	var out strings.Builder
	fmt.Fprintf(&out, "Verified Python source excerpt for %s (partial, original receipt: %s)\n", p, header)
	// Include a small module prefix for imports and initialization context.
	out.WriteString("[module prefix]\n")
	prefix := 0
	for prefix < len(lines) && out.Len()+len(lines[prefix]) < 700 {
		out.WriteString(lines[prefix])
		prefix++
	}
	for _, match := range matches {
		if out.Len()+80 >= terminalBenchPythonExcerptBytes {
			break
		}
		fmt.Fprintf(&out, "\n[definition at receipt-relative line %d]\n", match.line+1)
		start := out.Len()
		for j := match.line; j < len(lines); j++ {
			line := lines[j]
			trimmed := strings.TrimSpace(line)
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			if j > match.line && trimmed != "" && indent <= match.indent {
				break
			}
			if out.Len()+len(line)+32 > terminalBenchPythonExcerptBytes || out.Len()-start+len(line) > 1800 {
				break
			}
			out.WriteString(line)
		}
		out.WriteString("\n[excerpt ends]\n")
	}
	return out.String(), true
}
