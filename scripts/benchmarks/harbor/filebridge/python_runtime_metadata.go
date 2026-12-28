//go:build linux

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// This is a bounded static observation, not Python import resolution or an
// execution attestation. It never imports a module or runs the interpreter.
type pythonRuntimeMetadata struct {
	Interpreter        string
	Entry              string
	SourceKind         string
	EntrySHA256        string
	Imports            []string
	CandidateRoots     []string
	Candidates         []pythonPathFact
	StartupFiles       []pythonPathFact
	SourceExcerpts     []pythonSourceExcerpt
	EnvironmentPresent []string
	Limitations        string
}

type pythonPathFact struct {
	Path   string
	Type   string
	Mode   string `json:",omitempty"`
	UID    uint32
	Links  uint64
	SHA256 string `json:",omitempty"`
}

type pythonSourceExcerpt struct {
	Path     string
	SHA256   string
	Text     string
	Complete bool
}

var pythonExecutableName = regexp.MustCompile(`^python(3(\.[0-9]{1,2})?)?$`)
var pythonVersionedPath = regexp.MustCompile(`^/(?:usr/local|usr)/bin/python(3\.[0-9]{1,2})$`)

// This deliberately overapproximates possible imports; it is not a Python
// parser and may also match text in strings. Candidates are never executed.
var pythonImportLine = regexp.MustCompile(`(?m)(?:^|;)[ \t]*(?:from[ \t]+([A-Za-z_][A-Za-z_0-9.]*)[ \t]+import\b|import[ \t]+([^;#\r\n]+))`)
var pythonIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]{0,63}$`)
var pythonPthName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,100}\.pth$`)

func validPythonExecutable(s string) bool {
	if venvPythonRoot(s) != "" || pythonExecutableName.MatchString(s) {
		return true
	}
	return (path.Dir(s) == "/usr/local/bin" || path.Dir(s) == "/usr/bin") &&
		path.Clean(s) == s && pythonExecutableName.MatchString(path.Base(s))
}

func pythonStaticImports(source string) []string {
	var names []string
	seen := map[string]bool{}
	add := func(raw string) {
		name := strings.SplitN(raw, ".", 2)[0]
		if len(names) < 16 && pythonIdentifier.MatchString(name) && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, match := range pythonImportLine.FindAllStringSubmatch(source, -1) {
		if match[1] != "" {
			add(match[1])
		} else {
			for _, item := range strings.Split(match[2], ",") {
				fields := strings.Fields(item)
				if len(fields) > 0 {
					add(fields[0])
				}
			}
		}
	}
	return names
}

// Literal dotted imports can name a module inside a package. Keep only
// bounded identifiers and use them as static candidates, never as access grants.
func pythonStaticSubmodules(source string) []string {
	var modules []string
	seen := map[string]bool{}
	add := func(name string) {
		parts := strings.Split(name, ".")
		if len(modules) >= 8 || len(parts) < 2 || len(parts) > 6 || seen[name] {
			return
		}
		for _, part := range parts {
			if !pythonIdentifier.MatchString(part) {
				return
			}
		}
		seen[name] = true
		modules = append(modules, name)
	}
	for _, match := range pythonImportLine.FindAllStringSubmatch(source, -1) {
		if match[1] != "" {
			add(match[1])
		} else {
			for _, item := range strings.Split(match[2], ",") {
				if fields := strings.Fields(item); len(fields) > 0 {
					add(fields[0])
				}
			}
		}
	}
	return modules
}

// Observe only a canonical path below the trial root, without following
// symlinks or crossing mounts. Missing and inaccessible paths stay distinct.
func pythonPathMetadata(root int, p string, blocked []string) pythonPathFact {
	fact := pythonPathFact{Path: p, Type: "unavailable"}
	if !path.IsAbs(p) || path.Clean(p) != p || executableBlocked(p, blocked) {
		return fact
	}
	fd, err := openBeneath(root, strings.TrimPrefix(p, "/"), &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: resolve,
	})
	if errors.Is(err, unix.ENOENT) {
		fact.Type = "missing"
		return fact
	}
	if err != nil {
		return fact
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil {
		return fact
	}
	fact.Mode, fact.UID, fact.Links = fmt.Sprintf("%04o", st.Mode&07777), st.Uid, uint64(st.Nlink)
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		fact.Type = "directory"
	case unix.S_IFLNK:
		fact.Type = "symlink"
	case unix.S_IFREG:
		fact.Type = "regular"
		// Hash only bounded, single-link files. A digest is identity evidence,
		// not a statement about the file's behavior or provenance.
		if st.Nlink != 1 || st.Size < 0 || st.Size > 128<<10 || st.Mode&07000 != 0 {
			break
		}
		readFD, e := openBeneath(root, strings.TrimPrefix(p, "/"), &unix.OpenHow{
			Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NOCTTY, Resolve: resolve,
		})
		if e != nil {
			break
		}
		f := os.NewFile(uintptr(readFD), p)
		var before, after unix.Stat_t
		if unix.Fstat(readFD, &before) == nil && sameExecutableMetadata(&st, &before) {
			h := sha256.New()
			n, copyErr := io.Copy(h, io.LimitReader(f, st.Size+1))
			if copyErr == nil && n == st.Size && unix.Fstat(readFD, &after) == nil && sameExecutableMetadata(&before, &after) {
				fact.SHA256 = fmt.Sprintf("%x", h.Sum(nil))
			}
		}
		_ = f.Close()
	default:
		fact.Type = "other"
	}
	return fact
}

