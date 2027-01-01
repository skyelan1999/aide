package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const knowledgeTimelineBytes = 8 << 20
const knowledgeTimelineEntries = 32
const knowledgeTimelinePlainBytes = 32 << 20

type knowledgeTimeSnapshot struct {
	ID       string                         `json:"id"`
	Observed string                         `json:"observed"`
	Digest   string                         `json:"digest"`
	Graph    knowledgeGraph                 `json:"graph"`
	AI       *knowledgeAIConclusionSnapshot `json:"ai,omitempty"`
}
type knowledgeTimeStore struct {
	Version          int                     `json:"version"`
	Workspace        string                  `json:"workspace"`
	Code             bool                    `json:"code"`
	Dropped          int                     `json:"dropped"`
	Snapshots        []knowledgeTimeSnapshot `json:"snapshots"`
	originalEnvelope string
	originalFile     os.FileInfo
	upgradeTo        int
	compressed       bool
}
type knowledgeTimeChange struct {
	Before *knowledgeNode `json:"before,omitempty"`
	After  *knowledgeNode `json:"after,omitempty"`
}
type knowledgeTimeComparison struct {
	Before       knowledgeTimeSnapshot         `json:"before"`
	After        knowledgeTimeSnapshot         `json:"after"`
	Added        []knowledgeNode               `json:"added"`
	Changed      []knowledgeTimeChange         `json:"changed"`
	Removed      []knowledgeNode               `json:"removed"`
	AddedEdges   []knowledgeEdge               `json:"addedEdges"`
	RemovedEdges []knowledgeEdge               `json:"removedEdges"`
	Conclusions  knowledgeConclusionComparison `json:"conclusions"`
}

func knowledgeTimeKey(token string) []byte {
	k := sha256.Sum256([]byte("aide-knowledge-timeline-v1\x00" + token))
	return k[:]
}
func knowledgeTimeFile(data, workspace string, code bool) string {
	return filepath.Join(data, "cache", "knowledge-timeline", hash([]byte(fmt.Sprintf("%s:%t", workspace, code)))+".json")
}
func loadKnowledgeTime(file, workspace string, code bool, key []byte) (knowledgeTimeStore, error) {
	out := knowledgeTimeStore{Version: 1, Workspace: workspace, Code: code, Snapshots: []knowledgeTimeSnapshot{}}
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return out, fmt.Errorf("知识历史不是可读取的普通文件")
	}
	f, err := os.Open(file)
	if err != nil {
		return out, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if err != nil || len(b) > 16<<20 {
		return out, fmt.Errorf("知识历史文件超出容量")
	}
	var envelope knowledgeVectorEnvelope
	if json.Unmarshal(b, &envelope) != nil || (envelope.Version != 1 && envelope.Version != 2) {
		return out, fmt.Errorf("知识历史封装损坏")
	}
	plain, err := openWithKey(key, envelope.Ciphertext, envelope.Nonce)
	if err != nil {
		return out, fmt.Errorf("知识历史解密失败；保留原文件")
	}
	defer zeroBytes(plain)
	limit := knowledgeTimelineBytes
	if envelope.Version == 2 {
		if len(b) > knowledgeTimelineBytes {
			return out, fmt.Errorf("知识历史压缩文件超出容量")
		}
		decoded, err := decompressKnowledgeTime(plain)
		if err != nil {
			return out, err
		}
		defer zeroBytes(decoded)
		plain = decoded
		limit = knowledgeTimelinePlainBytes
		out.compressed = true
	}
	if len(plain) > limit || json.Unmarshal(plain, &out) != nil || (out.Version < 1 || out.Version > 3) || out.Workspace != workspace || out.Code != code || out.Dropped < 0 || len(out.Snapshots) > knowledgeTimelineEntries {
		return out, fmt.Errorf("知识历史身份或格式无效；保留原文件")
	}
	seen := map[string]bool{}
	for _, s := range out.Snapshots {
		if s.ID == "" || seen[s.ID] || s.Graph.Workspace != workspace || len(s.Digest) != 64 {
			return out, fmt.Errorf("知识历史快照无效")
		}
		seen[s.ID] = true
		if s.AI != nil && (out.Version < 2 || s.AI.Version == 2 && out.Version < 3) {
			return out, fmt.Errorf("AI结论历史需要新版格式；保留原文件")
		}
		if err := validateKnowledgeAIHistory(s.AI, s.Graph); err != nil {
			return out, err
		}
	}
	out.originalEnvelope = hash(b)
	out.originalFile = info
	return out, nil
}

