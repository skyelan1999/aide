package server

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"aide/internal/shellcmd"
)

var (
	terminalBenchPythonFromImport       = regexp.MustCompile(`(?m)^[ \t]*from[ \t]+([.A-Za-z_][.A-Za-z0-9_]*)[ \t]+import[ \t]+([^\r\n#]+)`)
	terminalBenchPythonImport           = regexp.MustCompile(`(?m)^[ \t]*import[ \t]+([^\r\n#]+)`)
	terminalBenchPythonModule           = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
	terminalBenchPythonSiblingReference = regexp.MustCompile(`(?:\b[A-Za-z_][A-Za-z0-9_]*[ \t]*/[ \t]*|\.with_name\([ \t]*)(["'])([A-Za-z_][A-Za-z0-9_]{0,127}\.py)(["'])`)
	terminalBenchPythonRunPathReference = regexp.MustCompile(`(?m)^[ \t]*(?:[A-Za-z_][A-Za-z0-9_]*[ \t]*=[ \t]*|return[ \t]+)?runpy[ \t]*\.[ \t]*run_path[ \t]*\([ \t]*(["'])(/[A-Za-z0-9_./-]+\.py)(["'])[ \t]*[,)]`)
)

// Literal sibling paths are candidates only. They never authorize a file read
// or execution; the caller still requires an observed and verified receipt.
func terminalBenchPythonReferencePaths(parent, content string) map[string]bool {
	return terminalBenchPythonReferencePathsMatching(parent, content, nil)
}

// When observed sources are available, count only those paths against the
// candidate limit. Unrelated standard-library imports must not hide a later
// local import that has already been read.
func terminalBenchPythonReferencePathsMatching(parent, content string, observed map[string]string) map[string]bool {
	result := terminalBenchPythonImportPathsMatching(parent, content, observed)
	root := benchPathRoot(parent)
	if root == "" || path.Ext(parent) != ".py" || len(content) > 32<<10 {
		return result
	}
	for _, match := range terminalBenchPythonSiblingReference.FindAllStringSubmatch(content, 64) {
		if len(result) >= 128 {
			break
		}
		if match[1] != match[3] {
			continue
		}
		p, err := benchPath(path.Join(path.Dir(parent), match[2]))
		if err == nil && benchPathRoot(p) == root {
			if observed == nil {
				result[p] = true
			} else if _, ok := observed[p]; ok {
				result[p] = true
			}
		}
	}
	terminalBenchAddRunPathReferences(result, root, content, observed)
	return result
}

// An exact absolute run_path literal is a candidate for review only.
// The caller must still have observed and revalidated the file.
func terminalBenchAddRunPathReferences(result map[string]bool, root, content string, observed map[string]string) {
	for _, match := range terminalBenchPythonRunPathReference.FindAllStringSubmatch(content, 64) {
		if len(result) >= 128 {
			break
		}
		if match[1] != match[3] {
			continue
		}
		p, err := benchPath(match[2])
		if err == nil && p == match[2] && benchPathRoot(p) == root {
			if observed == nil {
				result[p] = true
			} else if _, ok := observed[p]; ok {
				result[p] = true
			}
		}
	}
}

// These are possible local source paths, not a claim about Python's import
// resolution. Only previously observed files can become review evidence.
func terminalBenchPythonImportPaths(parent, content string) map[string]bool {
	return terminalBenchPythonImportPathsMatching(parent, content, nil)
}

