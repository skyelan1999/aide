package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Keep metadata catalogues bounded even when progressive indexing discovers
// very large trees. The local checkpoint codec enforces the same ceiling.
const knowledgeDiscoveryMaxEntries = 20000

// Read-ahead names are persisted in the encrypted cursor so small progressive
// steps do not have to reopen a large directory and replay its processed prefix.
const knowledgeDiscoveryReadAheadNames = 2048

// Discovery retains relative cursors and bounded metadata, never open directory
// handles or source text. The caller pins one workspace/source and owns the
// instance; Clone permits speculative scans without mutating the published view.
type knowledgeDiscoveryEntry struct {
	Path string
	Info os.FileInfo
}
type knowledgeDiscoveryCursor struct {
	Path         string
	Offset       int
	ReadOffset   int
	PendingNames []string
	ReadDone     bool
	Stamp        knowledgeFileStamp
	Started      bool
	Depth        int
	MetadataOnly bool
	Direct       bool
}
type knowledgeDiscovery struct {
	Queue      []knowledgeDiscoveryCursor
	Entries    map[string]knowledgeDiscoveryEntry
	Visited    map[string]bool
	Reasons    map[string]bool
	Complete   bool
	MaxEntries int
	ScopePaths []string
	Seeded     bool
}
type knowledgeDiscoveryBatch struct {
	Files       int
	Directories int
	Inspected   int
	Pending     int
	Complete    bool
	Reasons     []string
}

func newKnowledgeDiscovery(maxEntries int) *knowledgeDiscovery {
	if maxEntries < 1 {
		maxEntries = 50000
	}
	return &knowledgeDiscovery{Queue: []knowledgeDiscoveryCursor{{Path: "."}}, Entries: map[string]knowledgeDiscoveryEntry{}, Visited: map[string]bool{}, Reasons: map[string]bool{}, MaxEntries: maxEntries}
}

// Seed priority targets before enumerating the source root. Ancestors contribute
// metadata only: discovering a deep target must not enumerate its siblings.
func (d *knowledgeDiscovery) seed(priorities []string) {
	if d.Seeded {
		return
	}
	d.Seeded = true
	if len(priorities) == 0 && len(d.ScopePaths) == 0 {
		return
	}
	queue := []knowledgeDiscoveryCursor{}
	ancestors := map[string]bool{}
	targets := map[string]bool{}
	for _, rel := range append(append([]string(nil), priorities...), d.ScopePaths...) {
		if !knowledgeInScope(rel, d.ScopePaths, false) {
			continue
		}
		if rel == "." || !knowledgeSafePath(rel) || path.Clean(rel) != rel {
			continue
		}
		denied := false
		for _, part := range strings.Split(rel, "/") {
			if knowledgeSkip(part) {
				denied = true
				break
			}
		}
		if denied {
			continue
		}
		parts := strings.Split(rel, "/")
		for n := 0; n < len(parts); n++ {
			parent := "."
			if n > 0 {
				parent = strings.Join(parts[:n], "/")
			}
			if !ancestors[parent] {
				ancestors[parent] = true
				queue = append(queue, knowledgeDiscoveryCursor{Path: parent, Depth: n, MetadataOnly: true})
			}
		}
		if !targets[rel] {
			targets[rel] = true
			queue = append(queue, knowledgeDiscoveryCursor{Path: rel, Depth: len(parts) - 1, Direct: true})
		}
	}
	if len(d.ScopePaths) > 0 {
		d.Queue = queue
	} else {
		d.Queue = append(queue, d.Queue...)
	}
}
func knowledgeDiscoveryAncestors(root *os.Root, rel string) (bool, error) {
	for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
		info, err := root.Lstat(parent)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
	}
	return true, nil
}
func (d *knowledgeDiscovery) Clone() *knowledgeDiscovery {
	c := *d
	c.ScopePaths = append([]string(nil), d.ScopePaths...)
	c.Queue = append([]knowledgeDiscoveryCursor(nil), d.Queue...)
	for i := range c.Queue {
		c.Queue[i].PendingNames = append([]string(nil), d.Queue[i].PendingNames...)
	}
	c.Entries = make(map[string]knowledgeDiscoveryEntry, len(d.Entries))
	for k, v := range d.Entries {
		c.Entries[k] = v
	}
	c.Visited = make(map[string]bool, len(d.Visited))
	for k, v := range d.Visited {
		c.Visited[k] = v
	}
	c.Reasons = make(map[string]bool, len(d.Reasons))
	for k, v := range d.Reasons {
		c.Reasons[k] = v
	}
	return &c
}
func (d *knowledgeDiscovery) result(b knowledgeDiscoveryBatch) knowledgeDiscoveryBatch {
	b.Pending = len(d.Queue)
	b.Complete = d.Complete
	for k := range d.Reasons {
		b.Reasons = append(b.Reasons, k)
	}
	sort.Strings(b.Reasons)
	return b
}

