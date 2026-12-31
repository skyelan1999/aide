package server

import (
	"errors"
	"regexp"
	"time"
)

// The first write capability is a reviewed, host-owned proposal only.
// The generated prefix prevents device filenames and special project paths.
var localMCPNoteName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}\.(md|txt)$`)

// Caller holds the MCP settings lock.
func (s *localMCPSetting) accessMode() string {
	if s.mode == localMCPReadWrite {
		return localMCPReadWrite
	}
	return localMCPReadOnly
}

// Caller holds a.mu.
func (a *App) localMCPNoteAvailableLocked() bool {
	return a.workspaceMode() == "local" && a.workspace != nil &&
		sandboxMode(a.settings.SandboxMode) != "read-only" &&
		!toolDeniedIn(a.settings.DisabledTools, localMCPNoteTool) &&
		!toolDeniedIn(a.settings.DisabledTools, "write_file") &&
		a.nativeEditorWriteErrorLocked() == nil
}

func (a *App) localMCPToolAvailable(name, mode string) bool {
	if t := mcpPPDefinition(name); t != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.mcpPPInstalledLocked() != "" && a.mcpPPAllowedLocked(t, mode)
	}
	if name == localMCPReadTool || name == localMCPDraftTool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.localMCPProjectAvailableLocked(name, mode)
	}
	if name != localMCPNoteTool {
		return a.localMCPClock(name) != nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return mode == localMCPReadWrite && a.localMCPNoteAvailableLocked()
}

func (a *App) localMCPReplyAllowedLocked(g *localMCPGrant, name string) bool {
	if t := mcpPPDefinition(name); t != nil {
		return a.mcpPPCurrentLocked(g, t)
	}
	return a.localMCPProjectAvailableLocked(name, g.mode)
}

func (a *App) localMCPGrantToolAvailable(g *localMCPGrant, name string) bool {
	if t := mcpPPDefinition(name); t != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.mcpPPCurrentLocked(g, t)
	}
	if name == localMCPReadTool || name == localMCPDraftTool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return g.workspaceID == a.wsID() && g.workspaceRev == a.wsRevision && a.localMCPProjectAvailableLocked(name, g.mode)
	}
	if name != localMCPNoteTool {
		return a.localMCPClock(name) != nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return g.mode == localMCPReadWrite && g.workspaceID == a.wsID() &&
		g.workspaceRev == a.wsRevision && a.localMCPNoteAvailableLocked()
}

func (a *App) localMCPProposeNote(g *localMCPGrant, args map[string]string, lockGen int64) (map[string]string, error) {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	a.localMCP.mu.Lock()
	defer a.localMCP.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	ls := a.loadLockStateLocked()
	if !a.localMCPActiveLocked(g) || g.ctx.Err() != nil || ls.Locked || ls.Gen != lockGen ||
		g.mode != localMCPReadWrite || !g.tools[localMCPNoteTool] ||
		g.workspaceID != a.wsID() || g.workspaceRev != a.wsRevision ||
		!a.localMCPNoteAvailableLocked() || g.notes >= 3 || !localMCPArgsOK(localMCPNoteTool, args) {
		return nil, errors.New("note proposal not authorized")
	}
	target := "mcp-notes/note-" + args["name"]
	if exists, err := boundPathExists(a.workspace, target); err != nil || exists {
		return nil, errors.New("note already exists or its path is unavailable")
	}
	// This pathway creates the same manual approval object as the workbench,
	// but never invokes a plugin handler, an agent run or automatic review.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	task := &Task{ID: newID(), Created: now, Prompt: "Local MCP note proposal: " + target,
		Status: "awaiting_approval", WorkspaceID: g.workspaceID, WorkspaceRev: g.workspaceRev,
		WorkspaceMode: "local", AgentRoot: a.snapshotAgentRootLocked(),
		Files: []Change{{Path: target, Content: args["content"], NoSymlinks: true}},
		Steps: []Step{{Name: "Local MCP", Status: "done", Content: "Manual review required. No workspace file has been written."}}}
	s := &Session{ID: newID(), Title: "Local MCP note proposal", Created: now, Updated: now, Runs: []*Task{task}}
	a.assignSessionNumber(s)
	a.sessions[s.ID] = s
	if err := a.save(s); err != nil {
		delete(a.sessions, s.ID)
		return nil, err
	}
	g.notes++
	a.broadcastSessionsChanged(s.ID)
	return map[string]string{"status": "proposal_pending", "path": target, "sessionId": s.ID, "proposalId": task.ID}, nil
}