func terminalBenchPythonImportPathsMatching(parent, content string, observed map[string]string) map[string]bool {
	result := map[string]bool{}
	root := benchPathRoot(parent)
	if root == "" || path.Ext(parent) != ".py" || len(content) > 32<<10 {
		return result
	}
	add := func(base, module string) {
		if len(result) >= 128 || len(module) > 256 || !terminalBenchPythonModule.MatchString(module) {
			return
		}
		parts := strings.Split(module, ".")
		if len(parts) > 8 {
			return
		}
		for i := range parts {
			dir := path.Join(append([]string{base}, parts[:i+1]...)...)
			candidates := []string{path.Join(dir, "__init__.py")}
			if i == len(parts)-1 {
				candidates = append(candidates, dir+".py")
			}
			for _, candidate := range candidates {
				if p, err := benchPath(candidate); len(result) < 128 && err == nil && benchPathRoot(p) == root {
					if observed == nil {
						result[p] = true
					} else if _, ok := observed[p]; ok {
						result[p] = true
					}
				}
			}
		}
	}
	// An absolute import can resolve from a project directory below the
	// trial root, including src layouts. Collect module names first so direct
	// package roots take priority over more speculative ancestor candidates.
	var absoluteModules []string
	modulesSeen := map[string]bool{}
	absolute := func(module string) {
		if len(absoluteModules) < 64 && len(module) <= 256 &&
			terminalBenchPythonModule.MatchString(module) && !modulesSeen[module] {
			modulesSeen[module] = true
			absoluteModules = append(absoluteModules, module)
		}
	}
	for _, match := range terminalBenchPythonImport.FindAllStringSubmatch(content, 32) {
		for _, part := range strings.SplitN(match[1], ",", 33) {
			if fields := strings.Fields(part); len(fields) > 0 {
				absolute(fields[0])
			}
		}
	}
	for _, match := range terminalBenchPythonFromImport.FindAllStringSubmatch(content, 32) {
		module := match[1]
		dots := len(module) - len(strings.TrimLeft(module, "."))
		name := module[dots:]
		if dots == 0 {
			absolute(name)
			for _, part := range strings.SplitN(match[2], ",", 33) {
				if fields := strings.Fields(part); len(fields) > 0 {
					absolute(name + "." + fields[0])
				}
			}
			continue
		}
		base := path.Dir(parent)
		for i := 1; i < dots && base != root; i++ {
			base = path.Dir(base)
		}
		if dots > 1 && base == root {
			// The root is not a Python package parent for relative imports.
			continue
		}
		// Importing a module through a package also executes the package
		// initializers on the way to that module. Consider only ordinary
		// in-root paths, and only previously observed files when available.
		for dir, depth := path.Dir(parent), 0; dir != root && depth < 16 &&
			strings.HasPrefix(dir, root+"/") && len(result) < 128; dir, depth = path.Dir(dir), depth+1 {
			candidate, err := benchPath(path.Join(dir, "__init__.py"))
			if err != nil || benchPathRoot(candidate) != root {
				continue
			}
			if observed == nil {
				result[candidate] = true
			} else if _, ok := observed[candidate]; ok {
				result[candidate] = true
			}
		}
		if name != "" {
			add(base, name)
		}
		for _, part := range strings.SplitN(match[2], ",", 33) {
			if fields := strings.Fields(part); len(fields) > 0 {
				if name == "" {
					add(base, fields[0])
				} else {
					add(base, name+"."+fields[0])
				}
			}
		}
	}
	// A package name appearing in the entry's ancestors identifies a
	// plausible import root, without inspecting or executing Python. Other
	// ancestor roots support sibling packages. These remain candidates only.
	var ancestors []string
	for dir := path.Dir(parent); len(ancestors) < 16 &&
		(dir == root || strings.HasPrefix(dir, root+"/")); dir = path.Dir(dir) {
		ancestors = append(ancestors, dir)
		if dir == root {
			break
		}
	}
	for _, module := range absoluteModules {
		first := strings.SplitN(module, ".", 2)[0]
		for _, dir := range ancestors {
			if dir != root && path.Base(dir) == first {
				add(path.Dir(dir), module)
			}
		}
	}
	for _, module := range absoluteModules {
		add(path.Dir(parent), module)
		add(root, module)
	}
	for _, dir := range ancestors {
		if dir == path.Dir(parent) || dir == root {
			continue
		}
		for _, module := range absoluteModules {
			add(dir, module)
		}
	}
	return result
}

// Recognize a single managed CPython command for source ordering and a
// read-only executable inspection. This does not enable runtime/package
// inspection or imply that the interpreter is trusted.
var terminalBenchManagedCPython = regexp.MustCompile(`^/opt/uv/python/cpython-(3\.[0-9]{1,2})(?:\.[0-9]{1,3})?-linux-(?:x86_64|aarch64)-(?:gnu|musl)/bin/python(3\.[0-9]{1,2})$`)

func terminalBenchPythonSourceEntry(command string) (string, bool) {
	if _, entry, ok := terminalBenchPythonReviewTarget(command); ok {
		return entry, true
	}
	_, entry, ok := terminalBenchManagedPythonScript(command)
	return entry, ok
}

func terminalBenchManagedPythonScript(command string) (string, string, bool) {
	if !strings.Contains(command, "/opt/uv/python/") {
		return "", "", false
	}
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) < 5 || len(commands[0]) > 32 {
		return "", "", false
	}
	w := commands[0]
	version := terminalBenchManagedCPython.FindStringSubmatch(w[0])
	if version == nil || version[1] != version[2] || w[1] != "-I" || w[2] != "-S" || w[3] != "-B" {
		return "", "", false
	}
	entry, err := benchPath(w[4])
	if err != nil || entry != w[4] || !strings.HasPrefix(entry, "/app/") || path.Ext(entry) != ".py" {
		return "", "", false
	}
	return w[0], entry, true
}

