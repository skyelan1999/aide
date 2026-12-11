package server

import (
	"sync"
	"time"
)

// semanticCorpusCache keeps parsed TF-IDF paragraphs per workspace/source so a
// task that searches several times does not re-read and re-tokenize unchanged
// files. Freshness is decided per file by size and modification time: an edited
// file is re-parsed on its next search, and files that disappeared are dropped.
// Only the local workspace is cached; reference sources keep their existing
// read-through path because their directory listings do not expose stable
// metadata.
type semanticCorpusCache struct {
	mu           sync.Mutex
	entries      map[string]*semanticCorpusEntry
	hits, misses int
}

type semanticCorpusEntry struct {
	files map[string]semanticCachedFile
}

type semanticCachedFile struct {
	size    int64
	modTime time.Time
	docs    []tfidfDoc
}

// semanticCorpusCacheKeyLimit bounds retained workspaces/sources. Exceeding it
// drops the whole cache instead of evicting selectively; the corpus is a pure
// performance cache and a rebuild only costs one walk.
const semanticCorpusCacheKeyLimit = 8

func (c *semanticCorpusCache) lookup(key, path string, size int64, modTime time.Time) ([]tfidfDoc, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
		c.misses++
		return nil, false
	}
	f, ok := e.files[path]
	if !ok || f.size != size || !f.modTime.Equal(modTime) {
		c.misses++
		return nil, false
	}
	c.hits++
	return f.docs, true
}

func (c *semanticCorpusCache) store(key, path string, size int64, modTime time.Time, docs []tfidfDoc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*semanticCorpusEntry)
	}
	e := c.entries[key]
	if e == nil {
		e = &semanticCorpusEntry{files: make(map[string]semanticCachedFile)}
		c.entries[key] = e
	}
	e.files[path] = semanticCachedFile{size: size, modTime: modTime, docs: docs}
}

// retain drops entries for files that were not seen in the latest walk.
func (c *semanticCorpusCache) retain(key string, seen map[string]struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
		return
	}
	for path := range e.files {
		if _, ok := seen[path]; !ok {
			delete(e.files, path)
		}
	}
}

func (c *semanticCorpusCache) stats() (hits, misses int, files int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		files += len(e.files)
	}
	return c.hits, c.misses, files
}
