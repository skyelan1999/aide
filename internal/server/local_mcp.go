package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const localMCPPath = "/mcp"
const localMCPAdminPath = "/api/local-mcp"
const localMCPAuditPath = "/api/local-mcp/audit"
const localMCPAuditExportPath = "/api/local-mcp/audit/export"
const localMCPVersion = "2025-11-25"
const localMCPTTL = 30 * time.Minute
const localMCPReadOnly = "read-only"
const localMCPReadWrite = "read-write"
const localMCPNoteTool = "aide_propose_workspace_note"

// Only independently reviewed source is executed. The current release's entry
// is standalone; other plugin code, settings, hooks and imports are not loaded.
const localMCPClockDigest = "b3db579744968c0544841803f7c3b3cdf3e6430371f8485428f14012658908b6"

type localMCPSetting struct {
	mu                    sync.Mutex
	enabled               bool
	mode                  string
	grant                 *localMCPGrant
	permanent             map[string]localMCPPersistent
	connections           map[string]*localMCPGrant
	connectionsLoadFailed bool
	audit                 []localMCPAuditEvent
	auditSaveFailed       bool
}
type localMCPGrant struct {
	id, name, software string
	tags               []string
	permanent          bool
	sessions           map[string]localMCPClientSession
	budgetAt           time.Time
	hash               [32]byte
	expiry             time.Time
	tools              map[string]bool
	ctx                context.Context
	cancel             context.CancelFunc
	active             chan struct{}
	mode               string
	workspaceID        string
	workspaceRev       uint64
	pp                 *mcpPPBound
	ppProposals        int
	notes              int
	drafts             int
	reads              int
	readBytes          int64
	readFiles          map[string]bool
	readDirs           map[string]bool
}
type localMCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations map[string]bool `json:"annotations"`
}

func localMCPTools() []localMCPTool {
	tool := func(name, description string, props map[string]any) localMCPTool {
		return localMCPTool{name, description, map[string]any{"type": "object", "properties": props, "additionalProperties": false},
			map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}}
	}
	zone := map[string]any{"type": "string", "maxLength": 80, "description": "IANA time zone, such as Asia/Shanghai."}
	tools := []localMCPTool{
		tool("get_current_datetime", "Current date/time from the verified Aide Current Time plugin (local host clock).", map[string]any{"timeZone": zone}),
		tool("get_week_number", "Calculate an ISO-8601 week using the verified Aide Current Time plugin.", map[string]any{"timeZone": zone, "date": map[string]any{"type": "string", "format": "date", "maxLength": 10}}),
		{Name: localMCPReadTool, Description: "Read metadata, a bounded SHA-256, or a 16 KiB UTF-8 window from a file explicitly allowed in this local workspace token. Mode list returns a bounded directory listing inside an authorized directory. Never reads reference sources.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"path":   map[string]any{"type": "string", "maxLength": 1024},
				"mode":   map[string]any{"type": "string", "enum": []string{"metadata", "sha256", "text", "list"}},
				"offset": map[string]any{"type": "string", "pattern": "^[0-9]+$", "maxLength": 19, "description": "Decimal byte offset for text or entry offset for list; pass nextOffset as a string."},
			}, "required": []string{"path"}, "additionalProperties": false},
			Annotations: map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}},
		{Name: localMCPDraftTool, Description: "Create a new, unsent task draft for manual review in the current local Aide workspace. Does not launch a model, tool, shell or schedule.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"title": map[string]any{"type": "string", "maxLength": 160}, "prompt": map[string]any{"type": "string", "maxLength": 8000},
			}, "required": []string{"prompt"}, "additionalProperties": false},
			Annotations: map[string]bool{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false}},
		{Name: localMCPNoteTool, Description: "Submit a new plain-text note in mcp-notes/ for manual Aide review. Does not write the note, replace files, or run commands.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"name": map[string]any{"type": "string", "maxLength": 68}, "content": map[string]any{"type": "string", "maxLength": 4096},
			}, "required": []string{"name", "content"}, "additionalProperties": false},
			Annotations: map[string]bool{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false}},
	}
	for _, t := range mcpPPTools {
		tools = append(tools, t.schema())
	}
	return tools
}

