package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ── knowledge_conclusions.go ──
const knowledgeConclusionScanBytes = 64 << 10
const knowledgeConclusionTextBytes = 4 << 10
const knowledgeConclusionItems = 16

// Hashes describe saved excerpts, never an unobserved complete source.
type knowledgeConclusion struct {
	Key         string   `json:"key"`
	Heading     string   `json:"heading"`
	HeadingPath []string `json:"headingPath"`
	HeadingLine int      `json:"headingLine"`
	Line        int      `json:"line"`
	EndLine     int      `json:"endLine"`
	Text        string   `json:"text"`
	TextHash    string   `json:"textHash"`
	SourceHash  string   `json:"sourceExcerptHash"`
	Partial     bool     `json:"partial,omitempty"`
	Ambiguous   bool     `json:"ambiguous,omitempty"`
}
type knowledgeConclusionSet struct {
	Version  int                   `json:"version"`
	Items    []knowledgeConclusion `json:"items"`
	Partial  bool                  `json:"partial"`
	Warnings []string              `json:"warnings"`
}
type knowledgeConclusionChange struct {
	Kind   string               `json:"kind"`
	Reason string               `json:"reason,omitempty"`
	Before *knowledgeConclusion `json:"before,omitempty"`
	After  *knowledgeConclusion `json:"after,omitempty"`
}

func conclusionBytePrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func conclusionTitle(title string) string {
	title = strings.TrimSpace(title)
	without := strings.TrimRight(title, "#")
	if len(without) < len(title) && (strings.HasSuffix(without, " ") || strings.HasSuffix(without, "\t")) {
		title = strings.TrimSpace(without)
	}
	return title
}

func explicitConclusionTitle(title string) bool {
	switch strings.ToLower(title) {
	case "结论", "主要结论", "最终结论", "结论与依据", "结论与证据", "结论与建议", "总结", "conclusion", "conclusions", "summary":
		return true
	}
	return false
}

func conclusionATX(line string) (int, string, bool) {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 || strings.HasPrefix(line, "\t") {
		return 0, "", false
	}
	line = line[indent:]
	count := len(line) - len(strings.TrimLeft(line, "#"))
	if count < 1 || count > 6 || len(line) > count && line[count] != ' ' && line[count] != '\t' {
		return 0, "", false
	}
	return count, conclusionTitle(line[count:]), true
}

func conclusionSetext(line string) int {
	if len(line)-len(strings.TrimLeft(line, " ")) > 3 || strings.HasPrefix(line, "\t") {
		return 0
	}
	line = strings.TrimSpace(line)
	if line != "" && strings.Trim(line, "=") == "" {
		return 1
	}
	if line != "" && strings.Trim(line, "-") == "" {
		return 2
	}
	return 0
}

