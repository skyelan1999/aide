package server

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

type knowledgeNodeConclusionChange struct {
	Node       string                           `json:"node"`
	Path       string                           `json:"path,omitempty"`
	Root       string                           `json:"root,omitempty"`
	Source     string                           `json:"source,omitempty"`
	Region     string                           `json:"region,omitempty"`
	SourceKind string                           `json:"sourceKind,omitempty"`
	Session    string                           `json:"session,omitempty"`
	BeforeAI   *knowledgeAIConclusionProvenance `json:"beforeAI,omitempty"`
	AfterAI    *knowledgeAIConclusionProvenance `json:"afterAI,omitempty"`
	Change     knowledgeConclusionChange        `json:"change"`
}
type knowledgeConclusionComparison struct {
	Version        int                                   `json:"version"`
	State          string                                `json:"state"`
	Changes        []knowledgeNodeConclusionChange       `json:"changes"`
	Sources        int                                   `json:"sources"`
	UnknownSources int                                   `json:"unknownSources"`
	Truncated      bool                                  `json:"truncated"`
	AIState        string                                `json:"aiState"`
	EvidenceState  string                                `json:"evidenceState"`
	Evidence       []knowledgeConclusionEvidenceChange   `json:"evidence"`
	ManualState    string                                `json:"manualState"`
	Manual         []knowledgeManualConclusionComparison `json:"manual"`
}

func knowledgeConclusionDocument(n knowledgeNode) bool {
	ext := strings.ToLower(n.Format)
	if ext == "" {
		ext = strings.ToLower(path.Ext(n.Path))
	}
	return n.Kind == "file" && (ext == ".md" || ext == ".markdown")
}

// The initial document phase reuses historical saved text only. It performs
// no current-source reads and never attributes mixed session text to an AI.
func compareKnowledgeConclusions(before, after knowledgeGraph) knowledgeConclusionComparison {
	out := knowledgeConclusionComparison{Version: 1, State: "partial_document_phase", Changes: []knowledgeNodeConclusionChange{}, AIState: "not_captured", EvidenceState: "not_captured"}
	old, current := map[string]knowledgeNode{}, map[string]knowledgeNode{}
	counts := map[string]int{}
	for _, n := range before.Nodes {
		old[n.ID] = n
		counts["before:"+n.ID]++
	}
	for _, n := range after.Nodes {
		current[n.ID] = n
		counts["after:"+n.ID]++
	}
	used := 0
	blockedSources := func(g knowledgeGraph) map[string]bool {
		blocked := map[string]bool{}
		for _, source := range g.Sources {
			region := source.Region
			if region == "" {
				region = source.ID
			}
			if source.State == "unavailable" || source.State == "disabled" {
				blocked[region] = true
			}
		}
		return blocked
	}
	oldBlocked, newBlocked := blockedSources(before), blockedSources(after)
	capture := func(n knowledgeNode, exists bool, blocked map[string]bool) *knowledgeConclusionSet {
		if !exists || !knowledgeConclusionDocument(n) {
			return nil
		}
		region := n.Region
		if region == "" {
			region = n.Root
			if n.Source != "" {
				region = "source:" + n.Source
			}
		}
		if blocked[region] {
			out.UnknownSources++
			return &knowledgeConclusionSet{Version: 1, Items: []knowledgeConclusion{}, Partial: true, Warnings: []string{"source_unavailable"}}
		}
		if n.ReadState != "" && n.ReadState != "ready" {
			out.UnknownSources++
			return &knowledgeConclusionSet{Version: 1, Items: []knowledgeConclusion{}, Partial: true, Warnings: []string{"source_not_ready"}}
		}
		bytes := min(len(n.Text), knowledgeConclusionScanBytes)
		if used+bytes > 256<<10 {
			out.UnknownSources++
			out.Truncated = true
			return nil
		}
		used += bytes
		complete := int64(len(n.Text)) == n.Size && (n.Size > 0 || n.ReadState == "ready")
		set := extractKnowledgeConclusions(n.Text, complete)
		if set.Partial {
			out.UnknownSources++
		}
		return &set
	}
	appendChanges := func(n knowledgeNode, changes []knowledgeConclusionChange) {
		for _, change := range changes {
			if len(out.Changes) >= 128 {
				out.Truncated = true
				return
			}
			out.Changes = append(out.Changes, knowledgeNodeConclusionChange{Node: n.ID, Path: n.Path, Root: n.Root, Source: n.Source, Region: n.Region, SourceKind: "document", Change: change})
		}
	}
	for _, n := range after.Nodes {
		previous, exists := old[n.ID]
		if !knowledgeConclusionDocument(n) && !knowledgeConclusionDocument(previous) {
			continue
		}
		out.Sources++
		if counts["after:"+n.ID] > 1 || counts["before:"+n.ID] > 1 || exists && (n.Root != previous.Root || n.Source != previous.Source || n.Region != previous.Region || n.Path != previous.Path) {
			out.UnknownSources++
			appendChanges(n, []knowledgeConclusionChange{{Kind: "unknown", Reason: "source_identity_ambiguous"}})
			continue
		}
		appendChanges(n, compareKnowledgeConclusionSets(capture(previous, exists, oldBlocked), capture(n, true, newBlocked)))
	}
	for _, n := range before.Nodes {
		if _, exists := current[n.ID]; !exists && knowledgeConclusionDocument(n) {
			out.Sources++
			appendChanges(n, compareKnowledgeConclusionSets(capture(n, true, oldBlocked), nil))
		}
	}
	return out
}