// Origin is a process-local citation guard, not a historical content change.
// Historical nodes deliberately cannot masquerade as live source citations.
func knowledgeTimeGraph(g knowledgeGraph) knowledgeGraph {
	g.Nodes = append([]knowledgeNode(nil), g.Nodes...)
	g.Edges = append([]knowledgeEdge(nil), g.Edges...)
	for i := range g.Nodes {
		g.Nodes[i].Origin = ""
	}
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID })
	g.Edges, _ = sortKnowledgeEdges(g.Edges)
	return g
}
func appendKnowledgeTime(store knowledgeTimeStore, g knowledgeGraph, now time.Time) (knowledgeTimeStore, bool, error) {
	return appendKnowledgeTimeAI(store, g, nil, now)
}
func appendKnowledgeTimeAI(store knowledgeTimeStore, g knowledgeGraph, ai *knowledgeAIConclusionSnapshot, now time.Time) (knowledgeTimeStore, bool, error) {
	next, compressed, err := prepareKnowledgeTime(store, g, ai, now)
	zeroBytes(compressed)
	return next, compressed != nil, err
}

// Reuse the exact compressed candidate that passed both retention budgets.
// A nil payload means this observation does not need a write.
func prepareKnowledgeTime(store knowledgeTimeStore, g knowledgeGraph, ai *knowledgeAIConclusionSnapshot, now time.Time) (knowledgeTimeStore, []byte, error) {
	g = knowledgeTimeGraph(g)
	if err := validateKnowledgeAIHistory(ai, g); err != nil {
		return store, nil, err
	}
	version := store.Version
	if ai != nil {
		version = max(version, 2)
		if ai.Version == 2 {
			version = 3
		}
	}
	if version > store.Version {
		store.upgradeTo = version
		store.Version = version
	}
	semantic, _ := json.Marshal(struct {
		Nodes []knowledgeNode
		Edges []knowledgeEdge
		Code  *knowledgeCodeSummary
		AI    *knowledgeAIConclusionSnapshot `json:"AI,omitempty"`
	}{g.Nodes, g.Edges, g.Code, ai})
	digest := hash(semantic)
	zeroBytes(semantic)
	if len(store.Snapshots) > 0 && store.Snapshots[len(store.Snapshots)-1].Digest == digest {
		return store, nil, nil
	}
	observed := now.UTC().Format(time.RFC3339Nano)
	snapshot := knowledgeTimeSnapshot{ID: "H" + hash([]byte(digest + observed))[:24], Observed: observed, Digest: digest, Graph: g, AI: ai}
	// Build a new slice so a failed write cannot mutate the caller's loaded history.
	store.Snapshots = append(append([]knowledgeTimeSnapshot(nil), store.Snapshots...), snapshot)
	for {
		raw, err := json.Marshal(store)
		if err != nil {
			return store, nil, err
		}
		if len(store.Snapshots) <= knowledgeTimelineEntries && len(raw) <= knowledgeTimelinePlainBytes {
			compressed, err := compressKnowledgeTime(raw)
			zeroBytes(raw)
			if err != nil {
				return store, nil, err
			}
			if knowledgeTimeEnvelopeSize(len(compressed)) <= knowledgeTimelineBytes {
				return store, compressed, nil
			}
			zeroBytes(compressed)
		} else {
			zeroBytes(raw)
		}
		if len(store.Snapshots) == 1 {
			return store, nil, fmt.Errorf("单次索引快照超过知识历史容量；现有历史保留")
		}
		store.Snapshots = store.Snapshots[1:]
		store.Dropped++
	}
}
func saveKnowledgeTime(file string, store knowledgeTimeStore, key []byte) error {
	plain, err := json.Marshal(store)
	if err != nil {
		return err
	}
	defer zeroBytes(plain)
	if len(plain) > knowledgeTimelinePlainBytes {
		return fmt.Errorf("知识历史超出容量")
	}
	compressed, err := compressKnowledgeTime(plain)
	if err != nil {
		return err
	}
	defer zeroBytes(compressed)
	raw, err := encodeKnowledgeTime(compressed, key)
	if err != nil {
		return err
	}
	return writeKnowledgeTime(file, store, raw)
}

func encodeKnowledgeTime(compressed, key []byte) ([]byte, error) {
	if knowledgeTimeEnvelopeSize(len(compressed)) > knowledgeTimelineBytes {
		return nil, fmt.Errorf("知识历史压缩文件超出容量")
	}
	ct, nonce, err := sealWithKey(key, compressed)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(knowledgeVectorEnvelope{2, ct, nonce}, "", "  ")
}

func writeKnowledgeTime(file string, store knowledgeTimeStore, raw []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if info, e := os.Lstat(dir); e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("知识历史目录无效")
	}
	if info, e := os.Lstat(file); e == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("知识历史目标无效")
	}
	if store.originalEnvelope != "" && !store.compressed {
		if err := backupKnowledgeTimeUpgrade(file, store.originalEnvelope, 4); err != nil {
			return err
		}
	}
	if store.upgradeTo != 0 {
		if err := backupKnowledgeTimeUpgrade(file, store.originalEnvelope, store.upgradeTo); err != nil {
			return err
		}
	}
	return atomicJSONBytes(file, raw)
}