// This is bounded explicit-section extraction, not semantic inference. HTML
// blocks are conservatively omitted and make capture partial.
func extractKnowledgeConclusions(text string, sourceComplete bool) knowledgeConclusionSet {
	out := knowledgeConclusionSet{Version: 1, Items: []knowledgeConclusion{}, Warnings: []string{}, Partial: !sourceComplete}
	if len(text) > knowledgeConclusionScanBytes {
		text = conclusionBytePrefix(text, knowledgeConclusionScanBytes)
		out.Partial = true
		out.Warnings = append(out.Warnings, "source_scan_limit")
	}
	if !utf8.ValidString(text) {
		out.Partial = true
		out.Warnings = append(out.Warnings, "invalid_utf8")
		return out
	}
	sourceHash := hash([]byte(text))
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	type heading struct {
		title             string
		level, line, body int
		path              []string
	}
	headings := []heading{}
	stack := []heading{}
	paragraph := []string{}
	paragraphLine := 0
	fence := byte(0)
	fenceLength := 0
	comment := false
	htmlBlock := false
	rawHTML := ""
	for i, line := range lines {
		if i == 0 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		trim := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if fence != 0 {
			if indent <= 3 && strings.HasPrefix(trim, string(fence)) {
				run := len(trim) - len(strings.TrimLeft(trim, string(fence)))
				if run >= fenceLength && strings.TrimSpace(trim[run:]) == "" {
					fence = 0
				}
			}
			continue
		}
		if comment {
			if strings.Contains(line, "-->") {
				comment = false
			}
			paragraph = nil
			continue
		}
		if strings.Contains(line, "<!--") {
			_, _, headingComment := conclusionATX(line)
			if headingComment || strings.Contains(line, "`") {
				out.Partial = true
				found := false
				for _, warning := range out.Warnings {
					if warning == "commented_heading_or_inline_code_unresolved" {
						found = true
					}
				}
				if !found {
					out.Warnings = append(out.Warnings, "commented_heading_or_inline_code_unresolved")
				}
			}
			comment = !strings.Contains(strings.SplitN(line, "<!--", 2)[1], "-->")
			paragraph = nil
			continue
		}
		if rawHTML != "" {
			if strings.Contains(strings.ToLower(line), "</"+rawHTML+">") {
				rawHTML = ""
			}
			paragraph = nil
			continue
		}
		if htmlBlock {
			if trim == "" {
				htmlBlock = false
			}
			paragraph = nil
			continue
		}
		if indent <= 3 && len(trim) >= 3 && (trim[0] == '`' || trim[0] == '~') {
			run := len(trim) - len(strings.TrimLeft(trim, string(trim[0])))
			if run >= 3 && (trim[0] != '`' || !strings.Contains(trim[run:], "`")) {
				fence, fenceLength = trim[0], run
				paragraph = nil
				continue
			}
		}
		if strings.HasPrefix(trim, "<") {
			out.Partial = true
			found := false
			for _, warning := range out.Warnings {
				if warning == "html_block_omitted" {
					found = true
				}
			}
			if !found {
				out.Warnings = append(out.Warnings, "html_block_omitted")
			}
			htmlBlock = true
			lower := strings.ToLower(trim)
			for _, name := range []string{"script", "style", "pre", "textarea"} {
				if (strings.HasPrefix(lower, "<"+name+">") || strings.HasPrefix(lower, "<"+name+" ")) && !strings.Contains(lower, "</"+name+">") {
					rawHTML = name
					htmlBlock = false
				}
			}
			paragraph = nil
			continue
		}
		if indent > 3 || strings.HasPrefix(line, "\t") || strings.HasPrefix(trim, ">") || trim == "" {
			paragraph = nil
			continue
		}
		level, title, ok := conclusionATX(line)
		headingLine, body := i+1, i+1
		if !ok && len(paragraph) > 0 {
			if level = conclusionSetext(line); level > 0 {
				title = strings.Join(paragraph, " ")
				headingLine = paragraphLine
				ok = true
			}
		}
		if ok {
			paragraph = nil
			if len(headings) >= 256 {
				out.Partial = true
				out.Warnings = append(out.Warnings, "heading_limit")
				lines = lines[:i]
				break
			}
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			path := []string{}
			for _, h := range stack {
				path = append(path, h.title)
			}
			path = append(path, title)
			h := heading{title, level, headingLine, body, path}
			headings = append(headings, h)
			stack = append(stack, h)
		} else {
			if len(paragraph) == 0 {
				paragraphLine = i + 1
			}
			paragraph = append(paragraph, trim)
		}
	}
	if comment {
		out.Partial = true
		out.Warnings = append(out.Warnings, "unterminated_comment")
	}
	counts := map[string]int{}
	for i, h := range headings {
		if !explicitConclusionTitle(h.title) {
			continue
		}
		if len(out.Items) >= knowledgeConclusionItems {
			out.Partial = true
			out.Warnings = append(out.Warnings, "conclusion_item_limit")
			break
		}
		end := len(lines)
		for _, next := range headings[i+1:] {
			if next.level <= h.level {
				end = next.line - 1
				break
			}
		}
		start := h.body
		for start < end && strings.TrimSpace(lines[start]) == "" {
			start++
		}
		for end > start && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		body := strings.Join(lines[start:end], "\n")
		clipped := conclusionBytePrefix(body, knowledgeConclusionTextBytes)
		encoded, _ := json.Marshal(h.path)
		base := hash(encoded)
		counts[base]++
		line, last := start+1, end
		if body == "" {
			line, last = h.line, h.line
		}
		out.Items = append(out.Items, knowledgeConclusion{Key: base + fmt.Sprintf(":%d", counts[base]), Heading: h.title, HeadingPath: h.path, HeadingLine: h.line, Line: line, EndLine: last, Text: clipped, TextHash: hash([]byte(clipped)), SourceHash: sourceHash, Partial: out.Partial || len(clipped) < len(body)})
	}
	for i := range out.Items {
		item := &out.Items[i]
		base := strings.Split(item.Key, ":")[0]
		item.Ambiguous = counts[base] > 1
		item.Partial = item.Partial || out.Partial
	}
	return out
}

