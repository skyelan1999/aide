package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"
)

const (
	knowledgeLocalCursorMaxBytes     = 192 << 20
	knowledgeLocalCursorFileMaxBytes = 260 << 20
)

// No OS handles survive restart. The DTO retains the bounded observations and
// materials necessary to keep older regions visible while a new cycle advances.
type knowledgeLocalStamp struct {
	Size, Date int64
	Mode       os.FileMode
}

func localStamp(s knowledgeFileStamp) knowledgeLocalStamp {
	return knowledgeLocalStamp{s.size, s.date, s.mode}
}
func (s knowledgeLocalStamp) stamp() knowledgeFileStamp {
	return knowledgeFileStamp{s.Size, s.Date, s.Mode}
}

type knowledgeLocalInfo struct {
	Rel   string
	Stamp knowledgeLocalStamp
}

func (s knowledgeLocalInfo) Name() string       { return path.Base(s.Rel) }
func (s knowledgeLocalInfo) Size() int64        { return s.Stamp.Size }
func (s knowledgeLocalInfo) ModTime() time.Time { return time.Unix(0, s.Stamp.Date) }
func (s knowledgeLocalInfo) Mode() os.FileMode  { return s.Stamp.Mode }
func (s knowledgeLocalInfo) IsDir() bool        { return s.Mode().IsDir() }
func (s knowledgeLocalInfo) Sys() any           { return nil }

type knowledgeLocalQueue struct {
	Path                 string
	Offset, ReadOffset   int
	PendingNames         []string
	ReadDone             bool
	Stamp                knowledgeLocalStamp
	Started              bool
	Depth                int
	MetadataOnly, Direct bool
}
type knowledgeLocalMaterial struct {
	Outline    knowledgeOutline
	Stamp      knowledgeLocalStamp
	Text, Code string
	CodeReady  bool
}
type knowledgeLocalMaterialGap struct {
	Stamp knowledgeLocalStamp
	Kind  string
}
type knowledgeLocalMaterialProgress struct {
	Cycle               int
	FileAfter, DirAfter string
	Validated           map[string]knowledgeLocalStamp
	Unavailable         map[string]knowledgeLocalMaterialGap
}
type knowledgeLocalPayload struct {
	Version            int
	Identity           string
	Cycle              int
	Queue              []knowledgeLocalQueue
	Entries, Published map[string]knowledgeLocalInfo
	Visited, Reasons   map[string]bool
	Complete           bool
	MaxEntries         int
	ScopePaths         []string
	Seeded             bool
	Materials          map[string]knowledgeLocalMaterial
	MaterialState      knowledgeLocalMaterialProgress
}
type knowledgeLocalCheckpoint struct {
	Area        knowledgeArea
	Policy      string
	Code        bool
	Files, Dirs int
	View        *knowledgeDiscoveryView
}