// ── knowledge_conclusion_body.go ──
// Text is an exact, bounded prefix of a persisted assistant message. Bytes is
// the original byte length, not a hash or assertion about an unseen suffix.
type knowledgeAIReplyBody struct {
	Text        string `json:"text"`
	Hash        string `json:"hash"`
	SourceBytes int    `json:"sourceBytes"`
	Complete    bool   `json:"complete"`
}

func knowledgeAIHistoryByteLimit(version int) int {
	if version == 2 {
		// 256 KiB source bytes can require 1.5 MiB of JSON escaping. Existing
		// 64 KiB conclusion metadata and the 8 MiB whole-history limit remain.
		return 2 << 20
	}
	return 72 << 10
}

func validateKnowledgeAIReplyBody(version int, r knowledgeAIConclusionRecord) bool {
	if version == 1 {
		return r.Body == nil
	}
	b := r.Body
	if b == nil || len(b.Text) == 0 || len(b.Text) > knowledgeConclusionScanBytes || !utf8.ValidString(b.Text) || b.SourceBytes < len(b.Text) || b.Hash != hash([]byte(b.Text)) || b.Complete != (b.SourceBytes == len(b.Text) && r.Status == "completed") {
		return false
	}
	if r.Unclassified && r.ReplyExcerpt != conclusionBytePrefix(b.Text, knowledgeConclusionTextBytes) {
		return false
	}
	for _, c := range r.Conclusions.Items {
		if c.SourceHash != b.Hash {
			return false
		}
	}
	return true
}

// Chunks remain exact source substrings. Prefer line boundaries so ordinary
// paragraphs are not split; a single oversized line is split at UTF-8 bounds.
// Chunk offsets are bytes only for stable identity; selection still uses UTF16.
func knowledgeBodyChunks(text, key, heading string, complete bool) []knowledgeConclusion {
	out := []knowledgeConclusion{}
	sourceHash, line := hash([]byte(text)), 1
	for start := 0; start < len(text); {
		chunk := conclusionBytePrefix(text[start:], knowledgeConclusionTextBytes)
		if start+len(chunk) < len(text) {
			if end := strings.LastIndexByte(chunk, '\n'); end >= len(chunk)/2 {
				chunk = chunk[:end+1]
			}
		}
		out = append(out, knowledgeConclusion{Key: fmt.Sprintf("%s:%d", key, start), Heading: fmt.Sprintf("%s · 第%d段", heading, len(out)+1), HeadingLine: line, Line: line, EndLine: line + strings.Count(strings.TrimSuffix(chunk, "\n"), "\n"), Text: chunk, TextHash: hash([]byte(chunk)), SourceHash: sourceHash, Partial: !complete || len(chunk) < len(text)})
		start += len(chunk)
		line += strings.Count(chunk, "\n")
	}
	return out
}