func (d *knowledgeDiscovery) inspectName(root *os.Root, parent, name string, depth int, files *int, children *[]knowledgeDiscoveryCursor) (consume, limitReached bool, err error) {
	consume = true
	if knowledgeSkip(name) {
		return
	}
	rel := path.Join(parent, name)
	if !knowledgeSafePath(rel) {
		return
	}
	current, statErr := root.Lstat(rel)
	if os.IsNotExist(statErr) {
		return
	}
	if statErr != nil {
		return false, false, statErr
	}
	if !knowledgeInScope(rel, d.ScopePaths, current.IsDir()) || current.Mode()&os.ModeSymlink != 0 {
		return
	}
	if current.IsDir() {
		if !d.Visited[rel] {
			d.Visited[rel] = true
			queued := false
			for _, pending := range d.Queue {
				if pending.Path == rel {
					queued = true
					break
				}
			}
			if !queued {
				*children = append(*children, knowledgeDiscoveryCursor{Path: rel, Depth: depth + 1})
			}
		}
		return
	}
	if !current.Mode().IsRegular() {
		return
	}
	if _, exists := d.Entries[rel]; !exists && len(d.Entries) >= d.MaxEntries {
		return false, true, nil
	}
	d.Entries[rel] = knowledgeDiscoveryEntry{rel, current}
	*files++
	return
}