func compareKnowledgeConclusionSets(before, after *knowledgeConclusionSet) []knowledgeConclusionChange {
	changes := []knowledgeConclusionChange{}
	old, current := map[string]knowledgeConclusion{}, map[string]knowledgeConclusion{}
	if before != nil && before.Version == 1 {
		for _, c := range before.Items {
			old[c.Key] = c
		}
	}
	if after != nil && after.Version == 1 {
		for _, c := range after.Items {
			current[c.Key] = c
		}
	}
	if after != nil {
		for _, c := range after.Items {
			previous, exists := old[c.Key]
			copy := c
			if c.Ambiguous || exists && previous.Ambiguous {
				changes = append(changes, knowledgeConclusionChange{Kind: "unknown", Reason: "duplicate_heading_identity", After: &copy})
				continue
			}
			if !exists {
				kind, reason := "added", "explicit_section_added"
				if before == nil || before.Version != 1 || before.Partial || after.Partial || c.Partial {
					kind, reason = "observed", "previous_capture_unknown"
				}
				changes = append(changes, knowledgeConclusionChange{Kind: kind, Reason: reason, After: &copy})
				continue
			}
			if previous.TextHash != c.TextHash {
				prev := previous
				kind, reason := "changed", "captured_text_changed"
				if previous.Partial || c.Partial {
					kind, reason = "unknown", "partial_capture_not_aligned"
				}
				changes = append(changes, knowledgeConclusionChange{Kind: kind, Reason: reason, Before: &prev, After: &copy})
			}
		}
	}
	if before != nil {
		for _, c := range before.Items {
			if _, exists := current[c.Key]; !exists {
				copy := c
				kind, reason := "removed", "explicit_section_missing"
				if c.Ambiguous || after == nil || after.Version != 1 || after.Partial {
					kind, reason = "unknown", "current_capture_incomplete"
				}
				changes = append(changes, knowledgeConclusionChange{Kind: kind, Reason: reason, Before: &copy})
			}
		}
	}
	return changes
}

// ── 选择：knowledge_conclusion_selection.go ──
type knowledgeConclusionCandidate struct {
	Code       bool                             `json:"code"`
	Token      string                           `json:"token"`
	Node       string                           `json:"node"`
	Path       string                           `json:"path,omitempty"`
	Root       string                           `json:"root,omitempty"`
	Source     string                           `json:"source,omitempty"`
	Region     string                           `json:"region,omitempty"`
	Session    string                           `json:"session,omitempty"`
	SourceKind string                           `json:"sourceKind"`
	AI         *knowledgeAIConclusionProvenance `json:"ai,omitempty"`
	Quote      knowledgeConclusion              `json:"quote"`
}
type knowledgeConclusionPick struct {
	Snapshot  string `json:"snapshot"`
	Node      string `json:"node"`
	Candidate string `json:"candidate"`
	Start     int    `json:"start"`
	End       int    `json:"end"`
}
type knowledgeConclusionSelection struct {
	Pick           knowledgeConclusionPick      `json:"pick"`
	Candidate      knowledgeConclusionCandidate `json:"candidate"`
	SourceTextHash string                       `json:"sourceTextHash"`
	Recorded       string                       `json:"recorded"`
}

func knowledgeCandidateToken(s knowledgeTimeSnapshot, c knowledgeConclusionCandidate) string {
	c.Token = ""
	raw, _ := json.Marshal(struct {
		Workspace, Snapshot, Digest string
		Candidate                   knowledgeConclusionCandidate
	}{s.Graph.Workspace, s.ID, s.Digest, c})
	return hash(raw)
}