// ── knowledge_conclusion_migration.go ──
// Preserve encrypted prior-format bytes before a payload2/3 or compressed-envelope write.
// Marker4 names the gzip envelope backup, not a payload version. A stale migration cannot
// replace a newer file, and an existing backup is never overwritten.
func backupKnowledgeTimeUpgrade(file, expected string, version int) error {
	if version != 2 && version != 3 && version != 4 {
		return fmt.Errorf("知识历史升级版本无效")
	}
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		if expected != "" {
			return fmt.Errorf("知识历史迁移前原文件已移除；不重建旧历史")
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("知识历史升级源无效；保留原文件")
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil || len(raw) > 16<<20 {
		return fmt.Errorf("知识历史升级备份读取失败；保留原文件")
	}
	if expected == "" || hash(raw) != expected {
		return fmt.Errorf("知识历史迁移前版本已变化，请重新读取；保留原文件")
	}
	label := "ai-v2"
	if version == 3 {
		label = "body-v3"
	}
	if version == 4 {
		label = "gzip-v2"
	}
	backup := file + ".before-" + label + "-" + expected[:12] + ".json"
	if existing, err := os.Lstat(backup); err == nil {
		if !existing.Mode().IsRegular() || existing.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("知识历史升级备份目标无效")
		}
		previousFile, err := os.Open(backup)
		if err != nil {
			return err
		}
		previous, err := io.ReadAll(io.LimitReader(previousFile, (16<<20)+1))
		closeErr := previousFile.Close()
		if err != nil || closeErr != nil || len(previous) > 16<<20 || hash(previous) != expected {
			return fmt.Errorf("知识历史升级备份不一致；保留原文件")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	out, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	created, _ := out.Stat()
	_, writeErr := out.Write(raw)
	if writeErr == nil {
		writeErr = out.Sync()
	}
	closeErr = out.Close()
	if writeErr != nil || closeErr != nil {
		if current, e := os.Lstat(backup); e == nil && created != nil && os.SameFile(created, current) {
			_ = os.Remove(backup)
		}
		return fmt.Errorf("知识历史升级备份写入失败；保留原文件")
	}
	return nil
}

// ── knowledge_conclusion_topics_compare.go ──
type knowledgeManualConclusionComparison struct {
	ID              string                              `json:"id"`
	Label           string                              `json:"label"`
	Alignment       string                              `json:"alignment"`
	State           string                              `json:"state"`
	TextChanged     bool                                `json:"textChanged"`
	HeadingChanged  bool                                `json:"headingChanged"`
	PositionChanged bool                                `json:"positionChanged"`
	SourceChanged   bool                                `json:"sourceChanged"`
	Before          *knowledgeConclusionSelection       `json:"before,omitempty"`
	After           *knowledgeConclusionSelection       `json:"after,omitempty"`
	Evidence        []knowledgeConclusionEvidenceChange `json:"evidence"`
}

func knowledgeSelectionEvidenceItem(id string, m knowledgeConclusionSelection) knowledgeConclusionEvidenceItem {
	c := m.Candidate
	kind := "file"
	if c.Session != "" {
		kind = "session"
	}
	return knowledgeConclusionEvidenceItem{identity: id, node: knowledgeNode{ID: c.Node, Kind: kind, Root: c.Root, Source: c.Source, Region: c.Region, Path: c.Path, Session: c.Session}, session: c.Session, sourceKind: c.SourceKind, conclusion: c.Quote, bound: true, manual: true, ai: c.AI, selection: &m}
}
func appendKnowledgeManualTopics(out *knowledgeConclusionComparison, before, after knowledgeTimeSnapshot, topics knowledgeConclusionTopics) {
	out.Manual = []knowledgeManualConclusionComparison{}
	if before.Graph.Workspace != after.Graph.Workspace || topics.Workspace != before.Graph.Workspace {
		out.ManualState = "workspace_identity_unknown"
		return
	}
	out.ManualState = "explicit_user_alignment"
	oldIndex, nextIndex := newKnowledgeConclusionReferenceIndex(before.Graph), newKnowledgeConclusionReferenceIndex(after.Graph)
	used := 0
	for _, topic := range topics.Topics {
		if topic.Disabled {
			continue
		}
		r := knowledgeManualConclusionComparison{ID: topic.ID, Label: topic.Label, Alignment: "explicit_user", State: "not_aligned_for_pair", Evidence: []knowledgeConclusionEvidenceChange{}}
		for _, member := range topic.Members {
			m := member
			if m.Pick.Snapshot == before.ID {
				r.Before = &m
			}
			if m.Pick.Snapshot == after.ID {
				r.After = &m
			}
		}
		if r.Before == nil && r.After == nil {
			continue
		}
		if r.Before != nil && r.After != nil {
			if !knowledgeTopicSelectionCurrent(before, *r.Before) || !knowledgeTopicSelectionCurrent(after, *r.After) {
				r.State = "anchor_mismatch"
			} else {
				r.State = "selected_excerpts_compared"
				a, b := r.Before.Candidate, r.After.Candidate
				r.TextChanged = a.Quote.TextHash != b.Quote.TextHash
				aHead, _ := json.Marshal(a.Quote.HeadingPath)
				bHead, _ := json.Marshal(b.Quote.HeadingPath)
				r.HeadingChanged = a.Quote.Heading != b.Quote.Heading || string(aHead) != string(bHead)
				r.PositionChanged = a.Quote.Line != b.Quote.Line || a.Quote.EndLine != b.Quote.EndLine || r.Before.Pick.Start != r.After.Pick.Start || r.Before.Pick.End != r.After.Pick.End
				r.SourceChanged = a.Node != b.Node || a.Root != b.Root || a.Source != b.Source || a.Region != b.Region || a.Path != b.Path || a.Session != b.Session || a.SourceKind != b.SourceKind
				if a.AI != nil && b.AI != nil && (a.AI.Run != b.AI.Run || a.AI.QuestionHash != b.AI.QuestionHash) {
					r.SourceChanged = true
				}
				evidence := knowledgeConclusionComparison{Evidence: []knowledgeConclusionEvidenceChange{}}
				compareKnowledgeEvidenceItems(&evidence, before, after, []knowledgeConclusionEvidenceItem{knowledgeSelectionEvidenceItem(topic.ID, *r.Before)}, []knowledgeConclusionEvidenceItem{knowledgeSelectionEvidenceItem(topic.ID, *r.After)}, oldIndex, nextIndex)
				r.Evidence = evidence.Evidence
				if evidence.Truncated {
					out.ManualState = "partial_explicit_user_alignment"
				}
			}
		}
		raw, _ := json.Marshal(r)
		used += len(raw)
		if used > 512<<10 {
			out.ManualState = "partial_explicit_user_alignment"
			out.Truncated = true
			break
		}
		out.Manual = append(out.Manual, r)
	}
}