// Step bounds admitted files, newly entered directories AND inspected entries,
// so a huge excluded directory cannot consume an unbounded request. Depth is a
// scope limit, not a claim that the entire source is covered. No retries write.
func (d *knowledgeDiscovery) Step(ctx context.Context, root *os.Root, fileBudget, dirBudget, depthBudget, entryBudget int, priorities []string) (knowledgeDiscoveryBatch, error) {
	b := knowledgeDiscoveryBatch{}
	started := time.Now()
	budgetAvailable := func() bool { return b.Inspected == 0 || time.Since(started) < knowledgeBatchDuration }
	if fileBudget < 1 || dirBudget < 1 || depthBudget < 0 || entryBudget < 1 {
		return b, fmt.Errorf("invalid discovery budget")
	}
	if d.Complete {
		return d.result(b), nil
	}
	d.seed(priorities)
	delete(d.Reasons, "time")
	delete(d.Reasons, "catalog_limit")
	for len(d.Queue) > 0 && b.Files < fileBudget && b.Inspected < entryBudget && budgetAvailable() {
		if err := ctx.Err(); err != nil {
			d.Reasons["time"] = true
			return d.result(b), err
		}
		cursor := &d.Queue[0]
		if cursor.Depth > depthBudget {
			d.Reasons["depth"] = true
			d.Queue = d.Queue[1:]
			continue
		}
		allowed, ancestorErr := knowledgeDiscoveryAncestors(root, cursor.Path)
		if ancestorErr != nil {
			return d.result(b), ancestorErr
		}
		if !allowed {
			d.removeTree(cursor.Path)
			d.Queue = d.Queue[1:]
			continue
		}
		info, err := root.Lstat(cursor.Path)
		if os.IsNotExist(err) {
			if cursor.Direct {
				for _, scope := range d.ScopePaths {
					if scope == cursor.Path {
						d.Reasons["scope_missing"] = true
					}
				}
			}
			d.removeTree(cursor.Path)
			d.Queue = d.Queue[1:]
			continue
		}
		if err != nil {
			return d.result(b), err
		}
		if cursor.Direct && info.IsDir() {
			cursor.Depth = strings.Count(cursor.Path, "/") + 1
			if cursor.Depth > depthBudget {
				d.Reasons["depth"] = true
				d.Queue = d.Queue[1:]
				continue
			}
		}
		if cursor.Direct && info.Mode().IsRegular() {
			if _, exists := d.Entries[cursor.Path]; !exists && len(d.Entries) >= d.MaxEntries {
				d.Reasons["catalog_limit"] = true
				return d.result(b), nil
			}
			d.Entries[cursor.Path] = knowledgeDiscoveryEntry{cursor.Path, info}
			b.Files++
			b.Inspected++
			d.Queue = d.Queue[1:]
			continue
		}
		if cursor.MetadataOnly && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if _, exists := d.Entries[cursor.Path]; !exists {
				if b.Directories >= dirBudget {
					break
				}
				if len(d.Entries) >= d.MaxEntries {
					d.Reasons["catalog_limit"] = true
					return d.result(b), nil
				}
				d.Entries[cursor.Path] = knowledgeDiscoveryEntry{cursor.Path, info}
				b.Directories++
				b.Inspected++
			}
			d.Queue = d.Queue[1:]
			continue
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			d.removeTree(cursor.Path)
			d.Queue = d.Queue[1:]
			continue
		}
		stamp := knowledgeStamp(info)
		if cursor.Started && cursor.Stamp != stamp {
			// An insertion/removal changes enumeration offsets. Restart only that
			// directory, removing stale children; stable IDs will be deduplicated.
			d.removeTree(cursor.Path)
			cursor.Offset = 0
			cursor.ReadOffset = 0
			cursor.PendingNames = nil
			cursor.ReadDone = false
			cursor.Started = false
		}
		if !cursor.Started {
			if b.Directories >= dirBudget {
				break
			}
			if len(d.Entries) >= d.MaxEntries {
				d.Reasons["catalog_limit"] = true
				return d.result(b), nil
			}
			cursor.Started = true
			cursor.Stamp = stamp
			b.Directories++
			d.Entries[cursor.Path] = knowledgeDiscoveryEntry{cursor.Path, info}
			d.Visited[cursor.Path] = true
		}
		// Older checkpoints only stored the number of inspected names. Treat that
		// count as the enumeration offset once, then use the persisted read-ahead.
		if cursor.ReadOffset == 0 && cursor.Offset > 0 && len(cursor.PendingNames) == 0 {
			cursor.ReadOffset = cursor.Offset
		}
		done := false
		limitReached := false
		children := []knowledgeDiscoveryCursor{}
		var readEntries []os.DirEntry
		readEntryIndex := 0
		for b.Files < fileBudget && b.Inspected < entryBudget && budgetAvailable() {
			if err = ctx.Err(); err != nil {
				d.Reasons["time"] = true
				break
			}
			if len(cursor.PendingNames) == 0 && readEntryIndex >= len(readEntries) {
				if cursor.ReadDone {
					done = true
					break
				}
				dir, openErr := root.Open(cursor.Path)
				if openErr != nil {
					return d.result(b), openErr
				}
				// No directory handle survives Step. Resume enumeration at the last
				// read-ahead boundary, not at the last inspected entry.
				skipped := 0
				for skipped < cursor.ReadOffset {
					if err = ctx.Err(); err != nil {
						break
					}
					count := cursor.ReadOffset - skipped
					if count > 256 {
						count = 256
					}
					var entries []os.DirEntry
					entries, err = dir.ReadDir(count)
					skipped += len(entries)
					if err != nil && err != io.EOF {
						break
					}
					if len(entries) == 0 {
						break
					}
				}
				if err != nil && err != io.EOF {
					dir.Close()
					if ctx.Err() != nil {
						d.Reasons["time"] = true
					}
					return d.result(b), err
				}
				if skipped < cursor.ReadOffset {
					dir.Close()
					d.removeTree(cursor.Path)
					cursor.Offset = 0
					cursor.ReadOffset = 0
					cursor.PendingNames = nil
					cursor.ReadDone = false
					cursor.Started = false
					continue
				}
				err = nil
				// Persisted pending names must stay within the checkpoint validator's
				// bound even when this scan step has a much larger entry budget.
				readAhead := knowledgeDiscoveryReadAheadNames
				entries, readErr := dir.ReadDir(readAhead)
				if readErr != nil && readErr != io.EOF {
					dir.Close()
					return d.result(b), readErr
				}
				cursor.ReadOffset += len(entries)
				readEntries = entries
				readEntryIndex = 0
				// File.ReadDir may report EOF only on a subsequent empty read. A
				// short successful batch proves that this directory was exhausted.
				cursor.ReadDone = readErr == io.EOF || len(entries) < readAhead
				dir.Close()
				if len(readEntries) == 0 && cursor.ReadDone {
					done = true
					break
				}
			}
			fromPending := len(cursor.PendingNames) > 0
			name := ""
			if fromPending {
				name = cursor.PendingNames[0]
			} else {
				name = readEntries[readEntryIndex].Name()
			}
			b.Inspected++
			consume, reachedLimit, inspectErr := d.inspectName(root, cursor.Path, name, cursor.Depth, &b.Files, &children)
			if inspectErr != nil {
				err = inspectErr
				consume = false
			}
			if reachedLimit {
				limitReached = true
			}
			if consume {
				cursor.Offset++
				if fromPending {
					cursor.PendingNames = cursor.PendingNames[1:]
				} else {
					readEntryIndex++
				}
			}
			if err != nil || limitReached {
				break
			}
		}
		for readEntryIndex < len(readEntries) {
			cursor.PendingNames = append(cursor.PendingNames, readEntries[readEntryIndex].Name())
			readEntryIndex++
		}
		if len(cursor.PendingNames) > 0 {
			cursor.PendingNames = append([]string(nil), cursor.PendingNames...)
		} else {
			cursor.PendingNames = nil
		}
		if cursor.ReadDone && len(cursor.PendingNames) == 0 {
			done = true
		}
		if limitReached {
			d.Reasons["catalog_limit"] = true
		}
		if err != nil {
			return d.result(b), err
		}
		if ctx.Err() != nil {
			d.Reasons["time"] = true
			return d.result(b), ctx.Err()
		}
		if limitReached {
			return d.result(b), nil
		}
		sort.SliceStable(children, func(i, j int) bool {
			a, b := knowledgePriorityRank(children[i].Path, priorities), knowledgePriorityRank(children[j].Path, priorities)
			if a != b {
				return a < b
			}
			return children[i].Path < children[j].Path
		})
		d.Queue = append(d.Queue, children...)
		if limitReached {
			return d.result(b), nil
		}
		if err != nil && err != io.EOF {
			if ctx.Err() != nil {
				d.Reasons["time"] = true
			}
			return d.result(b), err
		}
		if done {
			d.Queue = d.Queue[1:]
		}
	}
	if len(d.Queue) == 0 {
		d.Complete = true
	}
	return d.result(b), nil
}
func (d *knowledgeDiscovery) removeTree(p string) {
	for k := range d.Entries {
		if k == p || p == "." || len(k) > len(p) && k[:len(p)+1] == p+"/" {
			delete(d.Entries, k)
		}
	}
	// Pending descendants must be discoverable again after an offset restart.
	for k := range d.Visited {
		if k != p && (p == "." || len(k) > len(p) && k[:len(p)+1] == p+"/") {
			delete(d.Visited, k)
		}
	}
}

