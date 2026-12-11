package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ── knowledge_embedding_policy_test.go ──
func TestKnowledgeEmbeddingPolicyPersistence(t *testing.T) {
	a := testApp(t)
	get := request(a, "GET", "/api/knowledge-map/embedding-policy", nil)
	requireStatus(t, get, 200)
	var current struct {
		Policy      knowledgeEmbeddingPolicy `json:"policy"`
		WorkspaceID string                   `json:"workspaceId"`
		Revision    string                   `json:"revision"`
		HasKey      bool                     `json:"hasKey"`
	}
	if json.Unmarshal(get.Body.Bytes(), &current) != nil || current.Policy.Enabled {
		t.Fatal("invalid default")
	}
	policy := knowledgeEmbeddingPolicy{Enabled: true, BaseURL: "http://127.0.0.1:9998/v1", Model: "fixture", VectorWeight: .75}
	body := map[string]any{"policy": policy, "workspaceId": current.WorkspaceID, "revision": current.Revision, "apiKey": "fixture-private-key"}
	put := request(a, "PUT", "/api/knowledge-map/embedding-policy", body)
	requireStatus(t, put, 200)
	if strings.Contains(put.Body.String(), "fixture-private-key") {
		t.Fatal("key returned")
	}
	if json.Unmarshal(put.Body.Bytes(), &current) != nil || !current.HasKey {
		t.Fatal("key missing")
	}
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/embedding-policy", body), 409)
	raw, err := os.ReadFile(a.embeddingPolicyPath())
	if err != nil || strings.Contains(string(raw), "fixture-private-key") {
		t.Fatal("plaintext key persisted", err)
	}
	loaded, err := a.loadEmbeddingPolicy()
	if err != nil || loaded.Model != "fixture" || loaded.VectorWeight != .75 || loaded.Generation != 1 {
		t.Fatal(loaded, err)
	}
	body = map[string]any{"policy": loaded, "workspaceId": current.WorkspaceID, "revision": current.Revision, "clearKey": true}
	clear := request(a, "PUT", "/api/knowledge-map/embedding-policy", body)
	requireStatus(t, clear, 200)
	if a.vault.Has(a.embeddingVaultID()) {
		t.Fatal("key retained")
	}
}

func TestKnowledgeEmbeddingRAGIntegration(t *testing.T) {
	a := testApp(t)
	var calls atomic.Int32
	var unavailable atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unavailable.Load() {
			w.WriteHeader(503)
			fmt.Fprint(w, "private diagnostics")
			return
		}
		calls.Add(1)
		var body struct {
			Input []string `json:"input"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("body invalid")
		}
		data := []map[string]any{}
		for i, text := range body.Input {
			v := []float64{1, 0}
			if strings.Contains(text, "battery runtime is") {
				v = []float64{0, 1}
			}
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer s.Close()
	for name, text := range map[string]string{"literal.txt": "battery runtime is twenty minutes", "semantic.txt": "endurance and power use"} {
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g := a.knowledgeSnapshot(context.Background())
	base := documentRequest{Query: "battery runtime", Mode: "rag", Root: "workspace"}
	result, err := a.retrieveDocuments(context.Background(), g, base)
	if err != nil || calls.Load() != 0 || len(result.Hits) != 1 {
		t.Fatal("default should stay local", result, err)
	}
	p := knowledgeEmbeddingPolicy{Enabled: true, BaseURL: s.URL, Model: "fixture", VectorWeight: .75}
	if err := os.MkdirAll(filepath.Dir(a.embeddingPolicyPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(a.embeddingPolicyPath(), p); err != nil {
		t.Fatal(err)
	}
	result, err = a.retrieveDocuments(context.Background(), g, base)
	if err != nil || calls.Load() != 1 || len(result.Hits) != 2 || result.Hits[0].File.Path != "semantic.txt" || !strings.Contains(result.Engine, "weighted-rrf") {
		t.Fatal("hybrid path", result, err)
	}
	if result.Hits[0].Hash != hash([]byte("endurance and power use")) || result.Hits[0].Locator == "" {
		t.Fatal("provenance lost")
	}
	base.Mode = "original"
	_, err = a.retrieveDocuments(context.Background(), g, base)
	if err != nil || calls.Load() != 1 {
		t.Fatal("literal search contacted provider", err)
	}
	unavailable.Store(true)
	base.Mode = "rag"
	result, err = a.retrieveDocuments(context.Background(), g, base)
	if err != nil || len(result.Hits) != 1 || !strings.Contains(strings.Join(result.Warnings, " "), "回退") || strings.Contains(strings.Join(result.Warnings, " "), "private diagnostics") {
		t.Fatal("fallback", result, err)
	}
}

func TestKnowledgeEmbeddingRejectsChangedWorkspace(t *testing.T) {
	a := testApp(t)
	p := knowledgeEmbeddingPolicy{Enabled: true, Model: "fixture", VectorWeight: .5}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.wsRevision++
		a.mu.Unlock()
		fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1]},{"index":1,"embedding":[1]}]}`)
	}))
	defer s.Close()
	p.BaseURL = s.URL
	os.MkdirAll(filepath.Dir(a.embeddingPolicyPath()), 0700)
	atomicJSON(a.embeddingPolicyPath(), p)
	_, _, _, err := a.hybridDocumentHits(context.Background(), knowledgeID(a.wsID(), "scope", "", "."), "query", []documentHit{{Text: "document"}})
	if err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatal("stale result accepted", err)
	}
}

