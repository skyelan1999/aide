package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Keys are supplied by the caller from SecretVault, never persisted here.
type knowledgeEmbeddingProvider struct {
	BaseURL string
	Model   string
	APIKey  string
}

// Provider indices are local to each batch. Only vectors cross this boundary;
// file identity, hashes and citation locators remain in the source snapshot.
func knowledgeEmbeddings(ctx context.Context, cfg knowledgeEmbeddingProvider, texts []string) ([][]float64, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(cfg.Model) == "" {
		return nil, errors.New("invalid embedding provider configuration")
	}
	if len(texts) == 0 || len(texts) > 2501 {
		return nil, errors.New("embedding input count exceeds limit")
	}
	total := 0
	for _, text := range texts {
		total += len(text)
		if strings.TrimSpace(text) == "" || len(text) > 32<<10 || total > 16<<20 {
			return nil, errors.New("embedding input size invalid or exceeds limit")
		}
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/embeddings"
	u.RawPath = ""
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	out := make([][]float64, 0, len(texts))
	dimension := 0
	for start := 0; start < len(texts); start += 32 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := start + 32
		if end > len(texts) {
			end = len(texts)
		}
		body, err := json.Marshal(map[string]any{"model": cfg.Model, "input": texts[start:end], "encoding_format": "float"})
		if err != nil {
			return nil, errors.New("embedding request encoding failed")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("embedding request creation failed")
		}
		req.Header.Set("Content-Type", "application/json")
		if cfg.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Transport errors may include endpoint credentials or query text.
			return nil, errors.New("embedding provider connection failed")
		}
		vectors, nextDimension, err := decodeKnowledgeEmbeddings(resp, end-start, dimension)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		dimension = nextDimension
		out = append(out, vectors...)
	}
	return out, nil
}

func decodeKnowledgeEmbeddings(resp *http.Response, count, dimension int) ([][]float64, int, error) {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("embedding provider returned HTTP %d", resp.StatusCode)
	}
	const maxResponse = 8 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(b) > maxResponse {
		return nil, 0, errors.New("embedding response unreadable or exceeds limit")
	}
	var payload struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &payload) != nil || len(payload.Data) != count {
		return nil, 0, errors.New("embedding response count or format invalid")
	}
	out := make([][]float64, count)
	for _, item := range payload.Data {
		if item.Index == nil || *item.Index < 0 || *item.Index >= count || out[*item.Index] != nil {
			return nil, 0, errors.New("embedding response indices invalid")
		}
		if dimension == 0 {
			dimension = len(item.Embedding)
		}
		v, err := documentUnitVector(item.Embedding, dimension)
		if err != nil {
			return nil, 0, err
		}
		out[*item.Index] = v
	}
	return out, dimension, nil
}

// ── knowledge_vector_cache.go ──
const knowledgeVectorBytes = 4 << 20

type knowledgeVectorCache struct {
	mu        sync.Mutex
	namespace string
	rows      map[string][]float64
	order     []string
	bytes     int
}
type knowledgeVectorEnvelope struct {
	Version    int    `json:"version"`
	Ciphertext []byte `json:"ciphertext"`
	Nonce      []byte `json:"nonce"`
}
type knowledgeVectorPayload struct {
	Namespace string               `json:"namespace"`
	Rows      map[string][]float64 `json:"rows"`
	Order     []string             `json:"order"`
}