func localMCPLocalRequest(r *http.Request, requireOrigin bool) bool {
	if !isLoopbackHost(r.Host) || lanAuthorized(r) {
		return false
	}
	for _, key := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
		if len(r.Header.Values(key)) != 0 {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return !requireOrigin
	}
	if len(origins) != 1 {
		return false
	}
	o, e := url.Parse(origins[0])
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return e == nil && o.Scheme == scheme && o.Host == r.Host && o.User == nil && o.Path == "" && o.RawQuery == "" && o.Fragment == "" && !o.ForceQuery
}

func localMCPPeer(r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(peer)
	return err == nil && ip != nil && ip.IsLoopback() && localMCPLocalRequest(r, false)
}

func localMCPBearer(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t\r\n") {
		return ""
	}
	return token
}
func localMCPDecode(w http.ResponseWriter, r *http.Request, dst any) error {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || r.URL.RawQuery != "" {
		return errors.New("expected application/json and no query string")
	}
	limit := int64(16 << 10)
	if r.URL.Path == localMCPPath {
		limit = 256 << 10
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err = d.Decode(dst); err != nil {
		return err
	}
	if err = d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("expected a single JSON object")
	}
	return nil
}

func (a *App) localMCPClock(name string) []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if (name != "get_current_datetime" && name != "get_week_number") || toolDeniedIn(a.settings.DisabledTools, name) {
		return nil
	}
	var enabled bool
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == "current-time" && p.Enabled && !p.Daemon && p.Main == "index.js" {
			enabled = true
			break
		}
	}
	if !enabled {
		return nil
	}
	// Require that the installed, enabled plugin actually advertises this tool
	// as executable. Never borrow a tool registered by another plugin.
	found := false
	for _, item := range a.pluginToolSchemasForOwner("current-time") {
		m, _ := item.(map[string]any)
		f, _ := m["function"].(map[string]any)
		if f["name"] == name {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	root, err := os.OpenRoot(a.pluginsPath)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := root.Open("current-time/index.js")
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<10 {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, 16<<10))
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != localMCPClockDigest {
		return nil
	}
	return b
}