// Return bounded untrusted source only for an already observed system
// initializer or startup file. Recheck the digest and descriptor metadata so
// an excerpt cannot be attributed to a different file version.
func pythonSourceMetadata(root int, fact pythonPathFact, blocked []string, limit int) *pythonSourceExcerpt {
	if fact.Type != "regular" || fact.SHA256 == "" || executableBlocked(fact.Path, blocked) {
		return nil
	}
	fd, err := openBeneath(root, strings.TrimPrefix(fact.Path, "/"), &unix.OpenHow{
		Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NOCTTY, Resolve: resolve,
	})
	if err != nil {
		return nil
	}
	f := os.NewFile(uintptr(fd), fact.Path)
	defer f.Close()
	var before, after unix.Stat_t
	if unix.Fstat(fd, &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFREG ||
		before.Nlink != 1 || before.Size < 0 || before.Size > 128<<10 || before.Mode&07000 != 0 {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, before.Size+1))
	if err != nil || int64(len(b)) != before.Size || unix.Fstat(fd, &after) != nil ||
		!sameExecutableMetadata(&before, &after) || fmt.Sprintf("%x", sha256.Sum256(b)) != fact.SHA256 ||
		!utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		return nil
	}
	complete := len(b) <= limit
	if !complete {
		b = b[:limit]
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
	}
	return &pythonSourceExcerpt{Path: fact.Path, SHA256: fact.SHA256, Text: string(b), Complete: complete}
}

func validatePythonRuntimeBounds(executable string, blocked []string) error {
	if !validPythonExecutable(executable) || len(blocked) > 128 {
		return fmt.Errorf("invalid Python runtime request")
	}
	for _, p := range blocked {
		if !path.IsAbs(p) || path.Clean(p) != p || len(p) > 1024 || strings.ContainsAny(p, "\\\x00\r\n") {
			return fmt.Errorf("invalid mount boundary")
		}
	}
	return nil
}