func knowledgeVectorNamespace(workspace string, p knowledgeEmbeddingPolicy) string {
	b, _ := json.Marshal([]any{"embedding-cache-v1", workspace, p.BaseURL, p.Model, p.Generation})
	return hash(b)
}
func knowledgeVectorChunkKey(c documentHit) string {
	b, _ := json.Marshal([]any{c.ID, c.Hash, c.File.Origin, c.File.Source, c.File.Root, c.Locator, c.Offset, hash([]byte(c.Text))})
	return hash(b)
}
func knowledgeVectorEncryptionKey(accessKey []byte) []byte {
	key := sha256.Sum256(append(accessKey, []byte("aide-knowledge-vector-cache-v1")...))
	return key[:]
}
func (c *knowledgeVectorCache) reset(namespace string) {
	c.namespace = namespace
	c.rows = map[string][]float64{}
	c.order = nil
	c.bytes = 0
}
func (c *knowledgeVectorCache) invalidate(namespace, dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.namespace == namespace {
		c.reset(namespace)
	}
	_ = os.Remove(filepath.Join(dir, namespace+".vec")) // Regenerable, identity-hashed cache only.
}
func (c *knowledgeVectorCache) loadLocked(namespace, dir string, key []byte) error {
	if c.namespace == namespace {
		return nil
	}
	c.reset(namespace)
	f, err := os.Open(filepath.Join(dir, namespace+".vec"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errors.New("向量缓存读取失败")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (24<<20)+1))
	if err != nil || len(b) > 24<<20 {
		return errors.New("向量缓存超过上限")
	}
	var envelope knowledgeVectorEnvelope
	if json.Unmarshal(b, &envelope) != nil || envelope.Version != 1 {
		return errors.New("向量缓存格式无效")
	}
	plain, err := openWithKey(key, envelope.Ciphertext, envelope.Nonce)
	if err != nil {
		return errors.New("向量缓存解密失败")
	}
	defer zeroBytes(plain)
	var payload knowledgeVectorPayload
	if json.Unmarshal(plain, &payload) != nil || payload.Namespace != namespace || len(payload.Rows) > 4096 || len(payload.Order) != len(payload.Rows) {
		return errors.New("向量缓存身份或数量无效")
	}
	bytes := 0
	seen := map[string]bool{}
	for _, id := range payload.Order {
		v, ok := payload.Rows[id]
		if !ok || len(id) != 64 || seen[id] {
			return errors.New("向量缓存索引无效")
		}
		seen[id] = true
		if _, err := documentUnitVector(v, len(v)); err != nil {
			return errors.New("向量缓存数值无效")
		}
		bytes += len(v)*8 + len(id)
		if bytes > knowledgeVectorBytes {
			return errors.New("向量缓存超过内存上限")
		}
	}
	c.rows = payload.Rows
	c.order = payload.Order
	c.bytes = bytes
	return nil
}

// Cache hits supply vectors only; callers always re-read authorized source bytes.
func (c *knowledgeVectorCache) lookup(namespace, dir string, key []byte, ids []string) (map[int][]float64, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	warning := ""
	if err := c.loadLocked(namespace, dir, key); err != nil {
		warning = err.Error() + "，重新生成"
	}
	out := map[int][]float64{}
	for i, id := range ids {
		if v, ok := c.rows[id]; ok {
			out[i] = append([]float64(nil), v...)
		}
	}
	return out, warning
}
func (c *knowledgeVectorCache) store(namespace, dir string, key []byte, rows map[string][]float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.loadLocked(namespace, dir, key); err != nil {
		c.reset(namespace)
	}
	ids := make([]string, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v := rows[id]
		if _, err := documentUnitVector(v, len(v)); err != nil {
			return err
		}
		if _, exists := c.rows[id]; exists {
			continue
		}
		c.rows[id] = append([]float64(nil), v...)
		c.order = append(c.order, id)
		c.bytes += len(v)*8 + len(id)
		for c.bytes > knowledgeVectorBytes || len(c.order) > 4096 {
			old := c.order[0]
			c.order = c.order[1:]
			c.bytes -= len(c.rows[old])*8 + len(old)
			delete(c.rows, old)
		}
	}
	plain, err := json.Marshal(knowledgeVectorPayload{namespace, c.rows, c.order})
	if err != nil {
		return err
	}
	defer zeroBytes(plain)
	ct, nonce, err := sealWithKey(key, plain)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = atomicJSON(filepath.Join(dir, namespace+".vec"), knowledgeVectorEnvelope{1, ct, nonce}); err != nil {
		return err
	}
	// Only this cache's SHA-256 .vec files are regenerable; leave other files alone.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type file struct {
		name  string
		stamp int64
	}
	files := []file{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || len(name) != 68 || !strings.HasSuffix(name, ".vec") {
			continue
		}
		valid := true
		for _, r := range strings.TrimSuffix(name, ".vec") {
			if !strings.ContainsRune("0123456789abcdef", r) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		if info, e := entry.Info(); e == nil {
			files = append(files, file{name, info.ModTime().UnixNano()})
		}
	}
	sort.Slice(files, func(i, j int) bool {
		currentI, currentJ := files[i].name == namespace+".vec", files[j].name == namespace+".vec"
		if currentI != currentJ {
			return currentI
		}
		if files[i].stamp == files[j].stamp {
			return files[i].name < files[j].name
		}
		return files[i].stamp > files[j].stamp
	})
	for _, file := range files[min(8, len(files)):] {
		if err = os.Remove(filepath.Join(dir, file.name)); err != nil {
			return err
		}
	}
	return nil
}

// ── knowledge_hybrid.go ──
// Rank indices bind both retrieval channels to the same extracted source
// snapshot; a provider never supplies file identity, locators or citation text.
type documentRank struct {
	Index int
	Score float64
}

