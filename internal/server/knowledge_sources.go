package server

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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

// ── knowledge_references.go ──
// Capture the actual target span, rather than searching for its text again.
// Code/name mentions remain explicit text evidence, not runtime references.
var knowledgeReferenceTargets = regexp.MustCompile("`([^`\\r\\n]+)`|\"([^\"\\r\\n]+)\"|'([^'\\r\\n]+)'|\\((?:<([^<>\\r\\n]+)>|([^\\s()<>\"']+))(?:[ \\t]+\"[^\"\\r\\n]*\")?[ \\t]*\\)")

type knowledgeTextReference struct {
	target string
	offset int
}

func knowledgeTextReferences(text string) []knowledgeTextReference {
	out := []knowledgeTextReference{}
	for _, match := range knowledgeReferenceTargets.FindAllStringSubmatchIndex(text, 200) {
		for i := 2; i+1 < len(match); i += 2 {
			if match[i] >= 0 {
				raw := text[match[i]:match[i+1]]
				if len(raw) <= 1024 {
					out = append(out, knowledgeTextReference{raw, match[i]})
				}
				break
			}
		}
	}
	return out
}

func knowledgeLocalReference(raw string) string {
	value := strings.TrimSpace(raw)
	u, err := url.Parse(value)
	if err != nil || u.IsAbs() || u.Host != "" || strings.HasPrefix(value, "/") {
		return ""
	}
	value, _, _ = strings.Cut(value, "#")
	value, _, _ = strings.Cut(value, "?")
	value, err = url.PathUnescape(value)
	if err != nil || value == "" || strings.ContainsRune(value, 0) || !utf8.ValidString(value) || strings.HasPrefix(value, "/") {
		return ""
	}
	return value
}

func knowledgeReferenceBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("`'\"()[]<>{},;，；。！？“”‘’", r)
}

// Plain namespaced references must be whole targets, not filename prefixes or
// fragments inside an external URL. Local relative paths require delimiters.
func knowledgeNamespacedReference(text, target string) (knowledgeTextReference, bool) {
	for start := 0; start < len(text); {
		index := strings.Index(text[start:], target)
		if index < 0 {
			break
		}
		index += start
		end := index + len(target)
		before := index == 0
		if !before {
			r, _ := utf8.DecodeLastRuneInString(text[:index])
			before = knowledgeReferenceBoundary(r)
		}
		after := end == len(text)
		if !after {
			r, _ := utf8.DecodeRuneInString(text[end:])
			after = knowledgeReferenceBoundary(r) || r == '#' || r == '?'
		}
		if before && after {
			return knowledgeTextReference{target, index}, true
		}
		start = end
	}
	return knowledgeTextReference{}, false
}

func knowledgeReferenceLocation(text string, ref knowledgeTextReference) (int, int, string) {
	prefix := text[:ref.offset]
	return strings.Count(prefix, "\n") + 1, utf8.RuneCountInString(prefix[strings.LastIndex(prefix, "\n")+1:]) + 1, "显式引用：" + knowledgeClip(ref.target, 160)
}