func knowledgeDiscoveryKey(ar knowledgeArea) string {
	return ar.region() + "\x00" + ar.location + "\x00" + ar.origin
}
func knowledgeLocalCursorFile(data string, ar knowledgeArea, code bool) string {
	return filepath.Join(filepath.Dir(knowledgeCursorFile(data, ar, code)), "local-"+filepath.Base(knowledgeCursorFile(data, ar, code)))
}
func localPayload(identity string, v *knowledgeDiscoveryView, materials map[string]knowledgeFileMemo, location string) knowledgeLocalPayload {
	v.prepareMaterial()
	v.pruneMaterial()
	d := v.Cursor
	out := knowledgeLocalPayload{Version: 2, Identity: identity, Cycle: v.Cycle, Entries: map[string]knowledgeLocalInfo{}, Published: map[string]knowledgeLocalInfo{}, Visited: d.Visited, Reasons: d.Reasons, Complete: d.Complete, MaxEntries: d.MaxEntries, ScopePaths: d.ScopePaths, Seeded: d.Seeded, Materials: map[string]knowledgeLocalMaterial{}}
	out.MaterialState = knowledgeLocalMaterialProgress{Cycle: v.Material.Cycle, FileAfter: v.Material.FileAfter, DirAfter: v.Material.DirAfter, Validated: map[string]knowledgeLocalStamp{}, Unavailable: map[string]knowledgeLocalMaterialGap{}}
	for p, s := range v.Material.Validated {
		out.MaterialState.Validated[p] = localStamp(s)
	}
	for p, gap := range v.Material.Unavailable {
		out.MaterialState.Unavailable[p] = knowledgeLocalMaterialGap{localStamp(gap.Stamp), gap.Kind}
	}
	for _, q := range d.Queue {
		out.Queue = append(out.Queue, knowledgeLocalQueue{
			Path: q.Path, Offset: q.Offset, ReadOffset: q.ReadOffset,
			PendingNames: append([]string(nil), q.PendingNames...), ReadDone: q.ReadDone,
			Stamp: localStamp(q.Stamp), Started: q.Started, Depth: q.Depth,
			MetadataOnly: q.MetadataOnly, Direct: q.Direct,
		})
	}
	for p, e := range d.Entries {
		out.Entries[p] = knowledgeLocalInfo{p, localStamp(knowledgeStamp(e.Info))}
	}
	for p, e := range v.Published {
		if !e.Info.IsDir() {
			m, ok := materials[location+"\x00"+p]
			if ok && m.stamp == knowledgeStamp(e.Info) {
				out.Materials[p] = knowledgeLocalMaterial{Outline: m.outline, Stamp: localStamp(m.stamp), Text: m.text, Code: m.code, CodeReady: m.codeReady}
			}
		}
		out.Published[p] = knowledgeLocalInfo{p, localStamp(knowledgeStamp(e.Info))}
	}
	return out
}
func validateKnowledgeLocalCursor(d *knowledgeLocalPayload) error {
	if (d.Version != 1 && d.Version != 2) || d.Cycle < 1 || d.MaxEntries < 1 || d.MaxEntries > knowledgeDiscoveryMaxEntries || d.Entries == nil || d.Published == nil || d.Visited == nil || d.Reasons == nil || d.Materials == nil || len(d.Queue) > 50000 || len(d.Visited) > 50000 || len(d.Entries) > d.MaxEntries || len(d.Published) > 2*d.MaxEntries || len(d.Materials) > 2*d.MaxEntries || len(d.Reasons) > 16 || len(d.ScopePaths) > 32 || d.Complete != (len(d.Queue) == 0) {
		return fmt.Errorf("invalid local cursor bounds")
	}
	safe := func(p string) bool {
		if len(p) > 4096 || !knowledgeSafePath(p) || path.Clean(p) != p {
			return false
		}
		for _, part := range strings.Split(p, "/") {
			if part != "." && knowledgeSkip(part) {
				return false
			}
		}
		return true
	}
	for _, q := range d.Queue {
		if !safe(q.Path) || q.Offset < 0 || q.ReadOffset < 0 || q.Depth < 0 || q.Depth > 64 || len(q.PendingNames) > knowledgeDiscoveryReadAheadNames {
			return fmt.Errorf("invalid local queue")
		}
		if q.ReadOffset > 0 && (q.ReadOffset < q.Offset || q.ReadOffset-q.Offset != len(q.PendingNames)) {
			return fmt.Errorf("invalid local queue read-ahead")
		}
		for _, name := range q.PendingNames {
			if name == "" || len(name) > 4096 || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
				return fmt.Errorf("invalid local pending name")
			}
		}
	}
	for p := range d.Visited {
		if !safe(p) {
			return fmt.Errorf("invalid local visited path")
		}
	}
	for _, p := range d.ScopePaths {
		if !safe(p) {
			return fmt.Errorf("invalid local scope")
		}
	}
	for _, entries := range []map[string]knowledgeLocalInfo{d.Entries, d.Published} {
		for p, e := range entries {
			if !safe(p) || e.Rel != p || e.Size() < 0 || e.Mode()&os.ModeSymlink != 0 || !(e.IsDir() || e.Mode().IsRegular()) {
				return fmt.Errorf("invalid local metadata")
			}
		}
	}
	codeBytes, codeFiles := 0, 0
	for p, m := range d.Materials {
		info, ok := d.Published[p]
		if !ok || info.IsDir() || !safe(p) || m.Stamp != info.Stamp || len(m.Text) > 8192 || !knowledgeOutlineValid(m.Outline) || len(m.Code) > 256*1024 || !m.CodeReady && m.Code != "" {
			return fmt.Errorf("invalid local material")
		}
		if m.CodeReady {
			codeFiles++
			codeBytes += len(m.Code)
		}
	}
	if codeFiles > 80 || codeBytes > 4<<20 {
		return fmt.Errorf("invalid local code bounds")
	}
	for p, e := range d.Published {
		if !e.IsDir() {
			if _, ok := d.Materials[p]; !ok {
				if d.Version == 1 {
					return fmt.Errorf("missing local material")
				}
				if validated, ok := d.MaterialState.Validated[p]; ok && validated == e.Stamp {
					gap, failed := d.MaterialState.Unavailable[p]
					if !failed || gap.Stamp != e.Stamp {
						return fmt.Errorf("validated local material missing")
					}
				}
			}
		}
	}
	if d.Version == 2 {
		m := d.MaterialState
		if m.Cycle != d.Cycle || m.Validated == nil || m.Unavailable == nil || len(m.Validated) > len(d.Published) || len(m.Unavailable) > len(d.Published) || m.FileAfter != "" && !safe(m.FileAfter) || m.DirAfter != "" && !safe(m.DirAfter) {
			return fmt.Errorf("invalid material queue bounds")
		}
		for p, s := range m.Validated {
			if _, ok := d.Published[p]; !ok || !safe(p) || s.Size < 0 || s.Mode&os.ModeSymlink != 0 || !(s.Mode.IsRegular() || s.Mode.IsDir()) {
				return fmt.Errorf("invalid material validation")
			}
		}
		for p, gap := range m.Unavailable {
			e, ok := d.Published[p]
			if !ok || e.IsDir() || !safe(p) || gap.Stamp.Size < 0 || !gap.Stamp.Mode.IsRegular() || (gap.Kind != "io" && gap.Kind != "permission" && gap.Kind != "changed" && gap.Kind != "read") {
				return fmt.Errorf("invalid material gap")
			}
		}
	} else if d.MaterialState.Cycle != 0 || d.MaterialState.FileAfter != "" || d.MaterialState.DirAfter != "" || len(d.MaterialState.Validated) != 0 || len(d.MaterialState.Unavailable) != 0 {
		return fmt.Errorf("legacy cursor contains material queue state")
	}
	return nil
}
func (d knowledgeLocalPayload) restore(location string) (*knowledgeDiscoveryView, map[string]knowledgeFileMemo) {
	c := newKnowledgeDiscovery(d.MaxEntries)
	c.Queue = nil
	c.Visited = d.Visited
	c.Reasons = d.Reasons
	c.Complete = d.Complete
	c.ScopePaths = d.ScopePaths
	c.Seeded = d.Seeded
	for _, q := range d.Queue {
		c.Queue = append(c.Queue, knowledgeDiscoveryCursor{
			Path: q.Path, Offset: q.Offset, ReadOffset: q.ReadOffset,
			PendingNames: append([]string(nil), q.PendingNames...), ReadDone: q.ReadDone,
			Stamp: q.Stamp.stamp(), Started: q.Started, Depth: q.Depth,
			MetadataOnly: q.MetadataOnly, Direct: q.Direct,
		})
	}
	for p, e := range d.Entries {
		c.Entries[p] = knowledgeDiscoveryEntry{p, e}
	}
	v := &knowledgeDiscoveryView{Cursor: c, Published: map[string]knowledgeDiscoveryEntry{}, Cycle: d.Cycle}
	for p, e := range d.Published {
		v.Published[p] = knowledgeDiscoveryEntry{p, e}
	}
	materials := map[string]knowledgeFileMemo{}
	for p, m := range d.Materials {
		materials[location+"\x00"+p] = knowledgeFileMemo{outline: m.Outline, stamp: m.Stamp.stamp(), text: m.Text, code: m.Code, codeReady: m.CodeReady}
	}
	v.Material = knowledgeMaterialProgress{Cycle: d.MaterialState.Cycle, FileAfter: d.MaterialState.FileAfter, DirAfter: d.MaterialState.DirAfter, Validated: map[string]knowledgeFileStamp{}, Unavailable: map[string]knowledgeMaterialGap{}}
	for p, s := range d.MaterialState.Validated {
		v.Material.Validated[p] = s.stamp()
	}
	for p, gap := range d.MaterialState.Unavailable {
		v.Material.Unavailable[p] = knowledgeMaterialGap{gap.Stamp.stamp(), gap.Kind}
	}
	v.prepareMaterial()
	return v, materials
}
func loadKnowledgeLocalCursor(file, identity string, key []byte) (*knowledgeLocalPayload, error) {
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > knowledgeLocalCursorFileMaxBytes {
		return nil, fmt.Errorf("invalid local cursor file")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, knowledgeLocalCursorFileMaxBytes+1))
	if err != nil || len(b) > knowledgeLocalCursorFileMaxBytes {
		return nil, fmt.Errorf("local cursor exceeds capacity")
	}
	var env knowledgeVectorEnvelope
	if json.Unmarshal(b, &env) != nil || (env.Version != 1 && env.Version != 2) {
		return nil, fmt.Errorf("invalid local cursor envelope")
	}
	encoded, err := openWithKey(key, env.Ciphertext, env.Nonce)
	if err != nil {
		return nil, fmt.Errorf("local cursor decrypt failed")
	}
	defer zeroBytes(encoded)
	plain := encoded
	if env.Version == 2 {
		reader, openErr := gzip.NewReader(bytes.NewReader(encoded))
		if openErr != nil {
			return nil, fmt.Errorf("invalid local cursor compression")
		}
		plain, err = io.ReadAll(io.LimitReader(reader, knowledgeLocalCursorMaxBytes+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil || len(plain) > knowledgeLocalCursorMaxBytes {
			zeroBytes(plain)
			return nil, fmt.Errorf("local cursor exceeds capacity")
		}
		defer zeroBytes(plain)
	}
	var d knowledgeLocalPayload
	if len(plain) > knowledgeLocalCursorMaxBytes || json.Unmarshal(plain, &d) != nil {
		return nil, fmt.Errorf("invalid local cursor payload")
	}
	if d.Identity != identity {
		return nil, nil
	}
	if err := validateKnowledgeLocalCursor(&d); err != nil {
		return nil, err
	}
	return &d, nil
}
func encodeKnowledgeLocalCursor(d knowledgeLocalPayload, key []byte) ([]byte, error) {
	if err := validateKnowledgeLocalCursor(&d); err != nil {
		return nil, err
	}
	plain, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(plain)
	if len(plain) > knowledgeLocalCursorMaxBytes {
		return nil, fmt.Errorf("local cursor exceeds capacity")
	}
	var packed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&packed, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err = writer.Write(plain); err != nil {
		writer.Close()
		return nil, err
	}
	if err = writer.Close(); err != nil {
		return nil, err
	}
	compressed := packed.Bytes()
	defer zeroBytes(compressed)
	ct, nonce, err := sealWithKey(key, compressed)
	if err != nil {
		return nil, err
	}
	// Match atomicJSON's on-disk envelope without encoding it under a.mu.
	return json.MarshalIndent(knowledgeVectorEnvelope{2, ct, nonce}, "", "  ")
}
func saveKnowledgeLocalCursor(file string, d knowledgeLocalPayload, key []byte) error {
	encoded, err := encodeKnowledgeLocalCursor(d, key)
	if err != nil {
		return err
	}
	return writeKnowledgeLocalCursor(file, encoded)
}
func writeKnowledgeLocalCursor(file string, encoded []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("invalid local cursor directory")
	}
	if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("invalid local cursor destination")
	}
	return atomicJSONBytes(file, encoded)
}

