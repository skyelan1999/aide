package server

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"
)

const knowledgeRemoteInterval = 30 * time.Second
const knowledgeRemoteTimeout = 4 * time.Second

func knowledgeSafePath(p string) bool {
	return safePath(p) == nil && !strings.ContainsAny(p, "\x00\r\n\t")
}

// A source's public catalogue never contains its endpoint, credentials or MCP
// command. Origin is an opaque configuration identity used for stale citations.
type knowledgeCoverage struct {
	ScopePaths         []string `json:"scopePaths,omitempty"`
	Progressive        bool     `json:"progressive,omitempty"`
	DiscoveryBlocked   bool     `json:"discoveryBlocked,omitempty"`
	RefreshProgress    bool     `json:"refreshProgress,omitempty"`
	RefreshFiles       int      `json:"refreshFiles,omitempty"`
	RefreshDirectories int      `json:"refreshDirectories,omitempty"`
	Pending            int      `json:"pending,omitempty"`
	Cycle              int      `json:"cycle,omitempty"`
	CatalogLimit       int      `json:"catalogLimit,omitempty"`
	Files              int      `json:"files"`
	ReadErrors         int      `json:"readErrors,omitempty"`
	ReadPending        int      `json:"readPending,omitempty"`
	MaterialPending    int      `json:"materialPending,omitempty"`
	Directories        int      `json:"directories"`
	FileBudget         int      `json:"fileBudget"`
	DirectoryBudget    int      `json:"directoryBudget"`
	DepthBudget        int      `json:"depthBudget"`
	TextBytesPerFile   int      `json:"textBytesPerFile"`
	TotalKnown         bool     `json:"totalKnown"`
	Reasons            []string `json:"reasons"`
}

type knowledgeSource struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Type      string             `json:"type"`
	Region    string             `json:"region"`
	State     string             `json:"state"`
	Message   string             `json:"message,omitempty"`
	NodeCount int                `json:"nodeCount"`
	Coverage  *knowledgeCoverage `json:"coverage,omitempty"`
}

type knowledgeArea struct {
	root, source, name, kind, location, scope, origin string
	enabled                                           bool
	unavailableReason                                 string
	src                                               Source
	ws                                                WorkspaceConfig
	epoch, generation                                 uint64
}

func (ar knowledgeArea) region() string {
	if ar.source != "" {
		return "source:" + ar.source
	}
	return ar.root
}
func (ar knowledgeArea) id() string {
	if ar.source != "" {
		return ar.source
	}
	return ar.root
}
func (ar knowledgeArea) local() bool { return ar.kind == "local" || ar.kind == "skill" }
func (ar knowledgeArea) node(n knowledgeNode) knowledgeNode {
	n.SourceName, n.SourceType, n.Origin = ar.name, ar.kind, ar.origin
	if n.Kind == "file" {
		n.Format = strings.ToLower(path.Ext(n.Path))
	}
	if n.Kind == "file" && (ar.kind == "link" || ar.kind == "smb") {
		if u, err := url.Parse(ar.src.Config.URL); err == nil {
			if ext := strings.ToLower(path.Ext(u.Path)); ext != "" {
				n.Format = ext
			}
		}
	}
	return n
}