func TestKnowledgeEmbeddingCacheReuseAndInvalidation(t *testing.T) {
	a := testApp(t)
	var inputs atomic.Int32
	var dimension atomic.Int32
	dimension.Store(2)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		inputs.Store(int32(len(body.Input)))
		data := []map[string]any{}
		for i := range body.Input {
			v := make([]float64, dimension.Load())
			v[0] = 1
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer s.Close()
	p := knowledgeEmbeddingPolicy{Enabled: true, BaseURL: s.URL, Model: "fixture", VectorWeight: .5, Generation: 1}
	if err := os.MkdirAll(filepath.Dir(a.embeddingPolicyPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(a.embeddingPolicyPath(), p); err != nil {
		t.Fatal(err)
	}
	workspace := knowledgeID(a.wsID(), "scope", "", ".")
	chunks := []documentHit{{ID: "one", Hash: "one", Text: "battery evidence", Locator: "1"}, {ID: "two", Hash: "two", Text: "power evidence", Locator: "2"}}
	query := func(expected int32) {
		t.Helper()
		hits, engine, w, err := a.hybridDocumentHits(context.Background(), workspace, "battery", chunks)
		if err != nil || w != "" || !strings.Contains(engine, "weighted-rrf") || len(hits) != 2 || inputs.Load() != expected {
			t.Fatal("cache request", inputs.Load(), engine, w, err)
		}
	}
	query(3) // Query + both documents.
	query(1) // Only the fresh query; document vectors reused.
	a.mu.Lock()
	a.knowledgeVectors = nil
	a.mu.Unlock()
	query(1) // Encrypted disk reload after memory loss.
	chunks[1].Text = "changed source content"
	chunks[1].Hash = "changed"
	query(2) // Query + changed document only.
	p.Model = "new-model"
	p.Generation++
	if err := atomicJSON(a.embeddingPolicyPath(), p); err != nil {
		t.Fatal(err)
	}
	query(3)
	dimension.Store(3) // Provider silently changed dimension under the same model.
	_, engine, w, err := a.hybridDocumentHits(context.Background(), workspace, "battery", chunks)
	if err != nil || !strings.Contains(w, "回退") || strings.Contains(engine, "weighted-rrf") {
		t.Fatal("dimension mismatch did not invalidate", engine, w, err)
	}
	query(3) // All document vectors regenerated after invalidation.
}

// ── knowledge_embeddings_test.go ──
func TestKnowledgeEmbeddingsBatchOrder(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("request path/auth mismatch")
		}
		var body struct {
			Model    string   `json:"model"`
			Input    []string `json:"input"`
			Encoding string   `json:"encoding_format"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "fixture" || body.Encoding != "float" {
			t.Error("invalid request")
		}
		batch := int(calls.Add(1)) - 1
		if len(body.Input) > 32 {
			t.Error("oversized batch")
		}
		data := []map[string]any{}
		for i := len(body.Input) - 1; i >= 0; i-- {
			if body.Input[i] != fmt.Sprint(batch*32+i) {
				t.Error("input order changed")
			}
			data = append(data, map[string]any{"index": i, "embedding": []float64{float64(batch*32 + i + 1), 1}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer s.Close()
	texts := make([]string, 33)
	for i := range texts {
		texts[i] = fmt.Sprint(i)
	}
	v, err := knowledgeEmbeddings(context.Background(), knowledgeEmbeddingProvider{s.URL + "/v1", "fixture", "fixture-key"}, texts)
	if err != nil || len(v) != 33 || calls.Load() != 2 {
		t.Fatalf("batch result: %d %v", len(v), err)
	}
	for i := range v {
		if diff := v[i][0]/v[i][1] - float64(i+1); diff < -1e-10 || diff > 1e-10 {
			t.Fatal("provider index order lost")
		}
	}
}

func TestKnowledgeEmbeddingsMalformed(t *testing.T) {
	for _, body := range []string{
		`{"data":[]}`,
		`{"data":[{"embedding":[1]}]}`,
		`{"data":[{"index":2,"embedding":[1]}]}`,
		`{"data":[{"index":0,"embedding":[]}]}`,
		`{"data":[{"index":0,"embedding":[1e999]}]}`,
		`{"data":[{"index":0,"embedding":[1]}]} trailing`,
	} {
		t.Run(body, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
			defer s.Close()
			if _, err := knowledgeEmbeddings(context.Background(), knowledgeEmbeddingProvider{s.URL, "fixture", ""}, []string{"text"}); err == nil {
				t.Fatal("accepted malformed provider response")
			}
		})
	}
}

func TestKnowledgeEmbeddingsCancelAndRedirect(t *testing.T) {
	started := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := knowledgeEmbeddings(ctx, knowledgeEmbeddingProvider{s.URL, "fixture", ""}, []string{"text"})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not stop request")
	}
	s.Close()
	var forwarded atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { forwarded.Add(1) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	_, err := knowledgeEmbeddings(context.Background(), knowledgeEmbeddingProvider{redirect.URL, "fixture", "secret-fixture"}, []string{"private-text"})
	if err == nil || forwarded.Load() != 0 || strings.Contains(err.Error(), "secret-fixture") || strings.Contains(err.Error(), "private-text") {
		t.Fatalf("redirect/error boundary: %v", err)
	}
}

func TestKnowledgeEmbeddingsDimensionAndDuplicateIndices(t *testing.T) {
	for _, body := range []string{
		`{"data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[0,1]}]}`,
		`{"data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[1]}]}`,
	} {
		response := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
		if _, _, err := decodeKnowledgeEmbeddings(response, 2, 0); err == nil {
			t.Fatal("invalid dimensions/duplicates accepted")
		}
	}
	response := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"index":0,"embedding":[1]}]}`))}
	if _, _, err := decodeKnowledgeEmbeddings(response, 1, 2); err == nil {
		t.Fatal("dimension changed across batches")
	}
	for _, endpoint := range []string{"ftp://host", "https://user:password@host", "https://host?token=secret", "https://host#fragment", "https://"} {
		if _, err := knowledgeEmbeddings(context.Background(), knowledgeEmbeddingProvider{endpoint, "fixture", ""}, []string{"text"}); err == nil {
			t.Fatal("invalid endpoint accepted")
		}
	}
}

// ── knowledge_hybrid_test.go ──
func TestKnowledgeHybridFusionPreservesEvidence(t *testing.T) {
	chunks := []documentHit{{ID: "literal", Text: "battery runtime", Hash: "digest-a", Locator: "page 1", File: knowledgeNode{Source: "workspace"}}, {ID: "semantic", Text: "endurance and power use", Hash: "digest-b", Locator: "page 2", File: knowledgeNode{Source: "reference"}}}
	lexical := documentKeywordRanks(chunks, "battery runtime")
	vectors, err := documentVectorRanks([]float64{1, 0}, [][]float64{{0, 1}, {1, 0}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	hits, err := documentFuseRanks(chunks, lexical, vectors, .75, 12)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].ID != "semantic" || hits[0].Hash != "digest-b" || hits[0].Locator != "page 2" || hits[0].File.Source != "reference" {
		t.Fatal(hits)
	}
	if chunks[1].Score != 0 {
		t.Fatal("mutated source snapshot")
	}
	literalOnly, err := documentFuseRanks(chunks, lexical, vectors, 0, 12)
	if err != nil || len(literalOnly) != 1 || literalOnly[0].ID != "literal" {
		t.Fatal(literalOnly, err)
	}
}
func TestKnowledgeHybridVectorValidation(t *testing.T) {
	for _, test := range []struct {
		q []float64
		v [][]float64
		n int
	}{{nil, nil, 0}, {[]float64{1}, nil, 1}, {[]float64{1}, [][]float64{{1, 2}}, 1}, {[]float64{math.NaN()}, [][]float64{{1}}, 1}, {[]float64{1}, [][]float64{{math.Inf(1)}}, 1}} {
		if _, err := documentVectorRanks(test.q, test.v, test.n); err == nil {
			t.Fatal("invalid vectors admitted", test)
		}
	}
	ranks, err := documentVectorRanks([]float64{1e200, 1e200}, [][]float64{{1e200, 1e200}, {0, 0}, {-1, -1}}, 3)
	if err != nil || len(ranks) != 1 || ranks[0].Index != 0 || math.Abs(ranks[0].Score-1) > 1e-12 {
		t.Fatal(ranks, err)
	}
}
func TestKnowledgeHybridRejectsStaleRankIndices(t *testing.T) {
	chunks := []documentHit{{ID: "one"}}
	for _, ranks := range [][]documentRank{{{1, 1}}, {{0, math.NaN()}}, {{0, 1}, {0, 1}}, {{0, 0}}} {
		if _, err := documentFuseRanks(chunks, ranks, nil, .5, 12); err == nil {
			t.Fatal("invalid ranks admitted", ranks)
		}
	}
	a, err := documentFuseRanks([]documentHit{{ID: "a"}, {ID: "b"}}, []documentRank{{0, 1}}, []documentRank{{1, 1}}, .5, 12)
	if err != nil {
		t.Fatal(err)
	}
	b, err := documentFuseRanks([]documentHit{{ID: "a"}, {ID: "b"}}, []documentRank{{0, 1}}, []documentRank{{1, 1}}, .5, 12)
	if err != nil || !reflect.DeepEqual(a, b) || a[0].ID != "a" {
		t.Fatal("unstable tie", a, b, err)
	}
}

func TestKnowledgeHybridKeywordRetrievalCompatibility(t *testing.T) {
	a := testApp(t)
	body := []byte("battery runtime is twenty minutes\nOther details")
	if err := os.WriteFile(filepath.Join(a.workPath, "runtime.txt"), body, 0600); err != nil {
		t.Fatal(err)
	}
	g := a.knowledgeSnapshot(context.Background())
	for _, mode := range []string{"original", "rag"} {
		result, err := a.retrieveDocuments(context.Background(), g, documentRequest{Query: "battery runtime", Mode: mode, Root: "workspace", Path: "runtime.txt"})
		if err != nil || len(result.Hits) != 1 {
			t.Fatal(mode, result, err)
		}
		hit := result.Hits[0]
		if hit.File.Path != "runtime.txt" || hit.Hash != hash(body) || hit.Locator == "" || hit.ID == "" {
			t.Fatal("lost provenance", hit)
		}
		if mode == "rag" && result.Engine != "local-tfidf-retrieval; no embeddings" {
			t.Fatal("misreported vector capability", result.Engine)
		}
	}
	result, err := a.retrieveDocuments(context.Background(), g, documentRequest{Query: "BATTERY RUNTIME", Mode: "original", Root: "workspace", Path: "runtime.txt"})
	if err != nil || len(result.Hits) != 0 {
		t.Fatal("literal search changed case behavior", result, err)
	}
}

// ── knowledge_vector_cache_test.go ──
func TestKnowledgeVectorCachePersistenceAndIsolation(t *testing.T) {
	dir := t.TempDir()
	key := knowledgeVectorEncryptionKey([]byte("fixture-only"))
	p := knowledgeEmbeddingPolicy{BaseURL: "http://fixture/v1", Model: "fixture", Generation: 1}
	ns := knowledgeVectorNamespace("workspace-a", p)
	id := hash([]byte("private-document-id"))
	c := &knowledgeVectorCache{}
	if err := c.store(ns, dir, key, map[string][]float64{id: {.123456789, .987654321}}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ns+".vec"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(id)) || bytes.Contains(raw, []byte("0.123456789")) {
		t.Fatal("plaintext vectors leaked")
	}
	cold := &knowledgeVectorCache{}
	hits, warning := cold.lookup(ns, dir, key, []string{id})
	if warning != "" || len(hits) != 1 || hits[0][0] != .123456789 {
		t.Fatal("cold reload", hits, warning)
	}
	hits[0][0] = 99
	again, _ := cold.lookup(ns, dir, key, []string{id})
	if again[0][0] == 99 {
		t.Fatal("mutable cache alias")
	}
	for _, other := range []string{knowledgeVectorNamespace("workspace-b", p), knowledgeVectorNamespace("workspace-a", knowledgeEmbeddingPolicy{BaseURL: p.BaseURL, Model: "other", Generation: 1}), knowledgeVectorNamespace("workspace-a", knowledgeEmbeddingPolicy{BaseURL: p.BaseURL, Model: p.Model, Generation: 2})} {
		hits, warning := cold.lookup(other, dir, key, []string{id})
		if len(hits) != 0 || warning != "" {
			t.Fatal("identity reused", hits, warning)
		}
	}
	badKey := knowledgeVectorEncryptionKey([]byte("changed-access-token"))
	hits, warning = (&knowledgeVectorCache{}).lookup(ns, dir, badKey, []string{id})
	if len(hits) != 0 || warning == "" {
		t.Fatal("wrong key accepted")
	}
}

func TestKnowledgeVectorChunkKeyTracksContent(t *testing.T) {
	hit := documentHit{ID: "chunk", Hash: "file-hash", Text: "first", Locator: "paragraph 1"}
	initial := knowledgeVectorChunkKey(hit)
	hit.Text = "second"
	if initial == knowledgeVectorChunkKey(hit) {
		t.Fatal("changed text reused")
	}
	hit.Text = "first"
	hit.Hash = "new-file-hash"
	if initial == knowledgeVectorChunkKey(hit) {
		t.Fatal("file digest ignored")
	}
	hit.Hash = "file-hash"
	hit.Locator = "paragraph 2"
	if initial == knowledgeVectorChunkKey(hit) {
		t.Fatal("locator ignored")
	}
}

func TestKnowledgeVectorCacheBoundsAndCorruption(t *testing.T) {
	dir := t.TempDir()
	key := knowledgeVectorEncryptionKey([]byte("fixture"))
	ns := hash([]byte("fixture"))
	c := &knowledgeVectorCache{}
	rows := map[string][]float64{}
	v := make([]float64, 4096)
	v[0] = 1
	for i := 0; i < 150; i++ {
		rows[hash([]byte(fmt.Sprint(i)))] = v
	}
	if err := c.store(ns, dir, key, rows); err != nil {
		t.Fatal(err)
	}
	if c.bytes > knowledgeVectorBytes || len(c.rows) >= len(rows) {
		t.Fatal("memory limit not enforced", c.bytes, len(c.rows))
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("user file"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err := c.store(hash([]byte(fmt.Sprint("namespace", i))), dir, key, map[string][]float64{hash([]byte("id")): {1}}); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := filepath.Glob(filepath.Join(dir, "*.vec"))
	if len(entries) != 8 {
		t.Fatal("disk limit", len(entries))
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatal("unrelated file deleted")
	}
	if err := os.WriteFile(filepath.Join(dir, ns+".vec"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	cold := &knowledgeVectorCache{}
	id := hash([]byte("regenerated"))
	hits, w := cold.lookup(ns, dir, key, []string{id})
	if len(hits) != 0 || w == "" {
		t.Fatal("corruption reused")
	}
	if err := cold.store(ns, dir, key, map[string][]float64{id: {1}}); err != nil {
		t.Fatal(err)
	}
	hits, w = (&knowledgeVectorCache{}).lookup(ns, dir, key, []string{id})
	if len(hits) != 1 || w != "" {
		t.Fatal("regeneration failed", w)
	}
	cold.invalidate(ns, dir)
	if _, err := os.Stat(filepath.Join(dir, ns+".vec")); !os.IsNotExist(err) {
		t.Fatal("invalidation failed", err)
	}
}

func TestKnowledgeVectorCacheConcurrent(t *testing.T) {
	dir := t.TempDir()
	key := knowledgeVectorEncryptionKey([]byte("fixture"))
	c := &knowledgeVectorCache{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ns := hash([]byte(fmt.Sprint(i % 2)))
			id := hash([]byte(fmt.Sprint(i)))
			for j := 0; j < 3; j++ {
				if err := c.store(ns, dir, key, map[string][]float64{id: {1, 0}}); err != nil {
					t.Error(err)
				}
				c.lookup(ns, dir, key, []string{id})
			}
		}(i)
	}
	wg.Wait()
}

// ── knowledge_timeline_codec_test.go ──
func TestKnowledgeTimelineLargeCompressedRetention(t *testing.T) {
	g := knowledgeGraph{Workspace: "w"}
	for i := 0; i < 20052; i++ {
		g.Nodes = append(g.Nodes, knowledgeNode{ID: fmt.Sprintf("n%05d", i), Text: strings.Repeat("large-map evidence ", 16)})
	}
	s := knowledgeTimeStore{Version: 1, Workspace: "w"}
	s, _, err := appendKnowledgeTime(s, g, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	one, _ := json.Marshal(s)
	if len(one)*2 <= knowledgeTimelineBytes {
		t.Fatal("fixture does not reproduce legacy eviction")
	}
	g.Nodes[0].Text = "new independently observed evidence"
	s, changed, err := appendKnowledgeTime(s, g, time.Unix(2, 0))
	if err != nil || !changed || len(s.Snapshots) != 2 || s.Dropped != 0 {
		t.Fatal("lost distinct observations", changed, err, len(s.Snapshots))
	}
	file := filepath.Join(t.TempDir(), "history.json")
	key := knowledgeTimeKey("fixture")
	if err := saveKnowledgeTime(file, s, key); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(file)
	if len(raw) > knowledgeTimelineBytes {
		t.Fatal("physical budget exceeded")
	}
	s, err = loadKnowledgeTime(file, "w", false, key)
	if err != nil {
		t.Fatal(err)
	}
	c := compareKnowledgeTime(s.Snapshots[0], s.Snapshots[1])
	if len(c.Changed) != 1 || c.Changed[0].Before.Text != strings.Repeat("large-map evidence ", 16) || c.Changed[0].After.Text != g.Nodes[0].Text {
		t.Fatal("comparison lost exact evidence")
	}
	t.Logf("nodes=%d old snapshot=%d two snapshots stored=%d", len(g.Nodes), len(one), len(raw))
}

func TestKnowledgeTimelineLegacyCompressionMigration(t *testing.T) {
	file := filepath.Join(t.TempDir(), "history.json")
	key := knowledgeTimeKey("fixture")
	s, _, _ := appendKnowledgeTime(knowledgeTimeStore{Version: 1, Workspace: "w"}, knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "a", Text: "old evidence"}}}, time.Unix(1, 0))
	plain, _ := json.Marshal(s)
	ct, nonce, _ := sealWithKey(key, plain)
	if err := atomicJSON(file, knowledgeVectorEnvelope{1, ct, nonce}); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(file)
	loaded, err := loadKnowledgeTime(file, "w", false, key)
	if err != nil || loaded.compressed {
		t.Fatal("legacy unreadable", err)
	}
	if _, changed, err := appendKnowledgeTime(loaded, s.Snapshots[0].Graph, time.Unix(2, 0)); changed || err != nil {
		t.Fatal("format created fake observation")
	}
	if err := saveKnowledgeTime(file, loaded, key); err != nil {
		t.Fatal(err)
	}
	backup, _ := os.ReadFile(file + ".before-gzip-v2-" + hash(original)[:12] + ".json")
	if !bytes.Equal(original, backup) {
		t.Fatal("rollback bytes differ")
	}
	reloaded, err := loadKnowledgeTime(file, "w", false, key)
	if err != nil || !reloaded.compressed || reloaded.Snapshots[0].Digest != loaded.Snapshots[0].Digest {
		t.Fatal("migration altered history", err)
	}
	current, _ := os.ReadFile(file)
	if err := saveKnowledgeTime(file, loaded, key); err == nil {
		t.Fatal("stale migration accepted")
	}
	after, _ := os.ReadFile(file)
	if !bytes.Equal(current, after) {
		t.Fatal("failed migration replaced history")
	}
}

func TestKnowledgeTimelineCompressionRejectsCorruptionAndBomb(t *testing.T) {
	valid, _ := compressKnowledgeTime([]byte(`{"version":1}`))
	bomb, _ := compressKnowledgeTime(bytes.Repeat([]byte("x"), knowledgeTimelinePlainBytes+1))
	for _, b := range [][]byte{[]byte("invalid"), valid[:len(valid)-1], append(append([]byte(nil), valid...), 'x'), append(append([]byte(nil), valid...), valid...), bomb} {
		if plain, err := decompressKnowledgeTime(b); err == nil {
			zeroBytes(plain)
			t.Fatal("corrupt/oversize stream accepted")
		}
	}
	ct, nonce, _ := sealWithKey(knowledgeTimeKey("fixture"), valid)
	raw, _ := json.Marshal(knowledgeVectorEnvelope{2, ct, nonce})
	if knowledgeTimeEnvelopeSize(len(valid)) != len(raw) {
		t.Fatal("encoded budget estimate differs")
	}
}

func TestKnowledgeTimelineIndependentCapacityBounds(t *testing.T) {
	s := knowledgeTimeStore{Version: 1, Workspace: "w"}
	g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "a", Text: strings.Repeat("z", 17<<20)}}}
	s, _, err := appendKnowledgeTime(s, g, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].Number = 1
	next, _, err := appendKnowledgeTime(s, g, time.Unix(2, 0))
	if err != nil || len(next.Snapshots) != 1 || next.Dropped != 1 {
		t.Fatal("expanded budget not enforced", err)
	}
	// Deterministic, poorly compressible printable text exceeds the physical
	// envelope limit while remaining below the expanded JSON limit.
	rng := rand.New(rand.NewSource(1))
	text := make([]byte, 9<<20)
	for i := range text {
		text[i] = byte(32 + rng.Intn(95))
	}
	g.Nodes[0].Text = string(text)
	if _, changed, err := appendKnowledgeTime(knowledgeTimeStore{Version: 1, Workspace: "w"}, g, time.Unix(3, 0)); err == nil || changed {
		t.Fatal("physical budget not enforced")
	}
	if len(s.Snapshots) != 1 || s.Dropped != 0 {
		t.Fatal("capacity failure changed caller")
	}
}

func TestKnowledgeTimelineExistingV2ReaderCompatibility(t *testing.T) {
	s, _, err := appendKnowledgeTime(knowledgeTimeStore{Version: 1, Workspace: "w"}, knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "a", Text: "previously persisted evidence"}}}, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	writer := gzip.NewWriter(&encoded)
	if _, err = writer.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	key := knowledgeTimeKey("fixture")
	ciphertext, nonce, err := sealWithKey(key, encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "existing-v2.json")
	if err = atomicJSON(file, knowledgeVectorEnvelope{2, ciphertext, nonce}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := loadKnowledgeTime(file, "w", false, key)
	if err != nil {
		t.Fatal("existing v2 history unreadable", err)
	}
	if len(loaded.Snapshots) != 1 || loaded.Snapshots[0].Digest != s.Snapshots[0].Digest || loaded.Snapshots[0].Graph.Nodes[0].Text != "previously persisted evidence" {
		t.Fatal("existing evidence changed")
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("read rewrote existing ciphertext", err)
	}
}

// ── knowledge_timeline_test.go ──
func TestKnowledgeTimelinePersistenceEvidence(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "history.json")
	key := knowledgeTimeKey("fixture-key")
	s, err := loadKnowledgeTime(file, "w", false, key)
	if err != nil {
		t.Fatal(err)
	}
	g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "a", Text: "old claim", Origin: "transient", ContentHash: "old"}, {ID: "removed"}}, Edges: []knowledgeEdge{{From: "a", To: "removed", Kind: "call_candidate", Evidence: "AST", Confidence: "name_candidate"}}}
	s, changed, err := appendKnowledgeTime(s, g, time.Unix(1, 0))
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	if err = saveKnowledgeTime(file, s, key); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(file)
	if strings.Contains(string(raw), "old claim") {
		t.Fatal("plaintext history")
	}
	s, err = loadKnowledgeTime(file, "w", false, key)
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].Origin = "new-process"
	g.Sources = []knowledgeSource{{ID: "workspace", Coverage: &knowledgeCoverage{Cycle: 2}}}
	if _, changed, err = appendKnowledgeTime(s, g, time.Unix(2, 0)); err != nil || changed {
		t.Fatal("coverage/origin duplicate", changed, err)
	}
	g.Nodes = []knowledgeNode{{ID: "a", Text: "revised claim", ContentHash: "new"}, {ID: "added", Text: "supporting source"}}
	g.Edges = []knowledgeEdge{{From: "a", To: "added", Kind: "call_typed", Line: 4, Confidence: "type_binding"}}
	s, changed, err = appendKnowledgeTime(s, g, time.Unix(3, 0))
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	if err = saveKnowledgeTime(file, s, key); err != nil {
		t.Fatal(err)
	}
	s, err = loadKnowledgeTime(file, "w", false, key)
	if err != nil {
		t.Fatal(err)
	}
	c := compareKnowledgeTime(s.Snapshots[0], s.Snapshots[1])
	if len(c.Added) != 1 || len(c.Removed) != 1 || len(c.Changed) != 1 || c.Changed[0].Before.Text != "old claim" || c.Changed[0].After.Text != "revised claim" || len(c.AddedEdges) != 1 || c.AddedEdges[0].Confidence != "type_binding" || len(c.RemovedEdges) != 1 {
		t.Fatalf("%+v", c)
	}
	if _, err = loadKnowledgeTime(file, "other", false, key); err == nil {
		t.Fatal("workspace leak")
	}
	if _, err = loadKnowledgeTime(file, "w", true, key); err == nil {
		t.Fatal("mode leak")
	}
	if _, err = loadKnowledgeTime(file, "w", false, knowledgeTimeKey("wrong")); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestKnowledgeTimelineRetentionAndCorruption(t *testing.T) {
	s := knowledgeTimeStore{Version: 1, Workspace: "w"}
	for i := 0; i < 35; i++ {
		g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "a", Number: i}}}
		var err error
		s, _, err = appendKnowledgeTime(s, g, time.Unix(int64(i), 0))
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Snapshots) != 32 || s.Dropped != 3 {
		t.Fatal(len(s.Snapshots), s.Dropped)
	}
	file := filepath.Join(t.TempDir(), "bad.json")
	os.WriteFile(file, []byte("corrupt"), 0600)
	if _, err := loadKnowledgeTime(file, "w", false, knowledgeTimeKey("key")); err == nil {
		t.Fatal("corruption accepted")
	}
	raw, _ := os.ReadFile(file)
	if string(raw) != "corrupt" {
		t.Fatal("history overwritten")
	}
	link := filepath.Join(t.TempDir(), "link.json")
	os.Symlink(file, link)
	if _, err := loadKnowledgeTime(link, "w", false, knowledgeTimeKey("key")); err == nil {
		t.Fatal("symlink followed")
	}
}

func TestKnowledgeTimelineHandlerIsolation(t *testing.T) {
	a := testApp(t)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	g := knowledgeGraph{Workspace: workspace, Nodes: []knowledgeNode{{ID: "a", Text: "original"}}}
	if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].Text = "changed"
	if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
		t.Fatal(err)
	}
	url := "/api/knowledge-map/timeline?workspace=" + workspace
	w := request(a, "GET", url, nil)
	requireStatus(t, w, 200)
	var data struct {
		Entries []struct {
			ID string `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Entries) != 2 {
		t.Fatal(w.Body.String())
	}
	q := map[string]string{"before": data.Entries[0].ID, "after": data.Entries[1].ID}
	requireStatus(t, request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, q), 200)
	requireStatus(t, request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace+"&code=1", q), 404)
	requireStatus(t, request(a, "GET", "/api/knowledge-map/timeline?workspace=other", nil), 409)
	a.mu.Lock()
	a.settings.UserPasswordHash = "configured"
	a.mu.Unlock()
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "GET", url, nil), 423)
	requireStatus(t, request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, q), 423)
}

