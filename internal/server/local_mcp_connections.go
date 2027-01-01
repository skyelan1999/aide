package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Persistent credentials contain a hash, never the bearer itself. Scope
// changes require a new credential and an explicit owner confirmation.
type localMCPPersistent struct {
	ID           string                    `json:"id"`
	Name         string                    `json:"name"`
	Software     string                    `json:"software"`
	Tags         []string                  `json:"tags,omitempty"`
	Created      time.Time                 `json:"created"`
	TokenHash    string                    `json:"tokenHash"`
	Mode         string                    `json:"mode"`
	Tools        []string                  `json:"tools"`
	Workspace    string                    `json:"workspace"`
	ReadFiles    []string                  `json:"readFiles,omitempty"`
	ReadDirs     []string                  `json:"readDirs,omitempty"`
	PPDigest     string                    `json:"ppDigest,omitempty"`
	PPReferences []localMCPStoredReference `json:"ppReferences,omitempty"`
}

type localMCPStoredReference struct {
	ID, Path, Origin, Identity string
	Writable                   bool
}

type localMCPClientSession struct {
	Name, Version     string
	Created, LastSeen time.Time
}

// The owner label and clientInfo fields must never persist a pasted bearer.
var localMCPSecretLabel = regexp.MustCompile("(?i)[0-9a-f]{64}|bearer[[:space:]]+")

func localMCPLabel(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) > limit*utf8.UTFMax || !utf8.ValidString(s) || len([]rune(s)) > limit || localMCPSecretLabel.MatchString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ""
	}
	return s
}

func localMCPLabels(name, software string, tags []string, permanent bool) (string, string, []string, bool) {
	name, software = localMCPLabel(name, 80), localMCPLabel(software, 80)
	if permanent && (name == "" || software == "") || len(tags) > 8 {
		return "", "", nil, false
	}
	if name == "" {
		name = "临时连接"
	}
	if software == "" {
		software = "未标记客户端"
	}
	out, seen := []string{}, map[string]bool{}
	for _, tag := range tags {
		tag = localMCPLabel(tag, 32)
		if tag == "" || seen[tag] {
			return "", "", nil, false
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return name, software, out, true
}

func (a *App) localMCPConnectionsPath() string {
	return filepath.Join(ConfigDir(a.dataPath), "local-mcp-connections.json")
}

// Caller holds localMCP.mu.
func (a *App) saveLocalMCPConnections() error {
	rows := make([]localMCPPersistent, 0, len(a.localMCP.permanent))
	for _, row := range a.localMCP.permanent {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return atomicJSON(a.localMCPConnectionsPath(), rows)
}

// Caller holds a.mu. Source origin IDs include a process-local seed and
// workspace epoch, so persist a hash of the stable source configuration instead.
func (a *App) localMCPStoredPP(pp *mcpPPBound) (string, []localMCPStoredReference) {
	if pp == nil {
		return "", nil
	}
	origins := map[string]string{}
	for _, ar := range a.pluginSourceAreasLocked() {
		if ar.kind != "pp365" {
			continue
		}
		credentials := a.sourceCredentialEntryLocked(ar.source)
		b, _ := json.Marshal([]any{a.wsID(), ar.root, ar.source, ar.kind, ar.location, ar.enabled, ar.src, credentials})
		origins[pluginSourceID(ar)] = hash(b)
	}
	refs := make([]localMCPStoredReference, 0, len(pp.refs))
	for _, state := range pp.refs {
		r := state.ref
		refs = append(refs, localMCPStoredReference{r.ID, r.Path, origins[r.ID], r.identity, r.Writable})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].ID < refs[j].ID })
	return pp.digest, refs
}

// Caller holds localMCP.mu. A revoked grant is cancelled before it is removed.
func (a *App) localMCPActiveLocked(g *localMCPGrant) bool {
	return g != nil && a.localMCP.enabled && g.ctx.Err() == nil &&
		(g.permanent && a.localMCP.connections[g.id] == g || !g.permanent && a.localMCP.grant == g)
}

func (a *App) cancelLocalMCPConnectionsLocked() {
	if a.localMCP.grant != nil {
		a.localMCP.grant.cancel()
		a.localMCP.grant = nil
	}
	for id, g := range a.localMCP.connections {
		g.cancel()
		delete(a.localMCP.connections, id)
	}
}

// Restore only the scope explicitly granted by the owner. A different
// workspace, PP credential, package or permission requires reauthorization.
func (a *App) restoreLocalMCPConnectionLocked(p localMCPPersistent) *localMCPGrant {
	if p.Mode == localMCPReadWrite && a.localMCP.accessMode() != localMCPReadWrite {
		return nil
	}
	if g := a.localMCP.connections[p.ID]; g != nil {
		a.mu.Lock()
		current := g.workspaceID == a.wsID() && g.workspaceRev == a.wsRevision
		a.mu.Unlock()
		if current && g.ctx.Err() == nil {
			return g
		}
		g.cancel()
		delete(a.localMCP.connections, p.ID)
	}
	selected := map[string]bool{}
	for _, name := range p.Tools {
		if selected[name] || !a.localMCPToolAvailable(name, p.Mode) {
			return nil
		}
		selected[name] = true
	}
	if len(selected) == 0 {
		return nil
	}
	ids := make([]string, 0, len(p.PPReferences))
	for _, ref := range p.PPReferences {
		ids = append(ids, ref.ID)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.Workspace != a.wsID() {
		return nil
	}
	var files, dirs map[string]bool
	var err error
	if selected[localMCPReadTool] {
		files, dirs, err = a.localMCPReadScopeLocked(p.ReadFiles, p.ReadDirs)
		if err != nil {
			return nil
		}
	}
	pp, err := a.bindMCPPPGrantLocked(selected, ids, true, p.Workspace, p.Mode)
	if err != nil {
		return nil
	}
	digest, refs := a.localMCPStoredPP(pp)
	if digest != p.PPDigest || len(refs) != len(p.PPReferences) {
		return nil
	}
	for i := range refs {
		if refs[i] != p.PPReferences[i] {
			return nil
		}
	}
	raw, err := hex.DecodeString(p.TokenHash)
	if err != nil || len(raw) != sha256.Size {
		return nil
	}
	ctx, cancel := context.WithCancel(a.bgCtx)
	g := &localMCPGrant{id: p.ID, name: p.Name, software: p.Software, tags: p.Tags, permanent: true,
		ctx: ctx, cancel: cancel, tools: selected, mode: p.Mode, workspaceID: p.Workspace,
		workspaceRev: a.wsRevision, active: make(chan struct{}, 4), readFiles: files, readDirs: dirs, pp: pp,
		sessions: map[string]localMCPClientSession{}, budgetAt: time.Now()}
	copy(g.hash[:], raw)
	if a.localMCP.connections == nil {
		a.localMCP.connections = map[string]*localMCPGrant{}
	}
	a.localMCP.connections[p.ID] = g
	return g
}

// Caller holds localMCP.mu. Constant-time comparison never accepts the hash
// itself as a bearer, and restored grants retain the same permission checks.
func (a *App) localMCPAuthenticateLocked(bearer string) *localMCPGrant {
	if len(bearer) != 64 || !a.localMCP.enabled {
		return nil
	}
	digest := sha256.Sum256([]byte(bearer))
	if g := a.localMCP.grant; g != nil && subtle.ConstantTimeCompare(digest[:], g.hash[:]) == 1 && a.localMCPActiveLocked(g) {
		return g
	}
	for _, p := range a.localMCP.permanent {
		raw, err := hex.DecodeString(p.TokenHash)
		if err == nil && subtle.ConstantTimeCompare(digest[:], raw) == 1 {
			return a.restoreLocalMCPConnectionLocked(p)
		}
	}
	return nil
}

// Identify a known credential whose scope can no longer be restored, without
// recording its bearer or hash in the audit trail.
func (a *App) localMCPRejectedScopeLocked(bearer string, r *http.Request) localMCPAuditEvent {
	row := localMCPAuditEvent{Action: "authenticate", RequestID: newID(), Peer: localMCPPeerAddress(r), Outcome: "rejected"}
	if len(bearer) != 64 {
		return row
	}
	digest := sha256.Sum256([]byte(bearer))
	for _, p := range a.localMCP.permanent {
		raw, err := hex.DecodeString(p.TokenHash)
		if err == nil && subtle.ConstantTimeCompare(digest[:], raw) == 1 {
			row.ConnectionID, row.Name, row.Software, row.Tags = p.ID, p.Name, p.Software, p.Tags
			row.Mode, row.Operation, row.RequestID, row.Lifetime = p.Mode, "scope_unavailable", newID(), "permanent"
			break
		}
	}
	return row
}

func localMCPPeerAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return localMCPLabel(r.RemoteAddr, 100)
	}
	return localMCPLabel(host, 100)
}