// The scan gate owns the candidate maps. Only capture the current binding
// under a.mu and revalidate it before publishing a restore or writing a file.
type knowledgeLocalBinding struct {
	file, identity string
	key            []byte
}

func (a *App) knowledgeLocalBindingLocked(c knowledgeLocalCheckpoint) knowledgeLocalBinding {
	return knowledgeLocalBinding{
		file:     knowledgeLocalCursorFile(a.dataPath, c.Area, c.Code),
		identity: a.knowledgeCursorIdentityLocked(c.Area, c.Policy, c.Code, c.Files, c.Dirs),
		key:      knowledgeTimeKey("local-cursor-v1\x00" + a.token),
	}
}

func (a *App) knowledgeLocalBindingCurrentLocked(c knowledgeLocalCheckpoint, prior knowledgeLocalBinding) bool {
	if c.Area.epoch != a.wsRevision || a.settings.UserPasswordHash != "" && a.loadLockStateLocked().Locked || !a.knowledgeAreaCurrentLocked(c.Area) {
		return false
	}
	current := a.knowledgeLocalBindingLocked(c)
	defer zeroBytes(current.key)
	return prior.file == current.file && prior.identity == current.identity && bytes.Equal(prior.key, current.key)
}
func (a *App) knowledgeLocalResume(cache *knowledgeScanCache, ar knowledgeArea, p knowledgeIndexPolicy, code bool, files, dirs int) error {
	key := knowledgeDiscoveryKey(ar)
	if cache.discovery[key] != nil {
		return nil
	}
	c := knowledgeLocalCheckpoint{Area: ar, Policy: knowledgeLocalDiscoveryRevision(p), Code: code}
	a.mu.Lock()
	if ar.epoch != a.wsRevision || a.settings.UserPasswordHash != "" && a.loadLockStateLocked().Locked {
		a.mu.Unlock()
		return fmt.Errorf("local cursor workspace changed or locked")
	}
	binding := a.knowledgeLocalBindingLocked(c)
	a.mu.Unlock()
	defer zeroBytes(binding.key)
	d, err := loadKnowledgeLocalCursor(binding.file, binding.identity, binding.key)
	if err != nil || d == nil {
		return err
	}
	v, materials := d.restore(ar.location)
	// Never mutate a previous published cache while building a candidate.
	previous := make(map[string]knowledgeFileMemo, len(cache.previous)+len(materials))
	for k, v := range cache.previous {
		previous[k] = v
	}
	for k, v := range materials {
		previous[k] = v
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.knowledgeLocalBindingCurrentLocked(c, binding) {
		return fmt.Errorf("local cursor workspace changed or locked")
	}
	cache.discovery[key], cache.previous = v, previous
	return nil
}

// Commit only after a successful scan and final scope/cancellation checks.
func (a *App) knowledgeLocalCommit(ctx context.Context, cache *knowledgeScanCache, epoch uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.knowledgeContextErr(ctx) != nil || cache.err != nil || epoch != a.wsRevision || a.settings.UserPasswordHash != "" && a.loadLockStateLocked().Locked {
		return fmt.Errorf("local cursor candidate cancelled, changed or locked")
	}
	for _, c := range cache.localCheckpoints {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		binding := a.knowledgeLocalBindingLocked(c)
		encoded, err := func() ([]byte, error) {
			a.mu.Unlock()
			defer a.mu.Lock()
			d := localPayload(binding.identity, c.View, cache.files, c.Area.location)
			return encodeKnowledgeLocalCursor(d, binding.key)
		}()
		if err != nil {
			zeroBytes(binding.key)
			return err
		}
		current := epoch == a.wsRevision && a.knowledgeLocalBindingCurrentLocked(c, binding)
		zeroBytes(binding.key)
		if !current || cache.err != nil || a.knowledgeContextErr(ctx) != nil {
			return fmt.Errorf("local cursor candidate cancelled, changed or locked")
		}
		if err := writeKnowledgeLocalCursor(binding.file, encoded); err != nil {
			return err
		}
	}
	return nil
}

// ── knowledge_local_failure.go ──
const knowledgeLocalFallbackMaxNodes = knowledgeDiscoveryMaxEntries + 1200
const knowledgeLocalFallbackMaxEdges = 6500

func localReadFailureKind(err error) string {
	if errors.Is(err, syscall.EIO) {
		return "io"
	}
	if errors.Is(err, os.ErrPermission) {
		return "permission"
	}
	if errors.Is(err, os.ErrNotExist) {
		return "changed"
	}
	return "read"
}
func localReadFailureMessage(kind string) string {
	switch kind {
	case "io":
		return localReadUnavailableMessage(syscall.EIO)
	case "permission":
		return localReadUnavailableMessage(os.ErrPermission)
	case "changed":
		return localReadUnavailableMessage(os.ErrNotExist)
	default:
		return localReadUnavailableMessage(nil)
	}
}

func localReadUnavailableMessage(err error) string {
	if errors.Is(err, syscall.EIO) {
		return "本机文件正文读取发生 I/O 错误；云盘占位文件请先下载到本机"
	}
	if errors.Is(err, os.ErrPermission) {
		return "本地来源读取被拒绝，请检查目录权限"
	}
	if errors.Is(err, os.ErrNotExist) {
		return "本地来源目录或文件已变化，等待重新扫描"
	}
	return "本地来源本轮读取未完成，请检查目录和索引范围"
}

// Keep validated prefix nodes and same-origin prior observations. A failed
// source is never rebound; old slices and their coverage remain immutable.
func (c *knowledgeScanCache) localSourceFailure(g *knowledgeGraph, ar knowledgeArea, message string, coverage *knowledgeCoverage) {
	freshFiles := map[string]bool{}
	seen := map[string]knowledgeNode{}
	areaCount := 0
	for _, n := range g.Nodes {
		seen[n.ID] = n
		if n.Region == ar.region() {
			areaCount++
			if n.Kind == "file" {
				freshFiles[n.ID] = true
			}
		}
	}
	retained, clipped := 0, false
	if c != nil && c.priorGraph != nil && c.priorGraph.Workspace == g.Workspace {
		// Parent files first: do not retain stale symbols for a file freshly read in
		// this candidate, or a symbol whose parent did not fit the retained catalogue.
		for pass := 0; pass < 2; pass++ {
			for _, n := range c.priorGraph.Nodes {
				_, exists := seen[n.ID]
				if n.Region != ar.region() || n.Origin != ar.origin || n.Root != ar.root || n.Source != ar.source || exists {
					continue
				}
				if (n.Kind == "symbol") != (pass == 1) {
					continue
				}
				if n.Kind == "symbol" {
					if _, parent := seen[n.ParentFile]; !parent || freshFiles[n.ParentFile] {
						continue
					}
				}
				if areaCount >= knowledgeLocalFallbackMaxNodes {
					clipped = true
					continue
				}
				g.Nodes = append(g.Nodes, n)
				seen[n.ID] = n
				retained++
				areaCount++
			}
		}
		edgeSet := map[string]bool{}
		for _, e := range g.Edges {
			edgeSet[knowledgeEdgeKey(e)] = true
		}
		// Restore old evidence only when both endpoint observations are unchanged.
		// A fresh text/version must not inherit a relation proved by its old contents.
		compatible := map[string]bool{}
		for _, old := range c.priorGraph.Nodes {
			if now, ok := seen[old.ID]; ok && reflect.DeepEqual(old, now) && old.Region == ar.region() && old.Origin == ar.origin {
				compatible[old.ID] = true
			}
		}
		for _, e := range c.priorGraph.Edges {
			key := knowledgeEdgeKey(e)
			if compatible[e.From] && compatible[e.To] && !edgeSet[key] {
				if len(g.Edges) >= knowledgeLocalFallbackMaxEdges {
					clipped = true
					break
				}
				g.Edges = append(g.Edges, e)
				edgeSet[key] = true
			}
		}
		if coverage == nil {
			for _, s := range c.priorGraph.Sources {
				if s.Region == ar.region() && s.Coverage != nil {
					copy := *s.Coverage
					copy.Reasons = append([]string(nil), copy.Reasons...)
					coverage = &copy
					break
				}
			}
		}
	}
	files, dirs, count := 0, 0, 0
	wantedMemos := map[string]bool{}
	for _, n := range g.Nodes {
		if n.Region == ar.region() {
			count++
			if n.Kind == "directory" {
				dirs++
			} else if n.Kind == "file" {
				files++
				wantedMemos[ar.location+"\x00"+n.Path] = true
			}
		}
	}
	state := "unavailable"
	if count > 0 {
		state = "partial"
		if retained > 0 {
			message += "；部分资料保留上次可用观察"
		} else {
			message += "；先显示本轮已读取部分"
		}
	}
	if clipped {
		message += "；缓存观察达到保留上限"
	}
	knowledgeSetSource(g, ar, state, message, count)
	g.Truncated = true
	g.Warnings = append(g.Warnings, ar.name+"："+message)
	if coverage != nil {
		copy := *coverage
		copy.Reasons = append([]string(nil), copy.Reasons...)
		copy.Files = files
		copy.Directories = dirs
		copy.TotalKnown = false
		copy.RefreshProgress = false
		reasons := []string{"source-unavailable"}
		if clipped {
			reasons = append(reasons, "cached-observations-limit")
		}
		for _, reason := range reasons {
			present := false
			for _, prior := range copy.Reasons {
				if prior == reason {
					present = true
				}
			}
			if !present {
				copy.Reasons = append(copy.Reasons, reason)
			}
		}
		for i := range g.Sources {
			if g.Sources[i].Region == ar.region() {
				g.Sources[i].Coverage = &copy
			}
		}
	}
	// Retain retry material only for admitted observations, so repeated failed
	// refreshes cannot accumulate an unbounded history of deleted file contents.
	if c != nil {
		for key := range wantedMemos {
			if memo, ok := c.previous[key]; ok {
				if _, exists := c.files[key]; !exists {
					c.files[key] = memo
				}
			}
		}
	}
}
