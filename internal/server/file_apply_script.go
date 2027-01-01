package server

import (
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Restrict source evidence to a single ordinary script invocation. Shell
// expansions, pipelines, other interpreter flags and arbitrary env assignments use
// the existing review path with no source attestation.
var followupPython = regexp.MustCompile(`^(?:cd ([A-Za-z0-9_./-]+) && )?((?:PYTHONPATH=[A-Za-z0-9_./-]+ )?python3?(?: -I)?(?: -B)?) ([A-Za-z0-9_./-]+\.py)((?: [A-Za-z0-9_./=-]+)*)$`)

var followupNode = regexp.MustCompile(`^(?:cd ([A-Za-z0-9_./-]+) && )?(node) ([A-Za-z0-9_./-]+\.c?js)((?: [A-Za-z0-9_./=-]+)*)$`)

type reviewedScriptContextKey struct{}

// A page is often read as test data alongside several executable modules.
// Give the two groups independent bounds so the page cannot evict the code.
const (
	nodeRelatedJSBytes   = 64 << 10
	nodeRelatedHTMLBytes = 64000
)

type reviewedSource struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
}

type reviewedEntryScript struct {
	Related         []reviewedSource     `json:"relatedSources,omitempty"`
	Path            string               `json:"path"`
	SHA256          string               `json:"sha256"`
	Source          string               `json:"source"`
	Runtime         *pinnedPythonRuntime `json:"operatorPinnedPurePythonArchive,omitempty"`
	IsolatedImports bool                 `json:"isolatedImports,omitempty"`
}

// Use the original run from this exact verified handoff, including when it
// belongs to a delegated session. A generated follow-up prompt is not consent.
// Checkpoint resumes retain the same logical follow-up, so walk that persisted
// ancestry without accepting a different workspace or application source.
func fileApplyParent(s *Session, child *Task) *Task {
	if s == nil || child.FileAppliedFrom == "" {
		return nil
	}
	seen := map[string]bool{}
	for current := child; current != nil && !seen[current.ID]; {
		seen[current.ID] = true
		var appliedParent *Task
		for _, p := range s.Runs {
			if p.ID == current.FileAppliedFrom && p.FileApplyFollowupID == current.ID && p.Applied && p.WorkspaceID == child.WorkspaceID && p.WorkspaceRev == child.WorkspaceRev {
				appliedParent = p
				break
			}
		}
		if appliedParent != nil {
			if appliedParent.FileAppliedFrom == "" {
				return appliedParent
			}
			// A later proposal may continue the same logical task. Walk the
			// verified apply links back to the original human-authorized run;
			// never treat a generated follow-up prompt as new authorization.
			current = appliedParent
			continue
		}
		if current.ResumedFrom == "" {
			break
		}
		var previous *Task
		for _, candidate := range s.Runs {
			if candidate.ID == current.ResumedFrom {
				previous = candidate
				break
			}
		}
		if previous == nil || previous.FileAppliedFrom != current.FileAppliedFrom || previous.WorkspaceID != child.WorkspaceID || previous.WorkspaceRev != child.WorkspaceRev {
			break
		}
		current = previous
	}
	return nil
}