// ── knowledge_outline.go ──
// Structure is an aid to discovery, never evidence of a call or runtime edge.
// Only short declarations survive this streaming read, not the scanned body.
const knowledgeOutlineReadBytes = 256 << 10
const knowledgeOutlineMaxBytes = 4096
const knowledgeOutlineMaxEntries = 32
const knowledgeOutlineEntryBytes = 240

type knowledgeOutlineEntry struct {
	Kind string `json:"kind"`
	Line int    `json:"line"`
	Text string `json:"text"`
}
type knowledgeOutline struct {
	ContentHash string                  `json:"contentHash,omitempty"`
	Entries     []knowledgeOutlineEntry `json:"entries,omitempty"`
	Truncated   bool                    `json:"truncated,omitempty"`
}

var outlineGo = regexp.MustCompile(`^func\s+(\([^)]*\)\s*)?[\pL_][\pL\pN_]*(\[|\s*\()`)
var outlinePython = regexp.MustCompile(`^(async\s+)?(def|class)\s+[\pL_][\pL\pN_]*`)
var outlineJS = regexp.MustCompile(`^(export\s+)?(default\s+)?(async\s+)?(function\s*\*?\s+[\pL_$]|class\s+[\pL_$]|(const|let|var)\s+[\pL_$][\pL\pN_$]*\s*=\s*(async\s+)?(function\b|\([^;]*\)\s*=>|[\pL_$][\pL\pN_$]*\s*=>))`)