// The catalogue scan gate serializes recorders. Capture the bounded session
// evidence under a.mu, then release it for the history codec and graph work.
func (a *App) recordKnowledgeTime(g knowledgeGraph, code bool, epoch uint64) error {
	a.mu.Lock()
	workspace, revision, _, binding := a.knowledgeUpdatesIdentityLocked()
	if epoch != revision || g.Workspace != workspace {
		a.mu.Unlock()
		return fmt.Errorf("工作区已变化，未保存知识历史")
	}
	lock := a.loadLockStateLocked()
	if a.settings.UserPasswordHash != "" && lock.Locked {
		a.mu.Unlock()
		return nil
	}
	file := knowledgeTimeFile(a.dataPath, g.Workspace, code)
	key := knowledgeTimeKey(a.token)
	ai := captureKnowledgeAIConclusions(g, a.sessions, a.wsID())
	a.mu.Unlock()
	defer zeroBytes(key)

	store, err := loadKnowledgeTime(file, g.Workspace, code, key)
	if err != nil {
		return err
	}
	store, compressed, err := prepareKnowledgeTime(store, g, ai, time.Now())
	if err != nil || compressed == nil {
		return err
	}
	defer zeroBytes(compressed)
	raw, err := encodeKnowledgeTime(compressed, key)
	if err != nil {
		return err
	}
	return a.commitKnowledgeTime(file, store, raw, binding, lock.Gen)
}

