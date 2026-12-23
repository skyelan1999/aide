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
var terminalBenchTypeScriptReference = regexp.MustCompile(`\b(from[ \t]*|import[ \t]*(\([ \t]*)?|require[ \t]*\([ \t]*)["']([A-Za-z0-9_@~$-][A-Za-z0-9_@~$/.-]*)["']`)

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
		terminalBenchAddModuleCandidates(paths, base, benchPathRoot(parent))
	}
	return paths
}

func terminalBenchAddModuleCandidates(paths map[string]bool, base, root string) {
	candidates := []string{base}
	for _, ext := range []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".json"} {
		candidates = append(candidates, base+ext, path.Join(base, "index"+ext))
	}
	if path.Ext(base) == ".js" {
		stem := strings.TrimSuffix(base, ".js")
		candidates = append(candidates, stem+".ts", stem+".tsx")
	}
	for _, candidate := range candidates {
		if p, err := benchPath(candidate); err == nil && root != "" && benchPathRoot(p) == root {
			paths[p] = true
		}
	}
}

// Package import mappings are evidence only. Select manifests in the source
// file's ancestor directories, and follow only exact, local string mappings
// from manifests that were already read and can be revalidated.
func terminalBenchAddReferences(wanted map[string]bool, manifests, tsConfigs map[string]map[string]bool, observedTSConfigs map[string]bool, parent, content string) {
	terminalBenchAddTestIncludes(wanted, parent, content)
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
	root := benchPathRoot(parent)
	if root == "" {
		return
	}
	packageRefs := terminalBenchPackageReference.FindAllStringSubmatch(content, 64)
	typeScriptRefs := terminalBenchTypeScriptReference.FindAllStringSubmatch(content, 64)
	if len(packageRefs) == 0 && len(typeScriptRefs) == 0 {
		return
	}
	for dir, depth := path.Dir(parent), 0; depth < 32 && (dir == root || strings.HasPrefix(dir, root+"/")); dir, depth = path.Dir(dir), depth+1 {
		if len(packageRefs) > 0 {
			manifest := path.Join(dir, "package.json")
			if manifests[manifest] == nil {
				manifests[manifest] = map[string]bool{}
			}
			for _, ref := range packageRefs {
				manifests[manifest][ref[3]] = true
			}
		}
		// Use the nearest observed configuration. An unverified configuration
		// cannot supply mappings, and must not cause a parent to be substituted.
		config := path.Join(dir, "tsconfig.json")
		if len(typeScriptRefs) > 0 && observedTSConfigs[config] {
			if tsConfigs[config] == nil {
				tsConfigs[config] = map[string]bool{}
			}
			for _, ref := range typeScriptRefs {
				tsConfigs[config][ref[3]] = true
			}
			typeScriptRefs = nil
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

// TypeScript configuration accepts JSON comments and trailing commas. Remove
// those tokens while preserving quoted strings and rejecting unfinished comments.
func terminalBenchTypeScriptJSON(content string) ([]byte, bool) {
	if len(content) > 32<<10 {
		return nil, false
	}
	data := []byte(strings.TrimPrefix(content, "\ufeff"))
	quoted, escaped := false, false
	for i := 0; i < len(data); i++ {
		if quoted {
			if escaped {
				escaped = false
			} else if data[i] == '\\' {
				escaped = true
			} else if data[i] == '"' {
				quoted = false
			}
			continue
		}
		if data[i] == '"' {
			quoted = true
			continue
		}
		if data[i] != '/' || i+1 >= len(data) {
			continue
		}
		switch data[i+1] {
		case '/':
			for i < len(data) && data[i] != '\n' && data[i] != '\r' {
				data[i] = ' '
				i++
			}
			i--
		case '*':
			data[i], data[i+1] = ' ', ' '
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				if data[i] != '\n' && data[i] != '\r' {
					data[i] = ' '
				}
				i++
			}
			if i+1 >= len(data) {
				return nil, false
			}
			data[i], data[i+1] = ' ', ' '
			i++
		}
	}
	quoted, escaped = false, false
	for i := 0; i < len(data); i++ {
		if quoted {
			if escaped {
				escaped = false
			} else if data[i] == '\\' {
				escaped = true
			} else if data[i] == '"' {
				quoted = false
			}
			continue
		}
		if data[i] == '"' {
			quoted = true
		} else if data[i] == ',' {
			j := i + 1
			for j < len(data) && strings.ContainsRune(" \t\r\n", rune(data[j])) {
				j++
			}
			if j < len(data) && (data[j] == '}' || data[j] == ']') {
				data[i] = ' '
			}
		}
	}
	return data, !quoted
}

func terminalBenchSafeTypeScriptPath(p string) bool {
	if p == "" || len(p) > 512 || path.IsAbs(p) || strings.ContainsAny(p, "\\\x00\r\n?#%:*") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// Only a revalidated, previously observed tsconfig can contribute candidates.
// Inherited settings are left unresolved when their base URL is unknown.
func terminalBenchAddTypeScriptTargets(wanted map[string]bool, config, content string, refs map[string]bool) bool {
	if len(refs) == 0 {
		return false
	}
	data, ok := terminalBenchTypeScriptJSON(content)
	if !ok {
		return false
	}
	var settings struct {
		Extends         json.RawMessage `json:"extends"`
		CompilerOptions struct {
			BaseURL *string             `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if json.Unmarshal(data, &settings) != nil || len(settings.CompilerOptions.Paths) > 256 {
		return false
	}
	base := "."
	if settings.CompilerOptions.BaseURL != nil {
		base = *settings.CompilerOptions.BaseURL
		if base == "" {
			base = "."
		}
	} else if len(settings.Extends) > 0 && string(settings.Extends) != "null" {
		return false
	}
	if !terminalBenchSafeTypeScriptPath(base) {
		return false
	}
	keys := make([]string, 0, len(settings.CompilerOptions.Paths))
	for key := range settings.CompilerOptions.Paths {
		keys = append(keys, key)
	}
	// Exact mappings precede patterns. For patterns prefer the longest prefix.
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		ai, bi := strings.IndexByte(a, '*'), strings.IndexByte(b, '*')
		if (ai < 0) != (bi < 0) {
			return ai < 0
		}
		if ai != bi {
			return ai > bi
		}
		return a < b
	})
	orderedRefs := make([]string, 0, len(refs))
	for ref := range refs {
		orderedRefs = append(orderedRefs, ref)
	}
	sort.Strings(orderedRefs)
	added := false
	for _, ref := range orderedRefs {
		if !terminalBenchSafeTypeScriptPath(ref) {
			continue
		}
		for _, key := range keys {
			if len(key) > 512 || strings.Count(key, "*") > 1 {
				continue
			}
			prefix, suffix, wildcard := strings.Cut(key, "*")
			matched := ref == key
			capture := ""
			if wildcard {
				matched = len(ref) >= len(prefix)+len(suffix) && strings.HasPrefix(ref, prefix) && strings.HasSuffix(ref, suffix)
				if matched {
					capture = ref[len(prefix) : len(ref)-len(suffix)]
				}
			}
			if !matched {
				continue
			}
			targets := settings.CompilerOptions.Paths[key]
			if len(targets) > 8 {
				break
			}
			for _, target := range targets {
				if strings.Count(target, "*") > 1 || (!wildcard && strings.Contains(target, "*")) {
					continue
				}
				target = strings.Replace(target, "*", capture, 1)
				if !terminalBenchSafeTypeScriptPath(target) {
					continue
				}
				dir := path.Dir(config)
				candidate := path.Join(dir, base, target)
				if len(wanted) >= 4096 {
					return added
				}
				terminalBenchAddModuleCandidates(wanted, candidate, benchPathRoot(config))
				added = true
			}
			break
		}
	}
	return added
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
	tsConfigs := map[string]map[string]bool{}
	observedTSConfigs := map[string]bool{}
	for _, use := range task.ToolUses {
		if use.Tool != "read_file" && use.Tool != "write_file" {
			continue
		}
		var args struct{ Path string }
		if json.Unmarshal([]byte(use.Args), &args) == nil {
			if p, err := benchPath(args.Path); err == nil && path.Base(p) == "tsconfig.json" {
				observedTSConfigs[p] = true
			}
		}
	}
	terminalBenchAddReferences(wanted, manifests, tsConfigs, observedTSConfigs, file.Path, file.Before)
	terminalBenchAddReferences(wanted, manifests, tsConfigs, observedTSConfigs, file.Path, file.Content)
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
		for p := range tsConfigs {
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
			if tsConfigs[p] != nil && !wanted[p] && !terminalBenchAddTypeScriptTargets(map[string]bool{}, p, content, tsConfigs[p]) {
				continue
			}
			if len(content) > 32<<10 || size+len(content) > terminalBenchRelatedMaxBytes || (!rangeVerified && !verify(use)) {
				seen[p] = true
				continue
			}
			seen[p] = true
			related = append(related, terminalBenchRelatedFile{p, approvalFingerprint(content), content})
			size += len(content)
			if wanted[p] {
				terminalBenchAddReferences(wanted, manifests, tsConfigs, observedTSConfigs, p, content)
			}
			// A later dependency can introduce another import from a manifest
			// already verified during an earlier traversal step.
			for _, evidence := range related {
				terminalBenchAddPackageTargets(wanted, evidence.Path, evidence.Content, manifests[evidence.Path])
				terminalBenchAddTypeScriptTargets(wanted, evidence.Path, evidence.Content, tsConfigs[evidence.Path])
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
