package server

import (
	"crypto/sha256"
	"encoding/json"
	"log"
	"os"
	"sync"
	"time"
)

// Per-boot typed decoding reuse, never a persistent file/mtime cache. Callers
// still read the complete current bytes; even same-size/timestamp replacements
// must match SHA256 before a previous typed validation can be reused.
type startupSessionEntry struct {
	digest  [sha256.Size]byte
	session *Session
}

type startupSessionCache struct {
	catalogue       *lazySessionStore
	entries         map[string]startupSessionEntry
	decoded, reused int
}

func (c *startupSessionCache) decode(path string, data []byte) (*Session, error) {
	var digest [sha256.Size]byte
	if c != nil {
		digest = sha256.Sum256(data)
		if previous, ok := c.entries[path]; ok && previous.digest == digest {
			c.reused++
			return previous.session, nil
		}
	}
	var session Session
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, err
	}
	if c != nil {
		if c.entries == nil {
			c.entries = make(map[string]startupSessionEntry)
		}
		c.decoded++
		c.entries[path] = startupSessionEntry{digest: digest, session: &session}
		c.catalogue.record(path, data, &session)
	}
	return &session, nil
}

// Stage timings contain only aggregate counts, never session content or paths.
func startupStageTimer() func(string) {
	started, previous := time.Now(), time.Now()
	return func(stage string) {
		now := time.Now()
		log.Printf("startup: stage=%s elapsed=%s total=%s", stage, now.Sub(previous).Round(time.Millisecond), now.Sub(started).Round(time.Millisecond))
		previous = now
	}
}

// startupLoadedSession is one session file after the startup read/decode phase.
type startupLoadedSession struct {
	path      string
	data      []byte
	session   *Session
	digest    [sha256.Size]byte
	reused    bool
	readErr   error
	decodeErr error
}

const (
	// Bounded batch keeps peak raw-session memory at roughly batch × file size
	// while still overlapping I/O and decoding across workers.
	startupLoadBatch   = 16
	startupLoadWorkers = 8
)

// loadStartupSessions reads and decodes session files in bounded batches.
// Reads and JSON decoding run concurrently; cache installation stays serial and
// in file order so catalogue writes, counters and duplicate-ID precedence stay
// deterministic. Only one batch of raw bytes is retained at a time.
func loadStartupSessions(paths []string, cache *startupSessionCache) ([]startupLoadedSession, error) {
	loaded := make([]startupLoadedSession, len(paths))
	for start := 0; start < len(paths); start += startupLoadBatch {
		end := start + startupLoadBatch
		if end > len(paths) {
			end = len(paths)
		}
		batch := loaded[start:end]
		readStartupSessionBatch(batch, paths[start:end])
		for i := range batch {
			if batch[i].readErr != nil {
				return nil, batch[i].readErr
			}
		}
		var pending []int
		for i := range batch {
			batch[i].digest = sha256.Sum256(batch[i].data)
			if cache != nil {
				if previous, ok := cache.entries[batch[i].path]; ok && previous.digest == batch[i].digest {
					batch[i].session = previous.session
					batch[i].reused = true
					cache.reused++
					continue
				}
			}
			pending = append(pending, i)
		}
		decodeStartupSessionBatch(batch, pending)
		for i := range batch {
			if batch[i].decodeErr != nil {
				batch[i].data = nil
				continue
			}
			if !batch[i].reused && cache != nil {
				if cache.entries == nil {
					cache.entries = make(map[string]startupSessionEntry)
				}
				cache.decoded++
				cache.entries[batch[i].path] = startupSessionEntry{digest: batch[i].digest, session: batch[i].session}
				cache.catalogue.record(batch[i].path, batch[i].data, batch[i].session)
			}
			batch[i].data = nil
		}
	}
	return loaded, nil
}

func readStartupSessionBatch(batch []startupLoadedSession, paths []string) {
	for i := range batch {
		batch[i].path = paths[i]
	}
	workers := startupLoadWorkers
	if len(batch) < workers {
		workers = len(batch)
	}
	if workers == 0 {
		return
	}
	index := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range index {
				data, err := os.ReadFile(paths[i])
				batch[i].data = data
				batch[i].readErr = err
			}
		}()
	}
	for i := range batch {
		index <- i
	}
	close(index)
	wg.Wait()
}

func decodeStartupSessionBatch(batch []startupLoadedSession, pending []int) {
	workers := startupLoadWorkers
	if len(pending) < workers {
		workers = len(pending)
	}
	if workers == 0 {
		return
	}
	index := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range index {
				var session Session
				if err := json.Unmarshal(batch[i].data, &session); err != nil {
					batch[i].decodeErr = err
					continue
				}
				batch[i].session = &session
			}
		}()
	}
	for _, i := range pending {
		index <- i
	}
	close(index)
	wg.Wait()
}