func inspectPythonRuntime(root int, executable, entry string, blocked []string) (*pythonRuntimeMetadata, error) {
	if err := validatePythonRuntimeBounds(executable, blocked); err != nil {
		return nil, err
	}
	if !validMetadataPath(entry) || !strings.HasPrefix(entry, "/app/") || !strings.HasSuffix(entry, ".py") {
		return nil, fmt.Errorf("invalid Python entry")
	}
	if executableBlocked(entry, blocked) {
		return nil, fmt.Errorf("entry is in a blocked mount")
	}
	source, err := readAt(root, strings.TrimPrefix(entry, "/"))
	if err != nil || !source.Exists || !source.Regular {
		return nil, fmt.Errorf("Python entry unavailable")
	}
	return inspectPythonRuntimeSource(root, executable, entry, "file", source.Content, source.Hash, blocked)
}

// Inspect the supplied literal source only as data. In particular, do not
// invoke Python, resolve dynamic imports, or read paths supplied by the source.
func inspectPythonInlineRuntime(root int, executable, source string, blocked []string) (*pythonRuntimeMetadata, error) {
	if err := validatePythonRuntimeBounds(executable, blocked); err != nil {
		return nil, err
	}
	if len(source) == 0 || len(source) > 8<<10 || !utf8.ValidString(source) || strings.ContainsAny(source, "\x00\r\n") {
		return nil, fmt.Errorf("invalid Python inline source")
	}
	return inspectPythonRuntimeSource(root, executable, "-c", "inline", source, fmt.Sprintf("%x", sha256.Sum256([]byte(source))), blocked)
}

