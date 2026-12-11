package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSemanticFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSemanticSearchCorpusCacheReusesUnchangedFiles(t *testing.T) {
	a := testApp(t)
	writeSemanticFile(t, a.workspace.Name(), "alpha.md", "alpha beta gamma delta epsilon")

	if got := a.semanticSearch("alpha beta", "", a.workspace); !strings.Contains(got, "alpha.md") {
		t.Fatalf("first search missed the document: %s", got)
	}
	hits, misses, files := a.semanticCorpus.stats()
	if hits != 0 || misses == 0 || files != 1 {
		t.Fatalf("first search should populate the cache once, got hits=%d misses=%d files=%d", hits, misses, files)
	}

	if got := a.semanticSearch("alpha beta", "", a.workspace); !strings.Contains(got, "alpha.md") {
		t.Fatalf("second search missed the cached document: %s", got)
	}
	hits2, misses2, files2 := a.semanticCorpus.stats()
	if hits2 == 0 {
		t.Fatalf("second search did not reuse the parsed corpus: hits=%d", hits2)
	}
	if misses2 != misses || files2 != files {
		t.Fatalf("second search re-parsed unchanged file: misses %d->%d files %d->%d", misses, misses2, files, files2)
	}
}

func TestSemanticSearchCorpusCacheSeesEditedFile(t *testing.T) {
	a := testApp(t)
	p := writeSemanticFile(t, a.workspace.Name(), "note.md", "zetauniquetoken appears in the first revision")
	if got := a.semanticSearch("zetauniquetoken", "", a.workspace); !strings.Contains(got, "note.md") {
		t.Fatalf("initial content not searchable: %s", got)
	}

	if err := os.WriteFile(p, []byte("omegauniquetoken appears in the second revision"), 0600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}

	if got := a.semanticSearch("omegauniquetoken", "", a.workspace); !strings.Contains(got, "note.md") {
		t.Fatalf("edited content not searchable: %s", got)
	}
	if got := a.semanticSearch("zetauniquetoken", "", a.workspace); strings.Contains(got, "note.md") {
		t.Fatalf("stale content still returned after edit: %s", got)
	}
}

func TestSemanticSearchCorpusCacheDropsDeletedFiles(t *testing.T) {
	a := testApp(t)
	dir := a.workspace.Name()
	writeSemanticFile(t, dir, "keep.md", "keepthisdocument content stays searchable")
	gone := writeSemanticFile(t, dir, "gone.md", "gonethisdocument content should disappear")

	if got := a.semanticSearch("gonethisdocument", "", a.workspace); !strings.Contains(got, "gone.md") {
		t.Fatalf("fresh file not searchable: %s", got)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if got := a.semanticSearch("keepthisdocument", "", a.workspace); !strings.Contains(got, "keep.md") {
		t.Fatalf("surviving file lost after delete: %s", got)
	}
	if _, _, files := a.semanticCorpus.stats(); files != 1 {
		t.Fatalf("deleted file kept in cache: files=%d", files)
	}
}

func TestSemanticSearchReferenceSourceBypassesLocalCache(t *testing.T) {
	a := testApp(t)
	if err := os.WriteFile(filepath.Join(a.reference.Name(), "datasheet.txt"), []byte("crestfactor reference content"), 0600); err != nil {
		t.Fatal(err)
	}
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources,
		Source{ID: "ref-cache", Name: "Datasheets", Type: "local", Enabled: true},
	)
	if got := a.semanticSearch("crestfactor", "ref-cache", a.workspace); !strings.Contains(got, "datasheet.txt") {
		t.Fatalf("reference source search failed: %s", got)
	}
	if _, _, files := a.semanticCorpus.stats(); files != 0 {
		t.Fatalf("reference source should not populate the local cache: files=%d", files)
	}
}

func seedSemanticWorkspace(tb testing.TB, files int) *App {
	tb.Helper()
	root := tb.TempDir()
	a, err := New(filepath.Join(root, "work"), filepath.Join(root, "ref"), filepath.Join(root, "data"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(a.Close)
	body := strings.Repeat("semantic cache benchmark paragraph with several searchable tokens\n\n", 20)
	for i := 0; i < files; i++ {
		name := filepath.Join(a.workspace.Name(), "doc-"+string(rune('a'+i%26))+string(rune('a'+i/26))+".md")
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			tb.Fatal(err)
		}
	}
	return a
}

// TestSemanticSearchCorpusCacheSpeed 只记录冷启动与命中缓存的耗时，供提案度量引用；
// 不断言具体毫秒数，避免在不同机器上抖动。
func TestSemanticSearchCorpusCacheSpeed(t *testing.T) {
	a := seedSemanticWorkspace(t, 80)
	coldStart := time.Now()
	docs, _, msg := a.semanticSearchCorpus("", a.workspace)
	cold := time.Since(coldStart)
	if msg != "" || len(docs) == 0 {
		t.Fatalf("cold corpus failed: %s", msg)
	}
	warmStart := time.Now()
	if _, _, msg := a.semanticSearchCorpus("", a.workspace); msg != "" {
		t.Fatalf("warm corpus failed: %s", msg)
	}
	warm := time.Since(warmStart)
	t.Logf("80 files: cold=%s warm=%s docs=%d", cold, warm, len(docs))
}

func BenchmarkSemanticSearchCorpusWarm(b *testing.B) {
	a := seedSemanticWorkspace(b, 80)
	if _, _, msg := a.semanticSearchCorpus("", a.workspace); msg != "" {
		b.Fatalf("warmup failed: %s", msg)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, msg := a.semanticSearchCorpus("", a.workspace); msg != "" {
			b.Fatalf("corpus failed: %s", msg)
		}
	}
}