func knowledgeOutlineExtension(p string) string {
	ext := strings.ToLower(path.Ext(p))
	// Explicit source exports retain their declaration syntax (e.g. foo.go.txt).
	if ext == ".txt" {
		inner := strings.ToLower(path.Ext(strings.TrimSuffix(p, path.Ext(p))))
		switch inner {
		case ".go", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx":
			return inner
		}
	}
	return ext
}
func knowledgeOutlineSupported(p string) bool {
	switch knowledgeOutlineExtension(p) {
	case ".md", ".markdown", ".rst", ".go", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx":
		return true
	}
	return false
}

func knowledgeReadOutline(root *os.Root, p string) knowledgeOutline {
	if !knowledgeOutlineSupported(p) {
		return knowledgeOutline{}
	}
	f, err := root.Open(p)
	if err != nil {
		return knowledgeOutline{Truncated: true}
	}
	defer f.Close()
	return knowledgeExtractOutline(f, p)
}

func knowledgeExtractOutline(r io.Reader, p string) knowledgeOutline {
	out := knowledgeOutline{}
	if !knowledgeOutlineSupported(p) {
		return out
	}
	lr := &io.LimitedReader{R: r, N: knowledgeOutlineReadBytes + 1}
	digest := sha256.New()
	reader := io.TeeReader(lr, digest)
	s := bufio.NewScanner(reader)
	s.Buffer(make([]byte, 4096), 16<<10)
	ext := knowledgeOutlineExtension(p)
	doc := ext == ".md" || ext == ".markdown" || ext == ".rst"
	line, used, consumed := 0, 0, 0
	previous, previousLine, fence := "", 0, ""
	blockComment := false
	for s.Scan() {
		line++
		consumed += len(s.Bytes()) + 1
		if consumed > knowledgeOutlineReadBytes {
			out.Truncated = true
			break
		}
		raw := s.Text()
		if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
			out.Truncated = true
			break
		}
		t := strings.TrimSpace(raw)
		kind, value, at := "", "", line
		if doc {
			if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
				mark := t[:3]
				if fence == "" {
					fence = mark
				} else if strings.HasPrefix(t, fence) {
					fence = ""
				}
				previous = ""
				continue
			}
			if fence != "" {
				continue
			}
			if strings.HasPrefix(t, "#") {
				n := len(t) - len(strings.TrimLeft(t, "#"))
				if n <= 6 && len(t) > n && (t[n] == ' ' || t[n] == '\t') {
					kind, value = "heading", t
				}
			} else if previous != "" && len(t) >= 3 && (strings.Trim(t, "=") == "" || strings.Trim(t, "-") == "") {
				kind, value, at = "heading", previous, previousLine
			}
			if kind == "heading" {
				previous = ""
			} else {
				previous, previousLine = t, line
			}
		} else {
			// Conservative declaration candidates; do not claim parser/type resolution.
			if blockComment {
				if end := strings.Index(t, "*/"); end >= 0 {
					blockComment = false
				}
				continue
			}
			if strings.HasPrefix(t, "/*") {
				blockComment = !strings.Contains(t[2:], "*/")
				continue
			}
			matched := ext == ".go" && outlineGo.MatchString(t) || ext == ".py" && outlinePython.MatchString(t) || ext != ".go" && ext != ".py" && outlineJS.MatchString(t)
			if matched {
				kind, value = "declaration-candidate", t
				if i := strings.Index(value, "{"); i >= 0 {
					value = strings.TrimSpace(value[:i])
				}
			}
		}
		if kind == "" {
			continue
		}
		if len(value) > knowledgeOutlineEntryBytes {
			value = value[:knowledgeOutlineEntryBytes]
			for !utf8.ValidString(value) {
				value = value[:len(value)-1]
			}
			out.Truncated = true
		}
		if len(out.Entries) >= knowledgeOutlineMaxEntries || used+len(value) > knowledgeOutlineMaxBytes {
			out.Truncated = true
			break
		}
		used += len(value)
		out.Entries = append(out.Entries, knowledgeOutlineEntry{Kind: kind, Line: at, Text: strings.Clone(value)})
	}
	if s.Err() != nil || lr.N == 0 {
		out.Truncated = true
	}
	// Complete a bounded digest even if enough declarations were already found.
	// A partial prefix must never masquerade as a whole-file position proof.
	_, drainErr := io.Copy(io.Discard, reader)
	if lr.N == 0 {
		out.Truncated = true
	}
	if s.Err() == nil && drainErr == nil && lr.N > 0 {
		out.ContentHash = hex.EncodeToString(digest.Sum(nil))
	}
	return out
}

