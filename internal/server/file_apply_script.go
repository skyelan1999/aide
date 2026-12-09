package server

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Restrict source evidence to a single ordinary Python invocation. Shell
// expansions, pipelines, other interpreter flags and arbitrary env assignments use
// the existing review path with no source attestation.
var followupPython = regexp.MustCompile(`^(?:cd ([A-Za-z0-9_./-]+) && )?((?:PYTHONPATH=[A-Za-z0-9_./-]+ )?python3?(?: -I)?(?: -B)?) ([A-Za-z0-9_./-]+\.py)((?: [A-Za-z0-9_./=-]+)*)$`)

type reviewedPythonContextKey struct{}

type reviewedPythonScript struct {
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

func (a *App) followupScriptLocked(task *Task, command string) (*reviewedPythonScript, string) {
	if !task.AutoReview || a.workspaceMode() == "ssh" {
		return nil, command
	}
	m := followupPython.FindStringSubmatch(command)
	if m == nil || strings.HasPrefix(m[1], "/") || strings.HasPrefix(m[3], "/") || strings.HasPrefix(m[3], "-") || strings.Contains("/"+m[1]+"/"+m[3]+"/", "/../") {
		return nil, command
	}
	session := a.approvalSessionLocked(task)
	if session == nil {
		return nil, command
	}
	target := path.Join(m[1], m[3])
	withEvidence := func(evidence *reviewedPythonScript) (*reviewedPythonScript, string) {
		if evidence == nil {
			return nil, command
		}
		isolated := strings.Contains(m[2], " -I")
		evidence.IsolatedImports = isolated
		interpreter, importMode := m[2], "isolated"
		if !isolated {
			interpreter += " -I"
			importMode = "script"
		}
		cmd := interpreter + " -c " + shellQuote(reviewedPythonLoader) + " " + evidence.SHA256 + " " + importMode + " " + m[3] + m[4]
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
		if err != nil || string(b) != f.Content {
			return nil, command
		}
		isolated := strings.Contains(m[2], " -I")
		evidence := &reviewedPythonScript{Path: target, SHA256: hash(b), Source: f.Content, IsolatedImports: isolated}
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
func (a *App) followupReadScriptLocked(task *Task, target string) *reviewedPythonScript {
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
	b, err := a.readAppliedProposalLocked(task, Change{Path: target, BaseHash: snapshot.BaseHash, NoSymlinks: true})
	if err != nil || len(b) > 32000 || !utf8.Valid(b) || hash(b) != snapshot.BaseHash {
		return nil
	}
	return &reviewedPythonScript{Path: target, Source: string(b), SHA256: hash(b)}
}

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

func pinnedPythonCommand(command string, script *reviewedPythonScript, dir string) string {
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