func documentKeywordRanks(chunks []documentHit, text string) []documentRank {
	query := documentTokens(text)
	df := map[string]int{}
	terms := make([]map[string]float64, len(chunks))
	for i, c := range chunks {
		terms[i] = documentTokens(c.Text)
		for term := range terms[i] {
			df[term]++
		}
	}
	idf := func(t string) float64 { return math.Log(1+float64(len(chunks))/float64(1+df[t])) + 1 }
	qn := 0.0
	for t, v := range query {
		qn += math.Pow(v*idf(t), 2)
	}
	ranks := []documentRank{}
	for i := range chunks {
		dot, norm := 0.0, 0.0
		for t, v := range terms[i] {
			w := (1 + math.Log(v)) * idf(t)
			norm += w * w
			dot += w * query[t] * idf(t)
		}
		if dot > 0 && qn > 0 && norm > 0 {
			ranks = append(ranks, documentRank{i, dot / math.Sqrt(qn*norm)})
		}
	}
	sort.SliceStable(ranks, func(i, j int) bool { return ranks[i].Score > ranks[j].Score })
	return ranks
}

// Normalize with Hypot to avoid overflow/underflow of sum-of-squares. A zero
// document vector has no semantic evidence and does not enter the ranked list.
func documentUnitVector(v []float64, dimension int) ([]float64, error) {
	if len(v) != dimension || dimension < 1 || dimension > 4096 {
		return nil, fmt.Errorf("embedding dimension mismatch or exceeds limit")
	}
	norm := 0.0
	for _, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("embedding contains non-finite value")
		}
		norm = math.Hypot(norm, x)
	}
	if math.IsInf(norm, 0) {
		return nil, fmt.Errorf("embedding norm overflow")
	}
	out := make([]float64, dimension)
	if norm > 0 {
		for i, x := range v {
			out[i] = x / norm
		}
	}
	return out, nil
}
func documentVectorRanks(query []float64, vectors [][]float64, count int) ([]documentRank, error) {
	if count < 0 || count > 2500 || len(vectors) != count {
		return nil, fmt.Errorf("embedding count mismatch or exceeds limit")
	}
	q, err := documentUnitVector(query, len(query))
	if err != nil {
		return nil, err
	}
	ranks := []documentRank{}
	for i, v := range vectors {
		u, err := documentUnitVector(v, len(q))
		if err != nil {
			return nil, err
		}
		dot := 0.0
		for j, x := range u {
			dot += x * q[j]
		}
		if dot > 0 {
			ranks = append(ranks, documentRank{i, math.Min(1, dot)})
		}
	}
	sort.SliceStable(ranks, func(i, j int) bool { return ranks[i].Score > ranks[j].Score })
	return ranks, nil
}

// Weighted reciprocal rank fusion avoids comparing TF-IDF and cosine score
// magnitudes. Every candidate retains its original provenance and digest.
func documentFuseRanks(chunks []documentHit, keyword, vector []documentRank, vectorWeight float64, limit int) ([]documentHit, error) {
	if math.IsNaN(vectorWeight) || math.IsInf(vectorWeight, 0) || vectorWeight < 0 || vectorWeight > 1 || limit < 1 || limit > 40 {
		return nil, fmt.Errorf("invalid hybrid retrieval weights or limit")
	}
	scores := map[int]float64{}
	for channel, ranks := range [][]documentRank{keyword, vector} {
		weight := 1 - vectorWeight
		if channel == 1 {
			weight = vectorWeight
		}
		seen := map[int]bool{}
		for rank, item := range ranks {
			if item.Index < 0 || item.Index >= len(chunks) || math.IsNaN(item.Score) || math.IsInf(item.Score, 0) || item.Score <= 0 || seen[item.Index] {
				return nil, fmt.Errorf("invalid or duplicate retrieval rank")
			}
			seen[item.Index] = true
			if weight > 0 {
				scores[item.Index] += weight / float64(60+rank+1)
			}
		}
	}
	indices := make([]int, 0, len(scores))
	for i := range scores {
		indices = append(indices, i)
	}
	sort.Slice(indices, func(i, j int) bool {
		if scores[indices[i]] != scores[indices[j]] {
			return scores[indices[i]] > scores[indices[j]]
		}
		return indices[i] < indices[j]
	})
	if len(indices) > limit {
		indices = indices[:limit]
	}
	hits := make([]documentHit, 0, len(indices))
	for _, i := range indices {
		hit := chunks[i]
		hit.Score = scores[i]
		hits = append(hits, hit)
	}
	return hits, nil
}
