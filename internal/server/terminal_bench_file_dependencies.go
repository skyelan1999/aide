package server

import (
	"encoding/json"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Relative references are used only to select already observed files for
// review. They never grant access to a new path or authorize execution.
var terminalBenchRelativeReference = regexp.MustCompile(`["'](\.{1,2}/[^"'\r\n]+)["']`)
var terminalBenchPackageReference = regexp.MustCompile(`\b(from[ \t]*|import[ \t]*(\([ \t]*)?|require[ \t]*\([ \t]*)["'](#[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)*)["']`)

// Only explicit absolute paths in the user request are candidates. Matching
// a path never reads it; the caller still requires a prior verified receipt.
var terminalBenchPromptPath = regexp.MustCompile(`/(app|output|workspace|results)/[A-Za-z0-9_./-]+`)

func terminalBenchPromptFiles(prompt string) map[string]bool {
	paths := map[string]bool{}
	for _, match := range terminalBenchPromptPath.FindAllStringIndex(prompt, 128) {
		start, end := match[0], match[1]
		if start > 0 && !strings.ContainsRune(" \t\r\n`\"'([{<:=", rune(prompt[start-1])) {
			continue
		}
		if end < len(prompt) && !strings.ContainsRune(" \t\r\n`\"')]}>,;:!?", rune(prompt[end])) {
			continue
		}
		name := prompt[start:end]
		if strings.HasSuffix(name, ".") && !strings.HasSuffix(name, "..") {
			name = strings.TrimSuffix(name, ".")
		}
		if p, err := benchPath(name); err == nil && p == name {
			paths[p] = true
		}
	}
	return paths
}

const (
	terminalBenchRelatedMaxFiles = 12
	terminalBenchRelatedMaxBytes = 32 << 10
)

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

// Package import mappings are evidence only. Select manifests in the source
// file's ancestor directories, and follow only exact, local string mappings
// from manifests that were already read and can be revalidated.
func terminalBenchAddReferences(wanted map[string]bool, manifests map[string]map[string]bool, parent, content string) {
	for candidate := range terminalBenchReferencedPaths(parent, content) {
		wanted[candidate] = true
	}
	for candidate := range terminalBenchPythonReferencePaths(parent, content) {
		wanted[candidate] = true
	}
	switch strings.ToLower(path.Ext(parent)) {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
	default:
		return
	}
	refs := terminalBenchPackageReference.FindAllStringSubmatch(content, 64)
	root := benchPathRoot(parent)
	if root == "" || len(refs) == 0 {
		return
	}
	for dir, depth := path.Dir(parent), 0; depth < 32 && (dir == root || strings.HasPrefix(dir, root+"/")); dir, depth = path.Dir(dir), depth+1 {
		manifest := path.Join(dir, "package.json")
		if manifests[manifest] == nil {
			manifests[manifest] = map[string]bool{}
		}
		for _, ref := range refs {
			manifests[manifest][ref[3]] = true
		}
	}
}

// Conditional mappings may name different local modules for different
// runtimes. Retain the manifest as evidence and collect bounded candidates
// without claiming which condition applies.
func terminalBenchPackageTargets(raw json.RawMessage, depth int) []string {
	if depth > 3 || len(raw) == 0 {
		return nil
	}
	var target string
	if json.Unmarshal(raw, &target) == nil {
		return []string{target}
	}
	var conditions map[string]json.RawMessage
	if json.Unmarshal(raw, &conditions) != nil || len(conditions) == 0 || len(conditions) > 8 {
		return nil
	}
	keys := make([]string, 0, len(conditions))
	for key := range conditions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var targets []string
	for _, key := range keys {
		targets = append(targets, terminalBenchPackageTargets(conditions[key], depth+1)...)
		if len(targets) > 8 {
			return nil
		}
	}
	return targets
}

func terminalBenchAddPackageTargets(wanted map[string]bool, manifest, content string, refs map[string]bool) {
	var pkg struct {
		Imports map[string]json.RawMessage `json:"imports"`
	}
	if len(refs) == 0 || json.Unmarshal([]byte(content), &pkg) != nil {
		return
	}
	dir := path.Dir(manifest)
	for ref := range refs {
		for _, target := range terminalBenchPackageTargets(pkg.Imports[ref], 0) {
			if !strings.HasPrefix(target, "./") || strings.ContainsAny(target, "\\\x00\r\n?#%*") || target != "./"+path.Clean(target[2:]) {
				continue
			}
			p, err := benchPath(path.Join(dir, target[2:]))
			if err == nil && strings.HasPrefix(p, dir+"/") && benchPathRoot(p) == benchPathRoot(manifest) {
				wanted[p] = true
			}
		}
	}
}

// Only complete, previously read or verified-written files can be supplied.
// The caller must revalidate each one through the bound trial bridge.
func terminalBenchRelatedFiles(task *Task, file Change, verify func(ToolUse) bool) []terminalBenchRelatedFile {
	if task == nil || !task.TerminalBenchBridgeRequired || verify == nil {
		return nil
	}
	wanted := map[string]bool{}
	promptFiles := terminalBenchPromptFiles(task.Prompt)
	manifests := map[string]map[string]bool{}
	terminalBenchAddReferences(wanted, manifests, file.Path, file.Before+"\n"+file.Content)
	seen := map[string]bool{file.Path: true}
	rangeChecked := map[string]bool{}
	var related []terminalBenchRelatedFile
	size := 0
	// Traverse verified references one level at a time so nested imports do
	// not displace direct evidence. Missing or changed evidence is omitted.
	for len(related) < terminalBenchRelatedMaxFiles {
		eligible := make(map[string]bool, len(wanted)+len(manifests))
		for p := range wanted {
			eligible[p] = true
		}
		for p := range manifests {
			eligible[p] = true
		}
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
			if err != nil || !eligible[p] || seen[p] {
				continue
			}
			var content string
			rangeVerified := false
			if use.Tool == "read_file" {
				var ok bool
				content, rangeVerified, ok = terminalBenchRelatedReadContent(use, task.ToolUses, p,
					terminalBenchRelatedMaxBytes-size, rangeChecked, verify)
				if !ok {
					continue
				}
			} else {
				content = args.Content
				if use.Result != "Harbor file verified "+p+" SHA256 "+approvalFingerprint(content) {
					continue
				}
			}
			seen[p] = true
			if len(content) > 32<<10 || size+len(content) > terminalBenchRelatedMaxBytes || (!rangeVerified && !verify(use)) {
				continue
			}
			related = append(related, terminalBenchRelatedFile{p, approvalFingerprint(content), content})
			size += len(content)
			if wanted[p] {
				terminalBenchAddReferences(wanted, manifests, p, content)
			}
			// A later dependency can introduce another import from a manifest
			// already verified during an earlier traversal step.
			for _, evidence := range related {
				terminalBenchAddPackageTargets(wanted, evidence.Path, evidence.Content, manifests[evidence.Path])
			}
			added = true
			if len(related) == terminalBenchRelatedMaxFiles {
				break
			}
		}
		if !added {
			break
		}
	}
	// Direct dependencies take the budget first. Then include explicitly
	// requested inputs that were fully read and still match the trial.
	for i := len(task.ToolUses) - 1; i >= 0 && len(related) < terminalBenchRelatedMaxFiles; i-- {
		use := task.ToolUses[i]
		if use.Tool != "read_file" {
			continue
		}
		var args struct{ Path string }
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			continue
		}
		p, err := benchPath(args.Path)
		if err != nil || !promptFiles[p] || seen[p] {
			continue
		}
		content, rangeVerified, ok := terminalBenchRelatedReadContent(use, task.ToolUses, p,
			terminalBenchRelatedMaxBytes-size, rangeChecked, verify)
		if !ok {
			continue
		}
		seen[p] = true
		if len(content) > 32<<10 || size+len(content) > terminalBenchRelatedMaxBytes || (!rangeVerified && !verify(use)) {
			continue
		}
		related = append(related, terminalBenchRelatedFile{p, approvalFingerprint(content), content})
		size += len(content)
	}
	return related
}