func (a *App) followupScriptLocked(task *Task, command string) (*reviewedEntryScript, string) {
	if !task.AutoReview || a.workspaceMode() == "ssh" {
		return nil, command
	}
	m := followupPython.FindStringSubmatch(command)
	if m == nil {
		m = followupNode.FindStringSubmatch(command)
	}
	if m == nil || strings.HasPrefix(m[1], "/") || strings.HasPrefix(m[3], "/") || strings.HasPrefix(m[3], "-") || strings.Contains("/"+m[1]+"/"+m[3]+"/", "/../") {
		return nil, command
	}
	session := a.approvalSessionLocked(task)
	if session == nil {
		return nil, command
	}
	target := path.Join(m[1], m[3])
	withEvidence := func(evidence *reviewedEntryScript) (*reviewedEntryScript, string) {
		if evidence == nil {
			return nil, command
		}
		var cmd string
		if m[2] == "node" {
			evidence.Related = a.relatedNodeSourcesLocked(task, evidence)
			cmd = reviewedNodeCommand(m, evidence)
			if cmd == "" {
				return nil, command
			}
		} else {
			cmd = reviewedPythonCommand(m, evidence)
		}
		if m[1] != "" {
			cmd = "cd " + m[1] + " && " + cmd
		}
		return evidence, cmd
	}
	var parent *Task
	if task.FileAppliedFrom != "" {
		// Script evidence belongs to the immediate application, while the
		// original authorization may live several runs earlier in the chain.
		for _, run := range session.Runs {
			if run.ID != task.FileAppliedFrom || !run.Applied || run.WorkspaceID != task.WorkspaceID || run.AgentRoot != task.AgentRoot || run.WorktreeID != task.WorktreeID {
				continue
			}
			if run.WorkspaceRev != task.WorkspaceRev && (task.AgentRoot.ID == "" || task.AgentRoot.ContainerAbs == "") {
				continue
			}
			parent = run
			break
		}
	}
	if task.FileAppliedFrom == "" {
		// An explicit retry can use the most recent application in this session
		// as evidence, with fresh user authorization and a new review.
		for i := len(session.Runs) - 1; i >= 0; i-- {
			run := session.Runs[i]
			if run == task || !run.Applied || run.WorkspaceID != task.WorkspaceID || run.AgentRoot != task.AgentRoot || run.WorktreeID != task.WorktreeID {
				continue
			}
			// wsRevision is process-local. After a restart, require the full
			// stable root binding and verify the current file's exact bytes.
			if run.WorkspaceRev != task.WorkspaceRev && (task.AgentRoot.ID == "" || task.AgentRoot.ContainerAbs == "") {
				continue
			}
			for _, f := range run.Files {
				if f.Applied && f.Source == "" && f.Path == target {
					parent = run
					break
				}
			}
			if parent != nil {
				break
			}
		}
	}
	if parent == nil {
		return withEvidence(a.followupReadScriptLocked(task, target))
	}
	for _, f := range parent.Files {
		if !f.Applied || f.HistoryPending || f.Source != "" || f.Path != target || len(f.Content) > 32000 || !utf8.ValidString(f.Content) {
			continue
		}
		f.NoSymlinks = true
		b, err := a.readAppliedProposalLocked(task, f)
		// An older application is only a candidate for an independent Node
		// request. Never replace the exact entry of an automatic handoff.
		if err == nil && string(b) != f.Content && task.FileAppliedFrom == "" && m[2] == "node" {
			return withEvidence(a.followupReadScriptLocked(task, target))
		}
		if err != nil || string(b) != f.Content {
			return nil, command
		}
		evidence := &reviewedEntryScript{Path: target, SHA256: hash(b), Source: f.Content}
		// The child interpreter reads once and compiles those very bytes after
		// checking the digest. Editing the file after review cannot replace
		// the approved program. Other imports are explicitly outside this proof.
		return withEvidence(evidence)
	}
	return withEvidence(a.followupReadScriptLocked(task, target))
}

// followupReadScriptLocked reuses a server-recorded complete read, never source
// text supplied by the model. Current bytes must still match that read and the
// digest-pinned loader verifies them again at execution. Drift fails closed.
func (a *App) followupReadScriptLocked(task *Task, target string) *reviewedEntryScript {
	if task == nil || task.WorkspaceID == "" || task.WorkspaceID != a.wsID() || task.WorkspaceRev != a.wsRevision ||
		task.WorkspaceMode == "ssh" || a.workspaceMode() == "ssh" ||
		(task.AgentRoot.ID != "" && task.AgentRoot.ID != task.WorkspaceID) ||
		(task.AgentRoot.ContainerAbs != "" && task.AgentRoot.ContainerAbs != a.containerAbs) ||
		(task.AgentRoot.DisplayHost != "" && task.AgentRoot.DisplayHost != a.workspaceDisplay) ||
		(task.WorktreeID != "" && task.WorktreeID != a.currentWorktreeIDLocked()) {
		return nil
	}
	snapshot, ok := task.readSnapshots[target]
	if !ok || snapshot.BaseHash == "" {
		return nil
	}
	// HTML is a related page, never an entry script. A single page may use
	// the remaining dependency budget, including its embedded scripts.
	limit := 32000
	if path.Ext(target) == ".html" {
		limit = nodeRelatedHTMLBytes
	}
	b, err := a.readAppliedProposalLocked(task, Change{Path: target, BaseHash: snapshot.BaseHash, NoSymlinks: true})
	if err != nil || len(b) > limit || !utf8.Valid(b) || hash(b) != snapshot.BaseHash {
		return nil
	}
	return &reviewedEntryScript{Path: target, Source: string(b), SHA256: hash(b)}
}

