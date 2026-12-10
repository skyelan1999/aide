package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartupSessionCacheRechecksCurrentBytesAndTypedFields(t *testing.T) {
	cache := &startupSessionCache{}
	first := []byte(`{"id":"a","title":"old","runs":[]}`)
	one, err := cache.decode("session", first)
	if err != nil {
		t.Fatal(err)
	}
	two, err := cache.decode("session", append([]byte(nil), first...))
	if err != nil || one != two || cache.decoded != 1 || cache.reused != 1 {
		t.Fatal("identical bytes were not reused")
	}
	// Same path and byte count must never authorize reuse after a content change.
	changed := bytes.Replace(first, []byte("old"), []byte("new"), 1)
	three, err := cache.decode("session", changed)
	if err != nil || three == one || three.Title != "new" {
		t.Fatal("changed bytes reused a stale session")
	}
	if _, err := cache.decode("session", []byte(`{"id":"a","runs":"not an array"}`)); err == nil {
		t.Fatal("typed corruption accepted")
	}
	if _, err := cache.decode("session", []byte(`{"id":"a","runs":[{"stopRequested":"not a bool"}]}`)); err == nil {
		t.Fatal("nested typed corruption accepted")
	}
}

func TestStartupUnchangedSessionPreservesBytesAndModificationTime(t *testing.T) {
	a := testApp(t)
	s := mustPostSession(t, a, "unchanged history")
	work, reference, data := a.workPath, a.refPath, a.dataPath
	a.Close()
	path := SessionPath(data, s.ID, "active")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// An unknown forward-compatible field also detects a needless re-encoding.
	before = append(bytes.TrimSpace(before[:bytes.LastIndexByte(before, '}')]), []byte(",\n\"futureField\":true}\n")...)
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1600000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(work, reference, data)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || !bytes.Equal(before, after) || !info.ModTime().Equal(stamp) {
		t.Fatal("unchanged session was rewritten")
	}
	if restarted.sessions[s.ID] == nil {
		t.Fatal("session missing after restart")
	}
}

func TestStartupInterruptedSessionRecoveryIsStillPersisted(t *testing.T) {
	a := testApp(t)
	s := mustPostSession(t, a, "interrupted history")
	a.mu.Lock()
	live := a.sessions[s.ID]
	live.Runs = []*Task{nil, {ID: newID(), Status: "running", ApprovalState: "reviewing", StopRequested: true}}
	if err := a.save(live); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()
	work, reference, data := a.workPath, a.refPath, a.dataPath
	a.Close()
	restarted, err := New(work, reference, data)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	raw, err := os.ReadFile(SessionPath(data, s.ID, "active"))
	if err != nil {
		t.Fatal(err)
	}
	var saved Session
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Runs) != 2 || saved.Runs[1].Status != "cancelled" || saved.Runs[1].CanResume || saved.Runs[1].ApprovalState != "" {
		t.Fatal("interrupted stop intent was not persisted")
	}
}

func TestStartupCacheReleasedAtFirstReadyHealth(t *testing.T) {
	a := &App{startupSessions: &startupSessionCache{}}
	a.confirmImageIntegrityUpgrade()
	if a.startupSessions != nil {
		t.Fatal("startup cache retained beyond readiness")
	}
}

func BenchmarkStartupSessionValidation(b *testing.B) {
	data, err := json.Marshal(&Session{ID: "benchmark", Messages: []Message{{Role: "assistant", Content: strings.Repeat("historical tool output ", 50000)}}})
	if err != nil {
		b.Fatal(err)
	}
	for _, reuse := range []bool{false, true} {
		name := "full-typed-decode"
		if reuse {
			name = "fresh-byte-hash-and-reuse"
		}
		b.Run(name, func(b *testing.B) {
			var cache *startupSessionCache
			if reuse {
				cache = &startupSessionCache{}
				if _, err := cache.decode("session", data); err != nil {
					b.Fatal(err)
				}
			}
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := cache.decode("session", data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkLoadStartupSessions(b *testing.B) {
	const files = 64
	dir := b.TempDir()
	paths := make([]string, files)
	for i := range paths {
		paths[i] = filepath.Join(dir, fmt.Sprintf("session-%03d.json", i))
		payload, err := json.Marshal(&Session{ID: fmt.Sprintf("bench%03d", i), Title: "benchmark", Messages: []Message{{Role: "user", Content: strings.Repeat("history ", 60000)}}})
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(paths[i], payload, 0600); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("batched-read-decode", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			cache := &startupSessionCache{}
			if _, err := loadStartupSessions(paths, cache); err != nil {
				b.Fatal(err)
			}
			if cache.decoded != files {
				b.Fatalf("decoded=%d want %d", cache.decoded, files)
			}
		}
	})
	b.Run("serial-read-decode", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			cache := &startupSessionCache{}
			for _, p := range paths {
				data, err := os.ReadFile(p)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := cache.decode(p, data); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}

func TestLoadStartupSessionsBatchesPreserveOrderAndReuse(t *testing.T) {
	dir := t.TempDir()
	const files = 40
	paths := make([]string, files)
	titles := make([]string, files)
	for i := range paths {
		paths[i] = filepath.Join(dir, fmt.Sprintf("session-%02d.json", i))
		titles[i] = fmt.Sprintf("title-%02d", i)
		payload, err := json.Marshal(&Session{ID: fmt.Sprintf("s%02d", i), Title: titles[i], Messages: []Message{{Role: "user", Content: strings.Repeat("body ", 200)}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths[i], payload, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cache := &startupSessionCache{}
	first, err := loadStartupSessions(paths, cache)
	if err != nil {
		t.Fatal(err)
	}
	if cache.decoded != files || cache.reused != 0 {
		t.Fatalf("first load decoded=%d reused=%d", cache.decoded, cache.reused)
	}
	for i := range first {
		if first[i].decodeErr != nil || first[i].session == nil || first[i].session.Title != titles[i] {
			t.Fatalf("batch order changed at %d: %+v", i, first[i])
		}
		if first[i].data != nil {
			t.Fatalf("raw bytes retained for %d", i)
		}
	}
	second, err := loadStartupSessions(paths, cache)
	if err != nil {
		t.Fatal(err)
	}
	if cache.decoded != files || cache.reused != files {
		t.Fatalf("reuse decoded=%d reused=%d", cache.decoded, cache.reused)
	}
	for i := range second {
		if second[i].session != first[i].session {
			t.Fatalf("cache hit did not reuse typed session at %d", i)
		}
	}
	if err := os.WriteFile(paths[7], []byte(`{"id":"broken","runs":"not an array"}`), 0600); err != nil {
		t.Fatal(err)
	}
	fresh, err := loadStartupSessions(paths, &startupSessionCache{})
	if err != nil {
		t.Fatal(err)
	}
	if fresh[7].decodeErr == nil || fresh[6].session == nil || fresh[8].session == nil {
		t.Fatal("one corrupt session must not poison the batch")
	}
	if _, err := loadStartupSessions([]string{filepath.Join(dir, "missing.json")}, &startupSessionCache{}); err == nil {
		t.Fatal("missing file error was swallowed")
	}
}
