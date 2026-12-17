package server

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"
)

// Relative references are used only to select already observed files for
// review. They never grant access to a new path or authorize execution.
var terminalBenchRelativeReference = regexp.MustCompile(`["'](\.{1,2}/[^"'\r\n]+)["']`)

type terminalBenchRelatedFile struct {
	Path    string `json:"path"`
	Hash    string `json:"sha256"`
	Content string `json:"content"`
}

func terminalBenchReferencedPaths(parent, content string) map[string]bool {
	paths := map[string]bool{}
	for _, match := range terminalBenchRelativeReference.FindAllStringSubmatch(content, 64) {
		ref := match[1]
		if strings.ContainsAny(ref, "\\\x00") || strings.Contains(ref, "?") || strings.Contains(ref, "#") {
			continue
		}
		base := path.Join(path.Dir(parent), ref)
		candidates := []string{base}
		for _, ext := range []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".json"} {
			candidates = append(candidates, base+ext, path.Join(base, "index"+ext))
		}
		if path.Ext(base) == ".js" {
			stem := strings.TrimSuffix(base, ".js")
			candidates = append(candidates, stem+".ts", stem+".tsx")
		}
		for _, candidate := range candidates {
			p, err := benchPath(candidate)
			if err == nil && benchPathRoot(p) == benchPathRoot(parent) {
				paths[p] = true
			}
		}
	}
	return paths
}

// Only complete, previously read or verified-written files can be supplied.
// The caller must revalidate each one through the bound trial bridge.
func terminalBenchRelatedFiles(task *Task, file Change, verify func(ToolUse) bool) []terminalBenchRelatedFile {
	if task == nil || !task.TerminalBenchBridgeRequired || verify == nil {
		return nil
	}
	wanted := terminalBenchReferencedPaths(file.Path, file.Before+"\n"+file.Content)
	seen := map[string]bool{file.Path: true}
	var related []terminalBenchRelatedFile
	size := 0
	// Traverse only references in verified content, with a small bounded
	// number of files and bytes. Missing or changed evidence is omitted.
	for len(related) < 6 {
		added := false
		for i := len(task.ToolUses) - 1; i >= 0; i-- {
			use := task.ToolUses[i]
			if use.Tool != "read_file" && use.Tool != "write_file" {
				continue
			}
			var args struct{ Path, Content string }
			if json.Unmarshal([]byte(use.Args), &args) != nil {
				continue
			}
			p, err := benchPath(args.Path)
			if err != nil || !wanted[p] || seen[p] {
				continue
			}
			var content string
			if use.Tool == "read_file" {
				header, body, ok := strings.Cut(use.Result, "\n")
				if !ok || header != "Harbor file "+p+" SHA256 "+approvalFingerprint(body) {
					continue
				}
				content = body
			} else {
				content = args.Content
				if use.Result != "Harbor file verified "+p+" SHA256 "+approvalFingerprint(content) {
					continue
				}
			}
			seen[p] = true
			if len(content) > 32<<10 || size+len(content) > 16<<10 || !verify(use) {
				continue
			}
			related = append(related, terminalBenchRelatedFile{p, approvalFingerprint(content), content})
			size += len(content)
			for candidate := range terminalBenchReferencedPaths(p, content) {
				wanted[candidate] = true
			}
			added = true
			if len(related) == 6 {
				break
			}
		}
		if !added {
			break
		}
	}
	return related
}