// Traverse only source files already present in the review history. The
// ordinary evidence collector still revalidates selected historical files.
func terminalBenchPythonEvidenceDepths(entry string, sources map[string]string) map[string]int {
	found := map[string]int{}
	if _, ok := sources[entry]; !ok {
		return found
	}
	frontier := []string{entry}
	seen := map[string]bool{entry: true}
	for depth := 0; depth < 4 && len(frontier) > 0 && len(found) < terminalBenchRelatedMaxFiles; depth++ {
		var next []string
		for _, parent := range frontier {
			refs := terminalBenchPythonReferencePathsMatching(parent, sources[parent], sources)
			var paths []string
			for p := range refs {
				if _, ok := sources[p]; ok && !seen[p] {
					paths = append(paths, p)
				}
			}
			sort.Strings(paths)
			for _, p := range paths {
				if seen[p] || len(found) >= terminalBenchRelatedMaxFiles {
					continue
				}
				seen[p], found[p] = true, depth+1
				next = append(next, p)
			}
		}
		frontier = next
	}
	return found
}

// Split a single literal Python command into candidate statements. Quoted
// semicolons and comments must not introduce apparent imports. Unsupported
// quoting leaves the source unselected.
func terminalBenchPythonInlineStatements(source string) (string, bool) {
	var out strings.Builder
	var quote byte
	escaped := false
	for i := 0; i < len(source); i++ {
		c := source[i]
		if quote != 0 {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			if i+2 < len(source) && source[i+1] == c && source[i+2] == c {
				return "", false
			}
			quote = c
			out.WriteByte(c)
		case '#':
			return out.String(), true
		case ';':
			out.WriteByte('\n')
		default:
			out.WriteByte(c)
		}
	}
	if quote != 0 {
		return "", false
	}
	return out.String(), true
}

// Consider a small, literal list of project import roots as evidence
// candidates. Only paths with observed receipts can survive the caller's
// live verification. Never interpret an expression or consult the host.
var terminalBenchInlineSearchPath = regexp.MustCompile(`(?m)^sys\.path\.extend\(\[([A-Za-z0-9_./'", \t-]+)\]\)[ \t]*$`)
var terminalBenchInlineInsertedPath = regexp.MustCompile(`(?m)^[ \t]*sys\.path\.insert\([ \t]*0[ \t]*,[ \t]*(["']/app/[A-Za-z0-9_./-]+["'])[ \t]*\)[ \t]*$`)

// Inline commands have no entry file. Traverse only previously observed
// sources and, when supplied, require a fresh receipt at each import. The
// synthetic parent supplies the trial root for absolute imports only.
func terminalBenchPythonInlineEvidenceDepths(source string, sources map[string]string, valid func(string) bool) map[string]int {
	found := map[string]int{}
	statements, ok := terminalBenchPythonInlineStatements(source)
	if !ok {
		return found
	}
	type parent struct {
		path, content string
		depth         int
	}
	queue := []parent{{"/app/__aide_inline__.py", statements, 0}}
	seen := map[string]bool{}
	checked := 0
	for len(queue) > 0 && checked < terminalBenchRelatedMaxFiles {
		current := queue[0]
		queue = queue[1:]
		if current.depth >= 4 {
			continue
		}
		var refs map[string]bool
		if current.depth == 0 {
			// Relative imports have no package context in a -c invocation.
			var absolute []string
			for _, statement := range strings.Split(current.content, "\n") {
				match := terminalBenchPythonFromImport.FindStringSubmatch(statement)
				if len(match) > 1 && strings.HasPrefix(match[1], ".") {
					continue
				}
				absolute = append(absolute, statement)
			}
			imports := strings.Join(absolute, "\n")
			refs = terminalBenchPythonImportPathsMatching(current.path, imports, sources)
			terminalBenchAddRunPathReferences(refs, "/app", imports, sources)
			// An inserted literal root is another candidate, never proof of
			// Python import order or a reason to read an unobserved module.
			roots := terminalBenchInlineSearchPath.FindAllStringSubmatch(current.content, 2)
			roots = append(roots, terminalBenchInlineInsertedPath.FindAllStringSubmatch(current.content, 2)...)
			for _, match := range roots {
				for _, value := range strings.SplitN(match[1], ",", 9) {
					value = strings.TrimSpace(value)
					if len(value) < 3 || (value[0] != '"' && value[0] != '\'') || value[len(value)-1] != value[0] {
						continue
					}
					dir := value[1 : len(value)-1]
					if p, err := benchPath(dir); err != nil || p != dir || benchPathRoot(p) != "/app" {
						continue
					}
					for p := range terminalBenchPythonImportPathsMatching(path.Join(dir, "__aide_inline__.py"), imports, sources) {
						refs[p] = true
					}
				}
			}
		} else {
			refs = terminalBenchPythonReferencePathsMatching(current.path, current.content, sources)
		}
		var paths []string
		for p := range refs {
			if _, exists := sources[p]; exists && !seen[p] {
				paths = append(paths, p)
			}
		}
		sort.Strings(paths)
		for _, p := range paths {
			if seen[p] || checked >= terminalBenchRelatedMaxFiles {
				continue
			}
			seen[p] = true
			checked++
			if valid != nil && !valid(p) {
				continue
			}
			found[p] = current.depth + 1
			queue = append(queue, parent{p, sources[p], current.depth + 1})
		}
	}
	return found
}
