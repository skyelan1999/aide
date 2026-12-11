package server

import "os"

// workspaceFSContract is the first, deliberately narrow cut of the workspace
// surface described in proposals/p0-1-interface-inventory.md (§5A). It exists
// only to freeze the method set and signatures before any implementation moves:
// the compile-time assertion below fails if a method is renamed or its shape
// changes, so the later adapter cannot silently drift.
//
// Deliberately excluded (still App-owned): wsID/wsRevision identity, workspace
// configuration writes, containerAbs, root retirement/startup helpers, and the
// WriteRaw policy decision. WriteRaw stays here because callers already exist,
// but agent tool paths must never be routed through it: it bypasses the
// proposal/approval gate.
//
// The interface uses the current unexported method names on purpose. It is a
// contract for this package today, not yet an exported cross-package API; the
// exported adapter and value types come with the migration step.
type workspaceFSContract interface {
	root(which string) (*os.Root, error)
	workspaceMode() string
	readWorkspaceText(p string) ([]byte, error)
	writeWorkspaceText(p string, b []byte) error
	writeWorkspaceTextRaw(p string, b []byte) error
	workspaceStatExists(p string) bool
	listWorkspaceDir(p string) ([]map[string]any, error)
	workspaceRemotePath(p string) string
	workspaceRemoteSourcePath(base, p string) string
	workspaceRemoteCachePath() string
}

var _ workspaceFSContract = (*App)(nil)
