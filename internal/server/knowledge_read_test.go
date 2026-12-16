package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ── knowledge_discovery_test.go ──
func discoveryRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	p := t.TempDir()
	r, e := os.OpenRoot(p)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r, p
}
func TestKnowledgeDiscoveryResumesLargeDirectory(t *testing.T) {
	root, p := discoveryRoot(t)
	for i := 0; i < 1103; i++ {
		if e := os.WriteFile(filepath.Join(p, fmt.Sprintf("f%04d.txt", i)), []byte("text"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	d := newKnowledgeDiscovery(2000)
	steps := 0
	for !d.Complete {
		b, e := d.Step(context.Background(), root, 37, 2, 7, 50, nil)
		if e != nil {
			t.Fatal(e)
		}
		if b.Files > 37 || b.Inspected > 50 || b.Directories > 2 {
			t.Fatal(b)
		}
		steps++
		if steps > 100 {
			t.Fatal("did not converge")
		}
	}
	if len(d.Entries) != 1104 || steps < 30 {
		t.Fatal(len(d.Entries), steps)
	}
	if d.Queue != nil && len(d.Queue) != 0 {
		t.Fatal(d.Queue)
	}
}

func BenchmarkKnowledgeDiscoveryLargeLibrary(b *testing.B) {
	for _, fileCount := range []int{1_000, 10_000, 19_000} {
		b.Run(fmt.Sprintf("%d_files", fileCount), func(b *testing.B) {
			workspace := b.TempDir()
			for i := 0; i < fileCount; i++ {
				name := filepath.Join(workspace, fmt.Sprintf("file-%05d.md", i))
				if err := os.WriteFile(name, []byte("benchmark fixture\n"), 0600); err != nil {
					b.Fatal(err)
				}
			}
			root, err := os.OpenRoot(workspace)
			if err != nil {
				b.Fatal(err)
			}
			defer root.Close()

			b.Run("single_batch", func(b *testing.B) {
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					discovery := newKnowledgeDiscovery(fileCount + 1)
					batch, err := discovery.Step(context.Background(), root, fileCount+1, 1, 1, fileCount+2, nil)
					if err != nil {
						b.Fatal(err)
					}
					if !batch.Complete || batch.Files != fileCount {
						b.Fatalf("incomplete single batch: files=%d complete=%v pending=%d", batch.Files, batch.Complete, batch.Pending)
					}
				}
			})

			b.Run("progressive_256_files_512_entries", func(b *testing.B) {
				b.ReportAllocs()
				steps := 0
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					discovery := newKnowledgeDiscovery(fileCount + 1)
					for !discovery.Complete {
						batch, err := discovery.Step(context.Background(), root, 256, 16, 1, 512, nil)
						if err != nil {
							b.Fatal(err)
						}
						if batch.Inspected == 0 && !batch.Complete {
							b.Fatalf("progressive scan stalled: pending=%d reasons=%v", batch.Pending, batch.Reasons)
						}
						steps++
					}
					if len(discovery.Entries) != fileCount+1 {
						b.Fatalf("incomplete progressive catalogue: entries=%d want=%d", len(discovery.Entries), fileCount+1)
					}
				}
				b.ReportMetric(float64(steps)/float64(b.N), "steps/op")
			})
		})
	}
}
func TestKnowledgeDiscoveryExcludedAndCancel(t *testing.T) {
	root, p := discoveryRoot(t)
	for i := 0; i < 90; i++ {
		os.WriteFile(filepath.Join(p, fmt.Sprintf(".hidden%d", i)), []byte("secret"), 0600)
	}
	os.WriteFile(filepath.Join(p, "good.txt"), []byte("ok"), 0600)
	os.Symlink("good.txt", filepath.Join(p, "alias.txt"))
	os.Mkdir(filepath.Join(p, "vendor"), 0700)
	d := newKnowledgeDiscovery(100)
	b, e := d.Step(context.Background(), root, 5, 1, 7, 10, nil)
	if e != nil || b.Inspected != 10 || b.Complete {
		t.Fatal(b, e)
	}
	c := d.Clone()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e = c.Step(ctx, root, 5, 1, 7, 10, nil)
	if e != context.Canceled {
		t.Fatal(e)
	}
	if c.Queue[0].Offset != d.Queue[0].Offset {
		t.Fatal("cancel moved cursor")
	}
	for !d.Complete {
		if _, e = d.Step(context.Background(), root, 5, 1, 7, 10, nil); e != nil {
			t.Fatal(e)
		}
	}
	if len(d.Entries) != 2 {
		t.Fatal(d.Entries)
	}
}

func TestKnowledgeDiscoveryReadAheadCloneAndResume(t *testing.T) {
	root, p := discoveryRoot(t)
	for i := 0; i < 2200; i++ {
		if err := os.WriteFile(filepath.Join(p, fmt.Sprintf("read-ahead-%03d.txt", i)), []byte("text"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	d := newKnowledgeDiscovery(3000)
	if _, err := d.Step(context.Background(), root, 1, 2, 7, 5000, nil); err != nil {
		t.Fatal(err)
	}
	if len(d.Queue) != 1 || len(d.Queue[0].PendingNames) == 0 || d.Queue[0].ReadOffset <= d.Queue[0].Offset {
		t.Fatalf("expected bounded persisted read-ahead: %+v", d.Queue)
	}
	if got := len(d.Queue[0].PendingNames); got > knowledgeDiscoveryReadAheadNames {
		t.Fatalf("pending names exceed durable checkpoint bound: %d > %d", got, knowledgeDiscoveryReadAheadNames)
	}
	q := d.Queue[0]
	payload := knowledgeLocalPayload{
		Version: 1, Identity: "read-ahead-bound", Cycle: 1,
		Entries: map[string]knowledgeLocalInfo{}, Published: map[string]knowledgeLocalInfo{},
		Visited: map[string]bool{}, Reasons: map[string]bool{}, Materials: map[string]knowledgeLocalMaterial{},
		Complete: false, MaxEntries: 3000,
		Queue: []knowledgeLocalQueue{{Path: q.Path, Offset: q.Offset, ReadOffset: q.ReadOffset, PendingNames: append([]string(nil), q.PendingNames...), ReadDone: q.ReadDone, Started: q.Started}},
	}
	if err := validateKnowledgeLocalCursor(&payload); err != nil {
		t.Fatalf("large-budget cursor cannot be persisted: %v", err)
	}
	cursorFile := filepath.Join(t.TempDir(), "cursor.json")
	key := knowledgeTimeKey("read-ahead-bound")
	if err := saveKnowledgeLocalCursor(cursorFile, payload, key); err != nil {
		t.Fatalf("save large-budget cursor: %v", err)
	}
	loaded, err := loadKnowledgeLocalCursor(cursorFile, payload.Identity, key)
	if err != nil || loaded == nil || len(loaded.Queue) != 1 || loaded.Queue[0].ReadOffset != q.ReadOffset || len(loaded.Queue[0].PendingNames) != len(q.PendingNames) {
		t.Fatalf("read-ahead cursor did not survive encrypted persistence: loaded=%+v err=%v", loaded, err)
	}
	clone := d.Clone()
	clone.Queue[0].PendingNames[0] = "mutated-by-speculative-clone"
	if d.Queue[0].PendingNames[0] == clone.Queue[0].PendingNames[0] {
		t.Fatal("clone shares pending names with published cursor")
	}
	for !d.Complete {
		if _, err := d.Step(context.Background(), root, 1000, 2, 7, 5000, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.Entries) != 2201 {
		t.Fatalf("read-ahead resume lost entries: got %d want 2201", len(d.Entries))
	}
}

func TestKnowledgeDiscoveryCloneAndDirectoryMutation(t *testing.T) {
	root, p := discoveryRoot(t)
	os.WriteFile(filepath.Join(p, "old.txt"), []byte("old"), 0600)
	os.WriteFile(filepath.Join(p, "keep.txt"), []byte("keep"), 0600)
	d := newKnowledgeDiscovery(100)
	d.Step(context.Background(), root, 1, 1, 7, 10, nil)
	clone := d.Clone()
	clone.Step(context.Background(), root, 1, 1, 7, 10, nil)
	if len(d.Entries) != 2 {
		t.Fatal("clone changed published state")
	}
	os.Remove(filepath.Join(p, "old.txt"))
	os.WriteFile(filepath.Join(p, "new.txt"), []byte("new"), 0600)
	for !d.Complete {
		if _, e := d.Step(context.Background(), root, 1, 1, 7, 10, nil); e != nil {
			t.Fatal(e)
		}
	}
	if _, ok := d.Entries["old.txt"]; ok {
		t.Fatal("stale deleted file")
	}
	if _, ok := d.Entries["new.txt"]; !ok {
		t.Fatal("missing added file")
	}
}
func TestKnowledgeDiscoveryDepthAndCatalogLimits(t *testing.T) {
	root, p := discoveryRoot(t)
	os.MkdirAll(filepath.Join(p, "a", "b"), 0700)
	os.WriteFile(filepath.Join(p, "a", "b", "deep.txt"), []byte("deep"), 0600)
	d := newKnowledgeDiscovery(10)
	for !d.Complete {
		if _, e := d.Step(context.Background(), root, 5, 2, 1, 10, nil); e != nil {
			t.Fatal(e)
		}
	}
	if !d.Reasons["depth"] {
		t.Fatal("no scope warning")
	}
	if _, ok := d.Entries["a/b/deep.txt"]; ok {
		t.Fatal("depth bypass")
	}
	small := newKnowledgeDiscovery(1)
	b, e := small.Step(context.Background(), root, 5, 2, 7, 10, nil)
	if e != nil || b.Complete || !small.Reasons["catalog_limit"] {
		t.Fatal(b, e)
	}
}

func TestKnowledgeDiscoveryCatalogCanResume(t *testing.T) {
	root, p := discoveryRoot(t)
	for i := 0; i < 3; i++ {
		if e := os.WriteFile(filepath.Join(p, fmt.Sprintf("f%d.txt", i)), []byte("text"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	d := newKnowledgeDiscovery(2)
	b, e := d.Step(context.Background(), root, 10, 2, 7, 20, nil)
	if e != nil || b.Complete || !d.Reasons["catalog_limit"] || len(d.Entries) != 2 {
		t.Fatal(b, e)
	}
	d.MaxEntries = 10
	for !d.Complete {
		if _, e = d.Step(context.Background(), root, 10, 2, 7, 20, nil); e != nil {
			t.Fatal(e)
		}
	}
	if len(d.Entries) != 4 || d.Reasons["catalog_limit"] {
		t.Fatal(d.Entries, d.Reasons)
	}
}

func TestKnowledgeDiscoveryDirectPriority(t *testing.T) {
	root, p := discoveryRoot(t)
	for i := 0; i < 1000; i++ {
		if err := os.WriteFile(filepath.Join(p, fmt.Sprintf("ordinary-%04d.txt", i)), []byte("other"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(p, "important", "deep"), 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(p, "important", "deep", "target.txt"), []byte("target"), 0600)
	d := newKnowledgeDiscovery(2000)
	b, err := d.Step(context.Background(), root, 1, 4, 2, 8, []string{"important/deep/target.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Entries["important/deep/target.txt"]; !ok {
		t.Fatal("priority target delayed", b)
	}
	if b.Files != 1 || b.Inspected > 8 || b.Directories > 4 {
		t.Fatal(b)
	}
	for _, parent := range []string{".", "important", "important/deep"} {
		if _, ok := d.Entries[parent]; !ok {
			t.Fatal("missing ancestor", parent)
		}
	}
	for !d.Complete {
		if _, err = d.Step(context.Background(), root, 50, 10, 7, 100, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.Entries) != 1004 {
		t.Fatal("lost ordinary files", len(d.Entries))
	}
}
func TestKnowledgeDiscoveryPriorityRejectsSymlinkAncestor(t *testing.T) {
	root, p := discoveryRoot(t)
	os.Mkdir(filepath.Join(p, "real"), 0700)
	os.WriteFile(filepath.Join(p, "real", "secret.txt"), []byte("secret"), 0600)
	os.Symlink("real", filepath.Join(p, "alias"))
	d := newKnowledgeDiscovery(100)
	for !d.Complete {
		if _, err := d.Step(context.Background(), root, 2, 2, 7, 8, []string{"alias/secret.txt", ".hidden/file.txt", "../escape"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := d.Entries["alias/secret.txt"]; ok {
		t.Fatal("symlink ancestor admitted")
	}
}

func TestKnowledgeDiscoveryScopedDirectAddressing(t *testing.T) {
	root, p := discoveryRoot(t)
	os.MkdirAll(filepath.Join(p, "focus", "deep"), 0700)
	os.WriteFile(filepath.Join(p, "focus", "deep", "inside.txt"), []byte("inside"), 0600)
	for i := 0; i < 1100; i++ {
		os.WriteFile(filepath.Join(p, fmt.Sprintf("outside%04d.txt", i)), []byte("outside"), 0600)
	}
	d := newKnowledgeDiscovery(100)
	d.ScopePaths = []string{"focus/deep"}
	for !d.Complete {
		b, err := d.Step(context.Background(), root, 2, 2, 7, 5, nil)
		if err != nil {
			t.Fatal(err)
		}
		if b.Files > 2 || b.Inspected > 5 || b.Directories > 2 {
			t.Fatal(b)
		}
	}
	if len(d.Entries) != 4 {
		t.Fatal("scope includes siblings", len(d.Entries))
	}
	if _, ok := d.Entries["focus/deep/inside.txt"]; !ok {
		t.Fatal("scope missed")
	}
}

// ── knowledge_document_continuation_test.go ──
func TestKnowledgeDocumentContinuation(t *testing.T) {
	a := testApp(t)
	seedKnowledgeLocalRestart(t, a)
	var g knowledgeGraph
	for i := 0; i < 25; i++ {
		g = sharedSnapshot(t, a)
		if sharedTargetCount(g) == 120 {
			break
		}
	}
	if sharedTargetCount(g) != 120 {
		t.Fatal("fixture incomplete")
	}
	in := documentRequest{Query: "confidential", Mode: "original", Workspace: g.Workspace, Root: "workspace"}
	seen := map[string]bool{}
	cursor := ""
	last := 0
	for batch := 0; batch < 10; batch++ {
		in.Cursor = cursor
		r, err := a.retrieveDocuments(context.Background(), g, in)
		if err != nil {
			t.Fatal(err)
		}
		if r.Files > 32 || r.Scanned <= last || r.Scanned-last > 32 {
			t.Fatalf("bad batch bounds %+v", r)
		}
		for _, h := range r.Hits {
			if batch == 0 && len(seen) == 0 {
				verified, err := a.documentReference(context.Background(), g, h.File.ID, h.Locator, h.Offset, h.Hash)
				if err != nil || verified.Line != 1 || verified.Hash != h.Hash {
					t.Fatalf("source reference lost structured line/digest: %+v %v", verified, err)
				}
			}
			if h.Line != 1 {
				t.Fatalf("lost source line: %+v", h)
			}
			if seen[h.File.ID] {
				t.Fatal("duplicate file across batches")
			}
			seen[h.File.ID] = true
		}
		last = r.Scanned
		cursor = r.NextCursor
		if cursor == "" {
			if r.Scanned != r.Total {
				t.Fatal("false completion")
			}
			break
		}
		if batch == 0 {
			changed := in
			changed.Query = "different"
			changed.Cursor = cursor
			if _, err := a.retrieveDocuments(context.Background(), g, changed); err == nil {
				t.Fatal("changed query accepted cursor")
			}
			changed = in
			changed.Cursor = cursor
			changed.Region = "source:other"
			if _, err := a.retrieveDocuments(context.Background(), g, changed); err == nil {
				t.Fatal("changed filter accepted cursor")
			}
			altered := g
			altered.Nodes = append([]knowledgeNode(nil), g.Nodes...)
			altered.Nodes[0].Origin = "changed"
			// Ensure a file origin is changed, rather than a directory ignored by retrieval.
			for i := range altered.Nodes {
				if altered.Nodes[i].Kind == "file" {
					altered.Nodes[i].Origin = "changed"
					break
				}
			}
			changed = in
			changed.Cursor = cursor
			if _, err := a.retrieveDocuments(context.Background(), altered, changed); err == nil {
				t.Fatal("changed catalogue accepted cursor")
			}
		}
	}
	if len(seen) != 120 {
		t.Fatalf("only %d files found", len(seen))
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.retrieveDocuments(cancelled, g, in); err == nil {
		t.Fatal("cancelled request completed")
	}
	in.Cursor = "invalid"
	if _, err := a.retrieveDocuments(context.Background(), g, in); err == nil {
		t.Fatal("malformed cursor accepted")
	}
}

func TestKnowledgeDocumentContinuationKeepsAllOriginalMatches(t *testing.T) {
	a := testApp(t)
	var body strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&body, "needle match %03d\n", i)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "many.txt"), []byte(body.String()), 0600); err != nil {
		t.Fatal(err)
	}
	g := a.knowledgeSnapshot(context.Background())
	in := documentRequest{Query: "needle", Mode: "original", Workspace: g.Workspace, Root: "workspace", Path: "many.txt"}
	seen := map[string]bool{}
	cursor := ""
	wantSizes := []int{40, 40, 20}
	for page, want := range wantSizes {
		in.Cursor = cursor
		result, err := a.retrieveDocuments(context.Background(), g, in)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Hits) != want {
			t.Fatalf("page %d: got %d hits, want %d (offset %d)", page+1, len(result.Hits), want, result.MatchOffset)
		}
		if result.MatchOffset != page*40 {
			t.Fatalf("page %d: match continuation offset=%d, want %d", page+1, result.MatchOffset, page*40)
		}
		if result.Chunks > 50 {
			t.Fatalf("page %d rescanned too many chunks for 40 results: chunks=%d", page+1, result.Chunks)
		}
		for _, hit := range result.Hits {
			if seen[hit.ID] {
				t.Fatalf("duplicate hit %s on page %d", hit.ID, page+1)
			}
			seen[hit.ID] = true
		}
		cursor = result.NextCursor
		if page < len(wantSizes)-1 && cursor == "" {
			t.Fatalf("page %d ended before all matches were returned", page+1)
		}
	}
	if cursor != "" || len(seen) != 100 {
		t.Fatalf("continuation did not finish exactly 100 matches: cursor=%q hits=%d", cursor, len(seen))
	}
}

func TestKnowledgeDocumentContinuationResumesInsideChunkLimitedFile(t *testing.T) {
	a := testApp(t)
	paths := []string{"search-a.txt", "search-b.txt", "search-c.txt"}
	for _, name := range paths {
		body := strings.Repeat("x", 899994) + "needle"
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g := a.knowledgeSnapshot(context.Background())
	ids := make([]string, 0, len(paths))
	for _, name := range paths {
		found := false
		for _, node := range g.Nodes {
			if node.Kind == "file" && node.Path == name {
				ids = append(ids, node.ID)
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("indexed test file %q not found", name)
		}
	}
	in := documentRequest{Query: "needle", Mode: "original", Workspace: g.Workspace, Root: "workspace", IDs: ids}
	first, err := a.retrieveDocuments(context.Background(), g, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Hits) != 2 || first.NextCursor == "" || !first.Truncated {
		t.Fatalf("first bounded page should return two matches and continue inside the third file: hits=%d scanned=%d total=%d cursor=%q truncated=%v", len(first.Hits), first.Scanned, first.Total, first.NextCursor, first.Truncated)
	}
	raw, err := base64.RawURLEncoding.DecodeString(first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	var cursor struct {
		Position    int
		HitOffset   int
		ChunkOffset int
	}
	if err := json.Unmarshal(raw, &cursor); err != nil {
		t.Fatal(err)
	}
	if cursor.Position != 2 || cursor.HitOffset != 2 || cursor.ChunkOffset == 0 {
		t.Fatalf("cursor did not preserve partial-file position: %+v", cursor)
	}
	in.Cursor = first.NextCursor
	second, err := a.retrieveDocuments(context.Background(), g, in)
	if err != nil {
		t.Fatal(err)
	}
	firstPaths := map[string]bool{}
	for _, hit := range first.Hits {
		firstPaths[hit.File.Path] = true
	}
	if len(second.Hits) != 1 || firstPaths[second.Hits[0].File.Path] || second.NextCursor != "" || second.Scanned != second.Total {
		t.Fatalf("continuation lost or duplicated the final file match: hits=%+v scanned=%d total=%d cursor=%q", second.Hits, second.Scanned, second.Total, second.NextCursor)
	}
	if !containsPath(paths, second.Hits[0].File.Path) {
		t.Fatalf("continuation returned unexpected file %q", second.Hits[0].File.Path)
	}
}

func containsPath(paths []string, target string) bool {
	for _, p := range paths {
		if p == target {
			return true
		}
	}
	return false
}

func TestKnowledgeDocumentLineLocations(t *testing.T) {
	raw := []byte("heading\r\n\r\n中文 anchor\r\nlast\n")
	parsed, err := documentParse(context.Background(), raw, ".md")
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Blocks) != 5 || parsed.Blocks[2].Line != 3 || parsed.Blocks[2].Text != "中文 anchor\r" {
		t.Fatalf("source line mapping changed: %+v", parsed.Blocks)
	}
	for index, block := range parsed.Blocks {
		if block.Line != index+1 {
			t.Fatalf("wrong line for block %d: %+v", index, block)
		}
	}
}

// ── knowledge_outline_test.go ──
func TestKnowledgeOutlineDeepHeadingAndBounds(t *testing.T) {
	prefix := strings.Repeat("ordinary body, not cached by outline\n", 400)
	body := prefix + "```md\n# forged heading\n```\n## 深层恢复策略\r\n"
	o := knowledgeExtractOutline(strings.NewReader(body), "notes.md")
	if len(o.Entries) != 1 || o.Entries[0].Line != 404 || o.Entries[0].Text != "## 深层恢复策略" || o.Truncated {
		t.Fatalf("%+v", o)
	}
	if o.ContentHash != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
		t.Fatal("missing complete stream digest")
	}
	raw, _ := json.Marshal(o)
	if bytes.Contains(raw, []byte("ordinary body")) || !knowledgeOutlineValid(o) {
		t.Fatal(string(raw))
	}
	for _, body := range []string{strings.Repeat("## title\n", 100), strings.Repeat("x\n", knowledgeOutlineReadBytes), strings.Repeat("x", 20000)} {
		bounded := knowledgeExtractOutline(strings.NewReader(body), "notes.md")
		if !bounded.Truncated || !knowledgeOutlineValid(bounded) {
			t.Fatalf("bounds %+v", bounded)
		}
	}
	if e := knowledgeExtractOutline(strings.NewReader("Title\n=====\n\nOther\n-----\n"), "notes.rst"); len(e.Entries) != 2 || e.Entries[1].Line != 4 {
		t.Fatal(e)
	}
}
func TestKnowledgeOutlineDeclarationCandidates(t *testing.T) {
	cases := map[string]string{"main.go": "// func Fake() {}\n/*\nfunc Comment() {}\n*/\nfunc (r *Reader) Restore(ctx context.Context) error {\n}", "main.py": "# def fake():\nasync def restore(ctx):\n    pass", "main.js": "// function fake() {}\nexport async function restore(ctx) {\n}\nconst recover = (x) => x;"}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			o := knowledgeExtractOutline(strings.NewReader(body), name)
			if len(o.Entries) == 0 || !knowledgeOutlineValid(o) {
				t.Fatal(o)
			}
			for _, e := range o.Entries {
				if strings.Contains(e.Text, "Fake") || strings.Contains(e.Text, "Comment") || strings.Contains(e.Text, "fake") || e.Kind != "declaration-candidate" {
					t.Fatal(e)
				}
			}
		})
	}
	if e := knowledgeExtractOutline(strings.NewReader("# title"), "secret.bin"); len(e.Entries) != 0 {
		t.Fatal(e)
	}
}
func TestKnowledgeOutlineCachePersistenceEditDelete(t *testing.T) {
	a := testApp(t)
	file := filepath.Join(a.workPath, "deep.md")
	body := strings.Repeat("plain body\n", 1000) + "## TailTitle\n"
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	var last *knowledgeScanCache
	get := func() knowledgeGraph {
		t.Helper()
		c := newKnowledgeScanCache(last)
		g := a.knowledgeSnapshotModeCached(context.Background(), false, c)
		if c.err != nil {
			t.Fatal(c.err)
		}
		last = c
		return g
	}
	find := func(g knowledgeGraph) *knowledgeNode {
		for i := range g.Nodes {
			if g.Nodes[i].Root == "workspace" && g.Nodes[i].Path == "deep.md" {
				return &g.Nodes[i]
			}
		}
		return nil
	}
	first := find(get())
	if first == nil || len(first.Outline.Entries) != 1 || first.Outline.Entries[0].Line != 1001 || len(first.Text) > 8192 {
		t.Fatal(first)
	}
	second := find(get())
	if second == nil || &first.Outline.Entries[0] != &second.Outline.Entries[0] {
		t.Fatal("unchanged file outline not reused")
	}
	// Exercise the encrypted local checkpoint codec, not merely a JSON struct.
	for _, cp := range last.localCheckpoints {
		if cp.Area.root != "workspace" {
			continue
		}
		p := localPayload("fixture-outline", cp.View, last.files, cp.Area.location)
		if err := validateKnowledgeLocalCursor(&p); err != nil {
			t.Fatal(err)
		}
		key := bytes.Repeat([]byte{7}, 32)
		dest := filepath.Join(t.TempDir(), "cursor.json")
		if err := saveKnowledgeLocalCursor(dest, p, key); err != nil {
			t.Fatal(err)
		}
		disk, _ := os.ReadFile(dest)
		if bytes.Contains(disk, []byte("TailTitle")) {
			t.Fatal("plaintext checkpoint")
		}
		loaded, err := loadKnowledgeLocalCursor(dest, "fixture-outline", key)
		if err != nil {
			t.Fatal(err)
		}
		_, materials := loaded.restore(cp.Area.location)
		if len(materials[cp.Area.location+"\x00deep.md"].outline.Entries) != 1 {
			t.Fatal("outline lost on reload")
		}
	}
	if err := os.WriteFile(file, []byte(body+"## ChangedTitle\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed := find(get())
	if changed == nil || len(changed.Outline.Entries) != 2 {
		t.Fatal(changed)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		get()
	}
	if find(get()) != nil {
		t.Fatal("deleted file retained")
	}
}

func TestKnowledgeOutlineAIProjection(t *testing.T) {
	o := knowledgeOutline{Entries: []knowledgeOutlineEntry{{Kind: "heading", Line: 1, Text: "private unrelated title"}, {Kind: "heading", Line: 2, Text: "restore A"}, {Kind: "heading", Line: 3, Text: "restore B"}, {Kind: "heading", Line: 4, Text: "restore C"}, {Kind: "heading", Line: 5, Text: "restore D"}}}
	matches := knowledgeOutlineMatches(o, "restore")
	raw, _ := json.Marshal(matches)
	if len(matches.Entries) != 3 || bytes.Contains(raw, []byte("private")) || bytes.Contains(raw, []byte("restore D")) || len(o.Entries) != 5 {
		t.Fatal(string(raw))
	}
	if got := knowledgeOutlineMatches(o, "absent"); len(got.Entries) != 0 {
		t.Fatal(got)
	}
}

func TestKnowledgeOutlineViewBudget(t *testing.T) {
	c := newKnowledgeScanCache(nil)
	c.outlineBytes = knowledgeOutlineViewBudget - 100
	memo := knowledgeFileMemo{outline: knowledgeOutline{Entries: []knowledgeOutlineEntry{{Kind: "heading", Line: 1, Text: "First title"}, {Kind: "heading", Line: 2, Text: "Second title"}}}}
	kept := c.keepMaterial("one", memo)
	if len(kept.outline.Entries) != 1 || !kept.outline.Truncated || c.outlineBytes > knowledgeOutlineViewBudget {
		t.Fatal(kept, c.outlineBytes)
	}
	if len(memo.outline.Entries) != 2 {
		t.Fatal("modified previous immutable observation")
	}
	before := c.outlineBytes
	c.keepMaterial("one", kept)
	if c.outlineBytes != before {
		t.Fatal("alias double counted")
	}
}

func TestKnowledgeOutlinePartialDigestNotFullFile(t *testing.T) {
	body := strings.Repeat("x\n", knowledgeOutlineReadBytes)
	out := knowledgeExtractOutline(strings.NewReader(body), "large.md")
	if out.ContentHash != "" || !out.Truncated {
		t.Fatal(out)
	}
}

// ── knowledge_progressive_test.go ──
func progressiveFileCount(g knowledgeGraph) int {
	n := 0
	for _, v := range g.Nodes {
		if v.Root == "workspace" && v.Kind == "file" {
			n++
		}
	}
	return n
}
func TestKnowledgeProgressiveGraphAccumulatesAndRemoves(t *testing.T) {
	a := testApp(t)
	policy := defaultKnowledgeIndexPolicy()
	policy.FileBudget = 50
	a.mu.Lock()
	policyPath := a.knowledgeIndexPolicyPath()
	a.mu.Unlock()
	os.MkdirAll(filepath.Dir(policyPath), 0700)
	if e := atomicJSON(policyPath, policy); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 160; i++ {
		if e := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("f%03d.txt", i)), []byte("text"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	var previous *knowledgeScanCache
	count := 0
	var graph knowledgeGraph
	for i := 0; i < 40; i++ {
		c := newKnowledgeScanCache(previous)
		graph = a.knowledgeSnapshotModeCached(context.Background(), false, c)
		if c.err != nil {
			t.Fatal(c.err)
		}
		now := progressiveFileCount(graph)
		if now < count {
			t.Fatal("lost existing nodes", count, now)
		}
		count = now
		previous = c
	}
	if count < 160 {
		t.Fatal("did not accumulate", count)
	}
	source := coverageSource(t, graph, "workspace")
	if !source.Coverage.Progressive || source.Coverage.CatalogLimit == 0 {
		t.Fatal(source)
	}
	if e := os.Remove(filepath.Join(a.workPath, "f000.txt")); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(a.workPath, "f159.txt"), []byte("changed-longer"), 0600); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 40; i++ {
		c := newKnowledgeScanCache(previous)
		graph = a.knowledgeSnapshotModeCached(context.Background(), false, c)
		if c.err != nil {
			t.Fatal(c.err)
		}
		previous = c
	}
	found := false
	for _, n := range graph.Nodes {
		if n.Path == "f000.txt" {
			t.Fatal("deleted node retained after cycle")
		}
		if n.Path == "f159.txt" {
			found = true
			if n.Text != "changed-longer" {
				t.Fatal(n)
			}
		}
	}
	if !found {
		t.Fatal("missing changed file")
	}
}

func TestKnowledgeProgressiveCatalogAccumulatesBeyondOneLargeDirectory(t *testing.T) {
	a := testApp(t)
	// Give the workspace the full saved budget so this exercises a realistic
	// multi-cycle catalogue rather than the direct one-shot snapshot path.
	a.mu.Lock()
	reference, sources := a.reference, a.sourceRegistry.Sources
	a.reference, a.sourceRegistry.Sources = nil, nil
	policyPath := a.knowledgeIndexPolicyPath()
	a.mu.Unlock()
	t.Cleanup(func() {
		a.mu.Lock()
		a.reference, a.sourceRegistry.Sources = reference, sources
		a.mu.Unlock()
	})
	policy := defaultKnowledgeIndexPolicy()
	policy.FileBudget = 4000
	policy.DirectoryBudget = 500
	if err := os.MkdirAll(filepath.Dir(policyPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(policyPath, policy); err != nil {
		t.Fatal(err)
	}
	const want = 3800
	flat := filepath.Join(a.workPath, "flat")
	if err := os.MkdirAll(flat, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < want; i++ {
		name := filepath.Join(flat, fmt.Sprintf("f%04d.txt", i))
		if err := os.WriteFile(name, []byte("text"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var previous *knowledgeScanCache
	lastCount := 0
	var graph knowledgeGraph
	started := time.Now()
	for cycle := 0; cycle < 10; cycle++ {
		candidate := newKnowledgeScanCache(previous)
		graph = a.knowledgeSnapshotModeCached(context.Background(), false, candidate)
		if candidate.err != nil {
			t.Fatal(candidate.err)
		}
		count := 0
		for _, node := range graph.Nodes {
			if node.Root == "workspace" && node.Kind == "file" && strings.HasPrefix(node.Path, "flat/") {
				count++
			}
		}
		if count < lastCount {
			t.Fatalf("progressive view dropped files between cycles: %d -> %d", lastCount, count)
		}
		lastCount, previous = count, candidate
		// Discovery can finish before the budgeted material-reading pass.
		// Continue the existing bounded loop until both stages are complete.
		source := coverageSource(t, graph, "workspace")
		if count == want && source.State == "ready" && source.Coverage != nil && source.Coverage.Pending == 0 && len(source.Coverage.Reasons) == 0 {
			break
		}
	}
	source := coverageSource(t, graph, "workspace")
	if lastCount != want || source.State != "ready" || source.Coverage == nil || source.Coverage.Files < want || source.Coverage.Pending != 0 || len(source.Coverage.Reasons) != 0 {
		t.Fatalf("large progressive catalogue did not reach complete coverage: files=%d state=%s coverage=%+v", lastCount, source.State, source.Coverage)
	}
	t.Logf("progressively indexed %d flat files in %s", lastCount, time.Since(started).Round(time.Millisecond))
}

func TestKnowledgeProgressiveCancelledCandidateDoesNotAdvance(t *testing.T) {
	a := testApp(t)
	previous := newKnowledgeScanCache(nil)
	a.knowledgeSnapshotModeCached(context.Background(), false, previous)
	if previous.err != nil {
		t.Fatal(previous.err)
	}
	candidate := newKnowledgeScanCache(previous)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.knowledgeSnapshotModeCached(ctx, false, candidate)
	for key, v := range previous.discovery {
		if !v.Cursor.Complete || v.Cycle != 1 {
			t.Fatal(key, v)
		}
	}
}

func TestKnowledgeDiscoveryBudgetIncreaseKeepsCursor(t *testing.T) {
	a := testApp(t)
	for i := 0; i < 80; i++ {
		if err := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("budget-%03d.txt", i)), []byte("entry"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	area := knowledgeArea{scope: knowledgeID("scope", "", "", ""), root: "workspace", source: "workspace", kind: "local", location: a.workPath, enabled: true}
	policy := defaultKnowledgeIndexPolicy()
	cache := newKnowledgeScanCache(nil)
	first, _, err := cache.discover(context.Background(), root, area, policy, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if first.Cursor.MaxEntries != 12 || first.Cursor.Complete {
		t.Fatalf("expected a partial small catalog, got max=%d complete=%v", first.Cursor.MaxEntries, first.Cursor.Complete)
	}
	cycle := first.Cycle
	visited := len(first.Cursor.Visited)
	second, _, err := cache.discover(context.Background(), root, area, policy, 20, 5)
	if err != nil {
		t.Fatal(err)
	}
	if second.Cycle != cycle || second.Cursor.MaxEntries != 100 || len(second.Cursor.Visited) < visited {
		t.Fatalf("budget increase reset or shrank cursor: cycle %d->%d max=%d visited %d->%d", cycle, second.Cycle, second.Cursor.MaxEntries, visited, len(second.Cursor.Visited))
	}
}

func TestKnowledgeProgressiveCatalogExpandsWhenInitialCapacityIsReached(t *testing.T) {
	a := testApp(t)
	for i := 0; i < 40; i++ {
		if err := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("catalog-%03d.txt", i)), []byte("entry"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	area := knowledgeArea{scope: knowledgeID("scope", "", "", ""), root: "workspace", source: "workspace", kind: "local", location: a.workPath, enabled: true}
	cache := newKnowledgeScanCache(nil)
	maxSeen := 0
	for cycle := 0; cycle < 80; cycle++ {
		view, batch, err := cache.discover(context.Background(), root, area, defaultKnowledgeIndexPolicy(), 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		if view.Cursor.MaxEntries < maxSeen {
			t.Fatalf("catalogue shrank during continuation: %d -> %d", maxSeen, view.Cursor.MaxEntries)
		}
		maxSeen = view.Cursor.MaxEntries
		if view.Cursor.Complete {
			// testApp pre-populates its workspace with Aide-managed directories,
			// so assert the fixture files are present instead of assuming the
			// workspace contains only this test's root plus 40 files.
			for i := 0; i < 40; i++ {
				rel := fmt.Sprintf("catalog-%03d.txt", i)
				if _, ok := view.Cursor.Entries[rel]; !ok {
					t.Fatalf("catalogue completed without fixture entry %q (%d total entries)", rel, len(view.Cursor.Entries))
				}
			}
			if maxSeen <= 8 {
				t.Fatalf("catalogue did not grow beyond its initial cap: %d", maxSeen)
			}
			return
		}
		if batch.Pending == 0 {
			t.Fatalf("incomplete catalogue has no continuation work: %+v", batch)
		}
	}
	t.Fatalf("catalogue did not complete after progressive growth; final cap=%d", maxSeen)
}

func TestKnowledgeLocalDiscoveryRevisionIgnoresOnlyBudgets(t *testing.T) {
	base := defaultKnowledgeIndexPolicy()
	changedBudget := base
	changedBudget.FileBudget += 100
	changedBudget.DirectoryBudget += 20
	if knowledgeLocalDiscoveryRevision(base) != knowledgeLocalDiscoveryRevision(changedBudget) {
		t.Fatal("budget-only change invalidated local discovery")
	}
	changedScope := base
	changedScope.ScopePaths = map[string][]string{"workspace": {"docs"}}
	if knowledgeLocalDiscoveryRevision(base) == knowledgeLocalDiscoveryRevision(changedScope) {
		t.Fatal("scope change reused local discovery")
	}
}

func TestKnowledgeProgressiveUpdateAPI(t *testing.T) {
	a := testApp(t)
	for i := 0; i < 850; i++ {
		if e := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("entry%04d.txt", i)), []byte("entry"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	requireStatus(t, request(a, "GET", "/api/knowledge-map/updates", nil), 200)
	for i := 0; i < 10; i++ {
		a.knowledgeUpdates.views[0].checked = a.knowledgeUpdates.views[0].checked.Add(-knowledgeUpdateInterval)
		requireStatus(t, request(a, "GET", "/api/knowledge-map/updates", nil), 200)
	}
	if progressiveFileCount(a.knowledgeUpdates.views[0].graph) < 850 {
		t.Fatal("API kept first batch only")
	}
}

func TestKnowledgeUpdatesServePublishedGraphWhileScanIsBusy(t *testing.T) {
	a := testApp(t)
	for i := 0; i < 8; i++ {
		if e := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("cached-%d.txt", i)), []byte("cached"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	first := request(a, "GET", "/api/knowledge-map/updates", nil)
	requireStatus(t, first, 200)
	var baseline knowledgeUpdateResponse
	if err := json.Unmarshal(first.Body.Bytes(), &baseline); err != nil {
		t.Fatal(err)
	}
	if baseline.Revision == "" || !baseline.Reset || len(baseline.Nodes) == 0 {
		t.Fatalf("initial snapshot was incomplete: %+v", baseline)
	}

	state := &a.knowledgeUpdates
	state.gate <- struct{}{} // Simulate another request owning a long scan.
	busy := request(a, "GET", "/api/knowledge-map/updates?cursor="+baseline.Revision, nil)
	<-state.gate
	requireStatus(t, busy, 200)
	var stale knowledgeUpdateResponse
	if err := json.Unmarshal(busy.Body.Bytes(), &stale); err != nil {
		t.Fatal(err)
	}
	if !stale.Stale || stale.Revision != baseline.Revision || len(stale.Nodes) != 0 || len(stale.Warnings) == 0 {
		t.Fatalf("busy scan did not return a clearly marked cached delta: %+v", stale)
	}

	// A workspace epoch change must invalidate the fallback immediately.
	a.mu.Lock()
	a.wsRevision++
	a.mu.Unlock()
	state.gate <- struct{}{}
	changed := request(a, "GET", "/api/knowledge-map/updates?cursor="+baseline.Revision, nil)
	<-state.gate
	requireStatus(t, changed, 200)
	var bootstrap knowledgeUpdateResponse
	if err := json.Unmarshal(changed.Body.Bytes(), &bootstrap); err != nil {
		t.Fatal(err)
	}
	if !bootstrap.Provisional || !bootstrap.Reset || !bootstrap.Scanning || bootstrap.Revision == baseline.Revision || len(bootstrap.Edges) != 0 {
		t.Fatalf("workspace change did not reset to a partial session listing: %+v", bootstrap)
	}
	for _, n := range bootstrap.Nodes {
		if n.Kind != "session" {
			t.Fatalf("old workspace leaked into bootstrap: %+v", n)
		}
	}
}

func TestKnowledgeUpdatesKeepPublishedGraphWhenRefreshFailsAndResumeCache(t *testing.T) {
	a := testApp(t)
	if err := os.WriteFile(filepath.Join(a.workPath, "before.txt"), []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	first := request(a, "GET", "/api/knowledge-map/updates", nil)
	requireStatus(t, first, 200)
	var baseline knowledgeUpdateResponse
	if err := json.Unmarshal(first.Body.Bytes(), &baseline); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "after.txt"), []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}

	state := &a.knowledgeUpdates
	state.gate <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := a.knowledgeAcquireViewLocked(ctx, false, false)
	<-state.gate
	if err == nil {
		t.Fatal("cancelled refresh unexpectedly succeeded")
	}
	if state.views[0] == nil || state.views[0].cache == nil {
		t.Fatal("failed refresh did not retain its resumable scan cache")
	}
	state.views[0].checked = time.Now().Add(-knowledgeUpdateInterval)
	fallbackCtx, cancelFallback := context.WithCancel(context.Background())
	cancelFallback()
	view, release, stale, err := a.knowledgeAcquireUpdatesView(fallbackCtx, false)
	if err != nil {
		t.Fatalf("failed refresh hid the last complete graph: %v", err)
	}
	defer release()
	if !stale || view.revision != baseline.Revision {
		t.Fatalf("failed refresh should serve the last complete graph as stale: stale=%v revision=%s baseline=%s", stale, view.revision, baseline.Revision)
	}
	// A later successful request resumes the retained cursor and publishes the
	// new file instead of scanning forever from the old snapshot.
	state.views[0].checked = time.Now().Add(-knowledgeUpdateInterval)
	updated := request(a, "GET", "/api/knowledge-map/updates?cursor="+baseline.Revision, nil)
	requireStatus(t, updated, 200)
	var delta knowledgeUpdateResponse
	if err := json.Unmarshal(updated.Body.Bytes(), &delta); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, node := range delta.Nodes {
		if node.Path == "after.txt" {
			found = true
		}
	}
	if !found || delta.Revision == baseline.Revision {
		t.Fatalf("resumed refresh did not publish the changed graph: found=%v revision=%q baseline=%q", found, delta.Revision, baseline.Revision)
	}
}

func TestKnowledgeRefreshProgressOverlayKeepsPublishedGraphImmutable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("note"), 0600); err != nil {
		t.Fatal(err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	fileInfo, err := os.Stat(filepath.Join(root, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	published := knowledgeUpdateView{graph: knowledgeGraph{Sources: []knowledgeSource{{Region: "workspace", Coverage: &knowledgeCoverage{Files: 10, Directories: 4}}}}}
	cache := newKnowledgeScanCache(nil)
	cache.discovery["workspace\x00"+root+"\x00origin"] = &knowledgeDiscoveryView{
		Cycle: 3,
		Cursor: &knowledgeDiscovery{Queue: []knowledgeDiscoveryCursor{{Path: "pending"}}, Entries: map[string]knowledgeDiscoveryEntry{
			".":        {Path: ".", Info: rootInfo},
			"note.txt": {Path: "note.txt", Info: fileInfo},
		}, Visited: map[string]bool{}, Reasons: map[string]bool{}},
	}
	fallback := published
	overlayKnowledgeRefreshProgress(&fallback, cache)
	coverage := fallback.graph.Sources[0].Coverage
	if !coverage.RefreshProgress || coverage.RefreshFiles != 1 || coverage.RefreshDirectories != 1 || coverage.Pending != 1 || coverage.Cycle != 3 {
		t.Fatalf("stale view lacks discovery progress: %+v", *coverage)
	}
	if coverage.Files != 10 || coverage.Directories != 4 {
		t.Fatalf("displayed snapshot counts were changed by candidate discovery: %+v", *coverage)
	}
	if published.graph.Sources[0].Coverage.RefreshProgress || published.graph.Sources[0].Coverage.RefreshFiles != 0 {
		t.Fatal("progress overlay mutated the immutable published snapshot")
	}
}

func TestKnowledgeProgressiveRejectsReplacedAncestor(t *testing.T) {
	a := testApp(t)
	visible := filepath.Join(a.workPath, "visible")
	if e := os.Mkdir(visible, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(visible, "note.txt"), []byte("public"), 0600); e != nil {
		t.Fatal(e)
	}
	previous := newKnowledgeScanCache(nil)
	g := a.knowledgeSnapshotModeCached(context.Background(), false, previous)
	if previous.err != nil {
		t.Fatal(previous.err)
	}
	seen := false
	for _, n := range g.Nodes {
		seen = seen || n.Root == "workspace" && n.Path == "visible/note.txt"
	}
	if !seen {
		t.Fatal("missing initial file")
	}
	hidden := filepath.Join(a.workPath, ".hidden")
	if e := os.Mkdir(hidden, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(hidden, "note.txt"), []byte("secret"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(visible, filepath.Join(a.workPath, "moved")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(".hidden", visible); e != nil {
		t.Fatal(e)
	}
	next := newKnowledgeScanCache(previous)
	g = a.knowledgeSnapshotModeCached(context.Background(), false, next)
	if next.err != nil {
		t.Fatal(next.err)
	}
	for _, n := range g.Nodes {
		if n.Root == "workspace" && n.Path == "visible/note.txt" || n.Text == "secret" {
			t.Fatal("followed replaced ancestor", n)
		}
	}
}

func TestKnowledgeCancelledRefreshRetainsUnvisitedMaterial(t *testing.T) {
	a := testApp(t)
	for i := 0; i < 40; i++ {
		if err := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("retained-%03d.txt", i)), []byte("published evidence"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy := defaultKnowledgeIndexPolicy()
	policy.FileBudget = 50
	policy.DirectoryBudget = 20
	if err := os.MkdirAll(filepath.Dir(a.knowledgeIndexPolicyPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(a.knowledgeIndexPolicyPath(), policy); err != nil {
		t.Fatal(err)
	}
	complete := false
	for i := 0; i < 30; i++ {
		view, release, err := a.knowledgeAcquireView(context.Background(), false, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range view.graph.Sources {
			if s.Region == "workspace" && s.Coverage != nil && s.Coverage.Pending == 0 && s.Coverage.MaterialPending == 0 && s.Coverage.ReadPending == 0 {
				complete = true
			}
		}
		release()
		if complete {
			break
		}
	}
	if !complete {
		t.Fatal("fixture never completed initial published cycle")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// Enter the locked helper deterministically; the public gate may choose a
	// ready channel even when ctx is cancelled and is not relevant to this case.
	state := &a.knowledgeUpdates
	state.gate <- struct{}{}
	_, err := a.knowledgeAcquireViewLocked(ctx, false, true)
	<-state.gate
	if err == nil {
		t.Fatal("cancelled refresh succeeded")
	}
	view, release, err := a.knowledgeAcquireView(context.Background(), false, true)
	if err != nil {
		t.Fatalf("one cancelled attempt lost unvisited published text and forced a full rescan: %v", err)
	}
	defer release()
	files := 0
	for _, n := range view.graph.Nodes {
		if strings.HasPrefix(n.Name, "retained-") {
			files++
			if n.Text != "published evidence" {
				t.Fatal("published material lost")
			}
		}
	}
	if files != 40 {
		t.Fatalf("published files disappeared: %d", files)
	}
}

// ── knowledge_reference_progressive_test.go ──
// The optional read-only repository probe uses exactly the reference adapter,
// including the built-in source aliases and production per-source budgets.
func TestKnowledgeReferenceRepositoryProgressive(t *testing.T) {
	a := testApp(t)
	directory := os.Getenv("AIDE_TEST_REFERENCE_REPOSITORY")
	sourcePath := os.Getenv("AIDE_TEST_REFERENCE_SOURCE_PATH")
	expected := 300
	region := "context"
	if sourcePath != "" {
		expected = 1000
		region = "source:repository-probe"
		a.mu.Lock()
		a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, Source{ID: "repository-probe", Name: "repository-probe", Type: "local", Enabled: true, Config: SourceConfig{Path: sourcePath}})
		a.mu.Unlock()
	} else {
		if directory == "" {
			directory = t.TempDir()
			for i := 0; i < expected; i++ {
				p := filepath.Join(directory, fmt.Sprintf("module-%02d", i/10))
				if err := os.MkdirAll(p, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(p, fmt.Sprintf("file-%03d.go", i)), []byte("package fixture\nfunc Example() {}\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
		} else {
			expected = 1000
		}
		reference, err := a.openLocalSourceRoot(context.Background(), directory)
		if err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		a.reference.Close()
		a.reference = reference
		a.mu.Unlock()
	}
	var previous *knowledgeScanCache
	last := 0
	for batch := 0; batch < 12; batch++ {
		cache := newKnowledgeScanCache(previous)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		graph := a.knowledgeSnapshotModeCached(ctx, false, cache)
		cancel()
		if cache.err != nil {
			t.Fatalf("batch %d failed: %v", batch, cache.err)
		}
		count := 0
		for _, n := range graph.Nodes {
			if n.Region == region && n.Kind == "file" {
				count++
			}
		}
		if count < last {
			t.Fatalf("reference lost nodes: %d -> %d", last, count)
		}
		t.Logf("batch=%d referenceFiles=%d totalNodes=%d", batch, count, len(graph.Nodes))
		for _, source := range graph.Sources {
			if source.Region == region {
				t.Logf("sourceState=%s message=%q", source.State, source.Message)
			}
		}
		last = count
		previous = cache
		if count >= expected {
			return
		}
	}
	t.Fatalf("reference did not publish expected files: %d want >=%d", last, expected)
}

// ── knowledge_remote_progressive_test.go ──
func TestKnowledgeRemoteProgressiveCursor(t *testing.T) {
	ar := knowledgeArea{root: "source", source: "remote", name: "remote", kind: "sftp", scope: "w", origin: "origin"}
	p := defaultKnowledgeIndexPolicy()
	p.ScopePaths = map[string][]string{"remote": {"selected"}}
	p.PriorityPaths = map[string][]string{"remote": {"selected/important.md"}}
	listing := map[string][]map[string]any{".": {{"name": "selected", "dir": true}, {"name": "excluded.md", "size": int64(5)}}, "selected": {}}
	for i := 0; i < 5; i++ {
		listing["selected"] = append(listing["selected"], map[string]any{"name": fmt.Sprintf("file-%d.md", i), "size": int64(5)})
	}
	listing["selected"] = append(listing["selected"], map[string]any{"name": "important.md", "size": int64(5)})
	read := func(p string, _ int64) ([]byte, error) { return []byte(p), nil }
	list := func(p string) ([]map[string]any, error) { return append([]map[string]any(nil), listing[p]...), nil }
	d := newKnowledgeRemoteDiscovery()
	step := func() knowledgeRemoteResult {
		t.Helper()
		candidate := d.clone()
		r, err := candidate.step(context.Background(), ar, p, false, 2, 1, list, read)
		if err != nil {
			t.Fatal(err)
		}
		d = candidate
		return r
	}
	r := step()
	if r.coverage.TotalKnown || r.coverage.Pending == 0 {
		t.Fatalf("premature complete: %+v", r.coverage)
	}
	r = step()
	if r.coverage.Files != 2 {
		t.Fatalf("first file batch: %+v", r.coverage)
	}
	found := false
	for _, n := range r.nodes {
		if n.Path == "selected/important.md" {
			found = true
		}
		if n.Path == "excluded.md" {
			t.Fatal("scope leak")
		}
	}
	if !found {
		t.Fatal("priority not first batch")
	}
	for !d.Complete {
		r = step()
	}
	if r.coverage.Files != 6 || !r.coverage.TotalKnown {
		t.Fatalf("not accumulated: %+v", r.coverage)
	}
	listing["selected"] = listing["selected"][:5]
	for i := 0; i < 5; i++ {
		r = step()
		if d.Complete {
			break
		}
	}
	if r.coverage.Files != 5 || !r.coverage.TotalKnown || r.coverage.Cycle != 2 {
		t.Fatalf("refresh deletion: %+v", r.coverage)
	}
	before := d.clone()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	candidate := d.clone()
	if _, err := candidate.step(ctx, ar, p, false, 2, 1, list, read); err == nil {
		t.Fatal("cancel accepted")
	}
	if len(d.Published) != len(before.Published) || d.Cycle != before.Cycle {
		t.Fatal("candidate mutated published state")
	}
}

func TestKnowledgeRemoteProgressiveCodeBudget(t *testing.T) {
	ar := knowledgeArea{root: "workspace", scope: "test", kind: "ssh"}
	p := defaultKnowledgeIndexPolicy()
	d := newKnowledgeRemoteDiscovery()
	body := strings.Repeat("x", 256*1024)
	phase := 0
	list := func(string) ([]map[string]any, error) {
		entries := make([]map[string]any, 17)
		for i := range entries {
			entries[i] = map[string]any{"name": fmt.Sprintf("phase-%d-%02d.go", phase, i), "size": int64(len(body))}
		}
		return entries, nil
	}
	read := func(string, int64) ([]byte, error) { return []byte(body), nil }
	for phase = 0; phase < 2; phase++ {
		for i := 0; i < 20; i++ {
			r, err := d.step(context.Background(), ar, p, true, 1, 1, list, read)
			if err != nil {
				t.Fatal(err)
			}
			for _, files := range []map[string]knowledgeCodeFile{d.Code, d.CurrentCode} {
				bytes := 0
				for _, f := range files {
					bytes += len(f.Text)
				}
				if bytes > 4<<20 || len(files) > 80 {
					t.Fatal("code cache exceeded checkpoint budget")
				}
			}
			if err := validateKnowledgeRemoteCursor(d.clone(), ar); err != nil {
				t.Fatalf("unrestorable bounded cursor: %v", err)
			}
			if d.Complete {
				if r.coverage.TotalKnown || !d.Reasons["code-budget"] {
					t.Fatal("code limit concealed")
				}
				if len(d.Published) != 18 {
					t.Fatal("completed metadata catalogue retained missing old files")
				}
				for name := range d.Published {
					if name != "." && !strings.HasPrefix(name, fmt.Sprintf("phase-%d-", phase)) {
						t.Fatal("old code-limited generation survived enumeration")
					}
				}
				break
			}
			if i == 19 {
				t.Fatal("cycle did not finish")
			}
		}
	}
}

func TestKnowledgeRemoteProgressiveCodeCount(t *testing.T) {
	ar := knowledgeArea{root: "workspace", scope: "test", kind: "ssh"}
	p := defaultKnowledgeIndexPolicy()
	d := newKnowledgeRemoteDiscovery()
	list := func(string) ([]map[string]any, error) {
		entries := make([]map[string]any, 81)
		for i := range entries {
			entries[i] = map[string]any{"name": fmt.Sprintf("code-%02d.go", i), "size": int64(1)}
		}
		return entries, nil
	}
	var r knowledgeRemoteResult
	for i := 0; i < 4 && !d.Complete; i++ {
		var err error
		r, err = d.step(context.Background(), ar, p, true, 32, 1, list, func(string, int64) ([]byte, error) { return []byte("x"), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if !d.Complete || len(d.CurrentCode) != 80 || len(d.Code) != 80 || r.coverage.Files != 81 || r.coverage.TotalKnown || !d.Reasons["code-budget"] {
		t.Fatal("code count limit dropped file metadata or concealed partial code coverage")
	}
	if err := validateKnowledgeRemoteCursor(d.clone(), ar); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeRemoteProgressiveReadFailure(t *testing.T) {
	ar := knowledgeArea{root: "workspace", kind: "ssh", scope: "w"}
	p := defaultKnowledgeIndexPolicy()
	d := newKnowledgeRemoteDiscovery()
	candidate := d.clone()
	_, err := candidate.step(context.Background(), ar, p, false, 2, 2, func(string) ([]map[string]any, error) {
		return []map[string]any{{"name": "a.md", "size": int64(1)}}, nil
	}, func(string, int64) ([]byte, error) { return nil, fmt.Errorf("disconnected") })
	if err == nil || len(d.Published) != 0 || d.Queue[0].Offset != 0 {
		t.Fatal("failed scan changed committed cursor")
	}
}

func TestKnowledgeRemoteProgressiveDirectoryMutation(t *testing.T) {
	ar := knowledgeArea{root: "workspace", kind: "ssh", scope: "w"}
	p := defaultKnowledgeIndexPolicy()
	entries := []map[string]any{{"name": "a.md", "size": int64(1)}, {"name": "b.md", "size": int64(1)}, {"name": "c.md", "size": int64(1)}}
	list := func(string) ([]map[string]any, error) { return append([]map[string]any(nil), entries...), nil }
	read := func(string, int64) ([]byte, error) { return []byte("x"), nil }
	d := newKnowledgeRemoteDiscovery()
	step := func() knowledgeRemoteResult {
		t.Helper()
		r, err := d.step(context.Background(), ar, p, false, 1, 1, list, read)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	step()
	entries = entries[1:]
	r := step()
	if r.coverage.TotalKnown || d.Cycle != 2 || len(d.Current) != 0 {
		t.Fatalf("changed listing did not restart candidate: %+v", r.coverage)
	}
	for i := 0; i < 4 && !d.Complete; i++ {
		r = step()
	}
	if !r.coverage.TotalKnown || r.coverage.Files != 2 {
		t.Fatalf("stable replacement cycle incomplete: %+v", r.coverage)
	}
	if _, ok := d.Published["a.md"]; ok {
		t.Fatal("removed file survived completed cycle")
	}
}

func TestKnowledgeRemoteProgressiveLimits(t *testing.T) {
	for _, reason := range []string{"depth-budget", "catalog-limit"} {
		t.Run(reason, func(t *testing.T) {
			ar := knowledgeArea{root: "workspace", kind: "ssh", scope: "w"}
			p := defaultKnowledgeIndexPolicy()
			p.FileBudget, p.DirectoryBudget, p.DepthBudget = 1, 1, 0
			list := func(string) ([]map[string]any, error) {
				if reason == "depth-budget" {
					return []map[string]any{{"name": "deep", "dir": true}}, nil
				}
				entries := make([]map[string]any, 1100)
				for i := range entries {
					entries[i] = map[string]any{"name": fmt.Sprintf("f-%04d.bin", i), "size": int64(1)}
				}
				return entries, nil
			}
			d := newKnowledgeRemoteDiscovery()
			var r knowledgeRemoteResult
			for i := 0; i < 40 && !d.Complete; i++ {
				var err error
				r, err = d.step(context.Background(), ar, p, false, 10000, 2, list, func(string, int64) ([]byte, error) { t.Fatal("binary/deep file read"); return nil, nil })
				if err != nil {
					t.Fatal(err)
				}
			}
			if !d.Complete || r.coverage.TotalKnown || r.state != "partial" || !d.Reasons[reason] {
				t.Fatalf("limit reported as complete coverage: %+v", r.coverage)
			}
			if len(d.Published) > r.coverage.CatalogLimit || r.coverage.FileBudget != 32 {
				t.Fatal("unbounded catalogue or file batch")
			}
		})
	}
}

// Slow sources must publish useful work before consuming the complete file quota.
func TestKnowledgeRemoteProgressiveYieldsAndResumes(t *testing.T) {
	ar := knowledgeArea{root: "source", source: "slow", name: "slow", kind: "sftp", scope: "w", origin: "o"}
	p := defaultKnowledgeIndexPolicy()
	entries := []map[string]any{}
	for i := 0; i < 6; i++ {
		entries = append(entries, map[string]any{"name": fmt.Sprintf("%d.md", i), "size": int64(1)})
	}
	d := newKnowledgeRemoteDiscovery()
	list := func(string) ([]map[string]any, error) { return entries, nil }
	read := func(string, int64) ([]byte, error) { time.Sleep(knowledgeBatchDuration); return []byte("x"), nil }
	r, err := d.step(context.Background(), ar, p, false, 32, 10, list, read)
	if err != nil {
		t.Fatal(err)
	}
	if r.coverage.Files != 1 || d.Complete || r.coverage.Pending == 0 {
		t.Fatalf("no useful partial batch: %+v", r.coverage)
	}
	first := r.nodes
	for !d.Complete {
		r, err = d.step(context.Background(), ar, p, false, 32, 10, list, func(string, int64) ([]byte, error) { return []byte("x"), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if r.coverage.Files != 6 {
		t.Fatalf("lost continuation: %+v", r.coverage)
	}
	for _, n := range first {
		if _, ok := d.Published[n.Path]; !ok {
			t.Fatalf("lost published node %s", n.Path)
		}
	}
}

// ── knowledge_ftp_live_test.go ──
// This fixture speaks FTP on real TCP sockets and implicit FTPS with a local
// certificate. The adapter is exercised with the system curl binary, not a
// subprocess stub, and the listener remains bound to loopback only.
func TestKnowledgeFTPAndFTPSLiveAdapters(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl is not installed")
	}
	fixtureDir := t.TempDir()
	caPath := writeFTPCertificate(t, fixtureDir)
	wrapperPath := path.Join(fixtureDir, "curl-with-local-ca")
	wrapper := fmt.Sprintf("#!/bin/sh\nCURL_CA_BUNDLE=%s\nexport CURL_CA_BUNDLE\nexec %s \"$@\"\n", shellQuote(caPath), shellQuote(curl))
	if err := os.WriteFile(wrapperPath, []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{"ftp", "ftps"} {
		t.Run(kind, func(t *testing.T) {
			server := newLiveFTPFixture(t, kind == "ftps", caPath)
			defer server.Close()

			a := testApp(t)
			a.curlBin = wrapperPath
			url := fmt.Sprintf("%s://127.0.0.1:%d/pub", kind, server.Port())
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{
				"sources": []any{sourceBody("live-ftp", "live ftp", kind, map[string]any{"url": url, "username": "fixture"}, false)},
				"secrets": map[string]any{"live-ftp": map[string]any{"password": "fixture-password"}},
			}), 200)

			ar := liveFTPSourceArea(t, a)
			entries, err := a.knowledgeAreaList(context.Background(), ar, ".")
			if err != nil {
				t.Fatalf("live %s directory listing: %v", kind, err)
			}
			if !liveFTPHas(entries, "selected", true) || !liveFTPHas(entries, "root.md", false) {
				t.Fatalf("live %s listing missing expected entries: %#v", kind, entries)
			}

			content, err := a.knowledgeAreaRead(context.Background(), ar, "root.md", 64*1024)
			if err != nil || string(content) != "FTP fixture root body\n" {
				t.Fatalf("live %s RETR content=%q err=%v", kind, content, err)
			}

			var result knowledgeRemoteResult
			for i := 0; i < 8; i++ {
				a.knowledgeUpdates.remoteMu.Lock()
				for _, memo := range a.knowledgeUpdates.remote {
					memo.checked = time.Time{}
				}
				a.knowledgeUpdates.remoteMu.Unlock()
				result = a.knowledgeRemoteCached(context.Background(), ar, false, 2, 1)
				if result.coverage.TotalKnown {
					break
				}
			}
			if !result.coverage.Progressive || !result.coverage.TotalKnown || result.coverage.Files != 2 {
				t.Fatalf("live %s progressive scan did not finish with two files: coverage=%+v message=%q", kind, result.coverage, result.message)
			}
			if !liveFTPGraphHas(result.nodes, "root.md") || !liveFTPGraphHas(result.nodes, "selected/note.md") {
				t.Fatalf("live %s progressive graph is missing files: %#v", kind, result.nodes)
			}
		})
	}
}

func liveFTPSourceArea(t *testing.T, a *App) knowledgeArea {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ar := range a.knowledgeAreasLocked(a.wsID(), a.workspace.Name(), a.reference.Name()) {
		if ar.source == "live-ftp" {
			return ar
		}
	}
	t.Fatal("live FTP source was not registered")
	return knowledgeArea{}
}

func liveFTPHas(entries []map[string]any, name string, wantDir bool) bool {
	for _, entry := range entries {
		if entry["name"] == name && entry["dir"] == wantDir {
			return true
		}
	}
	return false
}

func liveFTPGraphHas(nodes []knowledgeNode, name string) bool {
	for _, node := range nodes {
		if node.Path == name && node.Kind == "file" {
			return true
		}
	}
	return false
}

func writeFTPCertificate(t *testing.T, dir string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := path.Join(dir, "ftp-ca.pem")
	certFile, err := os.Create(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := pem.Encode(certFile, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		_ = certFile.Close()
		t.Fatal(err)
	}
	if err := certFile.Close(); err != nil {
		t.Fatal(err)
	}
	keyPath := path.Join(dir, "ftp-server-key.pem")
	keyFile, err := os.Create(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := pem.Encode(keyFile, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}); err != nil {
		_ = keyFile.Close()
		t.Fatal(err)
	}
	if err := keyFile.Close(); err != nil {
		t.Fatal(err)
	}
	return certPath
}

type liveFTPFixture struct {
	listener net.Listener
	tls      bool
	certFile string
	keyFile  string
	done     chan struct{}
}

func newLiveFTPFixture(t *testing.T, useTLS bool, certPath string) *liveFTPFixture {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &liveFTPFixture{listener: listener, tls: useTLS, certFile: certPath, keyFile: strings.TrimSuffix(certPath, "ftp-ca.pem") + "ftp-server-key.pem", done: make(chan struct{})}
	go f.serve()
	t.Cleanup(f.Close)
	return f
}

func (f *liveFTPFixture) Port() int { return f.listener.Addr().(*net.TCPAddr).Port }

func (f *liveFTPFixture) Close() {
	_ = f.listener.Close()
	select {
	case <-f.done:
	case <-time.After(time.Second):
	}
}

func (f *liveFTPFixture) serve() {
	defer close(f.done)
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *liveFTPFixture) handle(conn net.Conn) {
	defer conn.Close()
	if f.tls {
		cert, err := tlsLoadKeyPair(f.certFile, f.keyFile)
		if err != nil {
			return
		}
		tlsConn := tlsServer(conn, cert)
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn = tlsConn
	}
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	send := func(code int, msg string) bool {
		if _, err := fmt.Fprintf(w, "%d %s\r\n", code, msg); err != nil {
			return false
		}
		return w.Flush() == nil
	}
	if !send(220, "aide test FTP service") {
		return
	}
	cwd := "/"
	var passive net.Listener
	defer func() {
		if passive != nil {
			_ = passive.Close()
		}
	}()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		parts := strings.SplitN(strings.TrimSpace(line), " ", 2)
		command, arg := strings.ToUpper(parts[0]), ""
		if len(parts) > 1 {
			arg = parts[1]
		}
		switch command {
		case "USER":
			if !send(331, "password required") {
				return
			}
		case "PASS":
			if arg != "fixture-password" {
				_ = send(530, "login incorrect")
				return
			}
			if !send(230, "logged in") {
				return
			}
		case "SYST":
			if !send(215, "UNIX Type: L8") {
				return
			}
		case "FEAT":
			if _, err := w.WriteString("211-Features\r\n UTF8\r\n211 End\r\n"); err != nil || w.Flush() != nil {
				return
			}
		case "OPTS", "NOOP", "TYPE", "PBSZ", "PROT":
			if !send(200, "ok") {
				return
			}
		case "PWD":
			if !send(257, "\""+cwd+"\" is current directory") {
				return
			}
		case "CWD":
			if strings.HasPrefix(arg, "/") {
				cwd = path.Clean(arg)
			} else {
				cwd = path.Join(cwd, arg)
			}
			if cwd != "/pub" && cwd != "/pub/selected" {
				_ = send(550, "not found")
				continue
			}
			if !send(250, "directory changed") {
				return
			}
		case "EPSV":
			if passive != nil {
				_ = passive.Close()
			}
			passive, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				_ = send(425, "passive listener failed")
				return
			}
			p := passive.Addr().(*net.TCPAddr).Port
			if !send(229, fmt.Sprintf("Entering Extended Passive Mode (|||%d|)", p)) {
				return
			}
		case "PASV":
			if passive != nil {
				_ = passive.Close()
			}
			passive, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				_ = send(425, "passive listener failed")
				return
			}
			p := passive.Addr().(*net.TCPAddr).Port
			if !send(227, fmt.Sprintf("Entering Passive Mode (127,0,0,1,%d,%d)", p/256, p%256)) {
				return
			}
		case "LIST", "NLST":
			if passive == nil {
				_ = send(425, "use passive mode")
				continue
			}
			dataListener := passive
			passive = nil
			if !send(150, "opening data connection") {
				_ = dataListener.Close()
				return
			}
			data, acceptErr := dataListener.Accept()
			_ = dataListener.Close()
			if acceptErr != nil {
				_ = send(425, "data connection failed")
				continue
			}
			if f.tls {
				cert, certErr := tlsLoadKeyPair(f.certFile, f.keyFile)
				if certErr != nil {
					_ = data.Close()
					return
				}
				secured := tlsServer(data, cert)
				if handshakeErr := secured.Handshake(); handshakeErr != nil {
					_ = data.Close()
					_ = send(425, "TLS data connection failed")
					continue
				}
				data = secured
			}
			listing := "-rw-r--r-- 1 fixture fixture 23 Oct 13 12:00 root.md\r\n"
			if cwd == "/pub" {
				listing = "drwxr-xr-x 1 fixture fixture 0 Oct 13 12:00 selected\r\n" + listing
			}
			if cwd == "/pub/selected" {
				listing = "-rw-r--r-- 1 fixture fixture 30 Oct 13 12:00 note.md\r\n"
			}
			_, _ = data.Write([]byte(listing))
			_ = data.Close()
			if !send(226, "transfer complete") {
				return
			}
		case "RETR":
			if passive == nil {
				_ = send(425, "use passive mode")
				continue
			}
			dataListener := passive
			passive = nil
			content := []byte("FTP fixture root body\n")
			if strings.Contains(arg, "note.md") {
				content = []byte("FTP fixture nested note body\n")
			}
			if !send(150, "opening data connection") {
				_ = dataListener.Close()
				return
			}
			data, acceptErr := dataListener.Accept()
			_ = dataListener.Close()
			if acceptErr != nil {
				_ = send(425, "data connection failed")
				continue
			}
			if f.tls {
				cert, certErr := tlsLoadKeyPair(f.certFile, f.keyFile)
				if certErr != nil {
					_ = data.Close()
					return
				}
				secured := tlsServer(data, cert)
				if handshakeErr := secured.Handshake(); handshakeErr != nil {
					_ = data.Close()
					_ = send(425, "TLS data connection failed")
					continue
				}
				data = secured
			}
			_, _ = data.Write(content)
			_ = data.Close()
			if !send(226, "transfer complete") {
				return
			}
		case "QUIT":
			_ = send(221, "goodbye")
			return
		default:
			if !send(200, "ok") {
				return
			}
		}
	}
}

// Keep TLS calls behind helpers so the protocol fixture stays visually focused.
func tlsLoadKeyPair(certFile, keyFile string) (tls.Certificate, error) {
	return tls.LoadX509KeyPair(certFile, keyFile)
}
func tlsServer(conn net.Conn, cert tls.Certificate) *tls.Conn {
	return tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
}

// ── knowledge_ftp_progressive_test.go ──
func TestKnowledgeListingPreservesLargeDirectory(t *testing.T) {
	for _, unix := range []bool{false, true} {
		var b strings.Builder
		for i := 0; i < 2105; i++ {
			if unix {
				fmt.Fprintf(&b, "-rw-r--r-- 1 u g 5 Oct 9 12:00 file-%04d.md\n", i)
			} else {
				fmt.Fprintf(&b, "file-%04d.md\n", i)
			}
		}
		entries := knowledgeFTPListing(b.String(), ".")
		if len(entries) != 2105 {
			t.Fatalf("unix=%v silently truncated to %d", unix, len(entries))
		}
		if unix && len(parseSFTPList(b.String(), ".")) != 2000 {
			t.Fatal("interactive listing limit changed")
		}
	}
	if entries := knowledgeFTPListing("../escape\n.\n..\nsub/\ngood.md\n", "."); len(entries) != 2 {
		t.Fatal("unsafe listing entries", entries)
	}
}

// Exercise the configured adapter, memo and encrypted checkpoint using a
// deterministic curl subprocess. This is not a live FTP/TLS server acceptance.
func TestKnowledgeFTPProgressiveAdapter(t *testing.T) {
	for _, kind := range []string{"ftp", "ftps"} {
		t.Run(kind, func(t *testing.T) {
			a := testApp(t)
			stub := filepath.Join(t.TempDir(), "curl")
			script := `#!/bin/sh
url=""
for arg in "$@"; do case "$arg" in ftp*) url="$arg";; esac; done
case "$url" in
 */selected/)
  echo important.md
  i=0; while [ "$i" -lt 5 ]; do echo "file-$i.md"; i=$((i+1)); done;;
 */) echo selected/; echo excluded.md;;
 *) echo adapter-content;;
esac
`
			if err := os.WriteFile(stub, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			a.curlBin = stub
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []any{sourceBody("remote", "remote", kind, map[string]any{"url": kind + "://example.test/pub"}, false)}}), 200)
			p := defaultKnowledgeIndexPolicy()
			p.ScopePaths = map[string][]string{"remote": {"selected"}}
			p.PriorityPaths = map[string][]string{"remote": {"selected/important.md"}}
			v := indexPolicyResponse(t, a)
			requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", map[string]any{"policy": p, "workspaceId": v["workspaceId"], "revision": v["revision"]}), 200)
			area := func(app *App) knowledgeArea {
				app.mu.Lock()
				defer app.mu.Unlock()
				for _, ar := range app.knowledgeAreasLocked(app.wsID(), app.workspace.Name(), app.reference.Name()) {
					if ar.source == "remote" {
						return ar
					}
				}
				t.Fatal("missing source")
				return knowledgeArea{}
			}
			ar := area(a)
			step := func(app *App, ar knowledgeArea) knowledgeRemoteResult {
				app.knowledgeUpdates.remoteMu.Lock()
				for _, memo := range app.knowledgeUpdates.remote {
					memo.checked = time.Time{}
				}
				app.knowledgeUpdates.remoteMu.Unlock()
				return app.knowledgeRemoteCached(context.Background(), ar, false, 2, 1)
			}
			step(a, ar)
			r := step(a, ar)
			if !r.coverage.Progressive || r.coverage.Files != 2 || r.coverage.TotalKnown {
				t.Fatalf("no bounded progression: %+v %s", r.coverage, r.message)
			}
			found := false
			for _, n := range r.nodes {
				if n.Path == "selected/important.md" {
					found = true
				}
				if n.Path == "excluded.md" {
					t.Fatal("scope leak")
				}
			}
			if !found {
				t.Fatal("priority absent")
			}
			restarted, err := New(a.workPath, a.refPath, a.dataPath)
			if err != nil {
				t.Fatal(err)
			}
			defer restarted.Close()
			restarted.curlBin = stub
			ar = area(restarted)
			r = step(restarted, ar)
			if r.coverage.Files <= 2 {
				t.Fatalf("checkpoint did not resume: %+v %s", r.coverage, r.message)
			}
			for i := 0; i < 5 && !r.coverage.TotalKnown; i++ {
				r = step(restarted, ar)
			}
			if r.coverage.Files != 6 || !r.coverage.TotalKnown {
				t.Fatalf("incomplete catalogue: %+v %s", r.coverage, r.message)
			}
		})
	}
}

// ── knowledge_ftp_service_live_test.go ──
// Called only by the opt-in real protocol suite. Data and credentials belong
// to its disposable server; no user workspace or configured host is involved.
func assertKnowledgeFTPLiveProgressive(t *testing.T, host string) {
	for _, kind := range []string{"ftp", "ftps"} {
		t.Run(kind, func(t *testing.T) {
			a := testApp(t)
			seed := "index-seed"
			config := map[string]any{"host": host, "port": 22, "username": "fixture", "auth": "password", "path": "/srv/refs"}
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []any{sourceBody(seed, seed, "sftp", config, true)}, "secrets": map[string]any{seed: map[string]any{"password": "fixture-pass"}}}), 200)
			marker := "live-index-literal-" + kind
			for i := 0; i < 6; i++ {
				name := fmt.Sprintf("nested/live-file-%d.md", i)
				if i == 0 {
					name = "nested/live-priority.md"
				}
				body := map[string]string{"source": seed, "path": name, "content": "# Remote fixture\n" + marker + "\n"}
				previous := request(a, "GET", "/api/file?source="+seed+"&path="+url.QueryEscape(name), nil)
				if previous.Code == 200 {
					var file struct {
						Hash string `json:"hash"`
					}
					if err := json.Unmarshal(previous.Body.Bytes(), &file); err != nil || file.Hash == "" {
						t.Fatal("existing seed file has no revision hash", err)
					}
					body["hash"] = file.Hash
				}
				// A missing source file is currently reported as 400. The guarded
				// PUT below must still succeed; unreadable existing files cannot
				// be overwritten without their hash.
				requireStatus(t, request(a, "PUT", "/api/file", body), 200)
			}
			id := "live-index-" + kind
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []any{sourceBody(id, kind, kind, map[string]any{"url": "ftp://" + host, "username": "fixture"}, false)}, "secrets": map[string]any{id: map[string]any{"password": "fixture-pass"}}}), 200)
			policy := defaultKnowledgeIndexPolicy()
			policy.ScopePaths = map[string][]string{id: {"nested"}}
			policy.PriorityPaths = map[string][]string{id: {"nested/live-priority.md"}}
			version := indexPolicyResponse(t, a)
			requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", map[string]any{"policy": policy, "workspaceId": version["workspaceId"], "revision": version["revision"]}), 200)
			area := func(app *App) knowledgeArea {
				app.mu.Lock()
				defer app.mu.Unlock()
				for _, ar := range app.knowledgeAreasLocked(app.wsID(), app.workspace.Name(), app.reference.Name()) {
					if ar.source == id {
						return ar
					}
				}
				t.Fatal("source missing after load")
				return knowledgeArea{}
			}
			step := func(ctx context.Context, app *App) knowledgeRemoteResult {
				app.knowledgeUpdates.remoteMu.Lock()
				for _, memo := range app.knowledgeUpdates.remote {
					memo.checked = time.Time{}
				}
				app.knowledgeUpdates.remoteMu.Unlock()
				return app.knowledgeRemoteCached(ctx, area(app), false, 2, 1)
			}
			paths := func(r knowledgeRemoteResult) map[string]bool {
				out := map[string]bool{}
				for _, n := range r.nodes {
					if n.Kind != "file" {
						continue
					}
					if !strings.HasPrefix(n.Path, "nested/") || n.Source != id {
						t.Fatalf("source/scope leak: %+v", n)
					}
					out[n.Path] = true
				}
				return out
			}
			step(context.Background(), a) // Discover root; do not treat it as complete.
			r := step(context.Background(), a)
			before := paths(r)
			if r.coverage == nil || !r.coverage.Progressive || r.coverage.TotalKnown || len(before) == 0 || len(before) > 2 || !before["nested/live-priority.md"] {
				t.Fatalf("missing bounded priority publication: %+v paths=%v", r.coverage, before)
			}
			// New App loads sources, secrets, policy and encrypted cursor from disk.
			// This is an App reload, not a separate OS process or browser restart.
			reloaded, err := New(a.workPath, a.refPath, a.dataPath)
			if err != nil {
				t.Fatal(err)
			}
			defer reloaded.Close()
			r = step(context.Background(), reloaded)
			after := paths(r)
			if len(after) <= len(before) || len(after)-len(before) > 2 {
				t.Fatalf("checkpoint did not resume bounded progress: %d -> %d: %+v", len(before), len(after), r.coverage)
			}
			for p := range before {
				if !after[p] {
					t.Fatal("published node lost after reload", p)
				}
			}
			cancelled, cancel := context.WithCancel(context.Background())
			cancel()
			failed := step(cancelled, reloaded)
			if failed.state != "unavailable" || failed.coverage == nil || failed.coverage.TotalKnown || len(paths(failed)) != len(after) {
				t.Fatalf("cancellation lost published data or claimed completion: %+v", failed.coverage)
			}
			for batch := 0; batch < 12 && !r.coverage.TotalKnown; batch++ {
				r = step(context.Background(), reloaded)
				current := paths(r)
				if len(current) < len(after) || len(current)-len(after) > 2 {
					t.Fatalf("non-monotonic or unbounded batch: %d -> %d", len(after), len(current))
				}
				after = current
			}
			if !r.coverage.TotalKnown || r.coverage.Pending != 0 || len(after) != 7 {
				t.Fatalf("selected catalogue incomplete: %+v paths=%v", r.coverage, after)
			}
			graph := knowledgeGraph{Workspace: knowledgeID(reloaded.wsID(), "scope", "", "."), Nodes: r.nodes}
			found, err := reloaded.retrieveDocuments(context.Background(), graph, documentRequest{Query: marker, Mode: "original", Workspace: graph.Workspace, Source: id})
			if err != nil {
				t.Fatal(err)
			}
			if found.Engine != "literal-source-text" || len(found.Hits) != 6 || found.NextCursor != "" {
				t.Fatalf("literal remote retrieval incomplete: %+v", found)
			}
			seen := map[string]bool{}
			for _, hit := range found.Hits {
				if hit.File.Source != id || !after[hit.File.Path] || seen[hit.File.Path] || hit.Locator == "" || hit.Hash != hash([]byte("# Remote fixture\n"+marker+"\n")) || !strings.Contains(hit.Text, marker) {
					t.Fatalf("source evidence missing: %+v", hit)
				}
				seen[hit.File.Path] = true
			}
			if kind == "ftps" {
				addresses, err := net.LookupIP(host)
				if err != nil {
					t.Fatal(err)
				}
				var ip string
				for _, address := range addresses {
					if address.To4() != nil {
						ip = address.String()
						break
					}
				}
				if ip == "" {
					t.Fatal("fixture IPv4 address missing")
				}
				// Same real service and credentials, but its certificate only names
				// the fixture hostname. Faster scheduling must still reject this IP.
				requireStatus(t, request(reloaded, "PUT", "/api/sources", map[string]any{"sources": []any{sourceBody(id, kind, kind, map[string]any{"url": "ftp://" + ip, "username": "fixture"}, false)}}), 200)
				if body, err := reloaded.knowledgeAreaRead(context.Background(), area(reloaded), "nested/live-priority.md", 64*1024); err == nil || len(body) != 0 {
					t.Fatal("FTPS certificate hostname mismatch was accepted")
				}
			}
			t.Logf("PASS real %s: partial priority publication, disk App reload, cancellation retention, scoped catalogue7, literal source hits6", kind)
		})
	}
}

// ── knowledge_web_test.go ──
func TestKnowledgeWebParserTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	text := "throw new Error('source must not execute');\nasync function save(){return fetch('/api/save', {method:'POST'});}\ndocument.getElementById('save').addEventListener('click',save);\nfunction dynamic(url){fetch(url);}\n"
	units, err := codeParseBatch(ctx, "JavaScript", []knowledgeCodeFile{{ID: "F", Text: text}})
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 1 {
		t.Fatal(units)
	}
	u := units[0]
	if len(u.Diagnostics) != 0 || len(u.Events) != 1 || len(u.Requests) != 1 || len(u.UnresolvedWeb) != 1 {
		t.Fatalf("source records lost in parser transport: %+v", u)
	}
	e, r := u.Events[0], u.Requests[0]
	if e.Target != "save" || e.Callback != "save" || e.Line != 3 || e.Column != 1 || e.Event != "click" {
		t.Fatalf("event identity/position lost: %+v", e)
	}
	if r.Caller != e.Callback || r.URL != "/api/save" || r.Method != "POST" || r.Line != 2 || r.Column < 1 {
		t.Fatalf("request identity/position lost: %+v", r)
	}
	if u.UnresolvedWeb[0].Reason != "dynamic_url" || u.UnresolvedWeb[0].Line != 4 {
		t.Fatal(u.UnresolvedWeb)
	}
}

func TestKnowledgeWebHTMLParserTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	units, err := codeParseBatch(ctx, "HTML", []knowledgeCodeFile{{ID: "H", Text: "<button id='save'>保存</button>\n<script src='./app.js'></script>"}})
	if err != nil || len(units) != 1 {
		t.Fatalf("%+v %v", units, err)
	}
	u := units[0]
	if len(u.Diagnostics) != 0 || len(u.Symbols) != 1 || len(u.Scripts) != 1 || u.Scripts[0].Path != "./app.js" || u.Symbols[0].Key != "button#save" {
		t.Fatalf("HTML transport lost identity: %+v", u)
	}
}

func TestKnowledgeWebGoRouteDeclarations(t *testing.T) {
	source := `package main
import http "net/http"
type App struct{}
func (a *App) save(w http.ResponseWriter,r *http.Request){}
func handler(w http.ResponseWriter,r *http.Request){}
func (a *App) routes(){
 mux:=http.NewServeMux()
 mux.HandleFunc("POST /api/save", a.save)
 http.HandleFunc("GET /api/read", handler)
 mux.HandleFunc("/api/inline",func(w http.ResponseWriter,r *http.Request){})
}

func bind(mux *http.ServeMux){mux.HandleFunc("GET /api/bound",handler)}
`
	u := codeGo(knowledgeCodeFile{ID: "G", Node: knowledgeNode{Path: "server.go"}, Text: source})
	if len(u.Routes) != 4 {
		t.Fatalf("lost source route declaration: %+v", u)
	}
	for i, want := range []string{"App.save", "handler", "App.routes.anonymous@10:31", "handler"} {
		r := u.Routes[i]
		if i == 2 {
			if !strings.HasPrefix(r.Handler, "App.routes.anonymous@10:") {
				t.Fatal(r)
			}
		} else if r.Handler != want {
			t.Fatalf("route %d: %+v", i, r)
		}
		if r.Line < 8 || r.Column < 1 {
			t.Fatal(r)
		}
	}
	if u.Routes[0].Method != "POST" || u.Routes[0].Path != "/api/save" || u.Routes[1].Pattern != "GET /api/read" {
		t.Fatal(u.Routes)
	}
	for _, text := range []string{
		`func bad(){mux:=http.NewServeMux();mux=custom;mux.HandleFunc("/fake",handler)}`,
		`func bad(http *Custom){http.HandleFunc("/fake",handler)}`,
		`func bad(){custom.HandleFunc("/fake",handler)}`,
		`func bad(){mux:=http.NewServeMux();mux.HandleFunc(path,handler)}`,
		`func bad(callback func(http.ResponseWriter,*http.Request)){http.HandleFunc("/fake",callback)}`,
	} {
		x := codeGo(knowledgeCodeFile{ID: "G", Node: knowledgeNode{Path: "server.go"}, Text: "package main\nimport http \"net/http\"\nfunc handler(w http.ResponseWriter,r *http.Request){}\n" + text})
		resolved := 0
		for _, route := range x.Routes {
			if route.Handler != "" {
				resolved++
			}
		}
		if resolved != 0 || len(x.UnresolvedWeb) == 0 {
			t.Fatalf("invented or silently lost route: %+v", x)
		}
	}
}

const knowledgeWebServerFixture = `package main
import "net/http"
func service(){}
func handler(w http.ResponseWriter,r *http.Request){service()}
func routes(){mux:=http.NewServeMux();mux.HandleFunc("POST /api/save",handler)}
`

func TestKnowledgeWebIndexedPathAPI(t *testing.T) {
	a := testApp(t)
	files := map[string]string{
		"index.html": "<button id='save'>保存</button>\n<script src='./app.js'></script>",
		"app.js":     "async function save(){fetch('/api/save',{method:'POST'});}\ndocument.getElementById('save').onclick=save;",
		"server.go":  knowledgeWebServerFixture,
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g := a.knowledgeSnapshotModeCached(context.Background(), true, nil)
	from, to := "", ""
	for _, n := range g.Nodes {
		if n.Name == "button#save" {
			from = n.ID
		}
		if n.Name == "service" {
			to = n.ID
		}
	}
	if from == "" || to == "" {
		t.Fatalf("actual index omitted endpoints: code=%+v warnings=%+v", g.Code, g.Warnings)
	}
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	s := &a.knowledgeUpdates
	s.once.Do(func() { s.gate = make(chan struct{}, 1) })
	s.workspace, s.epoch = workspace, epoch
	s.views[1] = &knowledgeUpdateView{revision: "web-fixture", graph: g}
	q := knowledgePathRequest{Workspace: workspace, Revision: "web-fixture", Code: true, From: from, To: to}
	w := request(a, "POST", "/api/knowledge-map/paths", q)
	requireStatus(t, w, 200)
	var result knowledgePathResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Found || len(result.Steps) != 6 || result.Workspace != workspace || result.Revision != q.Revision {
		t.Fatalf("actual index/HTTP chain missing: %+v", result)
	}
	for i, step := range result.Steps {
		if step.Edge.Line < 1 || step.Edge.Column < 1 || result.Nodes[i].ContentHash == "" {
			t.Fatalf("lost source identity step %d: %+v", i, step)
		}
	}
	q.Revision = "stale"
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	q.Revision = "web-fixture"
	q.Code = false
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	q.Code = true
	q.Workspace = "other"
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
}

func knowledgeWebGraphFixture(t *testing.T, html, js, server, serverRoot string) knowledgeGraph {
	t.Helper()
	files := []knowledgeCodeFile{
		{ID: "H", Text: html, Node: knowledgeNode{ID: "H", Kind: "file", Root: "workspace", Region: "workspace", Path: "index.html"}},
		{ID: "J", Text: js, Node: knowledgeNode{ID: "J", Kind: "file", Root: "workspace", Region: "workspace", Path: "app.js"}},
		{ID: "G", Text: server, Node: knowledgeNode{ID: "G", Kind: "file", Root: serverRoot, Region: serverRoot, Path: "server.go"}},
	}
	g := knowledgeGraph{Workspace: "fixture", Nodes: []knowledgeNode{files[0].Node, files[1].Node, files[2].Node}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	expandKnowledgeCode(ctx, &g, files)
	return g
}

func TestKnowledgeWebButtonServicePath(t *testing.T) {
	g := knowledgeWebGraphFixture(t, "<main>\n  <button id='save'>保存</button>\n<script src='./app.js'></script></main>", "async function save(){return fetch('/api/save',{method:'POST'});}\ndocument.getElementById('save').addEventListener('click',save);", knowledgeWebServerFixture, "workspace")
	from, to := "", ""
	for _, n := range g.Nodes {
		if n.Name == "button#save" {
			from = n.ID
		}
		if n.Name == "service" {
			to = n.ID
		}
	}
	result, err := findKnowledgePath(context.Background(), g, knowledgePathRequest{From: from, To: to})
	if err != nil || !result.Found || len(result.Steps) != 6 {
		t.Fatalf("missing real multi-stage chain: %+v %v graph=%+v diagnostics=%+v", result, err, g.Edges, g.Code.Diagnostics)
	}
	want := []string{"dom_event", "event_callback", "http_request", "http_route", "route_handler", "call_candidate"}
	if result.Steps[0].Edge.Line != 2 || result.Steps[0].Edge.Column != 3 {
		t.Fatalf("HTML source position lost: %+v", result.Steps[0])
	}
	for i, step := range result.Steps {
		if step.Edge.Kind != want[i] || step.Edge.Line < 1 || step.Edge.Column < 1 || step.Edge.Evidence == "" || step.Edge.Confidence == "" {
			t.Fatalf("step %d lost provenance: %+v", i, step)
		}
		if result.Nodes[i].ContentHash == "" {
			t.Fatalf("step %d lost content identity", i)
		}
	}
}

func TestKnowledgeWebRouteAndPageIsolation(t *testing.T) {
	page := "<button id='save'>x</button><script src='./app.js'></script>"
	js := "function save(){fetch('/api/save',{method:'POST'});} document.getElementById('save').onclick=save;"
	for _, tc := range []struct{ name, html, js, server, root, absent string }{
		{"unloaded script", "<button id='save'>x</button>", js, knowledgeWebServerFixture, "workspace", "dom_event"},
		{"duplicate DOM ID", page + "<div id='save'></div>", js, knowledgeWebServerFixture, "workspace", "dom_event"},
		{"external base", "<base href='https://external.test/'>" + page, js, knowledgeWebServerFixture, "workspace", "dom_event"},
		{"wrong method", page, strings.ReplaceAll(js, "'POST'", "'DELETE'"), knowledgeWebServerFixture, "workspace", "http_route"},
		{"external origin", page, strings.ReplaceAll(js, "'/api/save'", "'https://external.test/api/save'"), knowledgeWebServerFixture, "workspace", "http_route"},
		{"cross root", page, js, knowledgeWebServerFixture, "context", "http_route"},
		{"duplicate route", page, js, strings.ReplaceAll(knowledgeWebServerFixture, "mux.HandleFunc(\"POST /api/save\",handler)", "mux.HandleFunc(\"POST /api/save\",handler);mux.HandleFunc(\"POST /api/save\",handler)"), "workspace", "http_route"},
		{"unknown duplicate handler", page, js, strings.ReplaceAll(knowledgeWebServerFixture, "mux.HandleFunc(\"POST /api/save\",handler)", "mux.HandleFunc(\"POST /api/save\",handler);mux.HandleFunc(\"POST /api/save\",unknown)"), "workspace", "http_route"},
		{"dynamic registration", page, js, strings.ReplaceAll(knowledgeWebServerFixture, "mux.HandleFunc(\"POST /api/save\",handler)", "mux.HandleFunc(\"POST /api/save\",handler);mux.HandleFunc(dynamicPattern,handler)"), "workspace", "http_route"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := knowledgeWebGraphFixture(t, tc.html, tc.js, tc.server, tc.root)
			for _, e := range g.Edges {
				if e.Kind == tc.absent {
					t.Fatalf("invented %s: %+v", tc.absent, e)
				}
			}
			if g.Code.WebUnresolved == 0 {
				t.Fatal("lost unresolved evidence")
			}
		})
	}
}

// ── knowledge_web_helpers_test.go ──
func TestKnowledgeWebHelperPathIsolation(t *testing.T) {
	js := `const $=id=>document.getElementById(id);
async function api(path,options={}){const headers={};const response=await fetch('/api'+path,{...options,headers});return response.json();}
function save(){api('/save',{method:'POST'});}
function other(){api('/other');}
$('save').onclick=save;
$('other').onclick=other;`
	server := strings.ReplaceAll(knowledgeWebServerFixture, `mux.HandleFunc("POST /api/save",handler)`, `mux.HandleFunc("POST /api/save",handler);mux.HandleFunc("GET /api/other",otherHandler)`) + "\nfunc otherHandler(w http.ResponseWriter,r *http.Request){otherService()}\nfunc otherService(){}\n"
	g := knowledgeWebGraphFixture(t, `<button id="save">保存</button><button id="other">其他</button><script src="/app.js?v=1"></script>`, js, server, "workspace")
	ids := map[string]string{}
	for _, n := range g.Nodes {
		ids[n.Name] = n.ID
	}
	result, err := findKnowledgePath(context.Background(), g, knowledgePathRequest{From: ids["button#save"], To: ids["service"]})
	if err != nil || !result.Found || len(result.Steps) != 6 {
		t.Fatalf("helper/root script path missing: %+v %v diagnostics=%+v", result, err, g.Code.Diagnostics)
	}
	if e := result.Steps[2].Edge; e.Confidence != "source_template" || !strings.Contains(e.Evidence, "wrapper api") {
		t.Fatalf("wrapper evidence promoted/lost: %+v", e)
	}
	result, err = findKnowledgePath(context.Background(), g, knowledgePathRequest{From: ids["button#save"], To: ids["otherService"]})
	if err != nil || result.Found {
		t.Fatalf("shared API wrapper mixed call-site contexts: %+v %v", result, err)
	}
}

func TestKnowledgeWebRootScriptAmbiguity(t *testing.T) {
	page := knowledgeCodeFile{ID: "H", Node: knowledgeNode{Root: "workspace", Region: "workspace", Path: "web/index.html"}}
	files := map[string]knowledgeCodeFile{
		"J1": {ID: "J1", Node: knowledgeNode{Root: "workspace", Region: "workspace", Path: "web/app.js"}},
		"J2": {ID: "J2", Node: knowledgeNode{Root: "workspace", Region: "workspace", Path: "app.js"}},
	}
	if got := knowledgeWebScriptFile(page, "/app.js?v=1", files); got != "" {
		t.Fatal("ambiguous source root silently selected", got)
	}
	delete(files, "J2")
	if got := knowledgeWebScriptFile(page, "/app.js?v=1", files); got != "J1" {
		t.Fatal(got)
	}
	for _, src := range []string{"//external.test/app.js", "https://external.test/app.js", "file:///app.js"} {
		if got := knowledgeWebScriptFile(page, src, files); got != "" {
			t.Fatal(src, got)
		}
	}
}

// ── knowledge_typescript_test.go ──
func TestIssue801TypeScriptTSXSymbolsAndRelativeCalls(t *testing.T) {
	files := []knowledgeCodeFile{
		{ID: "worker", Node: knowledgeNode{ID: "worker", Path: "worker.ts", Root: "workspace"}, Text: "export function StarLinkTypeScriptWorker(value: number): number { return value + 1; }\n"},
		{ID: "caller", Node: knowledgeNode{ID: "caller", Path: "caller.ts", Root: "workspace"}, Text: "import { StarLinkTypeScriptWorker } from './worker';\nexport function StarLinkTypeScriptCaller(value: number): number { return StarLinkTypeScriptWorker(value); }\n"},
		{ID: "component", Node: knowledgeNode{ID: "component", Path: "component.tsx", Root: "workspace"}, Text: "type Props = {name: string};\nexport function TypedComponent(props: Props) {return <span>{props.name}</span>;}\n"},
	}
	g := knowledgeGraph{}
	for _, file := range files {
		g.Nodes = append(g.Nodes, file.Node)
	}
	expandKnowledgeCode(context.Background(), &g, files)
	found := map[string]string{}
	for _, n := range g.Nodes {
		if n.Kind == "symbol" {
			found[n.Name] = n.ID
			if n.Language != "TypeScript" {
				t.Fatal("language missing", n)
			}
			if n.Line < 1 || n.ParentFile == "" {
				t.Fatal("source position missing", n)
			}
		}
	}
	for _, name := range []string{"StarLinkTypeScriptWorker", "StarLinkTypeScriptCaller", "TypedComponent"} {
		if found[name] == "" {
			t.Fatalf("missing %s: %+v", name, g.Code)
		}
	}
	var matched bool
	for _, edge := range g.Edges {
		if edge.From == found["StarLinkTypeScriptCaller"] && edge.To == found["StarLinkTypeScriptWorker"] {
			if edge.Kind != "call_candidate" || edge.Confidence != "name_candidate" {
				t.Fatal("static edge promoted", edge)
			}
			matched = true
		}
	}
	if !matched {
		t.Fatalf("relative imported call missing: %+v", g.Edges)
	}
	if !strings.Contains(strings.Join(g.Code.Diagnostics, "\n"), "JSX/TSX") {
		t.Fatal("JSX dispatch limit not disclosed")
	}
}

func TestTypeScriptSourceOnlySyntaxFailureAndAmbiguity(t *testing.T) {
	files := []knowledgeCodeFile{
		{ID: "bad", Node: knowledgeNode{ID: "bad", Path: "bad.ts"}, Text: "export function broken(value: ) {}"},
		{ID: "namespace", Node: knowledgeNode{ID: "namespace", Path: "namespace.ts"}, Text: "namespace Hidden { export function Run(){} }"},
		{ID: "types", Node: knowledgeNode{ID: "types", Path: "types.ts"}, Text: "import type {Danger} from './worker';\ndeclare function declared():void;\nexport function runtime(){ return 1; }"},
	}
	units, err := codeParseBatch(context.Background(), "JavaScript", files)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 3 || len(units[0].Diagnostics) == 0 || len(units[0].Symbols) != 0 || len(units[1].Diagnostics) == 0 || len(units[1].Symbols) != 0 {
		t.Fatalf("unsupported syntax did not fail closed: %+v", units)
	}
	if len(units[2].Imports) != 0 || len(units[2].Calls) != 0 || len(units[2].Symbols) != 1 || units[2].Symbols[0].Name != "runtime" {
		t.Fatalf("type-only declarations became runtime evidence: %+v", units[2])
	}
}

func TestTypeScriptNeverExecutesProjectSource(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	text := "require('node:fs').writeFileSync(" + strconv.Quote(marker) + ",'executed');export function Safe(value:number):number{return value;}"
	units, err := codeParseBatch(context.Background(), "JavaScript", []knowledgeCodeFile{{ID: "untrusted", Text: text, Node: knowledgeNode{Path: "untrusted.ts"}}})
	if err != nil || len(units) != 1 || len(units[0].Symbols) != 1 {
		t.Fatalf("source parser unavailable: %+v %v", units, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("project source was executed", err)
	}
}

// ── knowledge_coverage_test.go ──
func coverageSource(t *testing.T, graph knowledgeGraph, region string) knowledgeSource {
	t.Helper()
	for _, source := range graph.Sources {
		if source.Region == region {
			return source
		}
	}
	t.Fatal("missing source", region)
	return knowledgeSource{}
}
func TestKnowledgeCoverageSmallLocal(t *testing.T) {
	a := testApp(t)
	before := coverageSource(t, a.knowledgeSnapshot(context.Background()), "workspace").Coverage
	if err := os.WriteFile(filepath.Join(a.workPath, "readme.md"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, ".secret"), []byte("ignored"), 0600); err != nil {
		t.Fatal(err)
	}
	g := a.knowledgeSnapshot(context.Background())
	source := coverageSource(t, g, "workspace")
	if source.State != "ready" || source.Coverage == nil {
		t.Fatal(source)
	}
	c := source.Coverage
	if c.Files != before.Files+1 || c.Directories != before.Directories || c.TotalKnown || c.TextBytesPerFile != 8192 || len(c.Reasons) != 0 {
		t.Fatal(c)
	}
}
func TestKnowledgeCoverageFileBudget(t *testing.T) {
	a := testApp(t)
	for i := 0; i < 801; i++ {
		if err := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("f%04d.txt", i)), []byte("text"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g := a.knowledgeSnapshot(context.Background())
	s := coverageSource(t, g, "workspace")
	c := s.Coverage
	if s.State != "partial" || c == nil || c.Files != c.FileBudget || c.TotalKnown {
		t.Fatal(s)
	}
	found := false
	for _, r := range c.Reasons {
		found = found || r == "files"
	}
	if !found && (!c.Progressive || c.Pending == 0) {
		t.Fatal("missing explicit budget or pending coverage", c)
	}
	// Coverage is part of revision identity and survives a delta with no node changes.
	rev := knowledgeGraphRevision(&g)
	view := &knowledgeUpdateView{graph: g, revision: rev.id, history: []knowledgeRevision{rev}}
	delta := knowledgeDelta(view, rev.id)
	if len(delta.Nodes) != 0 || coverageSource(t, knowledgeGraph{Sources: delta.Sources}, "workspace").Coverage.Files != c.Files {
		t.Fatal(delta)
	}
	old := rev.id
	g.Sources[1].Coverage.Reasons = append(c.Reasons, "time")
	if knowledgeGraphRevision(&g).id == old {
		t.Fatal("coverage change did not revise graph")
	}
}

func TestKnowledgeCoverageDirectoryBeyondLegacyThousandEntryLimit(t *testing.T) {
	a := testApp(t)
	// Keep this fixture to one active area so it can use most of the 4,000-file
	// per-source ceiling; production divides the global budget among active areas.
	a.mu.Lock()
	reference, sources := a.reference, a.sourceRegistry.Sources
	a.reference, a.sourceRegistry.Sources = nil, nil
	a.mu.Unlock()
	t.Cleanup(func() {
		a.mu.Lock()
		a.reference, a.sourceRegistry.Sources = reference, sources
		a.mu.Unlock()
	})
	const count = 3800
	flat := filepath.Join(a.workPath, "flat")
	if err := os.MkdirAll(flat, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		name := filepath.Join(flat, fmt.Sprintf("f%04d.txt", i))
		if err := os.WriteFile(name, []byte("text"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := defaultKnowledgeIndexPolicy()
	p.FileBudget = 4000
	p.DirectoryBudget = 500
	v := indexPolicyResponse(t, a)
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", map[string]any{
		"policy": p, "workspaceId": v["workspaceId"], "revision": v["revision"],
	}), 200)

	// A nil scan cache deliberately exercises the bounded direct snapshot path.
	started := time.Now()
	graph := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
	elapsed := time.Since(started)
	source := coverageSource(t, graph, "workspace")
	indexedFixtures := 0
	for _, node := range graph.Nodes {
		if node.Root == "workspace" && node.Kind == "file" && strings.HasPrefix(node.Path, "flat/") {
			indexedFixtures++
		}
	}
	if source.State != "ready" || source.Coverage == nil || source.Coverage.Files < count || indexedFixtures != count {
		t.Fatalf("large but in-budget directory was truncated: state=%s coverage=%+v indexed fixtures=%d want=%d", source.State, source.Coverage, indexedFixtures, count)
	}
	if len(source.Coverage.Reasons) != 0 {
		t.Fatalf("complete directory reported truncation: %+v", source.Coverage)
	}
	t.Logf("indexed %d flat files in %s (%.0f files/s)", indexedFixtures, elapsed.Round(time.Millisecond), float64(indexedFixtures)/elapsed.Seconds())
}

func TestKnowledgeCoverageDirectoryBeyondDynamicEntryBudgetIsExplicit(t *testing.T) {
	a := testApp(t)
	// Isolate the workspace source so this fixture exercises its full configured
	// 4,000-file budget instead of the production per-area split.
	a.mu.Lock()
	reference, sources := a.reference, a.sourceRegistry.Sources
	a.reference, a.sourceRegistry.Sources = nil, nil
	a.mu.Unlock()
	t.Cleanup(func() {
		a.mu.Lock()
		a.reference, a.sourceRegistry.Sources = reference, sources
		a.mu.Unlock()
	})
	const count = 10000
	flat := filepath.Join(a.workPath, "flat")
	if err := os.MkdirAll(flat, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		name := filepath.Join(flat, fmt.Sprintf("f%04d.txt", i))
		if err := os.WriteFile(name, []byte("text"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := defaultKnowledgeIndexPolicy()
	p.FileBudget = 4000
	p.DirectoryBudget = 1000
	v := indexPolicyResponse(t, a)
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", map[string]any{
		"policy": p, "workspaceId": v["workspaceId"], "revision": v["revision"],
	}), 200)

	// A nil scan cache deliberately exercises the bounded direct snapshot path.
	started := time.Now()
	graph := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
	elapsed := time.Since(started)
	source := coverageSource(t, graph, "workspace")
	if source.State != "partial" || source.Coverage == nil || source.Coverage.Files != p.FileBudget {
		t.Fatalf("directory over budget was not explicitly bounded: state=%s coverage=%+v", source.State, source.Coverage)
	}
	indexedFixtures := 0
	for _, node := range graph.Nodes {
		if node.Root == "workspace" && node.Kind == "file" && strings.HasPrefix(node.Path, "flat/") {
			indexedFixtures++
		}
	}
	if indexedFixtures != p.FileBudget {
		t.Fatalf("over-budget flat directory indexed %d fixture files, want %d", indexedFixtures, p.FileBudget)
	}
	t.Logf("bounded a %d-file flat directory at %d files in %s (%.0f indexed files/s)", count, indexedFixtures, elapsed.Round(time.Millisecond), float64(indexedFixtures)/elapsed.Seconds())
	found := false
	for _, reason := range source.Coverage.Reasons {
		found = found || reason == "directory_entries"
	}
	if !found {
		t.Fatalf("directory boundary was not reported: %+v", source.Coverage)
	}
}

func TestKnowledgeCoverageDepthBudget(t *testing.T) {
	a := testApp(t)
	before := coverageSource(t, a.knowledgeSnapshot(context.Background()), "workspace").Coverage
	p := a.workPath
	for i := 0; i < 9; i++ {
		p = filepath.Join(p, "nested")
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	s := coverageSource(t, a.knowledgeSnapshot(context.Background()), "workspace")
	found := false
	for _, reason := range s.Coverage.Reasons {
		found = found || reason == "depth"
	}
	if s.State != "partial" || !found || s.Coverage.Directories != before.Directories+7 {
		t.Fatal(s)
	}
}

func TestKnowledgeCoverageSessionLimit(t *testing.T) {
	a := testApp(t)
	a.mu.Lock()
	for i := 1; i <= 201; i++ {
		id := fmt.Sprintf("session%04d", i)
		a.sessions[id] = &Session{ID: id, Number: i, Title: id}
	}
	a.mu.Unlock()
	source := coverageSource(t, a.knowledgeSnapshot(context.Background()), "sessions")
	if source.State != "partial" || source.NodeCount != 200 || source.Message == "" {
		t.Fatal(source)
	}
}

// ── knowledge_context_dedup_test.go ──
func TestKnowledgeBuiltinContextIndexedOnceWithReadCompatibility(t *testing.T) {
	a := testApp(t)
	const body = "# reference evidence\n"
	if err := os.WriteFile(filepath.Join(a.refPath, "reference.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	areas := a.knowledgeAreasLocked(a.wsID(), a.workspace.Name(), a.reference.Name())
	var alias knowledgeArea
	for _, ar := range areas {
		if ar.source == contextSource {
			alias = ar
		}
	}
	a.mu.Unlock()
	if alias.origin == "" {
		t.Fatal("missing existing built-in read identity")
	}
	g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
	counts := map[string]int{}
	var canonical knowledgeNode
	for _, n := range g.Nodes {
		if n.Kind == "file" && n.Path == "reference.md" {
			counts[n.Region]++
			if n.Root == "context" {
				canonical = n
			}
		}
	}
	if counts["context"] != 1 || counts["source:context"] != 0 {
		t.Fatalf("built-in reference indexed twice or canonical identity lost: %v", counts)
	}
	if canonical.ID != knowledgeID(a.wsID(), "context", "", "reference.md") {
		t.Fatal("canonical node identity changed", canonical.ID)
	}
	for _, source := range g.Sources {
		if source.Region == "source:context" {
			t.Fatal("redundant source still consumes index budget")
		}
	}
	check := func(b []byte, err error) {
		t.Helper()
		if err != nil || string(b) != body {
			t.Fatalf("existing reference read broken: %q %v", b, err)
		}
	}
	check(a.knowledgeReadNode(context.Background(), canonical, g.Workspace, 1024))
	check(a.knowledgeReadViewer(context.Background(), "context", "", canonical.Path, canonical.Origin, g.Workspace, 1024))
	check(a.knowledgeReadViewer(context.Background(), "source", contextSource, canonical.Path, alias.origin, g.Workspace, 1024))
	check(a.knowledgeReadSource(context.Background(), alias.src, canonical.Path, 1024))
	if _, err := a.knowledgeReadViewer(context.Background(), "source", contextSource, canonical.Path, alias.origin+"stale", g.Workspace, 1024); err == nil {
		t.Fatal("stale viewer origin accepted")
	}
	// An explicit custom alias and the independently writable docs source retain
	// their own identity even when they happen to refer to the same directory.
	a.mu.Lock()
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, Source{ID: "custom-ref", Name: "custom", Type: "local", Enabled: true, Config: SourceConfig{Path: "/context"}})
	a.mu.Unlock()
	g = a.knowledgeSnapshotModeCached(context.Background(), false, nil)
	custom, docs := false, false
	for _, source := range g.Sources {
		custom = custom || source.Region == "source:custom-ref"
		docs = docs || source.Region == "source:system-docs"
	}
	if !custom || !docs {
		t.Fatal("explicit custom or distinct docs source was hidden", custom, docs)
	}
	customFiles := 0
	for _, n := range g.Nodes {
		if n.Kind == "file" && n.Path == "reference.md" && n.Source == "custom-ref" {
			customFiles++
		}
	}
	if customFiles != 1 {
		t.Fatal("custom alias lost its file", customFiles)
	}
}

// ── knowledge_code_budget_test.go ──
func TestKnowledgeCodeBudgetExcludesCatalogueEdges(t *testing.T) {
	files := []knowledgeCodeFile{
		{ID: "H", Text: "<button id='save'>Save</button>\n<script src='./app.js'></script>", Node: knowledgeNode{ID: "H", Kind: "file", Root: "workspace", Path: "index.html"}},
		{ID: "J", Text: "async function save(){return fetch('/api/save',{method:'POST'});}\ndocument.getElementById('save').addEventListener('click',save);", Node: knowledgeNode{ID: "J", Kind: "file", Root: "workspace", Path: "app.js"}},
		{ID: "G", Text: knowledgeWebServerFixture, Node: knowledgeNode{ID: "G", Kind: "file", Root: "workspace", Path: "server.go"}},
	}
	g := knowledgeGraph{Nodes: []knowledgeNode{files[0].Node, files[1].Node, files[2].Node}}
	for i := 0; i < 20000; i++ {
		id := fmt.Sprintf("D%d", i)
		g.Nodes = append(g.Nodes, knowledgeNode{ID: id, Kind: "directory"})
		g.Edges = append(g.Edges, knowledgeEdge{From: "root", To: id, Kind: "contains"})
	}
	expandKnowledgeCode(context.Background(), &g, files)
	from, to := "", ""
	for _, n := range g.Nodes {
		if n.Name == "button#save" {
			from = n.ID
		}
		if n.Name == "service" {
			to = n.ID
		}
	}
	result, err := findKnowledgePath(context.Background(), g, knowledgePathRequest{From: from, To: to})
	if err != nil || !result.Found || len(result.Steps) != 6 {
		t.Fatalf("catalogue edges consumed code relation budget: found=%v steps=%d err=%v", result.Found, len(result.Steps), err)
	}
	if g.Truncated {
		t.Fatal("unrelated catalogue falsely exhausted code budget")
	}
	// The code budget remains finite even with unrelated catalogue edges.
	for i := knowledgeCodeEdgeCount(g.Edges); i < knowledgeCodeEdgeLimit; i++ {
		g.Edges = append(g.Edges, knowledgeEdge{From: "H", To: fmt.Sprintf("reserved%d", i), Kind: "defines"})
	}
	before := len(g.Edges)
	expandKnowledgeCode(context.Background(), &g, files)
	if len(g.Edges) != before || !g.Truncated {
		t.Fatal("exhausted code budget admitted more relations")
	}
}

// ── knowledge_code_shadow_test.go ──
func TestKnowledgeCodeLexicalBindings(t *testing.T) {
	for _, test := range []struct {
		name, path, text string
		calls            map[string]string
		unresolved       int
	}{
		{"js-parameter", "main.js", "function target(){}\nfunction entry(target){target()}\nfunction positive(){target()}\n", map[string]string{"positive": "target"}, 1},
		{"python-parameter", "main.py", "def target(): pass\ndef entry(target):\n target()\ndef positive():\n target()\n", map[string]string{"positive": "target"}, 1},
		{"js-block", "main.js", "function target(){}\nfunction entry(){ {let target;target()} target() }\n", map[string]string{"entry": "target"}, 1},
		{"js-var-hoisting", "main.js", "function target(){}\nfunction entry(){target();if(true){var target}}\n", nil, 1},
		{"js-captured-parameter", "main.js", "function target(){}\nfunction entry(target){function inner(){target()}}\n", nil, 1},
		{"python-local-before-assignment", "main.py", "def target(): pass\ndef entry():\n target()\n target=unknown\n", nil, 1},
		{"python-captured-parameter", "main.py", "def target(): pass\ndef entry(target):\n def inner():\n  target()\n", nil, 1},
		{"python-class-not-closure", "main.py", "def target(): pass\nclass C:\n def target(self): pass\n def entry(self):\n  target()\n", map[string]string{"C.entry": "target"}, 0},
		{"python-global", "main.py", "def target(): pass\ndef outer():\n def target(): pass\n def entry():\n  global target\n  target()\n", map[string]string{"outer.entry": "target"}, 0},
		{"python-nonlocal", "main.py", "def target(): pass\ndef outer():\n def target(): pass\n def entry():\n  nonlocal target\n  target()\n", map[string]string{"outer.entry": "outer.target"}, 0},
		{"python-comprehension", "main.py", "def target(): pass\ndef entry(values):\n [target() for target in values]\n target()\n", map[string]string{"entry": "target"}, 1},
		{"js-assigned-function", "main.js", "const target=()=>{};\nfunction entry(){target()}\n", map[string]string{"entry": "target"}, 0},
		{"python-assigned-lambda", "main.py", "target=lambda: None\ndef entry():\n target()\n", map[string]string{"entry": "anonymous@1:1"}, 0},
		{"js-var-redeclaration", "main.js", "var target;function target(){}\nfunction entry(){target()}\n", map[string]string{"entry": "target"}, 0},
		{"js-destructured-parameter", "main.js", "function target(){}\nfunction entry({target}){target()}\n", nil, 1},
		{"js-default-parameter-shadow", "main.js", "function target(){}\nfunction entry(target=target()){}\n", nil, 1},
		{"js-this-method", "main.js", "class C{target(){} entry(){this.target()}}\n", map[string]string{"C.entry": "C.target"}, 0},
		{"python-global-assignment", "main.py", "def target(): pass\ndef entry():\n global target\n target=unknown\n target()\n", nil, 1},
		{"python-nonlocal-forward-assignment", "main.py", "def target(): pass\ndef outer():\n def entry():\n  nonlocal target\n  target=unknown\n  target()\n def target(): pass\n", nil, 1},
		{"python-comprehension-walrus", "main.py", "def target(): pass\ndef entry(values):\n [(target:=value) for value in values]\n target()\n", nil, 1},
		{"python-pattern-capture", "main.py", "def target(): pass\ndef entry(value):\n match value:\n  case {'target': target}:\n   target()\n", nil, 1},
		{"python-default-in-enclosing-scope", "main.py", "def target(): pass\ndef entry(target=target()): pass\n", map[string]string{"": "target"}, 0},
		{"python-self-method", "main.py", "class C:\n def target(self): pass\n def entry(self):\n  self.target()\n", map[string]string{"C.entry": "C.target"}, 0},
		{"python-self-reassigned", "main.py", "class C:\n def target(self): pass\n def entry(self):\n  self=unknown\n  self.target()\n", nil, 1},
		{"js-body-function-overrides-parameter", "main.js", "function target(){}\nfunction entry(target){target();function target(){}}\n", map[string]string{"entry": "entry.target"}, 0},
		{"js-default-cannot-see-body-function", "main.js", "function target(){}\nfunction entry(target=target()){function target(){}}\n", nil, 1},
		{"js-assigned-class", "main.js", "const Target=class {};\nfunction entry(){new Target()}\n", map[string]string{"entry": "Target"}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := knowledgeCodeFile{ID: "F", Node: knowledgeNode{ID: "F", Path: test.path, Root: "workspace"}, Text: test.text}
			graph := knowledgeGraph{Nodes: []knowledgeNode{file.Node}}
			expandKnowledgeCode(context.Background(), &graph, []knowledgeCodeFile{file})
			names := map[string]string{}
			for _, n := range graph.Nodes {
				names[n.ID] = n.Name
			}
			count := 0
			for _, edge := range graph.Edges {
				if edge.Kind != "call_candidate" {
					continue
				}
				if want, ok := test.calls[names[edge.From]]; !ok || names[edge.To] != want || edge.Confidence != "name_candidate" {
					t.Fatalf("incorrect lexical call %s -> %s: %+v", names[edge.From], names[edge.To], edge)
				}
				count++
			}
			if count != len(test.calls) || graph.Code.Unresolved != test.unresolved {
				t.Fatalf("calls=%d want=%d unresolved=%d want=%d diagnostics=%v", count, len(test.calls), graph.Code.Unresolved, test.unresolved, graph.Code.Diagnostics)
			}
		})
	}
}

func TestKnowledgeCodeSameLineAndScopedImports(t *testing.T) {
	for _, test := range []struct {
		name  string
		files []knowledgeCodeFile
		want  map[string]string
	}{
		{"block-declarations", []knowledgeCodeFile{{ID: "F", Node: knowledgeNode{ID: "F", Path: "main.js", Root: "workspace"}, Text: "function entry(){\n {function target(){} target()}\n {function target(){} target()}\n}\n"}}, map[string]string{"entry:2": "F:2", "entry:3": "F:3"}},
		{"scoped-import-aliases", []knowledgeCodeFile{
			{ID: "F", Node: knowledgeNode{ID: "F", Path: "main.py", Root: "workspace"}, Text: "def first():\n from one import target as call\n call()\ndef second():\n from two import target as call\n call()\n"},
			{ID: "one", Node: knowledgeNode{ID: "one", Path: "one.py", Root: "workspace"}, Text: "def target(): pass\n"},
			{ID: "two", Node: knowledgeNode{ID: "two", Path: "two.py", Root: "workspace"}, Text: "def target(): pass\n"},
		}, map[string]string{"first:3": "one:1", "second:6": "two:1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			graph := knowledgeGraph{}
			for _, f := range test.files {
				graph.Nodes = append(graph.Nodes, f.Node)
			}
			expandKnowledgeCode(context.Background(), &graph, test.files)
			nodes := map[string]knowledgeNode{}
			for _, n := range graph.Nodes {
				nodes[n.ID] = n
			}
			got := map[string]string{}
			for _, e := range graph.Edges {
				if e.Kind != "call_candidate" {
					continue
				}
				if e.Column < 1 {
					t.Fatal("call column missing", e)
				}
				from, to := nodes[e.From], nodes[e.To]
				got[fmt.Sprintf("%s:%d", from.Name, e.Line)] = fmt.Sprintf("%s:%d", to.ParentFile, to.Line)
			}
			if !reflect.DeepEqual(got, test.want) || graph.Code.Unresolved != 0 {
				t.Fatalf("got=%v want=%v unresolved=%v diagnostics=%v", got, test.want, graph.Code.Unresolved, graph.Code.Diagnostics)
			}
		})
	}
}

func TestKnowledgeCodeScopedImports(t *testing.T) {
	for _, test := range []struct {
		path, text, otherPath, otherText string
		calls                            int
		unresolved                       int
	}{
		{"main.js", "import * as lib from './lib.js';\nfunction entry(lib){lib.target()}\nfunction positive(){lib.target()}\n", "lib.js", "export function target(){}\n", 1, 1},
		{"main.py", "import lib\ndef entry(lib):\n lib.target()\ndef positive():\n lib.target()\n", "lib.py", "def target(): pass\n", 1, 1},
		{"main.py", "from lib import target\ndef entry(target):\n target()\ndef positive():\n target()\n", "lib.py", "def target(): pass\n", 1, 1},
	} {
		t.Run(test.path+test.text[:6], func(t *testing.T) {
			files := []knowledgeCodeFile{{ID: "F", Node: knowledgeNode{ID: "F", Path: test.path, Root: "workspace"}, Text: test.text}, {ID: "L", Node: knowledgeNode{ID: "L", Path: test.otherPath, Root: "workspace"}, Text: test.otherText}}
			graph := knowledgeGraph{Nodes: []knowledgeNode{files[0].Node, files[1].Node}}
			expandKnowledgeCode(context.Background(), &graph, files)
			names := map[string]string{}
			parents := map[string]string{}
			for _, n := range graph.Nodes {
				names[n.ID], parents[n.ID] = n.Name, n.ParentFile
			}
			count := 0
			for _, e := range graph.Edges {
				if e.Kind == "call_candidate" {
					if names[e.From] != "positive" || parents[e.To] != "L" || e.Confidence != "name_candidate" {
						t.Fatalf("wrong scoped import edge: %+v", e)
					}
					count++
				}
			}
			if count != test.calls || graph.Code.Unresolved != test.unresolved {
				t.Fatalf("calls=%d unresolved=%d diagnostics=%v", count, graph.Code.Unresolved, graph.Code.Diagnostics)
			}
		})
	}
}

// ── knowledge_code_test.go ──
func TestKnowledgeCodeConfidenceAndUnresolved(t *testing.T) {
	files := []knowledgeCodeFile{
		{ID: "Fa", Module: "example.test/project", Node: knowledgeNode{ID: "Fa", Path: "main.go", Root: "workspace"}, Text: "package main\nimport (\"example.test/project/lib\"; \"fmt\")\nfunc known(){}\nfunc entry(){known();lib.Target();fmt.Println(\"x\");missing();var f func();f()}\n"},
		{ID: "Fb", Module: "example.test/project", Node: knowledgeNode{ID: "Fb", Path: "lib/lib.go", Root: "workspace"}, Text: "package lib\nfunc Target(){}\n"},
	}
	g := knowledgeGraph{Nodes: []knowledgeNode{files[0].Node, files[1].Node}}
	expandKnowledgeCode(context.Background(), &g, files)
	if g.Code == nil || g.Code.Engine != "ast-name-resolution" || g.Code.Calls != 2 || g.Code.Unresolved != 3 || g.Code.UnresolvedImports != 1 {
		t.Fatalf("summary %#v", g.Code)
	}
	counts := map[string]int{}
	for _, e := range g.Edges {
		counts[e.Confidence]++
		if e.Kind == "call_candidate" && e.Confidence != "name_candidate" {
			t.Fatal("candidate promoted", e)
		}
	}
	if counts["source_declaration"] != 3 || counts["source_path"] != 1 || counts["name_candidate"] != 2 {
		t.Fatal("categories", counts)
	}
	if len(g.Code.UnresolvedRelations) != 4 {
		t.Fatal("missing unresolved records", g.Code.UnresolvedRelations)
	}
	for _, r := range g.Code.UnresolvedRelations {
		if r.File != "Fa" || r.From == "" || r.Reason == "" || r.Kind == "call" && r.Line != 4 {
			t.Fatal("missing provenance", r)
		}
	}
	raw, err := json.Marshal(g)
	if err != nil || !strings.Contains(string(raw), "outside_index_or_unknown_binding") {
		t.Fatal("wire evidence", err)
	}
	if len(g.Nodes) != 5 {
		t.Fatal("unresolved calls created fake nodes", len(g.Nodes))
	}
}

func TestKnowledgeCodeUnresolvedEvidenceBound(t *testing.T) {
	text := "package main\nfunc entry(){\n" + strings.Repeat("unknown()\n", 1100) + "}\n"
	f := knowledgeCodeFile{ID: "F", Node: knowledgeNode{ID: "F", Path: "main.go", Root: "workspace"}, Text: text}
	g := knowledgeGraph{Nodes: []knowledgeNode{f.Node}}
	expandKnowledgeCode(context.Background(), &g, []knowledgeCodeFile{f})
	if g.Code.Unresolved != 1100 || len(g.Code.UnresolvedRelations) != 1000 || !g.Code.RelationsTruncated {
		t.Fatalf("bound %#v", g.Code)
	}
}

// ── knowledge_references_equivalence_test.go ──
func appendKnowledgeMentionsLegacy(g *knowledgeGraph) {
	pathCounts := map[string]int{}
	for _, n := range g.Nodes {
		if n.Kind == "file" {
			pathCounts[n.Path]++
		}
	}
	for _, from := range g.Nodes {
		if from.Text == "" || from.Kind == "symbol" {
			continue
		}
		refs := map[string]knowledgeTextReference{}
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
			if _, exists := refs[rel]; !exists {
				refs[rel] = ref
			}
		}
		for _, to := range g.Nodes {
			if to.Kind != "file" || from.ID == to.ID {
				continue
			}
			stable := "[" + to.ID + "]"
			index := strings.Index(from.Text, stable)
			ref, explicit := knowledgeTextReference{stable, index}, index >= 0
			if !explicit && to.Root == "context" {
				ref, explicit = knowledgeNamespacedReference(from.Text, "/context/"+to.Path)
			}
			if !explicit && to.Root == "source" {
				ref, explicit = knowledgeNamespacedReference(from.Text, to.Source+":"+to.Path)
			}
			localRef, hasLocal := refs[to.Path]
			sameArea := from.Region == to.Region && from.Root == to.Root && from.Source == to.Source
			local := hasLocal && (sameArea || from.Kind == "session" && pathCounts[to.Path] == 1)
			if !explicit && local {
				ref = localRef
			}
			if explicit || local {
				line, column, evidence := knowledgeReferenceLocation(from.Text, ref)
				g.Edges = append(g.Edges, knowledgeEdge{From: from.ID, To: to.ID, Kind: "mention", Line: line, Column: column, Evidence: evidence, Confidence: "explicit_reference"})
				if len(g.Edges) >= 4000 {
					g.Truncated = true
					return
				}
			}
		}
	}
}

func TestKnowledgeReferenceIndexedEquivalence(t *testing.T) {
	paths := []string{"file.md", "file.md.bak", "a/file.md", "space file.md", "a/b.go", "unicode-\u6587\u4ef6.md", "a", "a b"}
	texts := []string{"[F1] [F3]", "See [next](file.md)", "`space file.md`", "reference /context/file.md#L2", "source-a:a/b.go source-a:a/b.go.bak", "https://example.test/source-a:a/b.go", "source-a:a source-a:a b", "[F2] and [local](a/b.go)", "x[F1]x [[F3]]", "[encoded](space%20file.md)", "[unicode](unicode-\u6587\u4ef6.md)", "source-a:space file.md?line=1", "/context/a /context/a b"}
	for seed := 0; seed < 24; seed++ {
		g := knowledgeGraph{}
		for i := 0; i < 80; i++ {
			n := knowledgeNode{ID: fmt.Sprintf("F%d", i), Kind: "file", Path: paths[(i+seed)%len(paths)], Root: "workspace", Region: "workspace", Text: texts[(i*7+seed)%len(texts)]}
			if i%3 == 0 {
				n.Root = "context"
				n.Region = "context"
			} else if i%3 == 1 {
				n.Root = "source"
				n.Source = "source-a"
				n.Region = "source:source-a"
			}
			if i%11 == 0 {
				n.Kind = "session"
			}
			if i%17 == 0 {
				n.Kind = "symbol"
			}
			g.Nodes = append(g.Nodes, n)
		}
		legacy := g
		appendKnowledgeMentionsLegacy(&legacy)
		appendKnowledgeMentions(&g)
		if !reflect.DeepEqual(g.Edges, legacy.Edges) || g.Truncated != legacy.Truncated {
			t.Fatalf("seed %d differs: new=%+v old=%+v", seed, g.Edges, legacy.Edges)
		}
	}
}
func TestKnowledgeReferenceLargeRepositoryWork(t *testing.T) {
	g := knowledgeGraph{}
	for i := 0; i < 20000; i++ {
		g.Nodes = append(g.Nodes, knowledgeNode{ID: fmt.Sprintf("F%d", i), Kind: "file", Root: "workspace", Region: "workspace", Path: fmt.Sprintf("src/module%d/file%d.md", i/40, i), Text: "Ordinary repository documentation without a path reference."})
	}
	legacy := g
	before := time.Now()
	appendKnowledgeMentionsLegacy(&legacy)
	oldTime := time.Since(before)
	before = time.Now()
	appendKnowledgeMentions(&g)
	newTime := time.Since(before)
	if !reflect.DeepEqual(g.Edges, legacy.Edges) {
		t.Fatal("large graph changed relations")
	}
	t.Logf("20000 text/file nodes: legacy=%s indexed=%s", oldTime, newTime)
}

func TestKnowledgeReferenceHierarchyDoesNotConsumeMentionBudget(t *testing.T) {
	g := knowledgeGraph{Nodes: []knowledgeNode{referenceNode("from", "from.md", "[a](a.md) [b](b.md)"), referenceNode("a", "a.md", ""), referenceNode("b", "b.md", "")}}
	for i := 0; i < 5000; i++ {
		g.Edges = append(g.Edges, knowledgeEdge{From: "directory", To: fmt.Sprint(i), Kind: "contains"})
	}
	appendKnowledgeMentions(&g)
	if len(g.Edges) != 5002 || g.Edges[5000].To != "a" || g.Edges[5001].To != "b" || g.Truncated {
		t.Fatal("directory edges starved real file references")
	}
	limited := knowledgeGraph{Nodes: g.Nodes, Edges: append([]knowledgeEdge(nil), g.Edges[5000:]...)}
	for len(limited.Edges) < 4000 {
		limited.Edges = append(limited.Edges, knowledgeEdge{Kind: "mention"})
	}
	appendKnowledgeMentions(&limited)
	if len(limited.Edges) != 4000 || !limited.Truncated {
		t.Fatal("actual mention budget must remain bounded")
	}
}

// ── knowledge_references_test.go ──
func referenceNode(id, path, text string) knowledgeNode {
	return knowledgeNode{ID: id, Kind: "file", Root: "workspace", Region: "workspace", Path: path, Text: text}
}

func TestKnowledgeReferenceSpacedReportSourcePath(t *testing.T) {
	g := knowledgeGraph{Nodes: []knowledgeNode{
		referenceNode("report", "reports/summary.md", "依据 [证据](<../evidence/分析 记录.md#原文>)"),
		referenceNode("evidence", "evidence/分析 记录.md", "引用 [代码](../src/source.go)"),
		referenceNode("source", "src/source.go", "package main"),
	}}
	appendKnowledgeMentions(&g)
	result, err := findKnowledgePath(context.Background(), g, knowledgePathRequest{From: "report", To: "source"})
	if err != nil || !result.Found || len(result.Steps) != 2 {
		t.Fatalf("explicit report/source path missing: %+v %v", result, err)
	}
	for _, step := range result.Steps {
		if step.Edge.Confidence != "explicit_reference" || step.Edge.Line != 1 || step.Edge.Column == 0 {
			t.Fatalf("lost source evidence: %+v", step)
		}
	}
}

func TestKnowledgeReferenceLocatorUsesMatchedOccurrence(t *testing.T) {
	text := "旧记录 ../src/source.go.bak\n\n引用 [源文件](../src/source.go)\n"
	g := knowledgeGraph{Nodes: []knowledgeNode{referenceNode("report", "reports/r.md", text), referenceNode("source", "src/source.go", "")}}
	appendKnowledgeMentions(&g)
	if len(g.Edges) != 1 || g.Edges[0].Line != 3 {
		t.Fatalf("locator points to an unrelated earlier substring: %+v", g.Edges)
	}
	prefix := "引用 [源文件]("
	if g.Edges[0].Column != len([]rune(prefix))+1 || !strings.Contains(g.Edges[0].Evidence, "../src/source.go") {
		t.Fatal(g.Edges[0])
	}
}

func TestKnowledgeReferenceNamespacedSuffixIsNotReference(t *testing.T) {
	g := knowledgeGraph{Nodes: []knowledgeNode{referenceNode("report", "report.md", "source-a:lib/file.md.bak https://example.test/source-a:lib/file.md"), {ID: "foreign", Kind: "file", Root: "source", Source: "source-a", Region: "source:source-a", Path: "lib/file.md"}}}
	appendKnowledgeMentions(&g)
	if len(g.Edges) != 0 {
		t.Fatalf("filename suffix or external URL invented a reference: %+v", g.Edges)
	}
}

func TestKnowledgeReferenceEncodingsAndAreaBoundaries(t *testing.T) {
	for _, token := range []string{"[正文](分析%20记录.md#L7)", "[正文](<分析 记录.md> \"标题\")", "`分析 记录.md`", "\"分析 记录.md\""} {
		g := knowledgeGraph{Nodes: []knowledgeNode{referenceNode("r", "r.md", token), referenceNode("local", "分析 记录.md", ""), {ID: "foreign", Kind: "file", Root: "source", Source: "other", Region: "source:other", Path: "分析 记录.md"}}}
		appendKnowledgeMentions(&g)
		if len(g.Edges) != 1 || g.Edges[0].To != "local" {
			t.Fatalf("token %q crossed identity or lost target: %+v", token, g.Edges)
		}
	}
	for _, text := range []string{"正文[foreign]结尾", "`other:分析 记录.md`", "参考 “other:分析 记录.md”"} {
		g := knowledgeGraph{Nodes: []knowledgeNode{referenceNode("r", "r.md", text), {ID: "foreign", Kind: "file", Root: "source", Source: "other", Region: "source:other", Path: "分析 记录.md"}}}
		appendKnowledgeMentions(&g)
		if len(g.Edges) != 1 || g.Edges[0].To != "foreign" {
			t.Fatalf("explicit identity lost: %q %+v", text, g.Edges)
		}
	}
	for _, token := range []string{"[正文](https://example.test/分析%20记录.md)", "[正文](file:///分析%20记录.md)", "`/分析 记录.md`", "[正文](分析%0020记录.md)"} {
		g := knowledgeGraph{Nodes: []knowledgeNode{referenceNode("r", "r.md", token), referenceNode("local", "分析 记录.md", "")}}
		appendKnowledgeMentions(&g)
		if len(g.Edges) != 0 {
			t.Fatalf("invalid/foreign URL linked locally: %q %+v", token, g.Edges)
		}
	}
}

func TestKnowledgeReferenceExtractionBounds(t *testing.T) {
	refs := knowledgeTextReferences(strings.Repeat("`file.md` ", 220))
	if len(refs) != 200 {
		t.Fatal(len(refs))
	}
	if len(knowledgeTextReferences("`"+strings.Repeat("x", 1025)+"`")) != 0 {
		t.Fatal("oversized target retained")
	}
}

func TestKnowledgeReferenceIndexedReportPathAPI(t *testing.T) {
	a := testApp(t)
	files := map[string]string{
		"reports/summary.md": "# 报告\n旧记录 ../src/source.go.bak\n依据 [证据](<../evidence/分析 记录.md#原文>)\n",
		"evidence/分析 记录.md":  "# 证据\n引用 [代码](../src/source.go)\n",
		"src/source.go":      "package source\n",
	}
	for name, text := range files {
		filename := filepath.Join(a.workPath, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
	ids := map[string]string{}
	for _, n := range g.Nodes {
		if n.Root == "workspace" && n.Kind == "file" {
			ids[n.Path] = n.ID
		}
	}
	for name := range files {
		if ids[name] == "" {
			t.Fatalf("index omitted %q", name)
		}
	}
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	s := &a.knowledgeUpdates
	s.once.Do(func() { s.gate = make(chan struct{}, 1) })
	s.workspace, s.epoch = workspace, epoch
	s.views[0] = &knowledgeUpdateView{revision: "explicit-fixture", graph: g}
	q := knowledgePathRequest{Workspace: workspace, Revision: "explicit-fixture", From: ids["reports/summary.md"], To: ids["src/source.go"]}
	w := request(a, "POST", "/api/knowledge-map/paths", q)
	requireStatus(t, w, 200)
	var result knowledgePathResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Found || len(result.Steps) != 2 || len(result.Nodes) != 3 || result.Workspace != workspace || result.Revision != q.Revision {
		t.Fatalf("indexed report path/identity lost: %+v", result)
	}
	for i, line := range []int{3, 2} {
		edge := result.Steps[i].Edge
		if edge.Kind != "mention" || edge.Confidence != "explicit_reference" || edge.Line != line || edge.Column < 1 {
			t.Fatalf("invalid evidence at step %d: %+v", i, edge)
		}
	}
	if result.Nodes[1].ID != ids["evidence/分析 记录.md"] {
		t.Fatal("path bypassed actual evidence file")
	}
	q.Revision = "stale"
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	q.Revision = "explicit-fixture"
	q.Workspace = "other-workspace"
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
}