func TestKnowledgeTimelineCanonicalAndCapacity(t *testing.T) {
	s := knowledgeTimeStore{Version: 1, Workspace: "w"}
	e := knowledgeEdge{From: "a", To: "b", Kind: "mention"}
	g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "b"}, {ID: "a"}}, Edges: []knowledgeEdge{e, e}}
	s, _, err := appendKnowledgeTime(s, g, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	g.Edges = []knowledgeEdge{e}
	g.Nodes[0], g.Nodes[1] = g.Nodes[1], g.Nodes[0]
	if _, changed, err := appendKnowledgeTime(s, g, time.Unix(2, 0)); err != nil || changed {
		t.Fatal("duplicate/order created history", changed, err)
	}
	g.Nodes[0].Text = strings.Repeat("x", knowledgeTimelinePlainBytes)
	if _, _, err := appendKnowledgeTime(s, g, time.Unix(3, 0)); err == nil {
		t.Fatal("oversize accepted")
	}
	if len(s.Snapshots) != 1 || len(s.Snapshots[0].Graph.Nodes[0].Text) != 0 {
		t.Fatal("failed append mutated history")
	}
}
func TestKnowledgeTimelineUpdatesRestartAndEpoch(t *testing.T) {
	a := testApp(t)
	note := filepath.Join(a.workPath, "note.md")
	if err := os.WriteFile(note, []byte("first evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "GET", "/api/knowledge-map/updates", nil), 200)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	file := knowledgeTimeFile(a.dataPath, workspace, false)
	first, err := loadKnowledgeTime(file, workspace, false, knowledgeTimeKey(a.token))
	if err != nil || len(first.Snapshots) != 1 {
		t.Fatal(first, err)
	}
	if err := os.WriteFile(note, []byte("second evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	a.knowledgeUpdates.views[0].checked = time.Time{}
	requireStatus(t, request(a, "GET", "/api/knowledge-map/updates", nil), 200)
	second, err := loadKnowledgeTime(file, workspace, false, knowledgeTimeKey(a.token))
	if err != nil || len(second.Snapshots) != 2 {
		t.Fatal(second, err)
	}
	a.Close()
	restarted, err := New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	requireStatus(t, request(restarted, "GET", "/api/knowledge-map/timeline?workspace="+workspace, nil), 200)
	persisted, err := loadKnowledgeTime(file, workspace, false, knowledgeTimeKey(restarted.token))
	if err != nil || len(persisted.Snapshots) != 2 {
		t.Fatal(persisted, err)
	}
	changed := compareKnowledgeTime(persisted.Snapshots[0], persisted.Snapshots[1])
	found := false
	for _, n := range changed.Changed {
		if n.Before.Text == "first evidence" && n.After.Text == "second evidence" {
			found = true
		}
	}
	if !found {
		t.Fatal("no real file evidence change", changed)
	}
	restarted.mu.Lock()
	restarted.wsRevision = epoch + 1
	restarted.mu.Unlock()
	if err := restarted.recordKnowledgeTime(knowledgeGraph{Workspace: workspace}, false, epoch); err == nil {
		t.Fatal("stale epoch stored")
	}
	unauth := httptest.NewRecorder()
	restarted.Handler().ServeHTTP(unauth, httptest.NewRequest("GET", "/api/knowledge-map/timeline?workspace="+workspace, nil))
	requireStatus(t, unauth, 401)
}

// ── knowledge_map_mentions_test.go ──
func TestKnowledgeMentionLocationUsesUTF8LineAndColumn(t *testing.T) {
	text := "# 报告\n参考 [F0123456789ab] 继续。\n"
	line, column, evidence := knowledgeMentionLocation(text, "[F0123456789ab]")
	if line != 2 || column != 4 {
		t.Fatalf("locator = %d:%d, want 2:4", line, column)
	}
	if evidence != "显式引用：[F0123456789ab]" {
		t.Fatalf("evidence = %q", evidence)
	}
}

func TestKnowledgeMentionLocationOmitsMissingToken(t *testing.T) {
	line, column, evidence := knowledgeMentionLocation("report without a link", "other.md")
	if line != 0 || column != 0 || evidence != "" {
		t.Fatalf("unexpected locator for absent token: %d:%d %q", line, column, evidence)
	}
}

// ── knowledge_shared_test.go ──
func sharedSnapshot(t *testing.T, a *App) knowledgeGraph {
	t.Helper()
	w := request(a, "GET", "/api/knowledge-map", nil)
	requireStatus(t, w, 200)
	var g knowledgeGraph
	if err := json.Unmarshal(w.Body.Bytes(), &g); err != nil {
		t.Fatal(err)
	}
	return g
}
func sharedTargetCount(g knowledgeGraph) int {
	count := 0
	for _, n := range g.Nodes {
		if n.Root == "workspace" && n.Kind == "file" && strings.HasPrefix(n.Path, "restart-") {
			count++
		}
	}
	return count
}
func TestKnowledgeSharedSnapshotSearchAndUpdates(t *testing.T) {
	a := testApp(t)
	seedKnowledgeLocalRestart(t, a)
	first := sharedSnapshot(t, a)
	second := sharedSnapshot(t, a)
	if sharedTargetCount(first) < 1 || sharedTargetCount(second) <= sharedTargetCount(first) {
		t.Fatal("snapshots did not continue", sharedTargetCount(first), sharedTargetCount(second))
	}
	var g knowledgeGraph
	for i := 0; i < 25; i++ {
		g = sharedSnapshot(t, a)
		if sharedTargetCount(g) == 120 {
			break
		}
	}
	if sharedTargetCount(g) != 120 {
		t.Fatal("catalogue did not accumulate", sharedTargetCount(g))
	}
	var target knowledgeNode
	for _, n := range g.Nodes {
		if n.Path == "restart-119.txt" && n.Root == "workspace" {
			target = n
		}
	}
	if target.ID == "" {
		t.Fatal("late file absent")
	}
	w := request(a, "POST", "/api/knowledge-map/documents/search", documentRequest{Query: "confidential", Mode: "original", Workspace: g.Workspace, IDs: []string{target.ID}})
	requireStatus(t, w, 200)
	var result documentResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Hits) != 1 || result.Hits[0].File.ID != target.ID {
		t.Fatal("search lost accumulated node", w.Body.String())
	}
	hit := result.Hits[0]
	w = request(a, "POST", "/api/knowledge-map/documents/reference", map[string]any{"id": target.ID, "workspace": g.Workspace, "origin": target.Origin, "locator": hit.Locator, "offset": hit.Offset, "hash": hit.Hash})
	requireStatus(t, w, 200)
	w = request(a, "GET", "/api/knowledge-map?id="+target.ID+"&workspace="+g.Workspace, nil)
	requireStatus(t, w, 200)
	if count := localUpdateCount(t, a); count != 120 {
		t.Fatal("updates forked catalogue", count)
	}
	// A fresh service can resume the catalogue created entirely by direct APIs.
	restarted, err := New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if count := sharedTargetCount(sharedSnapshot(t, restarted)); count != 120 {
		t.Fatal("direct catalogue not persisted", count)
	}
	// External policy edits invalidate memory as well as persisted identity.
	p := defaultKnowledgeIndexPolicy()
	p.FileBudget = 50
	p.ScopePaths = map[string][]string{"workspace": {"restart-119.txt"}}
	if err := atomicJSON(restarted.knowledgeIndexPolicyPath(), p); err != nil {
		t.Fatal(err)
	}
	if count := sharedTargetCount(sharedSnapshot(t, restarted)); count != 1 {
		t.Fatal("old policy revived", count)
	}
}
func TestKnowledgeSharedCancellationAndConcurrency(t *testing.T) {
	a := testApp(t)
	seedKnowledgeLocalRestart(t, a)
	sharedSnapshot(t, a)
	files, _ := filepath.Glob(filepath.Join(a.dataPath, "cache", "knowledge-cursors", "local-*.json"))
	before := map[string]string{}
	for _, p := range files {
		b, _ := os.ReadFile(p)
		before[p] = string(b)
	}
	a.knowledgeUpdates.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	_, err := a.knowledgeCurrentGraph(ctx, false)
	cancel()
	<-a.knowledgeUpdates.gate
	if err == nil {
		t.Fatal("busy cancelled scan succeeded")
	}
	for p, b := range before {
		now, _ := os.ReadFile(p)
		if string(now) != b {
			t.Fatal("cancelled wait changed checkpoint")
		}
	}
	// Snapshot and update requests use one gate and independent immutable responses.
	var wg sync.WaitGroup
	failures := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			url := "/api/knowledge-map"
			if i%2 == 0 {
				url += "/updates"
			}
			w := request(a, "GET", url, nil)
			if w.Code != 200 {
				failures <- w.Body.String()
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for msg := range failures {
		t.Error(msg)
	}
	g := sharedSnapshot(t, a)
	ids := map[string]bool{}
	for _, n := range g.Nodes {
		if ids[n.ID] {
			t.Fatal("duplicate", n.ID)
		}
		ids[n.ID] = true
	}
	if sharedTargetCount(g) < sharedTargetCount(a.knowledgeUpdates.views[0].graph) {
		t.Fatal("snapshot lost published nodes")
	}
}

// ── knowledge_go_types_test.go ──
func TestKnowledgeGoTypesHostConstraintsAndExternalTests(t *testing.T) {
	other := "windows"
	if runtime.GOOS == other {
		other = "linux"
	}
	files := []goTypeFile{
		{ID: "caller", Path: "main.go", Root: "workspace", Module: "example.test/p", Text: "package main\nimport \"example.test/p/lib\"\nfunc run(){lib.Target()}\n"},
		{ID: "host", Path: "lib/target_" + runtime.GOOS + ".go", Root: "workspace", Module: "example.test/p", Text: "//go:build " + runtime.GOOS + "\n\npackage lib\nfunc Target(){}\n"},
		{ID: "other", Path: "lib/target_" + other + ".go", Root: "workspace", Module: "example.test/p", Text: "//go:build " + other + "\n\npackage lib\nfunc Target(){}\n"},
		{ID: "external-test", Path: "lib/lib_test.go", Root: "workspace", Module: "example.test/p", Text: "package lib_test\nimport \"example.test/p/lib\"\nfunc test(){lib.Target()}\n"},
		{ID: "excluded-invalid", Path: "lib/excluded.go", Root: "workspace", Module: "example.test/p", Text: "//go:build ignore\n\nthis is invalid Go\n"},
	}
	r, err := checkGoTypes(files)
	if err != nil || r.Checked != 2 || len(r.Bindings) != 1 || r.Bindings[0].TargetFile != "host" || len(r.Diagnostics) != 0 {
		t.Fatalf("wrong production binding: %+v, %v", r, err)
	}
	if r.GOOS != runtime.GOOS || r.GOARCH != runtime.GOARCH {
		t.Fatal("missing target identity", r)
	}
}

func TestKnowledgeGoTypesBuildTagsCannotReadProjectDisk(t *testing.T) {
	files := []goTypeFile{{ID: "outside", Path: "../../outside.go", Root: "workspace", Text: "//go:build ignore\n\ninvalid"}}
	r, err := checkGoTypes(files)
	if err != nil || r.Packages != 0 {
		t.Fatalf("constraint reader accessed project path: %+v %v", r, err)
	}
}

func TestKnowledgeGoTypesBindings(t *testing.T) {
	files := []goTypeFile{
		{ID: "Fa", Path: "main.go", Root: "workspace", Module: "example.test/p", Text: `package p
import "example.test/p/lib"
type A struct{}
type B struct{}
func (A) Same(){}
func (B) Same(){}
type I interface{Same()}
func entry(a A,b B,i I,f func()){a.Same();b.Same();i.Same();f();lib.Target();func(){a.Same()}()}
`},
		{ID: "Fb", Path: "lib/lib.go", Root: "workspace", Module: "example.test/p", Text: "package lib\nfunc Target(){}\n"},
	}
	r, err := checkGoTypes(files)
	if err != nil || r.Checked != 2 || len(r.Bindings) != 4 {
		t.Fatalf("%+v %v", r, err)
	}
	targets := map[string]int{}
	for _, b := range r.Bindings {
		targets[b.Target]++
		if b.Line < 1 || b.Column < 1 {
			t.Fatal(b)
		}
	}
	if targets["A.Same"] != 2 || targets["B.Same"] != 1 || targets["Target"] != 1 {
		t.Fatal(targets)
	}
	kfiles := []knowledgeCodeFile{}
	g := knowledgeGraph{}
	for _, f := range files {
		n := knowledgeNode{ID: f.ID, Path: f.Path, Root: f.Root}
		g.Nodes = append(g.Nodes, n)
		kfiles = append(kfiles, knowledgeCodeFile{ID: f.ID, Text: f.Text, Module: f.Module, Node: n})
	}
	// Large catalogue membership must not suppress indexed type bindings.
	for i := 0; i < 20000; i++ {
		g.Edges = append(g.Edges, knowledgeEdge{From: "catalogue", To: "Fa", Kind: "contains"})
	}
	expandKnowledgeCode(context.Background(), &g, kfiles)
	applyKnowledgeGoTypes(&g, r)
	if g.Code.TypedCalls != 4 {
		t.Fatalf("graph %+v", g.Code)
	}
	unresolved := 0
	for _, v := range g.Code.UnresolvedRelations {
		if v.Name == "i.Same" || v.Name == "<variable>.f" {
			unresolved++
		}
	}
	if unresolved != 2 {
		t.Fatal("dynamic calls incorrectly promoted", g.Code.UnresolvedRelations)
	}
	for _, diagnostic := range g.Code.Diagnostics {
		if strings.Contains(diagnostic, "a.Same（") || strings.Contains(diagnostic, "b.Same（") {
			t.Fatal("resolved call retained stale unresolved diagnostic", diagnostic)
		}
	}
	for _, e := range g.Edges {
		if e.Kind == "call_typed" && e.Confidence != "type_binding" {
			t.Fatal(e)
		}
	}
}

func TestKnowledgeGoTypesSingleMethodInterface(t *testing.T) {
	files := []goTypeFile{{ID: "F", Path: "main.go", Root: "workspace", Text: `package p
type Worker struct{}
func (Worker) Same(){}
type I interface{Same()}
func entry(w Worker, i I){w.Same();i.Same()}
`}}
	result, err := checkGoTypes(files)
	if err != nil {
		t.Fatal(err)
	}
	file := knowledgeCodeFile{ID: "F", Node: knowledgeNode{ID: "F", Kind: "file", Root: "workspace", Path: "main.go"}, Text: files[0].Text}
	graph := knowledgeGraph{Nodes: []knowledgeNode{file.Node}}
	expandKnowledgeCode(context.Background(), &graph, []knowledgeCodeFile{file})
	applyKnowledgeGoTypes(&graph, result)
	for _, edge := range graph.Edges {
		if edge.Kind == "call_candidate" {
			t.Fatalf("interface dispatched to concrete method: %+v", edge)
		}
	}
	if graph.Code.TypedCalls != 1 || graph.Code.Unresolved != 1 || len(graph.Code.UnresolvedRelations) != 1 || graph.Code.UnresolvedRelations[0].Name != "i.Same" || graph.Code.UnresolvedRelations[0].Reason != "dynamic_binding" {
		t.Fatalf("incorrect call classification: %+v", graph.Code)
	}
}

func TestKnowledgeGoTypesResolvedDiagnosticsByColumn(t *testing.T) {
	resolved := knowledgeUnresolvedRelation{From: "caller", File: "file", Line: 9, Column: 12, Name: "value.Compute", Kind: "call"}
	dynamic := resolved
	dynamic.Column = 33
	dynamic.Reason = "dynamic_binding"
	g := knowledgeGraph{
		Nodes: []knowledgeNode{
			{ID: "file", Kind: "file", Path: "main.go"},
			{ID: "caller", Kind: "symbol", Language: "Go", ParentFile: "file", Name: "entry"},
			{ID: "target", Kind: "symbol", Language: "Go", ParentFile: "file", Name: "Primary.Compute", Line: 5},
		},
		Code: &knowledgeCodeSummary{Unresolved: 2, UnresolvedRelations: []knowledgeUnresolvedRelation{resolved, dynamic}, Diagnostics: []string{
			knowledgeUnresolvedCallDiagnostic("main.go", resolved),
			knowledgeUnresolvedCallDiagnostic("main.go", dynamic),
			"unrelated syntax error",
		}},
	}
	applyKnowledgeGoTypes(&g, goTypeResult{Bindings: []goTypeBinding{{File: "file", Caller: "entry", Line: 9, Column: 12, TargetFile: "file", Target: "Primary.Compute", TargetLine: 5}}})
	if g.Code.TypedCalls != 1 || g.Code.Unresolved != 1 || len(g.Code.Diagnostics) != 2 {
		t.Fatalf("unexpected summary: %+v", g.Code)
	}
	if g.Code.Diagnostics[0] != "AST: "+knowledgeUnresolvedCallDiagnostic("main.go", dynamic) || g.Code.Diagnostics[1] != "AST: unrelated syntax error" {
		t.Fatal("removed unresolved call on the same line or unrelated error", g.Code.Diagnostics)
	}
}

func TestKnowledgeGoTypesFailClosed(t *testing.T) {
	for _, test := range []struct{ name, text, bad string }{
		{"syntax", "package p\nfunc target(){}\nfunc entry(){target()}\n", "package p\nfunc broken("},
		{"type", "package p\nfunc target(){}\nfunc entry(){target();missing()}\n", ""},
		{"external", "package p\nimport \"outside.test/module\"\nfunc entry(){module.Call()}\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := []goTypeFile{{ID: "F", Path: "a.go", Root: "workspace", Text: test.text}}
			if test.bad != "" {
				files = append(files, goTypeFile{ID: "bad", Path: "b.go", Root: "workspace", Text: test.bad})
			}
			r, e := checkGoTypes(files)
			if e != nil || r.Checked != 0 || len(r.Bindings) != 0 || len(r.Diagnostics) == 0 {
				t.Fatalf("%+v %v", r, e)
			}
		})
	}
	files := []goTypeFile{{ID: "Fa", Path: "a.go", Root: "workspace", Source: "one", Text: "package p\nfunc entry(){target()}"}, {ID: "Fb", Path: "b.go", Root: "workspace", Source: "two", Text: "package p\nfunc target(){}"}}
	r, e := checkGoTypes(files)
	if e != nil || len(r.Bindings) != 0 {
		t.Fatal("source isolation", r, e)
	}
}

func TestKnowledgeGoTypeHelperBounds(t *testing.T) {
	raw, _ := json.Marshal([]goTypeFile{{ID: "F", Path: "a.go", Text: "package p\nfunc target(){}\nfunc entry(){target()}"}})
	var out bytes.Buffer
	if err := RunGoTypeHelper(bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var r goTypeResult
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || len(r.Bindings) != 1 {
		t.Fatal(err, r)
	}
	for _, raw := range []string{"nullbad", strings.Repeat(" ", 8*1024*1024+1)} {
		if RunGoTypeHelper(strings.NewReader(raw), &out) == nil {
			t.Fatal("invalid accepted")
		}
	}
	if _, e := checkGoTypes([]goTypeFile{{ID: "F", Text: strings.Repeat("x", 256*1024+1)}}); e == nil {
		t.Fatal("file bound")
	}
	var limited goTypeOutput
	if _, e := limited.Write(make([]byte, 2*1024*1024+1)); e == nil {
		t.Fatal("output bound")
	}
}

func TestKnowledgeGoTypeProcessCancellationAndEnvironment(t *testing.T) {
	slow := filepath.Join(t.TempDir(), "slow.sh")
	if e := os.WriteFile(slow, []byte("#!/bin/sh\nsleep 30\n"), 0700); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, e := runGoTypeProcess(ctx, slow, nil); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("cancel", e)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("cancellation retained descendants")
	}
	t.Setenv("AIDE_PARENT_TEST_SECRET", "placeholder-not-a-credential")
	probe := filepath.Join(t.TempDir(), "environment.sh")
	script := "#!/bin/sh\nif [ -n \"$AIDE_PARENT_TEST_SECRET\" ]; then exit 9; fi\nprintf '%s' '{\"engine\":\"go/types-indexed-snapshot-v1\",\"bindings\":[],\"diagnostics\":[]}'\n"
	if e := os.WriteFile(probe, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := runGoTypeProcess(context.Background(), probe, nil); e != nil {
		t.Fatal("environment leaked", e)
	}
}