func appendKnowledgeMentions(g *knowledgeGraph) {
	mentions := 0
	for _, edge := range g.Edges {
		if edge.Kind == "mention" {
			mentions++
		}
	}
	pathCounts := map[string]int{}
	paths := map[string][]int{}
	ids := map[string][]int{}
	namespaced := map[string][]int{}
	prefixes := map[string]int{}
	for i, n := range g.Nodes {
		if n.Kind == "file" {
			pathCounts[n.Path]++
			paths[n.Path] = append(paths[n.Path], i)
			ids[n.ID] = append(ids[n.ID], i)
			prefix := ""
			if n.Root == "context" {
				prefix = "/context/"
			} else if n.Root == "source" {
				prefix = n.Source + ":"
			}
			if prefix != "" {
				target := prefix + n.Path
				namespaced[target] = append(namespaced[target], i)
				prefixes[prefix] = max(prefixes[prefix], len(target))
			}
		}
	}
	for _, from := range g.Nodes {
		if from.Text == "" || from.Kind == "symbol" {
			continue
		}
		// Resolve actual reference targets through indexes, instead of testing
		// every file against every document (quadratic on large repositories).
		refs := map[int]knowledgeTextReference{}
		put := func(indices []int, ref knowledgeTextReference) {
			for _, i := range indices {
				if from.ID != g.Nodes[i].ID {
					if _, exists := refs[i]; !exists {
						refs[i] = ref
					}
				}
			}
		}
		for _, span := range knowledgeStableReferences.FindAllStringSubmatchIndex(from.Text, -1) {
			put(ids[from.Text[span[2]:span[3]]], knowledgeTextReference{from.Text[span[0]:span[1]], span[0]})
		}
		for prefix, maxLength := range prefixes {
			for start := 0; start < len(from.Text); {
				at := strings.Index(from.Text[start:], prefix)
				if at < 0 {
					break
				}
				at += start
				start = at + len(prefix)
				if at > 0 {
					r, _ := utf8.DecodeLastRuneInString(from.Text[:at])
					if !knowledgeReferenceBoundary(r) {
						continue
					}
				}
				for end := start; end <= min(len(from.Text), at+maxLength); end++ {
					if end < len(from.Text) {
						r, _ := utf8.DecodeRuneInString(from.Text[end:])
						if !knowledgeReferenceBoundary(r) && r != '#' && r != '?' {
							continue
						}
					}
					target := from.Text[at:end]
					put(namespaced[target], knowledgeTextReference{target, at})
				}
			}
		}
		for _, ref := range knowledgeTextReferences(from.Text) {
			rel := knowledgeLocalReference(ref.target)
			if rel == "" {
				continue
			}
			if from.Kind == "file" {
				rel = path.Clean(path.Join(path.Dir(from.Path), rel))
			} else {
				rel = path.Clean(rel)
			}
			for _, i := range paths[rel] {
				to := g.Nodes[i]
				sameArea := from.Region == to.Region && from.Root == to.Root && from.Source == to.Source
				if sameArea || from.Kind == "session" && pathCounts[to.Path] == 1 {
					put([]int{i}, ref)
				}
			}
		}
		order := make([]int, 0, len(refs))
		for i := range refs {
			order = append(order, i)
		}
		sort.Ints(order) // Preserve historical graph order and the bounded edge cap.
		for _, i := range order {
			if mentions >= 4000 {
				g.Truncated = true
				return
			}
			to, ref := g.Nodes[i], refs[i]
			line, column, evidence := knowledgeReferenceLocation(from.Text, ref)
			g.Edges = append(g.Edges, knowledgeEdge{From: from.ID, To: to.ID, Kind: "mention", Line: line, Column: column, Evidence: evidence, Confidence: "explicit_reference"})
			mentions++
		}
	}
}

var knowledgeStableReferences = regexp.MustCompile(`\[([^\[\]\r\n]+)\]`)

// ── knowledge_session_text.go ──
// A compact summary has no per-workspace provenance. Keep it in the chat,
// but do not use it (or unanchored legacy messages) as scoped map/model text.
func knowledgeScopedSessionText(s *Session, scope string) (string, bool) {
	known, duplicates := map[string]bool{}, map[string]bool{}
	for _, r := range s.Runs {
		if r == nil {
			continue
		}
		if _, exists := known[r.ID]; exists {
			duplicates[r.ID] = true
		}
		known[r.ID] = r.WorkspaceID == scope
	}
	start := max(0, len(s.Messages)-256)
	partial := start > 0 || s.Compact != ""
	parts := []string{}
	for i := len(s.Messages) - 1; i >= start; i-- {
		m := s.Messages[i]
		if m.SourceRunID == "" {
			if m.Content != "" {
				partial = true
			}
			continue
		}
		bound, exists := known[m.SourceRunID]
		if !exists || duplicates[m.SourceRunID] {
			partial = true
			continue
		}
		if !bound {
			continue
		}
		if len(parts) >= 6 {
			partial = true
			break
		}
		parts = append(parts, knowledgeClip(m.Content, 800))
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return knowledgeClip(strings.Join(parts, "\n"), 6000), partial
}