func (a *App) commitKnowledgeTime(file string, store knowledgeTimeStore, raw []byte, binding string, lockGen int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if lock := a.loadLockStateLocked(); lock.Gen != lockGen || a.settings.UserPasswordHash != "" && lock.Locked {
		return nil
	}
	_, _, _, current := a.knowledgeUpdatesIdentityLocked()
	if current != binding || file != knowledgeTimeFile(a.dataPath, store.Workspace, store.Code) {
		return fmt.Errorf("工作区已变化，未保存知识历史")
	}
	// Never overwrite a replaced history or resurrect one cleared during encoding.
	info, err := os.Lstat(file)
	if store.originalFile == nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("知识历史已变化，未保存本轮快照")
		}
	} else if err != nil || !os.SameFile(store.originalFile, info) || store.originalFile.Size() != info.Size() || !store.originalFile.ModTime().Equal(info.ModTime()) {
		return fmt.Errorf("知识历史已变化，未保存本轮快照")
	}
	return writeKnowledgeTime(file, store, raw)
}
func compareKnowledgeTime(before, after knowledgeTimeSnapshot) knowledgeTimeComparison {
	out := knowledgeTimeComparison{Before: before, After: after, Added: []knowledgeNode{}, Changed: []knowledgeTimeChange{}, Removed: []knowledgeNode{}, AddedEdges: []knowledgeEdge{}, RemovedEdges: []knowledgeEdge{}}
	out.Conclusions = compareKnowledgeConclusions(before.Graph, after.Graph)
	appendKnowledgeAIComparison(&out.Conclusions, before.AI, after.AI, before.Graph.Workspace)
	appendKnowledgeConclusionEvidence(&out.Conclusions, before, after)
	old := map[string]knowledgeNode{}
	current := map[string]bool{}
	for _, n := range before.Graph.Nodes {
		old[n.ID] = n
	}
	for _, n := range after.Graph.Nodes {
		current[n.ID] = true
		if prev, ok := old[n.ID]; !ok {
			out.Added = append(out.Added, n)
		} else {
			a, _ := json.Marshal(prev)
			b, _ := json.Marshal(n)
			if string(a) != string(b) {
				prevCopy, nextCopy := prev, n
				out.Changed = append(out.Changed, knowledgeTimeChange{&prevCopy, &nextCopy})
			}
		}
	}
	for _, n := range before.Graph.Nodes {
		if !current[n.ID] {
			out.Removed = append(out.Removed, n)
		}
	}
	oldEdges, nextEdges := map[string]bool{}, map[string]bool{}
	for _, e := range before.Graph.Edges {
		oldEdges[knowledgeEdgeKey(e)] = true
	}
	for _, e := range after.Graph.Edges {
		nextEdges[knowledgeEdgeKey(e)] = true
		if !oldEdges[knowledgeEdgeKey(e)] {
			out.AddedEdges = append(out.AddedEdges, e)
		}
	}
	for _, e := range before.Graph.Edges {
		if !nextEdges[knowledgeEdgeKey(e)] {
			out.RemovedEdges = append(out.RemovedEdges, e)
		}
	}
	// Keep historical coverage/code diagnostics but avoid returning two redundant full graphs.
	out.Before.Graph.Nodes = nil
	out.Before.Graph.Edges = nil
	out.Before.AI = nil
	out.After.Graph.Nodes = nil
	out.After.Graph.Edges = nil
	out.After.AI = nil
	return out
}
func (a *App) knowledgeTimeline(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	workspace := r.URL.Query().Get("workspace")
	code := r.URL.Query().Get("code") == "1"
	var query struct {
		Before string `json:"before"`
		After  string `json:"after"`
	}
	if r.Method == "POST" {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		d.DisallowUnknownFields()
		if d.Decode(&query) != nil || query.Before == "" || query.After == "" || len(query.Before) > 64 || len(query.After) > 64 {
			fail(w, 400, fmt.Errorf("历史比较参数无效"))
			return
		}
		if d.Decode(&struct{}{}) != io.EOF {
			fail(w, 400, fmt.Errorf("历史比较只接受一个对象"))
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.settings.UserPasswordHash != "" && a.loadLockStateLocked().Locked {
		fail(w, 423, fmt.Errorf("请先解锁工作台"))
		return
	}
	if workspace == "" || workspace != knowledgeID(a.wsID(), "scope", "", ".") {
		fail(w, 409, fmt.Errorf("工作区已变化，请重新同步星图"))
		return
	}
	store, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, code), workspace, code, knowledgeTimeKey(a.token))
	if err != nil {
		fail(w, 500, err)
		return
	}
	if r.Method == "POST" {
		var before, after *knowledgeTimeSnapshot
		for i := range store.Snapshots {
			s := &store.Snapshots[i]
			if s.ID == query.Before {
				before = s
			}
			if s.ID == query.After {
				after = s
			}
		}
		if before == nil || after == nil {
			fail(w, 404, fmt.Errorf("历史快照不存在或已超出保留范围"))
			return
		}
		comparison := compareKnowledgeTime(*before, *after)
		topics, e := loadKnowledgeTopics(knowledgeTopicFile(a.dataPath, workspace, code), workspace, code, knowledgeTopicKey(a.token))
		if e != nil {
			comparison.Conclusions.ManualState = "unavailable"
		} else {
			appendKnowledgeManualTopics(&comparison.Conclusions, *before, *after, topics)
		}
		jsonOut(w, 200, comparison)
		return
	}
	entries := []map[string]any{}
	for _, s := range store.Snapshots {
		entries = append(entries, map[string]any{"id": s.ID, "observed": s.Observed, "digest": s.Digest, "nodes": len(s.Graph.Nodes), "edges": len(s.Graph.Edges), "truncated": s.Graph.Truncated, "sources": s.Graph.Sources, "warnings": s.Graph.Warnings})
	}
	encoding := "aes-gcm"
	if store.compressed {
		encoding = "gzip-aes-gcm"
	}
	jsonOut(w, 200, map[string]any{"workspace": workspace, "code": code, "entries": entries, "dropped": store.Dropped, "limit": knowledgeTimelineEntries, "bytesLimit": knowledgeTimelineBytes, "plainBytesLimit": knowledgeTimelinePlainBytes, "storageEncoding": encoding})
}

// ── knowledge_timeline_codec.go ──
// Keep the vector-cache codec unchanged. Timeline envelope v2 compresses before
// encryption; its expanded JSON and physical file have independent hard limits.
func compressKnowledgeTime(plain []byte) ([]byte, error) {
	var b bytes.Buffer
	w, err := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err = w.Write(plain); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func decompressKnowledgeTime(compressed []byte) ([]byte, error) {
	b := bytes.NewReader(compressed)
	r, err := gzip.NewReader(b)
	if err != nil {
		return nil, fmt.Errorf("知识历史压缩格式损坏；保留原文件")
	}
	r.Multistream(false)
	plain, readErr := io.ReadAll(io.LimitReader(r, knowledgeTimelinePlainBytes+1))
	closeErr := r.Close()
	if readErr != nil || closeErr != nil || b.Len() != 0 || len(plain) > knowledgeTimelinePlainBytes {
		zeroBytes(plain)
		return nil, fmt.Errorf("知识历史解压失败或超出容量；保留原文件")
	}
	return plain, nil
}

func knowledgeTimeEnvelopeSize(compressedBytes int) int {
	// JSON has base64 ciphertext (GCM adds 16 bytes) and a 12-byte nonce.
	header, _ := json.Marshal(knowledgeVectorEnvelope{Version: 2, Ciphertext: []byte{}, Nonce: make([]byte, 12)})
	return len(header) + ((compressedBytes+16+2)/3)*4
}