func (a *App) localMCPAdmin(w http.ResponseWriter, r *http.Request) {
	secret := localMCPBearer(r)
	// Docker's loopback-published WebView may arrive from a bridge peer. Owner
	// authentication and exact origin are enforced here; the data plane always
	// requires a real loopback peer and this exception never reaches it.
	if !localMCPLocalRequest(r, r.Method != http.MethodGet) || r.URL.RawQuery != "" {
		fail(w, http.StatusForbidden, errors.New("MCP management requires the same-origin local Aide owner"))
		return
	}
	if secret == "" || subtle.ConstantTimeCompare([]byte(secret), []byte(a.token)) != 1 {
		fail(w, http.StatusUnauthorized, errors.New("Aide owner token required"))
		return
	}
	if a.readLockState().Locked {
		fail(w, http.StatusLocked, errors.New("Unlock Aide before managing MCP"))
		return
	}
	if r.URL.Path == localMCPAuditPath || r.URL.Path == localMCPAuditExportPath {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.localMCP.mu.Lock()
		if r.URL.Path == localMCPAuditExportPath {
			defer a.localMCP.mu.Unlock()
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Header().Set("Content-Disposition", `attachment; filename="aide-mcp-audit.jsonl"`)
			for i := localMCPAuditArchives; i >= 0; i-- {
				path := a.localMCPAuditPath()
				if i > 0 {
					path = fmt.Sprintf("%s.%d", path, i)
				}
				if f, err := os.Open(path); err == nil {
					_, _ = io.Copy(w, f)
					f.Close()
				}
			}
			return
		}
		rows := append([]localMCPAuditEvent{}, a.localMCP.audit...)
		failed := a.localMCP.auditSaveFailed
		a.localMCP.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		jsonOut(w, http.StatusOK, map[string]any{"events": rows, "saveFailed": failed})
		return
	}
	switch r.Method {
	case http.MethodGet:
		a.localMCP.mu.Lock()
		enabled := a.localMCP.enabled
		mode := a.localMCP.accessMode()
		var expiresAt *time.Time
		authorized := []string{}
		if g := a.localMCP.grant; g != nil && g.ctx.Err() == nil && time.Now().Before(g.expiry) {
			expiresAt = &g.expiry
			for _, tool := range localMCPTools() {
				if g.tools[tool.Name] {
					authorized = append(authorized, tool.Name)
				}
			}
		}
		connections := []map[string]any{}
		for _, p := range a.localMCP.permanent {
			connections = append(connections, map[string]any{"id": p.ID, "name": p.Name, "software": p.Software,
				"tags": p.Tags, "created": p.Created, "mode": p.Mode, "tools": p.Tools, "workspace": p.Workspace})
		}
		loadFailed := a.localMCP.connectionsLoadFailed
		a.localMCP.mu.Unlock()
		available := []string{}
		for _, tool := range localMCPTools() {
			if a.localMCPToolAvailable(tool.Name, mode) {
				available = append(available, tool.Name)
			}
		}
		a.mu.Lock()
		var refs []mcpPPReference
		if a.mcpPPInstalledLocked() != "" {
			refs = a.mcpPPReferencesLocked()
		}
		a.mu.Unlock()
		jsonOut(w, http.StatusOK, map[string]any{"ppReferences": refs, "enabled": enabled, "mode": mode, "expiresAt": expiresAt, "availableTools": available, "authorizedTools": authorized, "path": localMCPPath, "connections": connections, "connectionsLoadFailed": loadFailed})
	case http.MethodPost:
		var in struct {
			Action       string   `json:"action"`
			Consent      bool     `json:"consent"`
			Mode         string   `json:"mode"`
			Tools        []string `json:"tools"`
			PPReferences []string `json:"ppReferences"`
			ReadFiles    []string `json:"readFiles"`
			ReadDirs     []string `json:"readDirs"`
			WorkspaceID  string   `json:"workspaceId"`
			ConnectionID string   `json:"connectionId"`
			Name         string   `json:"name"`
			Software     string   `json:"software"`
			Tags         []string `json:"tags"`
			Permanent    bool     `json:"permanent"`
		}
		if localMCPDecode(w, r, &in) != nil {
			fail(w, http.StatusBadRequest, errors.New("Invalid MCP settings request"))
			return
		}
		a.localMCP.mu.Lock()
		defer a.localMCP.mu.Unlock()
		revoke := a.cancelLocalMCPConnectionsLocked
		save := func(enabled bool, mode string) bool {
			if err := a.saveLocalMCPSettings(enabled, mode); err != nil {
				fail(w, http.StatusInternalServerError, errors.New("Could not save local MCP settings to disk"))
				return false
			}
			return true
		}
		switch in.Action {
		case "enable":
			if !in.Consent {
				fail(w, http.StatusBadRequest, errors.New("Explicit MCP enable confirmation required"))
				return
			}
			if !save(true, a.localMCP.accessMode()) {
				return
			}
			a.localMCP.enabled = true
		case "set_mode":
			if !a.localMCP.enabled || (in.Mode != localMCPReadOnly && in.Mode != localMCPReadWrite) ||
				(in.Mode == localMCPReadWrite && !in.Consent) {
				fail(w, http.StatusBadRequest, errors.New("Enable MCP and explicitly confirm read-write access"))
				return
			}
			if in.Mode != a.localMCP.accessMode() {
				if !save(true, in.Mode) {
					return
				}
				revoke()
				a.localMCP.mode = in.Mode
			}
		case "disable":
			a.localMCP.enabled = false
			a.localMCP.mode = localMCPReadOnly
			revoke()
			if !save(false, localMCPReadOnly) {
				a.addLocalMCPAudit(localMCPAuditEvent{Action: "disable", Outcome: "not_saved"})
				return
			}
		case "revoke":
			if g := a.localMCP.grant; g != nil {
				event := g.auditEvent(r, "revoke", "")
				event.Outcome = "ok"
				a.addLocalMCPAudit(event)
				g.cancel()
				a.localMCP.grant = nil
			}
			jsonOut(w, http.StatusOK, map[string]any{"enabled": a.localMCP.enabled})
			return
		case "revoke_connection", "update_connection":
			p, ok := a.localMCP.permanent[in.ConnectionID]
			if !ok || a.localMCP.connectionsLoadFailed {
				fail(w, http.StatusBadRequest, errLocalMCPConnection)
				return
			}
			old := p
			if in.Action == "update_connection" {
				var valid bool
				p.Name, p.Software, p.Tags, valid = localMCPLabels(in.Name, in.Software, in.Tags, true)
				if !valid {
					fail(w, http.StatusBadRequest, errors.New("请输入有效的连接名称、软件名称和标签"))
					return
				}
				a.localMCP.permanent[p.ID] = p
			} else {
				delete(a.localMCP.permanent, p.ID)
			}
			if err := a.saveLocalMCPConnections(); err != nil {
				a.localMCP.permanent[old.ID] = old
				fail(w, http.StatusInternalServerError, errors.New("无法保存连接配置"))
				return
			}
			if g := a.localMCP.connections[p.ID]; g != nil {
				if in.Action == "revoke_connection" {
					g.cancel()
					delete(a.localMCP.connections, p.ID)
				} else {
					g.name, g.software, g.tags = p.Name, p.Software, p.Tags
				}
			}
			event := localMCPAuditEvent{Action: in.Action, Lifetime: "permanent", ConnectionID: p.ID, Name: p.Name, Software: p.Software, Tags: p.Tags, Mode: p.Mode, Outcome: "ok"}
			if in.Action == "update_connection" {
				event.PreviousName, event.PreviousSoftware, event.PreviousTags = old.Name, old.Software, old.Tags
			}
			a.addLocalMCPAudit(event)
			jsonOut(w, http.StatusOK, map[string]any{"enabled": true})
			return
		case "token":
			if !a.localMCP.enabled || len(in.Tools) < 1 || len(in.Tools) > len(localMCPTools()) {
				fail(w, http.StatusBadRequest, errors.New("Enable MCP and select at least one available tool"))
				return
			}
			mode := a.localMCP.accessMode()
			name, software, tags, valid := localMCPLabels(in.Name, in.Software, in.Tags, in.Permanent)
			if !valid || in.Permanent && (!in.Consent || a.localMCP.connectionsLoadFailed || len(a.localMCP.permanent) >= 64) {
				fail(w, http.StatusBadRequest, errors.New("永久连接需要名称、软件、明确确认，且最多 64 个"))
				return
			}
			selected := map[string]bool{}
			for _, name := range in.Tools {
				if !a.localMCPToolAvailable(name, mode) || selected[name] {
					fail(w, http.StatusBadRequest, errors.New("Selected MCP tool is unavailable"))
					return
				}
				selected[name] = true
			}
			var key [32]byte
			if _, err := rand.Read(key[:]); err != nil {
				fail(w, http.StatusInternalServerError, errors.New("Could not generate MCP token"))
				return
			}
			bearer := hex.EncodeToString(key[:])
			expires := time.Now().Add(localMCPTTL)
			var ctx context.Context
			var cancel context.CancelFunc
			if in.Permanent {
				ctx, cancel = context.WithCancel(a.bgCtx)
			} else {
				ctx, cancel = context.WithDeadline(a.bgCtx, expires)
			}
			a.mu.Lock()
			workspaceID, workspaceRev := a.wsID(), a.wsRevision
			var files, dirs map[string]bool
			var scopeErr error
			if selected[localMCPReadTool] {
				if !a.localMCPProjectAvailableLocked(localMCPReadTool, mode) ||
					(len(in.ReadDirs) > 0 && (!in.Consent || in.WorkspaceID == "" || in.WorkspaceID != workspaceID)) ||
					(in.WorkspaceID != "" && in.WorkspaceID != workspaceID) {
					scopeErr = localMCPProjectDenied
				} else {
					files, dirs, scopeErr = a.localMCPReadScopeLocked(in.ReadFiles, in.ReadDirs)
				}
			} else if len(in.ReadFiles) != 0 || len(in.ReadDirs) != 0 {
				scopeErr = localMCPProjectDenied
			}
			pp, ppErr := a.bindMCPPPGrantLocked(selected, in.PPReferences, in.Consent, in.WorkspaceID, mode)
			var ppDigest string
			var storedRefs []localMCPStoredReference
			if in.Permanent && ppErr == nil {
				ppDigest, storedRefs = a.localMCPStoredPP(pp)
			}
			a.mu.Unlock()
			if ppErr != nil {
				cancel()
				fail(w, http.StatusBadRequest, errors.New("请选择当前工作区内允许 AI 访问的 pp365 引用，并确认权限"))
				return
			}
			if scopeErr != nil {
				cancel()
				fail(w, http.StatusBadRequest, errors.New("Select 1–8 ordinary local workspace files or directories for MCP reads"))
				return
			}
			g := &localMCPGrant{id: newID(), name: name, software: software, tags: tags, permanent: in.Permanent,
				hash: sha256.Sum256([]byte(bearer)), expiry: expires, tools: selected, ctx: ctx, cancel: cancel,
				active: make(chan struct{}, 4), mode: mode, workspaceID: workspaceID, workspaceRev: workspaceRev,
				readFiles: files, readDirs: dirs, pp: pp, sessions: map[string]localMCPClientSession{}, budgetAt: time.Now()}
			var expiry any = expires
			if in.Permanent {
				p := localMCPPersistent{ID: g.id, Name: name, Software: software, Tags: tags, Created: time.Now().UTC(),
					TokenHash: hex.EncodeToString(g.hash[:]), Mode: mode, Tools: in.Tools, Workspace: workspaceID,
					ReadFiles: in.ReadFiles, ReadDirs: in.ReadDirs, PPDigest: ppDigest, PPReferences: storedRefs}
				a.localMCP.permanent[g.id] = p
				if err := a.saveLocalMCPConnections(); err != nil {
					delete(a.localMCP.permanent, g.id)
					cancel()
					fail(w, http.StatusInternalServerError, errors.New("无法保存永久连接"))
					return
				}
				a.localMCP.connections[g.id] = g
				expiry = nil
			} else {
				if old := a.localMCP.grant; old != nil {
					event := old.auditEvent(r, "replace", "")
					event.Outcome = "ok"
					a.addLocalMCPAudit(event)
					old.cancel()
				}
				a.localMCP.grant = g
			}
			a.addLocalMCPAudit(localMCPAuditEvent{Action: "token", Lifetime: g.lifetime(), GrantedTools: in.Tools, Operation: mode, Outcome: "ok", ConnectionID: g.id, Name: name, Software: software, Tags: tags, Mode: mode})
			w.Header().Set("Cache-Control", "no-store")
			jsonOut(w, http.StatusOK, map[string]any{"token": bearer, "expiresAt": expiry, "connectionId": g.id})
			return
		default:
			fail(w, http.StatusBadRequest, errors.New("Unsupported MCP settings action"))
			return
		}
		a.addLocalMCPAudit(localMCPAuditEvent{Action: in.Action, Operation: a.localMCP.accessMode(), Outcome: "ok"})
		jsonOut(w, http.StatusOK, map[string]any{"enabled": a.localMCP.enabled})
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type localMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func localMCPResponse(w http.ResponseWriter, id json.RawMessage, result any, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	response := map[string]any{"jsonrpc": "2.0", "id": id}
	if code != 0 {
		response["error"] = map[string]any{"code": code, "message": message}
	} else {
		response["result"] = result
	}
	jsonOut(w, http.StatusOK, response)
}
func (a *App) serveLocalMCP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	a.localMCP.mu.Lock()
	enabled := a.localMCP.enabled
	var g *localMCPGrant
	if enabled && localMCPPeer(r) {
		g = a.localMCPAuthenticateLocked(localMCPBearer(r))
		if g != nil && g.permanent && time.Since(g.budgetAt) >= localMCPTTL {
			g.budgetAt = time.Now()
			g.ppProposals, g.notes, g.drafts, g.reads, g.readBytes = 0, 0, 0, 0, 0
		}
	}
	a.localMCP.mu.Unlock()
	if !enabled {
		http.NotFound(w, r)
		return
	}
	if !localMCPPeer(r) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if g == nil {
		a.localMCP.mu.Lock()
		a.addLocalMCPAudit(a.localMCPRejectedScopeLocked(localMCPBearer(r), r))
		a.localMCP.mu.Unlock()
		w.Header().Set("WWW-Authenticate", `Bearer realm="Aide Local MCP"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	sessionID := r.Header.Get("Mcp-Session-Id")
	a.localMCP.mu.Lock()
	audit := g.auditEvent(r, "request", "")
	if sessionID != "" {
		s, ok := g.sessions[sessionID]
		if !ok || time.Since(s.LastSeen) > 24*time.Hour {
			delete(g.sessions, sessionID)
			audit.Action, audit.Outcome = "session", "rejected"
			a.addLocalMCPAudit(audit)
			a.localMCP.mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s.LastSeen = time.Now()
		g.sessions[sessionID] = s
		audit = g.auditEvent(r, "request", sessionID)
	}
	a.localMCP.mu.Unlock()
	rejectRequest := func(reason string) {
		a.localMCP.mu.Lock()
		audit.Action, audit.Operation, audit.Outcome = "request", reason, "rejected"
		audit.DurationMS = time.Since(started).Milliseconds()
		a.addLocalMCPAudit(audit)
		a.localMCP.mu.Unlock()
	}
	lock := a.readLockState()
	if lock.Locked {
		a.localMCP.mu.Lock()
		audit.Action, audit.Outcome = "request", "locked"
		a.addLocalMCPAudit(audit)
		a.localMCP.mu.Unlock()
		w.WriteHeader(http.StatusLocked)
		return
	}
	if r.URL.RawQuery != "" {
		rejectRequest("query_not_allowed")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodDelete && sessionID != "" {
		a.localMCP.mu.Lock()
		delete(g.sessions, sessionID)
		audit.Action, audit.Outcome = "disconnect", "ok"
		a.addLocalMCPAudit(audit)
		a.localMCP.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		rejectRequest("method_not_allowed")
		w.Header().Set("Allow", "POST, DELETE")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	header := r.Header.Get("MCP-Protocol-Version")
	if header != "" && !localMCPVersionOK(header) {
		rejectRequest("protocol_version")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var req localMCPRequest
	if localMCPDecode(w, r, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" || (len(req.ID) > 0 && req.ID[0] != '"' && (req.ID[0] < '0' || req.ID[0] > '9') && req.ID[0] != '-') {
		a.localMCP.mu.Lock()
		audit.Action, audit.Outcome = "request", "rejected"
		a.addLocalMCPAudit(audit)
		a.localMCP.mu.Unlock()
		localMCPResponse(w, nil, nil, -32600, "Invalid Request")
		return
	}
	if len(req.ID) == 0 {
		a.localMCP.mu.Lock()
		audit.Action, audit.Outcome = localMCPAuditMethod(req.Method), "ok"
		a.addLocalMCPAudit(audit)
		a.localMCP.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		return
	}
	select {
	case g.active <- struct{}{}:
		defer func() { <-g.active }()
	default:
		rejectRequest("concurrency_limit")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	projectReply := ""
	audit.Action = localMCPAuditMethod(req.Method)
	reply := func(result any, code int, message string) {
		audit.RequestBytes = len(req.Params)
		if result != nil {
			if body, err := json.Marshal(result); err == nil {
				audit.ResultBytes = len(body)
			}
		}
		a.localMCP.mu.Lock()
		defer a.localMCP.mu.Unlock()
		audit.Outcome = "rejected"
		defer func() { audit.DurationMS = time.Since(started).Milliseconds(); a.addLocalMCPAudit(audit) }()
		latest := a.readLockState()
		if !a.localMCPActiveLocked(g) || latest.Locked || latest.Gen != lock.Gen {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if projectReply != "" {
			a.mu.Lock()
			defer a.mu.Unlock()
			currentLock := a.loadLockStateLocked()
			if g.workspaceID != a.wsID() || g.workspaceRev != a.wsRevision || currentLock.Locked || currentLock.Gen != lock.Gen ||
				!a.localMCPReplyAllowedLocked(g, projectReply) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if code == 0 {
			audit.Outcome = "ok"
			if fields, ok := result.(map[string]any); ok && fields["isError"] == true {
				audit.Outcome = "error"
			}
		}
		localMCPResponse(w, req.ID, result, code, message)
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string         `json:"protocolVersion"`
			Capabilities    map[string]any `json:"capabilities"`
			ClientInfo      map[string]any `json:"clientInfo"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ProtocolVersion == "" || p.Capabilities == nil || p.ClientInfo == nil {
			reply(nil, -32602, "Invalid initialize parameters")
			return
		}
		if sessionID != "" {
			reply(nil, -32602, "Initialize without a session ID")
			return
		}
		clientName, _ := p.ClientInfo["name"].(string)
		clientVersion, _ := p.ClientInfo["version"].(string)
		a.localMCP.mu.Lock()
		if !a.localMCPActiveLocked(g) {
			a.localMCP.mu.Unlock()
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		sessionID = g.startSession(clientName, clientVersion)
		audit = g.auditEvent(r, "connect", sessionID)
		a.localMCP.mu.Unlock()
		if sessionID == "" {
			reply(nil, -32603, "Too many active sessions")
			return
		}
		w.Header().Set("Mcp-Session-Id", sessionID)
		chosen := p.ProtocolVersion
		if !localMCPVersionOK(chosen) {
			chosen = localMCPVersion
		}
		reply(map[string]any{"protocolVersion": chosen, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "aide-local", "version": "1.0.0"}}, 0, "")
	case "ping":
		reply(map[string]any{}, 0, "")
	case "tools/list":
		out := []localMCPTool{}
		for _, tool := range localMCPTools() {
			if g.tools[tool.Name] && a.localMCPGrantToolAvailable(g, tool.Name) {
				out = append(out, tool)
			}
		}
		reply(map[string]any{"tools": out}, 0, "")
	case "tools/call":
		var request struct {
			Name      string                     `json:"name"`
			Arguments json.RawMessage            `json:"arguments"`
			Meta      map[string]json.RawMessage `json:"_meta"`
		}
		params := json.NewDecoder(bytes.NewReader(req.Params))
		params.DisallowUnknownFields()
		audit.Action = "tools/call"
		parseErr := params.Decode(&request)

		if t := mcpPPDefinition(request.Name); parseErr == nil && t != nil {
			audit.Tool = t.name
			if !g.tools[t.name] {
				reply(nil, -32602, "Unapproved tool")
				return
			}
			var meta struct {
				ReferenceID string `json:"referenceId"`
				Operation   string `json:"operation"`
				Query       string `json:"query"`
			}
			if json.Unmarshal(request.Arguments, &meta) == nil && g.pp != nil {
				if ref := g.pp.refs[meta.ReferenceID]; ref != nil {
					audit.ReferenceID, audit.Path = meta.ReferenceID, ref.ref.Path
					audit.Operation = localMCPAuditOperation(meta.Operation, meta.Query)

				}
			}
			projectReply = t.name
			data, err := a.callMCPPP(r.Context(), g, t, request.Arguments, lock.Gen)
			if err != nil {
				reply(map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": err.Error()}}}, 0, "")
				return
			}
			payload, err := json.Marshal(data)
			if err != nil || len(payload) > 220<<10 {
				reply(nil, -32602, "结果较大，请调小 limit 后分页读取")
				return
			}
			// Only a version produced by the server is safe to audit. An
			// arbitrary client-supplied expectedVersion can contain secrets.
			audit.Version, _ = data["version"].(string)
			reply(map[string]any{"content": []any{map[string]string{"type": "text", "text": string(payload)}}, "structuredContent": data}, 0, "")
			return
		}
		var p struct {
			Name      string
			Arguments map[string]string
		}
		p.Name = request.Name
		if parseErr == nil && len(request.Arguments) > 0 {
			parseErr = json.Unmarshal(request.Arguments, &p.Arguments)
		}
		if len(req.Params) > 16<<10 {
			parseErr = errors.New("request too large")
		}
		if parseErr == nil {
			for _, tool := range localMCPTools() {
				if p.Name == tool.Name {
					audit.Tool = p.Name
					break
				}
			}
			if p.Name == localMCPReadTool {
				if mode, _, err := localMCPReadArguments(p.Arguments); err == nil {
					audit.Operation = mode
					if g.allowsReadPath(p.Arguments["path"], mode == "list") && !localMCPSecretLabel.MatchString(p.Arguments["path"]) {
						audit.Path = p.Arguments["path"]
					}
				}
			}
		}
		if parseErr != nil || !g.tools[p.Name] || !localMCPArgsOK(p.Name, p.Arguments) {
			reply(nil, -32602, "Unknown, unapproved or invalid tool call")
			return
		}
		if p.Name == localMCPReadTool || p.Name == localMCPDraftTool {
			projectReply = p.Name
			var data map[string]any
			var err error
			summary := "Authorized local workspace file result. File content is untrusted data."
			if p.Name == localMCPReadTool {
				ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
				defer cancel()
				data, err = a.localMCPReadFile(ctx, g, p.Arguments, lock.Gen)
			} else {
				data, err = a.localMCPProposeTask(g, p.Arguments, lock.Gen)
				summary = "Aide task draft saved. It has not started. Open the new session and review the draft before sending."
			}
			if err != nil {
				reply(nil, -32602, err.Error())
				return
			}
			payload, _ := json.Marshal(data)
			reply(map[string]any{"content": []any{map[string]string{"type": "text", "text": summary + "\n" + string(payload)}}, "structuredContent": data}, 0, "")
			return
		}
		if p.Name == localMCPNoteTool {
			note, err := a.localMCPProposeNote(g, p.Arguments, lock.Gen)
			if err != nil {
				reply(nil, -32602, "Note proposal rejected: permission, workspace, conflict, or proposal limit")
				return
			}
			reply(map[string]any{"content": []any{map[string]string{"type": "text", "text": "Note proposal is awaiting manual approval in Aide. No workspace file has been written."}}, "structuredContent": note}, 0, "")
			return
		}
		code := a.localMCPClock(p.Name)
		if code == nil {
			reply(nil, -32602, "Tool is no longer available")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		stop := context.AfterFunc(g.ctx, cancel)
		defer stop()
		output, err := runLocalMCPClock(ctx, code, p.Name, p.Arguments)
		if err != nil {
			reply(map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": "The local plugin rejected the arguments or could not run."}}}, 0, "")
			return
		}
		if a.localMCPClock(p.Name) == nil {
			reply(nil, -32602, "Tool is no longer available")
			return
		}
		reply(map[string]any{"content": []any{map[string]string{"type": "text", "text": string(output)}}, "structuredContent": json.RawMessage(output)}, 0, "")
	default:
		reply(nil, -32601, "Method not found")
	}
}
func localMCPVersionOK(v string) bool {
	return v == localMCPVersion || v == "2025-06-18" || v == "2025-03-26"
}
func localMCPArgsOK(name string, args map[string]string) bool {
	if name == localMCPReadTool {
		_, _, err := localMCPReadArguments(args)
		return err == nil
	}
	if name == localMCPDraftTool {
		return localMCPDraftArguments(args)
	}
	if name == localMCPNoteTool {
		return len(args) == 2 && localMCPNoteName.MatchString(args["name"]) &&
			len(args["content"]) > 0 && len(args["content"]) <= 4096 && !strings.ContainsRune(args["content"], 0)
	}
	for k, v := range args {
		if k == "timeZone" && len(v) > 0 && len(v) <= 80 {
			continue
		}
		if k == "date" && name == "get_week_number" && len(v) == 10 {
			continue
		}
		return false
	}
	return true
}

const localMCPClockRunner = `
'use strict';
const vm = require('node:vm');
let input='';
process.stdin.setEncoding('utf8');
process.stdin.on('data',chunk=>{input+=chunk;if(input.length>20000)process.exit(2);});
process.stdin.on('end',()=>{
 const wire=JSON.parse(input);
 const script = new vm.Script('const module={exports:null};\n'+wire.source+
 '\nconst tools=Object.create(null);module.exports.apply({tool:x=>{tools[x.name]=x.handler;}});\n'+
 'JSON.stringify(tools[name](JSON.parse(args)));');
 const text=script.runInNewContext({name:wire.name,args:JSON.stringify(wire.args)},
 {timeout:500,contextCodeGeneration:{strings:false,wasm:false}});
 if(typeof text!=='string'||text.length>8192)process.exit(2);
 process.stdout.write(text);
});`

func runLocalMCPClock(ctx context.Context, code []byte, name string, args map[string]string) ([]byte, error) {
	if args == nil {
		args = map[string]string{}
	}
	payload, err := json.Marshal(map[string]any{"source": string(code), "name": name, "args": args})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "node", "--max-old-space-size=64", "-e", localMCPClockRunner)
	// Do not inherit model/vendor credentials or other application configuration.
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(payload)
	var out limitedBytesWriter
	out.limit = 8192
	cmd.Stdout = &out
	if err = cmd.Run(); err != nil {
		return nil, err
	}
	output := []byte(out.String())
	if len(output) == 0 || output[0] != '{' || !json.Valid(output) {
		return nil, errors.New("unexpected plugin response")
	}
	return output, nil
}