// Return only historical excerpts. A node filter allows a source outside the
// first bounded page to be selected without reading any current file.
func knowledgeConclusionCandidates(s knowledgeTimeSnapshot, node string, code ...bool) ([]knowledgeConclusionCandidate, bool) {
	view := len(code) > 0 && code[0]
	filtered := s
	if node != "" {
		filtered.Graph.Nodes = nil
		for _, n := range s.Graph.Nodes {
			if n.ID == node {
				filtered.Graph.Nodes = append(filtered.Graph.Nodes, n)
			}
		}
		if s.AI != nil {
			ai := *s.AI
			ai.Records = nil
			for _, r := range s.AI.Records {
				if r.Node == node {
					ai.Records = append(ai.Records, r)
				}
			}
			filtered.AI = &ai
		}
	}
	items, partial := knowledgeConclusionEvidenceItems(filtered)
	// A source body is selectable even when it has no explicit conclusion.
	blocked := knowledgeConclusionUnavailable(filtered.Graph)
	counts := map[string]int{}
	for _, n := range filtered.Graph.Nodes {
		counts[n.ID]++
	}
	for _, n := range filtered.Graph.Nodes {
		if n.Kind != "file" {
			continue
		}
		if counts[n.ID] != 1 || n.Path == "" || !utf8.ValidString(n.Text) || n.ReadState != "" && n.ReadState != "ready" {
			partial = true
			continue
		}
		if n.Text == "" {
			if n.Size != 0 || n.ReadState != "ready" {
				partial = true
			}
			continue
		}
		region := n.Region
		if region == "" {
			region = n.Root
			if n.Source != "" {
				region = "source:" + n.Source
			}
		}
		if blocked[region] {
			partial = true
			continue
		}
		if len(items) >= 256 {
			partial = true
			break
		}
		text := conclusionBytePrefix(n.Text, knowledgeConclusionTextBytes)
		complete := int64(len(n.Text)) == n.Size && (n.Size > 0 || n.ReadState == "ready")
		heading := "文档摘录（未标记结论）"
		if !knowledgeConclusionDocument(n) {
			heading = "已保存文本摘录（非Markdown，行号为保存文本行）"
		}
		q := knowledgeConclusion{Key: "saved_document_excerpt", Heading: heading, HeadingLine: 1, Line: 1, EndLine: strings.Count(text, "\n") + 1, Text: text, TextHash: hash([]byte(text)), SourceHash: hash([]byte(n.Text)), Partial: !complete || len(text) < len(n.Text)}
		items = append(items, knowledgeConclusionEvidenceItem{node: n, sourceKind: "document_excerpt", conclusion: q})
		// Preserve the original first-excerpt identity for existing selections.
		// Additional chunks expose only bytes already present in this snapshot.
		body := conclusionBytePrefix(n.Text, knowledgeConclusionScanBytes)
		heading = fmt.Sprintf("文档历史正文（已保存%d字节）", len(body))
		if !knowledgeConclusionDocument(n) {
			heading = fmt.Sprintf("已保存文本正文（非Markdown，已保存%d字节，文本行号）", len(body))
		}
		if !complete || len(body) != len(n.Text) {
			heading += "（非完整记录）"
		}
		for _, chunk := range knowledgeBodyChunks(body, "saved_document_body", heading, complete && len(body) == len(n.Text)) {
			items = append(items, knowledgeConclusionEvidenceItem{node: n, sourceKind: "document_excerpt", conclusion: chunk})
		}
	}
	if filtered.AI != nil && validateKnowledgeAIHistory(filtered.AI, filtered.Graph) == nil {
		for _, r := range filtered.AI.Records {
			if r.Body == nil {
				continue // Legacy observations never acquire today's text.
			}
			heading := fmt.Sprintf("AI历史正文（已保存%d/%d字节）", len(r.Body.Text), r.Body.SourceBytes)
			if !r.Body.Complete {
				heading += "（非完整记录）"
			}
			for _, chunk := range knowledgeBodyChunks(r.Body.Text, "saved_assistant_body", heading, r.Body.Complete) {
				items = append(items, knowledgeConclusionEvidenceItem{node: knowledgeNode{ID: r.Node, Kind: "session", Region: "sessions", Session: r.Session}, session: r.Session, sourceKind: "assistant_reply", conclusion: chunk, ai: knowledgeAIProvenance(r)})
			}
		}
	}
	out := []knowledgeConclusionCandidate{}
	used := 0
	for _, item := range items {
		q := item.conclusion
		q.Heading = conclusionBytePrefix(q.Heading, 256)
		q.HeadingPath = append([]string(nil), q.HeadingPath...)
		for i := range q.HeadingPath {
			q.HeadingPath[i] = conclusionBytePrefix(q.HeadingPath[i], 256)
		}
		c := knowledgeConclusionCandidate{Node: item.node.ID, Path: item.node.Path, Root: item.node.Root, Source: item.node.Source, Region: item.node.Region, Session: item.session, SourceKind: item.sourceKind, AI: item.ai, Quote: q}
		invalid := false
		for _, value := range []string{c.Node, c.Path, c.Root, c.Source, c.Region, c.Session} {
			invalid = invalid || !utf8.ValidString(value)
		}
		if invalid {
			partial = true
			continue
		}
		if len(c.Path) > 4096 || len(c.Node) > 128 || len(c.Source) > 128 || len(c.Region) > 256 || len(c.Session) > 128 {
			partial = true
			continue
		}
		c.Code = view
		c.Token = knowledgeCandidateToken(s, c)
		raw, _ := json.Marshal(c)
		if len(out) >= 128 || used+len(raw) > 256<<10 {
			partial = true
			break
		}
		out = append(out, c)
		used += len(raw)
	}
	return out, partial
}