func (g *localMCPGrant) lifetime() string {
	if g.permanent {
		return "permanent"
	}
	return "temporary"
}

func (g *localMCPGrant) auditEvent(r *http.Request, action, session string) localMCPAuditEvent {
	row := localMCPAuditEvent{Action: action, Lifetime: g.lifetime(), ConnectionID: g.id, Name: g.name, Software: g.software,
		Tags: g.tags, Mode: g.mode, Peer: localMCPPeerAddress(r), SessionID: session, RequestID: newID()}
	if s, ok := g.sessions[session]; ok {
		row.ClientName, row.ClientVersion = s.Name, s.Version
	}
	return row
}

func (g *localMCPGrant) startSession(name, version string) string {
	if g.sessions == nil {
		g.sessions = map[string]localMCPClientSession{}
	}
	now := time.Now()
	for id, session := range g.sessions {
		if now.Sub(session.LastSeen) > 24*time.Hour {
			delete(g.sessions, id)
		}
	}
	if len(g.sessions) >= 64 {
		var oldest string
		var at time.Time
		for id, session := range g.sessions {
			if oldest == "" || session.LastSeen.Before(at) {
				oldest, at = id, session.LastSeen
			}
		}
		delete(g.sessions, oldest)
	}
	id := newID()
	g.sessions[id] = localMCPClientSession{localMCPLabel(name, 80), localMCPLabel(version, 80), now, now}
	return id
}

var errLocalMCPConnection = errors.New("连接不存在或授权范围已变化")

func localMCPAuditOperation(operation, query string) string {
	for _, value := range []string{operation, query} {
		switch value {
		case "update", "baseline", "delivery", "workflow", "design", "version", "mergeDesign", "procurement", "inventory",
			"freeze", "organization", "overtime", "designAsset", "designAssetUpload", "capabilities", "field",
			"calculate", "validate", "export", "compare", "inspect", "schedule", "relation", "stock", "attachmentChunk":
			return value
		}
	}
	return ""
}

func localMCPAuditMethod(method string) string {
	switch method {
	case "initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list", "tools/call":
		return method
	default:
		return "unknown_method"
	}
}