// Only attach literal local references that were fully read in this run.
// The reviewer still has to assess dynamic imports and the actual side effects.
var nodeSourceReference = regexp.MustCompile(`(?:\brequire\s*\(\s*["'](\.{1,2}/[a-zA-Z0-9_./-]+)["']\s*\)|path\.join\(\s*__dirname\s*,\s*(?:["']\.\.["']\s*,\s*)?["']([a-zA-Z0-9_-]+\.(?:html|c?js))["']\s*\))`)

// Only follow explicit CommonJS filenames one hop beyond the entry's direct
// evidence. Dynamic names, package resolution and HTML stay with the reviewer.
var nodeLocalImport = regexp.MustCompile(`\brequire\s*\(\s*["'](\.{1,2}/[a-zA-Z0-9_./-]+\.c?js)["']\s*\)`)

func (a *App) relatedNodeSourcesLocked(task *Task, entry *reviewedEntryScript) []reviewedSource {
	const maxSources = 16
	var sources []reviewedSource
	seen := map[string]bool{entry.Path: true}
	jsLeft, htmlLeft := nodeRelatedJSBytes, nodeRelatedHTMLBytes
	add := func(parent, name string) {
		target := path.Join(path.Dir(parent), name)
		if seen[target] || safePath(target) != nil || path.Ext(target) == "" {
			return
		}
		seen[target] = true
		remaining := &jsLeft
		if path.Ext(target) == ".html" {
			remaining = &htmlLeft
		}
		source := a.followupReadScriptLocked(task, target)
		if source == nil || len(source.Source) > *remaining {
			return
		}
		sources = append(sources, reviewedSource{Path: target, SHA256: source.SHA256, Source: source.Source})
		*remaining -= len(source.Source)
	}
	for _, match := range nodeSourceReference.FindAllStringSubmatch(entry.Source, maxSources) {
		name := match[1]
		if name == "" {
			name = match[2]
			if strings.Contains(match[0], "..") {
				name = "../" + name
			}
		}
		add(entry.Path, name)
	}
	// A range captures the original length. Never traverse appended evidence.
	// Bound additional lookups even if all matches are absent or duplicated.
	lookups := maxSources
	for _, parent := range sources {
		if lookups == 0 || jsLeft == 0 || len(sources) == maxSources {
			break
		}
		if ext := path.Ext(parent.Path); ext != ".js" && ext != ".cjs" {
			continue
		}
		for _, match := range nodeLocalImport.FindAllStringSubmatch(parent.Source, lookups) {
			lookups--
			add(parent.Path, match[1])
			if len(sources) == maxSources {
				return sources
			}
		}
	}
	return sources
}

func reviewedNodeCommand(m []string, evidence *reviewedEntryScript) string {
	// Only hashes and paths, never user-provided source, enter the command line.
	checks := make(map[string]string, len(evidence.Related))
	for _, source := range evidence.Related {
		rel, err := filepath.Rel(path.Clean(m[1]), source.Path)
		if err != nil {
			return ""
		}
		checks[filepath.ToSlash(rel)] = source.SHA256
	}
	data, _ := json.Marshal(checks)
	return "node -e " + shellQuote(reviewedNodeLoader) + " " + evidence.SHA256 + " " + shellQuote(string(data)) + " " + m[3] + m[4]
}