func knowledgeOutlineValid(o knowledgeOutline) bool {
	if o.ContentHash != "" {
		b, err := hex.DecodeString(o.ContentHash)
		if err != nil || len(b) != 32 {
			return false
		}
	}
	if len(o.Entries) > knowledgeOutlineMaxEntries {
		return false
	}
	bytes, prev := 0, 0
	for _, e := range o.Entries {
		if e.Line <= prev || e.Line > knowledgeOutlineReadBytes || e.Kind != "heading" && e.Kind != "declaration-candidate" || len(e.Text) > knowledgeOutlineEntryBytes || !utf8.ValidString(e.Text) || strings.ContainsAny(e.Text, "\x00\n\r") {
			return false
		}
		prev = e.Line
		bytes += len(e.Text)
	}
	return bytes <= knowledgeOutlineMaxBytes
}

// AI receives only matching structural snippets, never the complete outline.
func knowledgeOutlineMatches(o knowledgeOutline, query string) knowledgeOutline {
	out := knowledgeOutline{Truncated: o.Truncated}
	terms := strings.Fields(strings.ToLower(query))
	for _, e := range o.Entries {
		for _, term := range terms {
			if term != "" && strings.Contains(strings.ToLower(e.Text), term) {
				out.Entries = append(out.Entries, e)
				break
			}
		}
		if len(out.Entries) == 3 {
			break
		}
	}
	return out
}

// Bound retained structure across a graph view, including entry overhead.
const knowledgeOutlineViewBudget = 8 << 20

func knowledgeOutlineCost(o knowledgeOutline) int {
	bytes := 0
	for _, e := range o.Entries {
		bytes += len(e.Text) + 64
	}
	return bytes
}
func (c *knowledgeScanCache) keepMaterial(key string, memo knowledgeFileMemo) knowledgeFileMemo {
	if old, ok := c.files[key]; ok {
		c.outlineBytes -= knowledgeOutlineCost(old.outline)
	}
	available := knowledgeOutlineViewBudget - c.outlineBytes
	used, n := 0, 0
	for _, e := range memo.outline.Entries {
		cost := len(e.Text) + 64
		if used+cost > available {
			break
		}
		used += cost
		n++
	}
	if n < len(memo.outline.Entries) {
		memo.outline.Entries = append([]knowledgeOutlineEntry(nil), memo.outline.Entries[:n]...)
		memo.outline.Truncated = true
	}
	c.outlineBytes += used
	c.files[key] = memo
	return memo
}