// Browser textarea offsets are UTF-16 units. Reject offsets inside a surrogate
// pair instead of rounding into another user's selected character.
func knowledgeConclusionUTF16(text string, start, end int) (string, bool) {
	if start < 0 || end <= start {
		return "", false
	}
	units, a, b := 0, -1, -1
	for i, r := range text {
		if units == start {
			a = i
		}
		if units == end {
			b = i
			break
		}
		if r > 0xffff {
			units += 2
		} else {
			units++
		}
	}
	if units == end && b < 0 {
		b = len(text)
	}
	if a < 0 || b < a || b > len(text) {
		return "", false
	}
	return text[a:b], true
}
func knowledgeConclusionSelect(s knowledgeTimeSnapshot, p knowledgeConclusionPick, recorded string, code ...bool) (knowledgeConclusionSelection, error) {
	view := len(code) > 0 && code[0]
	bad := func() (knowledgeConclusionSelection, error) {
		return knowledgeConclusionSelection{}, fmt.Errorf("片段身份或选择范围已变化，请重新读取")
	}
	if p.Snapshot != s.ID || p.Node == "" || len(p.Node) > 128 || len(p.Candidate) != 64 {
		return bad()
	}
	candidates, _ := knowledgeConclusionCandidates(s, p.Node, view)
	for _, c := range candidates {
		if c.Token == p.Candidate {
			text, ok := knowledgeConclusionUTF16(c.Quote.Text, p.Start, p.End)
			if !ok || strings.TrimSpace(text) == "" {
				return bad()
			}
			original := c.Quote.Text
			// Locate source lines within the retained excerpt; never claim an unseen line.
			prefix := ""
			units := 0
			for i, r := range original {
				if units == p.Start {
					prefix = original[:i]
					break
				}
				if r > 0xffff {
					units += 2
				} else {
					units++
				}
			}
			q := c.Quote
			q.Line += strings.Count(prefix, "\n")
			if q.Line < 1 {
				q.Line = 1
			}
			q.EndLine = q.Line + strings.Count(strings.TrimSuffix(text, "\n"), "\n")
			q.Text = text
			q.TextHash = hash([]byte(text))
			c.Quote = q
			return knowledgeConclusionSelection{Pick: p, Candidate: c, SourceTextHash: hash([]byte(original)), Recorded: recorded}, nil
		}
	}
	return bad()
}