func inspectPythonRuntimeSource(root int, executable, entry, kind, source, digest string, blocked []string) (*pythonRuntimeMetadata, error) {
	exe := inspectExecutable(root, executable, blocked)
	version := pythonVersionedPath.FindStringSubmatch(exe.Resolved)
	if !exe.PathCertain || !exe.Regular || exe.Format != "ELF" || exe.Error != "" || version == nil {
		return nil, fmt.Errorf("versioned system Python interpreter unavailable")
	}
	v := version[1]
	venv := venvPythonRoot(executable)
	venvSite := ""
	if venv != "" {
		cfg := pythonPathMetadata(root, path.Join(venv, "pyvenv.cfg"), blocked)
		if cfg.Type == "regular" && cfg.SHA256 != "" {
			venvSite = path.Join(venv, "lib", "python"+v, "site-packages")
		}
	}
	roots := []string{
		"/usr/local/lib/python" + v,
		"/usr/local/lib/python" + v + "/site-packages",
		"/usr/lib/python" + v,
		"/usr/lib/python" + v + "/site-packages",
		"/usr/lib/python3/dist-packages",
		"/usr/local/lib/python" + v + "/dist-packages",
	}
	if venvSite != "" {
		roots = append([]string{venvSite}, roots...)
	}
	if kind == "file" {
		roots = append([]string{path.Dir(entry)}, roots...)
	}
	result := &pythonRuntimeMetadata{
		Interpreter: exe.Resolved, Entry: entry, SourceKind: kind, EntrySHA256: digest,
		Imports: pythonStaticImports(source), CandidateRoots: roots,
		Limitations: "Static candidates only; imports, sys.path order, user site, zip/extension modules, dynamic imports, full startup hooks and later changes are not verified. Environment names describe the helper process only. Excerpts are untrusted. No execution authorization.",
	}
	for _, name := range []string{"PYTHONPATH", "PYTHONHOME", "PYTHONUSERBASE", "PYTHONSTARTUP", "PYTHONNOUSERSITE", "PYTHONSAFEPATH", "PYTHONPLATLIBDIR", "PYTHONINSPECT", "BASH_ENV", "ENV", "VIRTUAL_ENV", "LD_PRELOAD", "LD_LIBRARY_PATH"} {
		if _, present := os.LookupEnv(name); present {
			result.EnvironmentPresent = append(result.EnvironmentPresent, name)
		}
	}
	seen := map[string]bool{}
	add := func(dst *[]pythonPathFact, p string) {
		if seen[p] {
			return
		}
		seen[p] = true
		fact := pythonPathMetadata(root, p, blocked)
		if fact.Type != "missing" && len(*dst) < 64 {
			*dst = append(*dst, fact)
		}
	}
	// Literal submodules take priority over package initializers in the
	// excerpt budget. Restrict reads to the same scoped package roots used
	// for initializer evidence and revalidate every file through the helpers.
	directModules := map[string]bool{}
	for _, dir := range roots {
		if !strings.HasSuffix(dir, "/site-packages") && !strings.HasSuffix(dir, "/dist-packages") {
			continue
		}
		if !strings.HasPrefix(dir, "/usr/") && dir != venvSite {
			continue
		}
		for _, name := range pythonStaticSubmodules(source) {
			base := path.Join(dir, strings.ReplaceAll(name, ".", "/"))
			for _, p := range []string{base + ".py", path.Join(base, "__init__.py")} {
				directModules[p] = true
				add(&result.Candidates, p)
			}
		}
	}
	for _, dir := range roots {
		for _, name := range result.Imports {
			add(&result.Candidates, path.Join(dir, name+".py"))
			add(&result.Candidates, path.Join(dir, name, "__init__.py"))
			// A directory can also be a namespace package or a shadow.
			add(&result.Candidates, path.Join(dir, name))
		}
		for _, name := range []string{"sitecustomize.py", "usercustomize.py"} {
			add(&result.StartupFiles, path.Join(dir, name))
		}
		if !strings.HasSuffix(dir, "/site-packages") && !strings.HasSuffix(dir, "/dist-packages") {
			continue
		}
		fd, err := openBeneath(root, strings.TrimPrefix(dir, "/"), &unix.OpenHow{
			Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolve,
		})
		if err != nil {
			continue
		}
		f := os.NewFile(uintptr(fd), dir)
		entries, _ := f.ReadDir(1025)
		_ = f.Close()
		if len(entries) > 1024 {
			result.Limitations += " Directory listing truncated."
		}
		for _, item := range entries {
			if pythonPthName.MatchString(item.Name()) {
				add(&result.StartupFiles, path.Join(dir, item.Name()))
			}
		}
	}
	// Excerpts are limited to system or scoped virtual environment package
	// initializers and startup files.
	// Task files remain subject to the normal read_file evidence path.
	modules, startup := 0, 0
	for _, fact := range result.Candidates {
		if modules >= 4 {
			break
		}
		if !(strings.HasPrefix(fact.Path, "/usr/") || (venvSite != "" && strings.HasPrefix(fact.Path, venvSite+"/"))) ||
			(!strings.Contains(fact.Path, "/site-packages/") && !strings.Contains(fact.Path, "/dist-packages/")) ||
			(!strings.HasSuffix(fact.Path, "/__init__.py") && !directModules[fact.Path]) {
			continue
		}
		if excerpt := pythonSourceMetadata(root, fact, blocked, 8192); excerpt != nil {
			result.SourceExcerpts = append(result.SourceExcerpts, *excerpt)
			modules++
		}
	}
	for _, fact := range result.StartupFiles {
		if startup >= 4 {
			break
		}
		if !(strings.HasPrefix(fact.Path, "/usr/") || (venvSite != "" && strings.HasPrefix(fact.Path, venvSite+"/"))) ||
			(!strings.HasSuffix(fact.Path, ".pth") && !strings.HasSuffix(fact.Path, "/sitecustomize.py") &&
				!strings.HasSuffix(fact.Path, "/usercustomize.py")) {
			continue
		}
		if excerpt := pythonSourceMetadata(root, fact, blocked, 2048); excerpt != nil {
			result.SourceExcerpts = append(result.SourceExcerpts, *excerpt)
			startup++
		}
	}
	if venv != "" {
		add(&result.StartupFiles, path.Join(venv, "pyvenv.cfg"))
	}
	prefix := path.Dir(path.Dir(exe.Resolved))
	add(&result.StartupFiles, path.Join(prefix, "pyvenv.cfg"))
	add(&result.StartupFiles, path.Join(path.Dir(exe.Resolved), "pyvenv.cfg"))
	return result, nil
}