// Caller holds a.mu; configurations and slice fields are copied before any I/O.
func (a *App) knowledgeAreasLocked(scope, workspaceName, referenceName string) []knowledgeArea {
	state := &a.knowledgeUpdates
	state.originOnce.Do(func() {
		state.originSeed = make([]byte, 32)
		if _, err := rand.Read(state.originSeed); err != nil {
			state.originSeed = []byte(hash([]byte(fmt.Sprintf("%p:%d", a, time.Now().UnixNano()))))
		}
	})
	ws := a.wsConfig
	workspaceKind := "local"
	if ws.Workspace.Mode == "ssh" {
		workspaceKind = "ssh"
	}
	areas := []knowledgeArea{{root: "workspace", name: "工作区", kind: workspaceKind, location: workspaceName, enabled: true}}
	if referenceName != "" {
		areas = append(areas, knowledgeArea{root: "context", name: "引用目录", kind: "local", location: referenceName, enabled: true})
	}
	for _, src := range a.sourceRegistry.Sources {
		src.Config.Args = append([]string(nil), src.Config.Args...)
		src.Config.MCPTools = append([]MCPTool(nil), src.Config.MCPTools...)
		ar := knowledgeArea{root: "source", source: src.ID, name: src.Name, kind: src.Type, enabled: src.Enabled, src: src}
		if ar.local() {
			ar.location = referenceName
			if strings.TrimSpace(src.Config.Path) != "" {
				ar.location, _, _ = a.resolveHostPath(src.Config.Path)
			}
		}
		areas = append(areas, ar)
	}
	for i := range areas {
		ar := &areas[i]
		if ar.local() && a.startupUnavailableLocalPath(ar.location) {
			ar.unavailableReason = startupUnavailableSourceMessage
		}
		ar.scope, ar.ws, ar.epoch = scope, ws, a.wsRevision
		switch ar.kind {
		case "ssh", "workspace-sftp":
			ar.generation = a.sshSessionGeneration(sshControlSocket)
		case "sftp":
			ar.generation = a.sshSessionGeneration(sourceSocket(ar.source))
		}
		identity := []any{scope, ar.root, ar.source, ar.kind, ar.location, ar.enabled, ar.src, ar.epoch, ar.generation}
		if ar.source != "" {
			password, key := a.sourceCredentialLocked(ar.source)
			identity = append(identity, password, key)
		}
		if ar.kind == "ssh" || ar.kind == "workspace-sftp" {
			identity = append(identity, ws.Workspace)
		}
		b, _ := json.Marshal(identity)
		ar.origin = "O" + hash(append(append([]byte(nil), state.originSeed...), b...))[:24]
	}
	return areas
}

// Index the built-in reference mount once, under its existing context node IDs.
// Keep the full area list for origin validation and legacy/raw source viewers.
// Explicit aliases and the writable system-docs source retain their identities.
func knowledgeIndexAreas(areas []knowledgeArea) []knowledgeArea {
	reference := ""
	for _, ar := range areas {
		if ar.root == "context" && ar.source == "" && ar.kind == "local" && ar.enabled {
			reference = ar.location
			break
		}
	}
	if reference == "" {
		return areas
	}
	indexed := make([]knowledgeArea, 0, len(areas))
	for _, ar := range areas {
		if ar.root == "source" && ar.source == contextSource && ar.src.Builtin && ar.enabled && ar.kind == "local" && strings.TrimSpace(ar.src.Config.Path) == "" && ar.location == reference {
			continue
		}
		indexed = append(indexed, ar)
	}
	return indexed
}

func (a *App) knowledgeAreaCurrent(ar knowledgeArea) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.knowledgeAreaCurrentLocked(ar)
}

func (a *App) knowledgeAreaCurrentLocked(ar knowledgeArea) bool {
	var work, ref string
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if a.reference != nil {
		ref = a.reference.Name()
	}
	for _, current := range a.knowledgeAreasLocked(a.wsID(), work, ref) {
		if current.root == ar.root && current.source == ar.source {
			return current.enabled && current.origin == ar.origin
		}
	}
	return false
}

func knowledgeSetSource(g *knowledgeGraph, ar knowledgeArea, state, message string, count int) {
	for i := range g.Sources {
		if g.Sources[i].Region == ar.region() {
			g.Sources[i].State, g.Sources[i].Message, g.Sources[i].NodeCount = state, message, count
			return
		}
	}
}

type knowledgeRemoteResult struct {
	nodes          []knowledgeNode
	edges          []knowledgeEdge
	code           []knowledgeCodeFile
	state, message string
	truncated      bool
	coverage       *knowledgeCoverage
}
type knowledgeRemoteMemo struct {
	origin              string
	fileLimit, dirLimit int
	checked             time.Time
	result              knowledgeRemoteResult
	pending             chan struct{}
	policy              string
	discovery           *knowledgeRemoteDiscovery
}