func reviewedPythonCommand(m []string, evidence *reviewedEntryScript) string {
	evidence.IsolatedImports = strings.Contains(m[2], " -I")
	interpreter, importMode := m[2], "isolated"
	if !evidence.IsolatedImports {
		interpreter += " -I"
		importMode = "script"
	}
	return interpreter + " -c " + shellQuote(reviewedPythonLoader) + " " + evidence.SHA256 + " " + importMode + " " + m[3] + m[4]
}

// Compile the verified buffer as the CommonJS entry. Reopening the path via
// require(filename) would allow a different program to run after the check.
const reviewedNodeLoader = `const fs = require("node:fs");
const path = require("node:path");
const Module = require("node:module");
const [digest, checks] = process.argv.splice(1, 2);
const filename = process.argv[1] = path.resolve(process.argv[1]);
function readChecked(file, expected) {
    const fd = fs.openSync(file, fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW);
    const buf = Buffer.alloc(file.endsWith(".html") ? 64001 : 32001);
    let length = 0;
    try {
        while (length < buf.length) {
            const n = fs.readSync(fd, buf, length, buf.length - length, null);
            if (!n) break;
            length += n;
        }
    } finally {
        fs.closeSync(fd);
    }
    const source = buf.subarray(0, length);
    if (length === buf.length || require("node:crypto").createHash("sha256").update(source).digest("hex") !== expected) {
        throw new Error("reviewed script changed");
    }
    return source;
}
const source = readChecked(filename, digest);
for (const [name, expected] of Object.entries(JSON.parse(checks))) {
    readChecked(name, expected);
}
const main = new Module(filename, null);
main.id = ".";
main.filename = filename;
main.paths = Module._nodeModulePaths(path.dirname(filename));
process.mainModule = main;
Module._cache[filename] = main;
main._compile(source.toString("utf8"), filename);
main.loaded = true;`

// Isolated startup prevents workspace modules from shadowing the digest
// checker. Restore the requested import paths only after verifying the entry.
const reviewedPythonLoader = `import hashlib, os, sys
digest, import_mode, filename = sys.argv[1:4]
del sys.argv[:3]
with open(filename, 'rb') as script:
    source = script.read(32001)
if hashlib.sha256(source).hexdigest() != digest:
    sys.exit('reviewed script changed')
location = os.path.abspath(filename)
if import_mode == 'script':
    paths = [os.path.abspath(p) for p in os.environ.get('PYTHONPATH', '').split(os.pathsep) if p]
    sys.path[:0] = [os.path.dirname(location), *paths]
module = type(sys)('__main__')
module.__file__ = location
module.__cached__ = None
sys.modules['__main__'] = module
exec(compile(source, location, 'exec'), vars(module))`

func pinnedPythonCommand(command string, script *reviewedEntryScript, dir string) string {
	m := followupPython.FindStringSubmatch(command)
	archive := path.Join(dir, script.Runtime.SHA256+".zip")
	return "/usr/local/bin/python3 -I -S -B -c " + shellQuote(pinnedPythonLoader+"\n"+reviewedPythonLoader) + " " + shellQuote(archive) + " " + script.Runtime.SHA256 + " " + script.SHA256 + " isolated " + m[3] + m[4]
}

// Never process .pth files or import from the script's directory. The archive
// pinned by the review is copied into a private Linux memfd before zipimport.
const pinnedPythonLoader = `import hashlib, os, sys
archive_path, archive_hash = sys.argv[1:3]
del sys.argv[1:3]
with open(archive_path, 'rb') as archive:
    data = archive.read(32 * 1024 * 1024 + 1)
if len(data) > 32 * 1024 * 1024 or hashlib.sha256(data).hexdigest() != archive_hash:
    sys.exit('reviewed Python runtime changed')
archive_fd = os.memfd_create('aide-reviewed-python')
with os.fdopen(os.dup(archive_fd), 'wb') as frozen:
    frozen.write(data)
del data
sys.path.append('/proc/self/fd/' + str(archive_fd))`
