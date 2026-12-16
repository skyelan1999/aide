package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// ── knowledge_ai_updates_test.go ──
func TestIssue796AIUpdatesVisibilityAndCursorReset(t *testing.T) {
	a := sourceActionFixture(t)
	get := func(endpoint string) string {
		t.Helper()
		r := request(a, "GET", endpoint, nil)
		requireStatus(t, r, 200)
		return r.Body.String()
	}
	decode := func(raw string) knowledgeUpdateResponse {
		t.Helper()
		var d knowledgeUpdateResponse
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	manual := get("/api/knowledge-map/updates")
	if !strings.Contains(manual, "readonly-actions") {
		t.Fatal("fixture source missing")
	}
	first := decode(get("/api/knowledge-map/updates?scope=ai"))
	if first.Scope != "ai" {
		t.Fatal("host did not acknowledge AI scope")
	}
	if !first.Reset {
		t.Fatal("AI first snapshot must reset")
	}
	before := get("/api/knowledge-map/identity?scope=ai")
	humanBefore := get("/api/knowledge-map/identity")
	requireStatus(t, request(a, "PUT", "/api/sources/ai-visibility", map[string]any{"source": "readonly-actions", "workspaceId": a.wsID(), "visible": false}), 200)
	if after := get("/api/knowledge-map/identity?scope=ai"); after == before {
		t.Fatal("AI identity did not invalidate")
	}
	if after := get("/api/knowledge-map/identity"); after != humanBefore {
		t.Fatal("manual identity unexpectedly changed")
	}
	raw := get("/api/knowledge-map/updates?scope=ai&cursor=" + url.QueryEscape(first.Revision))
	hidden := decode(raw)
	if !hidden.Reset || hidden.Revision == first.Revision || strings.Contains(raw, "readonly-actions") {
		t.Fatalf("revoked data retained: %s", raw)
	}
	delta := decode(get("/api/knowledge-map/updates?scope=ai&cursor=" + hidden.Revision))
	if delta.Reset || len(delta.Nodes) != 0 || len(delta.Edges) != 0 {
		t.Fatal("unchanged scoped cursor not reused")
	}
	if !strings.Contains(get("/api/knowledge-map/updates"), "readonly-actions") {
		t.Fatal("manual browsing lost hidden source")
	}
	requireStatus(t, request(a, "PUT", "/api/sources/ai-visibility", map[string]any{"source": "readonly-actions", "workspaceId": a.wsID(), "visible": true}), 200)
	restored := get("/api/knowledge-map/updates?scope=ai&cursor=" + hidden.Revision)
	if !decode(restored).Reset || !strings.Contains(restored, "readonly-actions") {
		t.Fatal("restored source missing")
	}
}

// ── knowledge_background_test.go ──
func backgroundKnowledgeFixture(t *testing.T) *App {
	t.Helper()
	a := testApp(t)
	a.mu.Lock()
	a.sourceRegistry.Sources = nil
	p := a.knowledgeIndexPolicyPath()
	a.mu.Unlock()
	policy := defaultKnowledgeIndexPolicy()
	policy.FileBudget, policy.DirectoryBudget = 50, 20
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(p, policy); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 170; i++ {
		name := fmt.Sprintf("entry%04d.md", i)
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte("See [next](entry0169.md)"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func TestKnowledgeBackgroundCompletesWithoutFurtherRequests(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	first := request(a, "GET", "/api/knowledge-map/updates?background=1", nil)
	requireStatus(t, first, 200)
	var initial knowledgeUpdateResponse
	if err := json.Unmarshal(first.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if !knowledgeGraphScanning(knowledgeGraph{Sources: initial.Sources}) {
		t.Fatal("fixture must require subsequent batches")
	}
	// No more HTTP calls: only observe immutable publications. There is no
	// browser timer, animation frame, focus event or active request driving it.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		published := a.knowledgeUpdates.published[0].Load()
		if published != nil && !knowledgeGraphScanning(published.view.graph) {
			g := published.view.graph
			if progressiveFileCount(g) != 170 || published.view.revision == initial.Revision {
				t.Fatalf("incomplete background graph: %d", progressiveFileCount(g))
			}
			mentions := 0
			for _, e := range g.Edges {
				if e.Kind == "mention" {
					mentions++
				}
			}
			if mentions < 160 {
				t.Fatalf("late-discovered target did not acquire links: %d", mentions)
			}
			a.Close() // Also waits for the tracked worker to release its gate.
			if a.knowledgeUpdates.continuing[0] != nil {
				t.Fatal("completed worker retained its owner")
			}
			t.Logf("without further requests: %d files, %d mention edges", progressiveFileCount(g), mentions)
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("background catalogue stalled without browser activity")
}

func TestKnowledgeBackgroundOwnershipCancellation(t *testing.T) {
	for _, changed := range []string{"workspace", "policy", "shutdown"} {
		t.Run(changed, func(t *testing.T) {
			a := backgroundKnowledgeFixture(t)
			requireStatus(t, request(a, "GET", "/api/knowledge-map/updates?background=1", nil), 200)
			s := &a.knowledgeUpdates
			s.gate <- struct{}{}
			owner := s.continuing[0]
			a.knowledgeContinueLocked(false)
			if owner == nil || s.continuing[0] != owner {
				t.Fatal("duplicate request replaced the running owner")
			}
			before := s.published[0].Load()
			switch changed {
			case "workspace":
				a.mu.Lock()
				a.wsRevision++
				a.mu.Unlock()
			case "policy":
				p := defaultKnowledgeIndexPolicy()
				p.FileBudget = 100
				if err := atomicJSON(a.knowledgeIndexPolicyPath(), p); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				a.bgCancel()
			}
			<-s.gate
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				s.gate <- struct{}{}
				done := s.continuing[0] == nil
				<-s.gate
				if done {
					if s.published[0].Load() != before {
						t.Fatal("old owner published after identity change")
					}
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Fatal("old worker did not stop")
		})
	}
}

func TestKnowledgeBackgroundRequestCancellationIsIndependent(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	view, release, err := a.knowledgeAcquireView(ctx, false, true)
	if err != nil || !knowledgeGraphScanning(view.graph) {
		t.Fatalf("initial batch: %v", err)
	}
	a.knowledgeContinueLocked(false)
	release()
	cancel()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		p := a.knowledgeUpdates.published[0].Load()
		if p != nil && !knowledgeGraphScanning(p.view.graph) {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("request cancellation stopped app-owned continuation")
}

func TestKnowledgeBackgroundCancelledFirstBatchResumes(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &a.knowledgeUpdates
	s.once.Do(func() { s.gate = make(chan struct{}, 1) })
	s.gate <- struct{}{}
	_, err := a.knowledgeAcquireViewLocked(ctx, false, true)
	<-s.gate
	if err == nil {
		t.Fatal("cancelled first scan unexpectedly published")
	}
	a.knowledgeContinueFailed(false)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		p := a.knowledgeUpdates.published[0].Load()
		if p != nil && !knowledgeGraphScanning(p.view.graph) {
			if progressiveFileCount(p.view.graph) != 170 {
				t.Fatal("incomplete resumed scan")
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("first failed scan still needed a browser retry")
}

func TestKnowledgeBackgroundFreezesCompletedSources(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	requireStatus(t, request(a, "GET", "/api/knowledge-map/updates?background=1", nil), 200)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		p := a.knowledgeUpdates.published[0].Load()
		if p != nil && !knowledgeGraphScanning(p.view.graph) {
			a.Close()
			for _, v := range a.knowledgeUpdates.views[0].cache.discovery {
				if v.Cycle != 1 {
					t.Fatalf("finished source was repeatedly rescanned: cycle %d", v.Cycle)
				}
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("unequal source sizes never reached a common completed view")
}

func TestKnowledgeBackgroundHardLimitDoesNotSpin(t *testing.T) {
	c := &knowledgeCoverage{Progressive: true, Pending: 881, DiscoveryBlocked: true, CatalogLimit: knowledgeDiscoveryMaxEntries}
	g := knowledgeGraph{Truncated: true, Sources: []knowledgeSource{{State: "partial", Coverage: c}}}
	if knowledgeGraphScanning(g) {
		t.Fatal("hard-limited directories must not keep a continuation spinning")
	}
	c.MaterialPending = 1
	if !knowledgeGraphScanning(g) {
		t.Fatal("already-discovered material must still finish at the limit")
	}
	c.MaterialPending, c.DiscoveryBlocked = 0, false
	if !knowledgeGraphScanning(g) {
		t.Fatal("expandable catalogue must continue")
	}
}

func TestKnowledgeBackgroundFirstBusyRequestIsQueued(t *testing.T) {
	for _, code := range []bool{false, true} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			a := backgroundKnowledgeFixture(t)
			s := &a.knowledgeUpdates
			s.once.Do(func() { s.gate = make(chan struct{}, 1) })
			s.gate <- struct{}{}
			url, mode := "/api/knowledge-map/updates?background=1", 0
			if code {
				url, mode = url+"&code=1", 1
			}
			r := request(a, "GET", url, nil)
			<-s.gate
			requireStatus(t, r, 200)
			var initial knowledgeUpdateResponse
			if err := json.Unmarshal(r.Body.Bytes(), &initial); err != nil {
				t.Fatal(err)
			}
			if !initial.Scanning || !initial.Provisional || !initial.Reset || !initial.Truncated || len(initial.Warnings) == 0 {
				t.Fatalf("busy scan did not return a provisional view: %+v", initial)
			}
			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) {
				p := s.published[mode].Load()
				if p != nil && !knowledgeGraphScanning(p.view.graph) {
					if progressiveFileCount(p.view.graph) != 170 {
						t.Fatal("queued first request lost files")
					}
					return
				}
				time.Sleep(40 * time.Millisecond)
			}
			t.Fatal("busy first request required browser activity to retry")
		})
	}
}

func TestKnowledgeBackgroundStaleResponseContinues(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	requireStatus(t, request(a, "GET", "/api/knowledge-map/updates", nil), 200)
	s := &a.knowledgeUpdates
	s.gate <- struct{}{}
	r := request(a, "GET", "/api/knowledge-map/updates?background=1", nil)
	<-s.gate
	requireStatus(t, r, 200)
	var response knowledgeUpdateResponse
	if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil || !response.Stale {
		t.Fatal("fixture must serve a stale snapshot while the scan gate is busy")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		p := s.published[0].Load()
		if p != nil && !knowledgeGraphScanning(p.view.graph) {
			if progressiveFileCount(p.view.graph) != 170 {
				t.Fatal("stale response continuation dropped files")
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("stale 200 response needed a browser retry")
}

type knowledgeBlockedWriter struct {
	header  http.Header
	writing chan struct{}
	resume  <-chan struct{}
	once    sync.Once
}

func (w *knowledgeBlockedWriter) Header() http.Header { return w.header }
func (w *knowledgeBlockedWriter) WriteHeader(int)     {}
func (w *knowledgeBlockedWriter) Write(b []byte) (int, error) {
	w.once.Do(func() { close(w.writing) })
	<-w.resume
	return len(b), nil
}

func TestKnowledgeBackgroundSlowResponseDoesNotHoldScanGate(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	resume := make(chan struct{})
	t.Cleanup(func() { close(resume) })
	w := &knowledgeBlockedWriter{header: http.Header{}, writing: make(chan struct{}), resume: resume}
	responseDone := make(chan struct{})
	go func() {
		a.knowledgeMapUpdates(w, httptest.NewRequest(http.MethodGet, "/api/knowledge-map/updates?background=1", nil))
		close(responseDone)
	}()
	select {
	case <-w.writing:
	case <-time.After(10 * time.Second):
		t.Fatal("first response did not reach the blocked reader")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		p := a.knowledgeUpdates.published[0].Load()
		if p != nil && !knowledgeGraphScanning(p.view.graph) {
			if progressiveFileCount(p.view.graph) != 170 {
				t.Fatal("slow response lost indexed files")
			}
			select {
			case <-responseDone:
				t.Fatal("response must remain blocked while indexing finishes")
			default:
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("client socket backpressure still held the scan gate")
}

func TestKnowledgeBackdropPublishedOnlyDetached(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	workspace, _ := a.knowledgeUpdatesWorkspace()
	endpoint := "/api/knowledge-map/updates?scope=ai&published=1&workspace=" + workspace
	s := &a.knowledgeUpdates
	s.once.Do(func() { s.gate = make(chan struct{}, 1) })
	s.gate <- struct{}{} // Prove neither the first read nor warm-up needs the scan gate.
	requireStatus(t, request(a, "GET", endpoint, nil), 503)
	if s.starting[0].Load() != nil {
		t.Fatal("passive read started a filesystem scan")
	}
	requireStatus(t, request(a, "GET", endpoint+"&warm=1", nil), http.StatusAccepted)
	first := s.starting[0].Load()
	requireStatus(t, request(a, "GET", endpoint+"&warm=1", nil), http.StatusAccepted)
	if first == nil || s.starting[0].Load() != first || s.starting[1].Load() != nil {
		t.Fatal("valid warm-up did not queue only the requested view")
	}
	// A new workspace epoch must be queued even when an old starter is
	// still waiting for the gate. Replaced jobs never scan the new epoch.
	a.mu.Lock()
	a.wsRevision++
	newEpoch := a.wsRevision
	a.mu.Unlock()
	requireStatus(t, request(a, "GET", endpoint+"&warm=1", nil), http.StatusAccepted)
	if replacement := s.starting[0].Load(); replacement == nil || replacement.epoch != newEpoch || replacement == first {
		t.Fatal("new workspace epoch did not supersede the outdated starter")
	}
	<-s.gate
	// No subsequent HTTP requests or browser behavior until the job has
	// finished its finite multi-batch scan and published every late link.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		p := s.published[0].Load()
		if p != nil && !knowledgeGraphScanning(p.view.graph) && s.active[0].Load() == nil {
			if files := progressiveFileCount(p.view.graph); files != 170 {
				t.Fatalf("detached background stopped early at %d files", files)
			}
			w := request(a, "GET", endpoint, nil)
			requireStatus(t, w, 200)
			var response knowledgeUpdateResponse
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Scope != "ai" || response.Scanning ||
				progressiveFileCount(knowledgeGraph{Nodes: response.Nodes}) != 170 {
				t.Fatalf("resumed background omitted the completed shared publication: %v", err)
			}
			if err := os.WriteFile(filepath.Join(a.workPath, "external-edit.md"), []byte("outside change"), 0600); err != nil {
				t.Fatal(err)
			}
			// The last successful snapshot stays stable after passive reads,
			// even when the underlying workspace no longer matches it.
			requireStatus(t, request(a, "GET", endpoint+"&warm=1", nil), 200)
			if s.starting[0].Load() != nil || s.active[0].Load() != nil || s.published[0].Load() != p {
				t.Fatal("settled publication restarted a scanner")
			}
			requireStatus(t, request(a, "GET", "/api/knowledge-map/updates?scope=ai&published=1&warm=1&workspace=other", nil), 409)
			t.Log("170 files indexed with no browser requests during the scan; one shared publication and no settled/foreign warm restart")
			// Age the already completed publication to exercise throttled
			// refresh without sleeping 30s. There is still no manual-map request.
			s.gate <- struct{}{}
			now := time.Now().Add(-knowledgeBackdropRefreshInterval - time.Second)
			old := *p
			old.view.checked, s.views[0].checked = now, now
			s.published[0].Store(&old)
			<-s.gate
			requireStatus(t, request(a, "GET", endpoint+"&refresh=1", nil), 200)
			endRefresh := time.Now().Add(15 * time.Second)
			for time.Now().Before(endRefresh) {
				fresh := s.published[0].Load()
				if fresh != nil && !knowledgeGraphScanning(fresh.view.graph) && s.active[0].Load() == nil &&
					fresh.view.revision != p.view.revision && progressiveFileCount(fresh.view.graph) == 171 {
					t.Log("new external file found by throttled shared refresh without a manual map")
					return
				}
				time.Sleep(40 * time.Millisecond)
			}
			t.Fatal("settled backdrop refresh did not publish the added file")
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("host scan did not finish after the only caller left")
}

// ── knowledge_cursor_process_test.go ──
type knowledgeCursorProcessInput struct {
	Work, Reference, Data, Source, Receipt string
	Files, Dirs                            int
}
type knowledgeCursorProcessReceipt struct {
	Before, After int
	Origin        string
}

// Invoked only by the real isolated SSH acceptance test as a fresh process.
// Paths and identifiers refer exclusively to that test's temporary data.
func TestSSHKnowledgeCursorRestartHelper(t *testing.T) {
	raw := os.Getenv("AIDE_TEST_CURSOR_PROCESS")
	if raw == "" {
		t.Skip("isolated subprocess helper")
	}
	var input knowledgeCursorProcessInput
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		t.Fatal(err)
	}
	a, err := New(input.Work, input.Reference, input.Data)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.mu.Lock()
	var area knowledgeArea
	for _, ar := range a.knowledgeAreasLocked(a.wsID(), a.workspace.Name(), a.reference.Name()) {
		if ar.source == input.Source {
			area = ar
		}
	}
	policy, err := a.loadKnowledgeIndexPolicy()
	a.mu.Unlock()
	if err != nil || area.source == "" {
		t.Fatalf("reloaded source/policy missing: %v", err)
	}
	d, err := a.knowledgeCursorCheckpoint(area, knowledgeIndexRevision(policy), false, input.Files, input.Dirs, nil)
	if err != nil || d == nil {
		t.Fatalf("fresh process checkpoint not restored: %v", err)
	}
	before := d.snapshot(area, policy, input.Files, input.Dirs)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	after := a.knowledgeRemoteCached(ctx, area, false, input.Files, input.Dirs)
	if after.state == "unavailable" || after.coverage == nil || after.coverage.Files <= before.coverage.Files {
		t.Fatalf("fresh process did not resume real SSH: state=%s before=%d", after.state, before.coverage.Files)
	}
	for _, n := range after.nodes {
		if n.Origin != area.origin {
			t.Fatal("old process origin survived restart")
		}
		if n.Kind == "file" {
			b, err := a.knowledgeAreaRead(ctx, area, n.Path, 1024)
			if err != nil || string(b) != "real remote progressive evidence" {
				t.Fatalf("live SSH read after restart failed: %v", err)
			}
			break
		}
	}
	receipt, err := json.Marshal(knowledgeCursorProcessReceipt{before.coverage.Files, after.coverage.Files, area.origin})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input.Receipt, receipt, 0600); err != nil {
		t.Fatal(err)
	}
}

// ── knowledge_cursor_store_test.go ──
func TestKnowledgeCursorRestart(t *testing.T) {
	ar := knowledgeArea{root: "workspace", scope: "test", kind: "ssh", origin: "old-process", name: "workspace"}
	p := defaultKnowledgeIndexPolicy()
	d := newKnowledgeRemoteDiscovery()
	list := func(string) ([]map[string]any, error) {
		return []map[string]any{{"name": "a.md", "size": int64(6)}, {"name": "b.md", "size": int64(6)}}, nil
	}
	read := func(string, int64) ([]byte, error) { return []byte("secret"), nil }
	if _, err := d.step(context.Background(), ar, p, false, 1, 1, list, read); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "cache", "cursor.json")
	key := knowledgeTimeKey("test-cursor")
	if err := saveKnowledgeCursor(file, "identity", d, key); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(file)
	if bytes.Contains(raw, []byte("secret")) || bytes.Contains(raw, []byte("a.md")) {
		t.Fatal("unencrypted checkpoint")
	}
	ar.origin = "new-process"
	restored, err := loadKnowledgeCursor(file, "identity", ar, key)
	if err != nil || restored == nil || restored.Queue[0].Offset != 1 || restored.Published["a.md"].Origin != ar.origin {
		t.Fatalf("resume failed: %v", err)
	}
	candidate := restored.clone()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := candidate.step(cancelled, ar, p, false, 1, 1, list, read); err == nil {
		t.Fatal("cancelled scan accepted")
	}
	preserved := restored.snapshot(ar, p, 1, 1)
	if preserved.coverage.Files != 1 || restored.Queue[0].Offset != 1 || preserved.coverage.TotalKnown {
		t.Fatal("restored observations lost after failed candidate")
	}
	found := false
	for _, n := range preserved.nodes {
		if n.Path == "a.md" && n.Text == "secret" && n.Origin == ar.origin {
			found = true
		}
	}
	if !found {
		t.Fatal("restored text/current origin missing")
	}
	r, err := restored.step(context.Background(), ar, p, false, 1, 1, list, read)
	if err != nil || !r.coverage.TotalKnown || r.coverage.Files != 2 {
		t.Fatalf("continuation: %+v %v", r.coverage, err)
	}
	if other, err := loadKnowledgeCursor(file, "changed-policy", ar, key); err != nil || other != nil {
		t.Fatal("changed identity reused")
	}
	if _, err := loadKnowledgeCursor(file, "identity", ar, knowledgeTimeKey("other")); err == nil {
		t.Fatal("wrong key accepted")
	}
	if err := os.WriteFile(file, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKnowledgeCursor(file, "identity", ar, key); err == nil {
		t.Fatal("corrupt cache accepted")
	}
}

func TestKnowledgeCursorInvalidPaths(t *testing.T) {
	ar := knowledgeArea{root: "workspace", scope: "test", kind: "ssh"}
	d := newKnowledgeRemoteDiscovery()
	d.Queue[0].Path = "../escape"
	if validateKnowledgeRemoteCursor(d, ar) == nil {
		t.Fatal("unsafe path accepted")
	}
	file := filepath.Join(t.TempDir(), "cursor.json")
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, file); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKnowledgeCursor(file, "id", ar, knowledgeTimeKey("k")); err == nil {
		t.Fatal("symlink read accepted")
	}
	if err := saveKnowledgeCursor(file, "id", newKnowledgeRemoteDiscovery(), knowledgeTimeKey("k")); err == nil {
		t.Fatal("symlink write accepted")
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Fatal("target changed")
	}
}

// ── knowledge_index_policy_test.go ──
func indexPolicyResponse(t *testing.T, a *App) map[string]any {
	t.Helper()
	r := request(a, "GET", "/api/knowledge-map/index-policy", nil)
	requireStatus(t, r, 200)
	var v map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func TestKnowledgeIndexPolicyPersistenceAndConflict(t *testing.T) {
	a := testApp(t)
	v := indexPolicyResponse(t, a)
	p := defaultKnowledgeIndexPolicy()
	p.FileBudget = 50
	p.LanguageService = "go-types"
	p.PriorityPaths["workspace"] = []string{"important"}
	body := map[string]any{"policy": p, "workspaceId": v["workspaceId"], "revision": v["revision"]}
	oldEpoch := a.wsRevision
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", body), 200)
	if a.wsRevision <= oldEpoch {
		t.Fatal("cache epoch unchanged")
	}
	saved := indexPolicyResponse(t, a)
	if saved["policy"].(map[string]any)["languageService"] != "go-types" {
		t.Fatal("service not persisted", saved)
	}
	if saved["revision"] == v["revision"] {
		t.Fatal("revision unchanged")
	}
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", body), 409)
	a.mu.Lock()
	originalPath := a.wsConfig.Workspace.Path
	a.wsConfig.Workspace.Path = originalPath + "/another"
	isolated, isolatedErr := a.loadKnowledgeIndexPolicy()
	a.wsConfig.Workspace.Path = originalPath
	a.mu.Unlock()
	if isolatedErr != nil || isolated.FileBudget != 800 {
		t.Fatal("workspace policy leaked", isolated, isolatedErr)
	}
	a.mu.Lock()
	loaded, err := a.loadKnowledgeIndexPolicy()
	a.mu.Unlock()
	if err != nil || loaded.FileBudget != 50 {
		t.Fatal(loaded, err)
	}
	body["revision"] = saved["revision"]
	body["workspaceId"] = "stale"
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", body), 409)
	for _, invalid := range []string{"../escape", ".hidden", "node_modules/pkg", "a/../b", "/absolute"} {
		p.PriorityPaths["workspace"] = []string{invalid}
		if p.validate() == nil {
			t.Fatal("accepted", invalid)
		}
	}
}
func TestKnowledgeIndexPriorityBudget(t *testing.T) {
	a := testApp(t)
	for i := 0; i < 60; i++ {
		p := filepath.Join(a.workPath, "ordinary", string(rune('a'+i))+".md")
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("ordinary"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(a.workPath, "zz-focus"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "zz-focus", "important.md"), []byte("priority"), 0600); err != nil {
		t.Fatal(err)
	}
	p := defaultKnowledgeIndexPolicy()
	p.FileBudget = 50
	p.PriorityPaths["workspace"] = []string{"zz-focus/important.md"}
	v := indexPolicyResponse(t, a)
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", map[string]any{"policy": p, "workspaceId": v["workspaceId"], "revision": v["revision"]}), 200)
	graph := a.knowledgeSnapshot(context.Background())
	found := false
	for _, node := range graph.Nodes {
		if node.Root == "workspace" && node.Path == "zz-focus/important.md" {
			found = true
		}
	}
	c := coverageSource(t, graph, "workspace").Coverage
	if !found || c.Files < 1 || c.Files > c.FileBudget || c.FileBudget > 50 || !c.Progressive || c.Pending == 0 {
		t.Fatal("priority file missing or budget wrong", found, c)
	}
}

func TestKnowledgeIndexScopePersistenceAndGraph(t *testing.T) {
	a := testApp(t)
	os.MkdirAll(filepath.Join(a.workPath, "docs", "deep"), 0700)
	os.WriteFile(filepath.Join(a.workPath, "docs", "deep", "included.md"), []byte("inside"), 0600)
	os.WriteFile(filepath.Join(a.workPath, "outside.md"), []byte("outside"), 0600)
	p := defaultKnowledgeIndexPolicy()
	p.ScopePaths = map[string][]string{"workspace": {"docs/deep"}}
	v := indexPolicyResponse(t, a)
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/index-policy", map[string]any{"policy": p, "workspaceId": v["workspaceId"], "revision": v["revision"]}), 200)
	a.mu.Lock()
	loaded, err := a.loadKnowledgeIndexPolicy()
	a.mu.Unlock()
	if err != nil || len(loaded.ScopePaths["workspace"]) != 1 {
		t.Fatal(loaded, err)
	}
	for _, cached := range []bool{false, true} {
		var g knowledgeGraph
		if cached {
			g = a.knowledgeSnapshotModeCached(context.Background(), false, newKnowledgeScanCache(nil))
		} else {
			g = a.knowledgeSnapshot(context.Background())
		}
		found := false
		for _, n := range g.Nodes {
			if n.Root != "workspace" {
				continue
			}
			if n.Path == "outside.md" {
				t.Fatal("scope leaked", cached)
			}
			if n.Path == "docs/deep/included.md" {
				found = true
			}
		}
		if !found {
			t.Fatal("scope missing", cached)
		}
		c := coverageSource(t, g, "workspace").Coverage
		if len(c.ScopePaths) != 1 || c.ScopePaths[0] != "docs/deep" {
			t.Fatal(c)
		}
	}
	p.PriorityPaths["workspace"] = []string{"outside.md"}
	if p.validate() == nil {
		t.Fatal("out of scope priority accepted")
	}
	p.PriorityPaths = map[string][]string{}
	for _, invalid := range []string{"../escape", ".secret", "node_modules/pkg", "/absolute", "docs/../src"} {
		p.ScopePaths["workspace"] = []string{invalid}
		if p.validate() == nil {
			t.Fatal("unsafe scope accepted", invalid)
		}
	}
}

func TestKnowledgeIndexLanguageServiceValidation(t *testing.T) {
	p := defaultKnowledgeIndexPolicy()
	p.LanguageService = "external-command"
	if p.validate() == nil {
		t.Fatal("unknown service accepted")
	}
	p.LanguageService = "go-types"
	if p.validate() != nil {
		t.Fatal("Go service rejected")
	}
}

// ── knowledge_local_failure_test.go ──
func TestKnowledgeCloudPlaceholderReadMessage(t *testing.T) {
	err := &os.PathError{Op: "read", Path: "/private-source/file.md", Err: syscall.EIO}
	message := localReadUnavailableMessage(err)
	if !strings.Contains(message, "I/O") || !strings.Contains(message, "云盘占位") || strings.Contains(message, err.Path) {
		t.Fatal("I/O diagnosis missing actionable hint or exposed absolute path", message)
	}
}

func TestKnowledgeLocalReadFailurePublishesPrefixAndOtherSources(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires normal runtime user permissions")
	}
	a := testApp(t)
	for name, body := range map[string]string{"a-readable.md": "readable evidence", "z-unreadable.md": "not readable"} {
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a.refPath, "reference.md"), []byte("independent evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(a.workPath, "z-unreadable.md")
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(blocked, 0600)
	g, err := a.knowledgeCurrentGraph(context.Background(), false)
	if err != nil {
		t.Fatal("one unreadable file blocked publication", err)
	}
	readable, reference, partial := false, false, false
	for _, n := range g.Nodes {
		if n.Root == "workspace" && n.Path == "a-readable.md" && n.Text == "readable evidence" {
			readable = true
		}
		if n.Root == "context" && n.Path == "reference.md" {
			reference = true
		}
		if n.Path == "z-unreadable.md" && n.Text != "" {
			t.Fatal("unreadable text exposed")
		}
	}
	for _, s := range g.Sources {
		if s.Region == "workspace" {
			partial = s.State == "partial" && strings.Contains(s.Message, "权限")
		}
	}
	if !readable || !reference || !partial || !g.Truncated {
		t.Fatalf("partial publication lost evidence/boundary: %v %v %v", readable, reference, partial)
	}
	if err := os.Chmod(blocked, 0600); err != nil {
		t.Fatal(err)
	}
	recovered, err := a.knowledgeCurrentGraph(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range recovered.Nodes {
		if n.Path == "z-unreadable.md" && n.Text == "not readable" {
			found = true
		}
	}
	if !found {
		t.Fatal("later permission repair did not recover source")
	}
}

func TestKnowledgeUnreadableBodyDoesNotHideLaterFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires normal runtime user permissions")
	}
	for _, code := range []bool{false, true} {
		t.Run(fmt.Sprint("code=", code), func(t *testing.T) {
			a := testApp(t)
			for name, body := range map[string]string{
				"a-broken.go":   "package fixture\nfunc ObsoleteEvidence() {}\n",
				"m-readable.go": "package fixture\nfunc StillReadable() {}\n",
				"z-tail.md":     "later readable evidence",
			} {
				if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.knowledgeCurrentGraph(context.Background(), code); err != nil {
				t.Fatal(err)
			}
			blocked := filepath.Join(a.workPath, "a-broken.go")
			if err := os.Chmod(blocked, 0); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(blocked, 0600)
			g, err := a.knowledgeCurrentGraph(context.Background(), code)
			if err != nil {
				t.Fatal(err)
			}
			unavailable, tail, readableCode, marked := false, false, false, false
			brokenID := ""
			for _, n := range g.Nodes {
				if n.Region != "workspace" {
					continue
				}
				if n.Path == "a-broken.go" && n.Kind == "file" {
					brokenID = n.ID
					unavailable = n.ReadState == "unavailable" && n.Text == "" && n.ContentHash == ""
				}
				tail = tail || n.Path == "z-tail.md" && n.Text == "later readable evidence"
				readableCode = readableCode || n.Path == "m-readable.go" && strings.Contains(n.Text, "StillReadable")
			}
			for _, n := range g.Nodes {
				if brokenID != "" && n.ParentFile == brokenID {
					t.Fatal("unreadable body retained obsolete symbol evidence", n)
				}
			}
			for _, s := range g.Sources {
				if s.Region == "workspace" && s.Coverage != nil {
					marked = s.State == "partial" && s.Coverage.ReadErrors == 1 && strings.Contains(strings.Join(s.Coverage.Reasons, ","), "file-read-error")
				}
			}
			if !unavailable || !tail || !readableCode || !marked || !g.Truncated {
				t.Fatalf("one body error blocked later files or hid coverage: unavailable=%v tail=%v code=%v marked=%v", unavailable, tail, readableCode, marked)
			}
			if err := os.Chmod(blocked, 0600); err != nil {
				t.Fatal(err)
			}
			recovered, err := a.knowledgeCurrentGraph(context.Background(), code)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, n := range recovered.Nodes {
				if n.Path == "a-broken.go" && n.Kind == "file" {
					found = n.ReadState == "" && strings.Contains(n.Text, "ObsoleteEvidence")
				}
			}
			if !found {
				t.Fatal("repaired body was not retried")
			}
		})
	}
}

func TestKnowledgeLocalUnavailableRootRetainsSameOriginObservation(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires normal runtime user permissions")
	}
	a := testApp(t)
	if err := os.WriteFile(filepath.Join(a.workPath, "before.md"), []byte("prior observation"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := a.knowledgeCurrentGraph(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	originalNodes := append([]knowledgeNode(nil), before.Nodes...)
	originalCoverage := map[string]knowledgeCoverage{}
	for _, s := range before.Sources {
		if s.Coverage != nil {
			v := *s.Coverage
			v.Reasons = append([]string(nil), v.Reasons...)
			originalCoverage[s.Region] = v
		}
	}
	if err := os.Chmod(a.workPath, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(a.workPath, 0700)
	after, err := a.knowledgeCurrentGraph(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	found, marked := false, false
	for _, n := range after.Nodes {
		if n.Root == "workspace" && n.Path == "before.md" && n.Text == "prior observation" {
			found = true
		}
	}
	for _, s := range after.Sources {
		if s.Region == "workspace" {
			marked = s.State == "partial" && strings.Contains(s.Message, "上次可用观察") && s.Coverage != nil && !s.Coverage.TotalKnown
		}
	}
	if !found || !marked {
		t.Fatal("prior evidence lost or presented as current complete", found, marked)
	}
	if !reflect.DeepEqual(before.Nodes, originalNodes) {
		t.Fatal("previous published node slice mutated")
	}
	for _, s := range before.Sources {
		if s.Coverage != nil {
			copy := *s.Coverage
			copy.Reasons = append([]string(nil), copy.Reasons...)
			if !reflect.DeepEqual(copy, originalCoverage[s.Region]) {
				t.Fatal("previous published coverage mutated")
			}
		}
	}
}

func TestKnowledgeLocalFallbackRejectsChangedSourceIdentity(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires normal runtime user permissions")
	}
	a := testApp(t)
	for _, dir := range []string{"old-source", "new-source"} {
		if err := os.MkdirAll(filepath.Join(a.workPath, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a.workPath, "old-source", "old.md"), []byte("old source only"), 0600); err != nil {
		t.Fatal(err)
	}
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, Source{ID: "moving", Name: "moving", Type: "local", Enabled: true, Config: SourceConfig{Path: "old-source"}})
	if _, err := a.knowledgeCurrentGraph(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	for i := range a.sourceRegistry.Sources {
		if a.sourceRegistry.Sources[i].ID == "moving" {
			a.sourceRegistry.Sources[i].Config.Path = "new-source"
		}
	}
	a.mu.Unlock()
	inaccessible := filepath.Join(a.workPath, "new-source")
	if err := os.Chmod(inaccessible, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(inaccessible, 0700)
	current, err := a.knowledgeCurrentGraph(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range current.Nodes {
		if n.Source == "moving" {
			t.Fatal("changed source inherited old observations")
		}
	}
}

func TestKnowledgeLocalFallbackDoesNotRestoreEvidenceForChangedText(t *testing.T) {
	ar := knowledgeArea{root: "source", source: "s", origin: "o"}
	old := knowledgeNode{ID: "a", Kind: "file", Region: ar.region(), Root: ar.root, Source: ar.source, Origin: ar.origin, Path: "a.md", Text: "before"}
	prior := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{old, {ID: "b", Kind: "file", Region: ar.region(), Root: ar.root, Source: ar.source, Origin: ar.origin, Path: "b.md", Text: "target"}}, Edges: []knowledgeEdge{{From: "a", To: "b", Kind: "mention", Evidence: "old text"}}}
	fresh := old
	fresh.Text = "after"
	g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{fresh}, Sources: []knowledgeSource{{Region: ar.region()}}}
	cache := newKnowledgeScanCache(nil)
	cache.priorGraph = &prior
	cache.localSourceFailure(&g, ar, "read failed", nil)
	if len(g.Nodes) != 2 || g.Nodes[0].Text != "after" {
		t.Fatal("prefix or prior node lost")
	}
	if len(g.Edges) != 0 {
		t.Fatal("fresh text inherited stale relation evidence")
	}
}

func TestKnowledgeClosedAppCannotPublishRetainedObservation(t *testing.T) {
	a := testApp(t)
	if err := os.WriteFile(filepath.Join(a.workPath, "note.md"), []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.knowledgeCurrentGraph(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	revision := a.knowledgeUpdates.views[0].revision
	a.Close()
	if _, err := a.knowledgeCurrentGraph(context.Background(), false); err == nil {
		t.Fatal("closed app published candidate")
	}
	if a.knowledgeUpdates.views[0].revision != revision {
		t.Fatal("shutdown replaced published revision")
	}
	if view, release, _, err := a.knowledgeAcquireUpdatesView(context.Background(), false); err == nil {
		if release != nil {
			release()
		}
		t.Fatal("closed app replayed cached view", view != nil)
	}
}

func TestKnowledgeLocalFallbackBoundsNodesEdgesAndRetryMaterial(t *testing.T) {
	ar := knowledgeArea{root: "source", source: "s", origin: "o", location: "/fixture"}
	prior := knowledgeGraph{Workspace: "w", Sources: []knowledgeSource{{Region: ar.region(), Coverage: &knowledgeCoverage{TotalKnown: true}}}}
	cache := newKnowledgeScanCache(nil)
	cache.previous = map[string]knowledgeFileMemo{}
	for i := 0; i < knowledgeLocalFallbackMaxNodes+10; i++ {
		name := fmt.Sprintf("f%05d", i)
		prior.Nodes = append(prior.Nodes, knowledgeNode{ID: name, Path: name + ".md", Text: "cached", Kind: "file", Region: ar.region(), Root: ar.root, Source: ar.source, Origin: ar.origin})
		cache.previous[ar.location+"\x00"+name+".md"] = knowledgeFileMemo{text: "cached"}
	}
	for i := 0; i < knowledgeLocalFallbackMaxEdges+10; i++ {
		prior.Edges = append(prior.Edges, knowledgeEdge{From: "f00000", To: fmt.Sprintf("f%05d", i+1), Kind: "mention"})
	}
	cache.previous[ar.location+"\x00deleted.md"] = knowledgeFileMemo{text: "obsolete"}
	cache.priorGraph = &prior
	g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "fresh", Kind: "file", Path: "fresh.md", Region: ar.region(), Root: ar.root, Source: ar.source, Origin: ar.origin, Text: "fresh"}}, Sources: []knowledgeSource{{Region: ar.region()}}}
	cache.localSourceFailure(&g, ar, "unavailable", nil)
	if len(g.Nodes) > knowledgeLocalFallbackMaxNodes || len(g.Edges) > knowledgeLocalFallbackMaxEdges || len(cache.files) > knowledgeLocalFallbackMaxNodes {
		t.Fatal("unbounded local fallback", len(g.Nodes), len(g.Edges), len(cache.files))
	}
	if g.Nodes[0].ID != "fresh" || !g.Truncated {
		t.Fatal("fresh prefix displaced or incomplete graph marked complete")
	}
	if _, exists := cache.files[ar.location+"\x00deleted.md"]; exists {
		t.Fatal("discarded observations retained retry material")
	}
	if len(prior.Nodes) != knowledgeLocalFallbackMaxNodes+10 || !prior.Sources[0].Coverage.TotalKnown {
		t.Fatal("prior view mutated")
	}
}

// ── knowledge_local_store_test.go ──
func seedKnowledgeLocalRestart(t *testing.T, a *App) {
	t.Helper()
	p := defaultKnowledgeIndexPolicy()
	p.FileBudget = 50
	a.mu.Lock()
	file := a.knowledgeIndexPolicyPath()
	a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(file, p); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 120; i++ {
		if err := os.WriteFile(filepath.Join(a.workPath, fmt.Sprintf("restart-%03d.txt", i)), []byte("local confidential observation"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
func localUpdateCount(t *testing.T, a *App) int {
	t.Helper()
	w := request(a, "GET", "/api/knowledge-map/updates", nil)
	requireStatus(t, w, 200)
	var response knowledgeUpdateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	for _, warning := range response.Warnings {
		if strings.Contains(warning, "检查点") {
			t.Fatal(warning)
		}
	}
	count := 0
	for _, n := range a.knowledgeUpdates.views[0].graph.Nodes {
		if n.Root == "workspace" && n.Kind == "file" && strings.HasPrefix(n.Path, "restart-") {
			count++
		}
	}
	return count
}
func TestKnowledgeLocalRestartAPI(t *testing.T) {
	a := testApp(t)
	seedKnowledgeLocalRestart(t, a)
	before := localUpdateCount(t, a)
	if before < 1 || before >= 120 {
		t.Fatalf("not a partial first batch: %d", before)
	}
	files, err := filepath.Glob(filepath.Join(a.dataPath, "cache", "knowledge-cursors", "local-*.json"))
	if err != nil || len(files) == 0 {
		t.Fatal("missing local checkpoint", err)
	}
	for _, file := range files {
		b, _ := os.ReadFile(file)
		if bytes.Contains(b, []byte("confidential")) || bytes.Contains(b, []byte("restart-")) {
			t.Fatal("plaintext checkpoint")
		}
	}
	restarted, err := New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	after := localUpdateCount(t, restarted)
	if after <= before || after > 120 {
		t.Fatalf("did not resume: %d -> %d", before, after)
	}
	oldOrigin := ""
	for _, n := range a.knowledgeUpdates.views[0].graph.Nodes {
		if n.Root == "workspace" {
			oldOrigin = n.Origin
			break
		}
	}
	for _, n := range restarted.knowledgeUpdates.views[0].graph.Nodes {
		if n.Root == "workspace" && n.Origin == oldOrigin {
			t.Fatal("old process origin reused")
		}
	}
	// A cancelled candidate cannot write the existing committed cursor.
	previous := restarted.knowledgeUpdates.views[0].cache
	saved := map[string][]byte{}
	for _, file := range files {
		saved[file], _ = os.ReadFile(file)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	candidate := newKnowledgeScanCache(previous)
	restarted.knowledgeSnapshotModeCached(ctx, false, candidate)
	if err := restarted.knowledgeLocalCommit(ctx, candidate, restarted.wsRevision); err == nil {
		t.Fatal("cancelled checkpoint committed")
	}
	for file, before := range saved {
		after, _ := os.ReadFile(file)
		if !bytes.Equal(before, after) {
			t.Fatal("cancelled checkpoint changed")
		}
	}
	// A larger budget must load the small-budget checkpoint in a fresh process,
	// preserve its queue, and continue into files that were not previously read.
	p := defaultKnowledgeIndexPolicy()
	p.FileBudget = 200
	policyFile := restarted.knowledgeIndexPolicyPath()
	if err := atomicJSON(policyFile, p); err != nil {
		t.Fatal(err)
	}
	expanded, err := New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer expanded.Close()
	expandedCount := localUpdateCount(t, expanded)
	if expandedCount <= after || expandedCount > 120 {
		t.Fatalf("budget increase did not resume the persisted catalogue: %d -> %d", after, expandedCount)
	}

	// Semantic policy changes such as narrowing the scope must still start a
	// fresh catalogue instead of reviving paths outside the new scope.
	p = defaultKnowledgeIndexPolicy()
	p.FileBudget = 50
	p.ScopePaths = map[string][]string{"workspace": {"restart-119.txt"}}
	if err := atomicJSON(policyFile, p); err != nil {
		t.Fatal(err)
	}
	expanded.knowledgeUpdates.views = [2]*knowledgeUpdateView{}
	if count := localUpdateCount(t, expanded); count != 1 {
		t.Fatalf("old policy leaked: %d", count)
	}
}

func TestKnowledgeLocalProcessHelper(t *testing.T) {
	raw := os.Getenv("AIDE_TEST_LOCAL_CURSOR_PROCESS")
	if raw == "" {
		t.Skip("isolated process helper")
	}
	var input knowledgeCursorProcessInput
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		t.Fatal(err)
	}
	a, err := New(input.Work, input.Reference, input.Data)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	count := localUpdateCount(t, a)
	if err := os.WriteFile(input.Receipt, []byte(fmt.Sprint(count)), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestKnowledgeLocalFreshProcess(t *testing.T) {
	a := testApp(t)
	seedKnowledgeLocalRestart(t, a)
	before := localUpdateCount(t, a)
	input := knowledgeCursorProcessInput{Work: a.workPath, Reference: a.refPath, Data: a.dataPath, Receipt: filepath.Join(t.TempDir(), "receipt")}
	raw, _ := json.Marshal(input)
	cmd := exec.Command(os.Args[0], "-test.run=^TestKnowledgeLocalProcessHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), "AIDE_TEST_LOCAL_CURSOR_PROCESS="+string(raw))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fresh process: %v %s", err, output)
	}
	b, err := os.ReadFile(input.Receipt)
	if err != nil {
		t.Fatal(err)
	}
	after := 0
	if _, err := fmt.Sscan(string(b), &after); err != nil || after <= before {
		t.Fatalf("fresh process not resumed: %d -> %s (%v)", before, b, err)
	}
}
func TestKnowledgeLocalInvalidCheckpoint(t *testing.T) {
	a := testApp(t)
	seedKnowledgeLocalRestart(t, a)
	localUpdateCount(t, a)
	checkpoint := a.knowledgeUpdates.views[0].cache.localCheckpoints[0]
	a.mu.Lock()
	identity := a.knowledgeCursorIdentityLocked(checkpoint.Area, checkpoint.Policy, false, checkpoint.Files, checkpoint.Dirs)
	a.mu.Unlock()
	d := localPayload(identity, checkpoint.View, a.knowledgeUpdates.views[0].cache.files, checkpoint.Area.location)
	key := knowledgeTimeKey("local-test")
	file := filepath.Join(t.TempDir(), "cursor.json")
	if err := saveKnowledgeLocalCursor(file, d, key); err != nil {
		t.Fatal(err)
	}
	if loaded, err := loadKnowledgeLocalCursor(file, "different identity", key); err != nil || loaded != nil {
		t.Fatal("wrong identity reused")
	}
	if _, err := loadKnowledgeLocalCursor(file, identity, knowledgeTimeKey("wrong")); err == nil {
		t.Fatal("wrong key accepted")
	}
	d.Queue = append(d.Queue, knowledgeLocalQueue{Path: "../escape"})
	d.Complete = false
	if validateKnowledgeLocalCursor(&d) == nil {
		t.Fatal("unsafe path accepted")
	}
	d.Queue = []knowledgeLocalQueue{{Path: ".", Started: true, Offset: 2, ReadOffset: 4, PendingNames: []string{"one"}}}
	if validateKnowledgeLocalCursor(&d) == nil {
		t.Fatal("inconsistent local read-ahead accepted")
	}
	d.Queue[0].ReadOffset = 3
	d.Queue[0].PendingNames[0] = "../escape"
	if validateKnowledgeLocalCursor(&d) == nil {
		t.Fatal("unsafe pending directory name accepted")
	}
	target := filepath.Join(t.TempDir(), "target")
	os.WriteFile(target, []byte("keep"), 0600)
	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(target, link)
	if _, err := loadKnowledgeLocalCursor(link, identity, key); err == nil {
		t.Fatal("symlink read accepted")
	}
	d.Queue = nil
	d.Complete = true
	if err := saveKnowledgeLocalCursor(link, d, key); err == nil {
		t.Fatal("symlink write accepted")
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Fatal("target changed")
	}
}

func TestKnowledgeLocalCursorCompressedLargeMaterialsAndLegacyRead(t *testing.T) {
	const count = 2200
	identity := "large-local-cursor"
	text := strings.Repeat("x", 8192)
	d := knowledgeLocalPayload{
		Version: 1, Identity: identity, Cycle: 1, Entries: map[string]knowledgeLocalInfo{},
		Published: map[string]knowledgeLocalInfo{}, Visited: map[string]bool{}, Reasons: map[string]bool{},
		Complete: true, MaxEntries: count + 1, Materials: map[string]knowledgeLocalMaterial{},
	}
	for i := 0; i < count; i++ {
		rel := fmt.Sprintf("docs/file-%04d.md", i)
		info := knowledgeLocalInfo{Rel: rel, Stamp: knowledgeLocalStamp{Size: int64(len(text)), Mode: 0600}}
		d.Entries[rel] = info
		d.Published[rel] = info
		d.Materials[rel] = knowledgeLocalMaterial{Stamp: info.Stamp, Text: text}
	}
	key := knowledgeTimeKey("local-test-large")
	file := filepath.Join(t.TempDir(), "compressed.json")
	if err := saveKnowledgeLocalCursor(file, d, key); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var env knowledgeVectorEnvelope
	if err := json.Unmarshal(encoded, &env); err != nil || env.Version != 2 {
		t.Fatalf("expected compressed local cursor envelope v2: version=%d err=%v", env.Version, err)
	}
	if len(encoded) >= 16<<20 {
		t.Fatalf("compressed local cursor unexpectedly exceeds legacy 16 MiB budget: %d", len(encoded))
	}
	loaded, err := loadKnowledgeLocalCursor(file, identity, key)
	if err != nil || len(loaded.Materials) != count || loaded.Materials["docs/file-0000.md"].Text != text {
		t.Fatalf("compressed local checkpoint did not round trip: loaded=%v err=%v", loaded != nil, err)
	}

	// Existing encrypted v1 checkpoints remain readable after the format change.
	legacyD := knowledgeLocalPayload{
		Version: 1, Identity: identity, Cycle: 1, Entries: map[string]knowledgeLocalInfo{},
		Published: map[string]knowledgeLocalInfo{}, Visited: map[string]bool{}, Reasons: map[string]bool{},
		Complete: true, MaxEntries: 2, Materials: map[string]knowledgeLocalMaterial{},
	}
	legacyInfo := knowledgeLocalInfo{Rel: "legacy.md", Stamp: knowledgeLocalStamp{Size: 6, Mode: 0600}}
	legacyD.Entries[legacyInfo.Rel] = legacyInfo
	legacyD.Published[legacyInfo.Rel] = legacyInfo
	legacyD.Materials[legacyInfo.Rel] = knowledgeLocalMaterial{Stamp: legacyInfo.Stamp, Text: "legacy"}
	legacyPlain, err := json.Marshal(legacyD)
	if err != nil {
		t.Fatal(err)
	}
	legacyCipher, nonce, err := sealWithKey(key, legacyPlain)
	zeroBytes(legacyPlain)
	if err != nil {
		t.Fatal(err)
	}
	legacyFile := filepath.Join(t.TempDir(), "legacy.json")
	if err := atomicJSON(legacyFile, knowledgeVectorEnvelope{1, legacyCipher, nonce}); err != nil {
		t.Fatal(err)
	}
	zeroBytes(legacyCipher)
	legacy, err := loadKnowledgeLocalCursor(legacyFile, identity, key)
	if err != nil || len(legacy.Materials) != 1 {
		t.Fatalf("legacy local checkpoint is not readable: loaded=%v err=%v", legacy != nil, err)
	}
}

func TestKnowledgeLocalRestartAcrossCycles(t *testing.T) {
	a := testApp(t)
	seedKnowledgeLocalRestart(t, a)
	count := 0
	materialComplete := false
	for i := 0; i < 40; i++ {
		if a.knowledgeUpdates.views[0] != nil {
			a.knowledgeUpdates.views[0].checked = a.knowledgeUpdates.views[0].checked.Add(-knowledgeUpdateInterval)
		}
		count = localUpdateCount(t, a)
		for _, s := range a.knowledgeUpdates.views[0].graph.Sources {
			if s.Region == "workspace" && s.Coverage != nil {
				materialComplete = s.Coverage.Pending == 0 && s.Coverage.MaterialPending == 0 && s.Coverage.ReadPending == 0
			}
		}
		if count >= 120 && materialComplete {
			break
		}
	}
	if count != 120 || !materialComplete {
		t.Fatalf("incomplete catalogue/material validation: count=%d complete=%v", count, materialComplete)
	}
	a.knowledgeUpdates.views[0].checked = a.knowledgeUpdates.views[0].checked.Add(-knowledgeUpdateInterval)
	if count := localUpdateCount(t, a); count != 120 {
		t.Fatalf("lost nodes in next cycle: %d", count)
	}
	restarted, err := New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if count := localUpdateCount(t, restarted); count != 120 {
		t.Fatalf("older regions lost at restart: %d", count)
	}
	for _, n := range restarted.knowledgeUpdates.views[0].graph.Nodes {
		if n.Root == "workspace" && n.Kind == "file" && strings.HasPrefix(n.Path, "restart-") && n.Text != "local confidential observation" {
			t.Fatal("material not retained", n.Path)
		}
	}
	if err := os.Remove(filepath.Join(a.workPath, "restart-119.txt")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		restarted.knowledgeUpdates.views[0].checked = restarted.knowledgeUpdates.views[0].checked.Add(-knowledgeUpdateInterval)
		localUpdateCount(t, restarted)
	}
	for _, n := range restarted.knowledgeUpdates.views[0].graph.Nodes {
		if n.Path == "restart-119.txt" {
			t.Fatal("deleted node retained after resumed cycle")
		}
	}
}

// ── knowledge_material_queue_test.go ──
func TestKnowledgeMaterialTimeSliceLeavesExplicitPending(t *testing.T) {
	a := testApp(t)
	fixture := t.TempDir()
	root, openErr := os.OpenRoot(fixture)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer root.Close()
	for i := 0; i < 10; i++ {
		if err := os.WriteFile(filepath.Join(fixture, fmt.Sprintf("file-%02d.md", i)), []byte("body"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ar := knowledgeArea{root: "workspace", kind: "local", location: fixture, scope: a.wsID(), origin: "fixture", enabled: true}
	cache := newKnowledgeScanCache(nil)
	reads := 0
	cache.readText = func(root *os.Root, p string) (string, error) {
		reads++
		time.Sleep(100 * time.Millisecond)
		return knowledgeReadText(root, p)
	}
	run := func(c *knowledgeScanCache) knowledgeGraph {
		g := knowledgeGraph{Workspace: a.wsID(), Sources: []knowledgeSource{{Region: "workspace"}}}
		var code []knowledgeCodeFile
		size, skipped := 0, 0
		a.knowledgeProgressiveArea(context.Background(), &g, c, root, ar, ar.scope, "", defaultKnowledgeIndexPolicy(), 10, 3, false, &code, &size, &skipped)
		if c.err != nil {
			t.Fatal(c.err)
		}
		return g
	}
	g := run(cache)
	if reads < 1 || reads > 5 {
		t.Fatal("material phase ignored time slice between reads", reads)
	}
	if g.Sources[0].Coverage.MaterialPending < 5 || g.Sources[0].Coverage.ReadPending < 5 || !knowledgeGraphScanning(g) {
		t.Fatal("deferred work not reported/scanned", g.Sources[0].Coverage)
	}
	payload := localPayload("resume", cache.discovery[knowledgeDiscoveryKey(ar)], cache.files, ar.location)
	file := filepath.Join(t.TempDir(), "cursor.json")
	key := knowledgeTimeKey("material-resume")
	if err := saveKnowledgeLocalCursor(file, payload, key); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadKnowledgeLocalCursor(file, "resume", key)
	if err != nil {
		t.Fatal(err)
	}
	v, materials := loaded.restore(ar.location)
	next := newKnowledgeScanCache(nil)
	next.discovery[knowledgeDiscoveryKey(ar)] = v
	next.previous = materials
	nextReads := 0
	next.readText = func(root *os.Root, p string) (string, error) { nextReads++; return knowledgeReadText(root, p) }
	finished := run(next)
	if nextReads != 10-reads || finished.Sources[0].Coverage.MaterialPending != 0 || finished.Sources[0].Coverage.ReadPending != 0 {
		t.Fatal("restart did not resume deferred bodies", reads, nextReads, finished.Sources[0].Coverage)
	}
}

func TestKnowledgeMaterialBatchBoundsAndFairness(t *testing.T) {
	a := testApp(t)
	fixture := t.TempDir()
	root, openErr := os.OpenRoot(fixture)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer root.Close()
	for i := 0; i < 61; i++ {
		if err := os.WriteFile(filepath.Join(fixture, fmt.Sprintf("file-%03d.md", i)), []byte("body"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ar := knowledgeArea{root: "workspace", kind: "local", name: "fixture", location: fixture, scope: a.wsID(), origin: "fixture", enabled: true}
	var previous *knowledgeScanCache
	seen := map[string]bool{}
	complete := false
	for batch := 0; batch < 50; batch++ {
		cache := newKnowledgeScanCache(previous)
		reads := 0
		cache.readText = func(r *os.Root, p string) (string, error) {
			reads++
			seen[p] = true
			if p != "file-060.md" {
				return "", syscall.EIO
			}
			return knowledgeReadText(r, p)
		}
		g := knowledgeGraph{Workspace: a.wsID(), Sources: []knowledgeSource{{Region: "workspace"}}}
		var code []knowledgeCodeFile
		size, skipped := 0, 0
		a.knowledgeProgressiveArea(context.Background(), &g, cache, root, ar, ar.scope, "", defaultKnowledgeIndexPolicy(), 7, 3, false, &code, &size, &skipped)
		if cache.err != nil {
			t.Fatal(cache.err)
		}
		if reads > 7 {
			t.Fatalf("batch%d reopened growing prefix: reads=%d budget=7", batch, reads)
		}
		if len(seen) == 61 {
			for _, s := range g.Sources {
				if s.Coverage != nil && s.Coverage.Pending == 0 && s.Coverage.MaterialPending == 0 {
					complete = true
				}
			}
		}
		if complete {
			break
		}
		previous = cache
	}
	if len(seen) != 61 || !complete {
		t.Fatalf("material queue starved tail or never completed: seen=%d complete=%v", len(seen), complete)
	}
}

func TestKnowledgeMaterialQueueCheckpointAndClone(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"a.md", "b.md", "c.md"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte("body"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	v := &knowledgeDiscoveryView{Cursor: newKnowledgeDiscovery(100), Cycle: 1, Published: map[string]knowledgeDiscoveryEntry{}}
	for _, p := range []string{"a.md", "b.md", "c.md"} {
		info, e := root.Lstat(p)
		if e != nil {
			t.Fatal(e)
		}
		v.Published[p] = knowledgeDiscoveryEntry{p, info}
		v.Cursor.Entries[p] = v.Published[p]
	}
	v.prepareMaterial()
	v.Material.FileAfter = "a.md"
	v.Material.Validated["a.md"] = knowledgeStamp(v.Published["a.md"].Info)
	v.Material.Unavailable["a.md"] = knowledgeMaterialGap{knowledgeStamp(v.Published["a.md"].Info), "io"}
	clone := v.clone()
	clone.Material.FileAfter = "b.md"
	delete(clone.Material.Validated, "a.md")
	delete(clone.Material.Unavailable, "a.md")
	if v.Material.FileAfter != "a.md" || len(v.Material.Validated) != 1 || len(v.Material.Unavailable) != 1 {
		t.Fatal("clone mutated published queue")
	}
	payload := localPayload("identity", v, map[string]knowledgeFileMemo{}, dir)
	if err := validateKnowledgeLocalCursor(&payload); err != nil {
		t.Fatal(err)
	}
	key := knowledgeTimeKey("material-queue")
	file := filepath.Join(t.TempDir(), "cursor.json")
	if err := saveKnowledgeLocalCursor(file, payload, key); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadKnowledgeLocalCursor(file, "identity", key)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := loaded.restore(dir)
	if restored.Material.FileAfter != "a.md" || restored.materialPending() != 2 || restored.Material.Unavailable["a.md"].Kind != "io" {
		t.Fatal("checkpoint lost pending/gap observations", restored.Material)
	}
	if got := materialQueue([]string{"a.md", "b.md", "c.md"}, restored.Material.FileAfter, 1); len(got) != 1 || got[0] != "b.md" {
		t.Fatal("restart repeated prefix", got)
	}
	bad := *loaded
	bad.MaterialState.FileAfter = "../escape"
	if validateKnowledgeLocalCursor(&bad) == nil {
		t.Fatal("unsafe queue anchor accepted")
	}
}

func TestKnowledgeMaterialCycleWaitsForValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("body"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := root.Lstat("body.md")
	if err != nil {
		t.Fatal(err)
	}
	ar := knowledgeArea{root: "workspace", location: dir, origin: "fixture"}
	cache := newKnowledgeScanCache(nil)
	v := &knowledgeDiscoveryView{Cursor: newKnowledgeDiscovery(100), Cycle: 1, Published: map[string]knowledgeDiscoveryEntry{"body.md": {"body.md", info}}}
	v.Cursor.Complete = true
	v.Cursor.Queue = nil
	v.Cursor.Entries["body.md"] = v.Published["body.md"]
	cache.discovery[knowledgeDiscoveryKey(ar)] = v
	if _, _, err := cache.discover(context.Background(), root, ar, defaultKnowledgeIndexPolicy(), 1, 1); err != nil {
		t.Fatal(err)
	}
	if v.Cycle != 1 || v.materialPending() != 1 {
		t.Fatal("discovery restarted before pending material was validated")
	}
	v.Material.Validated["body.md"] = knowledgeStamp(info)
	if _, _, err := cache.discover(context.Background(), root, ar, defaultKnowledgeIndexPolicy(), 1, 1); err != nil {
		t.Fatal(err)
	}
	if v.Cycle != 2 {
		t.Fatal("completed material did not release next discovery cycle")
	}
}

// ── knowledge_material_reuse_test.go ──
func TestKnowledgeBatchMaterialAliasesReadEachBodyOnce(t *testing.T) {
	a := testApp(t)
	for _, name := range []string{"good.md", "unavailable.md"} {
		if err := os.WriteFile(filepath.Join(a.refPath, name), []byte("readable reference"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a.mu.Lock()
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, Source{ID: "body-alias", Name: "body-alias", Type: "local", Enabled: true})
	a.mu.Unlock()
	reads := map[string]int{}
	cache := newKnowledgeScanCache(nil)
	cache.readText = func(root *os.Root, p string) (string, error) {
		reads[p]++
		if p == "unavailable.md" {
			return "", &os.PathError{Op: "read", Path: p, Err: syscall.EIO}
		}
		return knowledgeReadText(root, p)
	}
	g := a.knowledgeSnapshotModeCached(context.Background(), false, cache)
	if cache.err != nil {
		t.Fatal(cache.err)
	}
	if reads["good.md"] != 1 || reads["unavailable.md"] != 1 {
		t.Fatal("aliases repeated current-batch body I/O", reads)
	}
	good, bad := map[string]knowledgeNode{}, map[string]knowledgeNode{}
	for _, n := range g.Nodes {
		if n.Path == "good.md" {
			good[n.Region] = n
		}
		if n.Path == "unavailable.md" {
			bad[n.Region] = n
		}
	}
	for _, region := range []string{"context", "source:body-alias"} {
		if good[region].Text != "readable reference" || bad[region].ReadState != "unavailable" || bad[region].Text != "" {
			t.Fatal("alias lost its own observation or body gap", region, good[region], bad[region])
		}
	}
	if good["context"].ID == good["source:body-alias"].ID || good["context"].Origin == good["source:body-alias"].Origin {
		t.Fatal("body reuse merged source identities")
	}
	// An I/O failure may heal without metadata changing (for example a cloud
	// placeholder becoming available). Do not inherit failures into the next batch.
	next := newKnowledgeScanCache(cache)
	if _, ok := next.previous[a.refPath+"\x00unavailable.md"]; ok {
		t.Fatal("failed body became a successful durable material")
	}
	nextReads := map[string]int{}
	next.readText = func(root *os.Root, p string) (string, error) {
		nextReads[p]++
		return knowledgeReadText(root, p)
	}
	recovered := a.knowledgeSnapshotModeCached(context.Background(), false, next)
	if next.err != nil || nextReads["unavailable.md"] != 1 || nextReads["good.md"] != 0 {
		t.Fatal("next-batch repair or successful memo reuse failed", next.err, nextReads)
	}
	repaired := map[string]bool{}
	for _, n := range recovered.Nodes {
		if n.Path == "unavailable.md" {
			if n.ReadState != "" || n.Text != "readable reference" {
				t.Fatal("same-metadata body repair remained unavailable", n)
			}
			repaired[n.Region] = true
		}
	}
	if !repaired["context"] || !repaired["source:body-alias"] {
		t.Fatal("repaired body missing from an alias", repaired)
	}
}

func TestKnowledgeBatchMaterialRevalidatesStampAndLocation(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.md")
	if err := os.WriteFile(file, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	cache := newKnowledgeScanCache(nil)
	reads := 0
	cache.readText = func(r *os.Root, p string) (string, error) { reads++; return knowledgeReadText(r, p) }
	info, _ := root.Lstat("file.md")
	if _, _, err := cache.material(root, dir, "file.md", info, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("changed body"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cache.material(root, dir, "file.md", info, false); err == nil {
		t.Fatal("stale caller metadata accepted a current-batch memo")
	}
	cache.err = nil
	info, _ = root.Lstat("file.md")
	text, _, err := cache.material(root, dir, "file.md", info, false)
	if err != nil || text != "changed body" || reads != 2 {
		t.Fatal("changed stamp reused old body", text, err, reads)
	}
	if _, _, err := cache.material(root, "different-location", "file.md", info, false); err != nil || reads != 3 {
		t.Fatal("distinct resolved location shared a body key", err, reads)
	}
}

func TestKnowledgeBatchMaterialCodeUpgradeKeepsVerifiedText(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file.go"), []byte("package fixture\nfunc Example() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, _ := root.Lstat("file.go")
	cache, reads := newKnowledgeScanCache(nil), 0
	cache.readText = func(r *os.Root, p string) (string, error) { reads++; return knowledgeReadText(r, p) }
	for _, want := range []bool{false, true, false, true} {
		text, code, err := cache.material(root, dir, "file.go", info, want)
		if err != nil || !strings.Contains(text, "Example") || want != strings.Contains(code, "Example") {
			t.Fatal("code upgrade/downgrade corrupted requested material", want, text, code, err)
		}
	}
	if reads != 1 {
		t.Fatal("code upgrade re-read verified text", reads)
	}
	// A code-only failure must not deny an alias that only requires text.
	cache.failedMaterial = map[string]knowledgeMaterialFailure{dir + "\x00file.go": {stamp: knowledgeStamp(info), err: syscall.EIO, codeOnly: true}}
	if _, _, err := cache.material(root, dir, "file.go", info, true); !errors.Is(err, syscall.EIO) {
		t.Fatal("code failure not retained for another code request", err)
	}
	if text, code, err := cache.material(root, dir, "file.go", info, false); err != nil || text == "" || code != "" {
		t.Fatal("code-only error poisoned plain text alias", text, code, err)
	}
}

// ── knowledge_path_fingerprint_test.go ──
func TestKnowledgePathIndexedTextFingerprint(t *testing.T) {
	for _, extra := range []int64{0, 20000} {
		t.Run(fmt.Sprintf("unobserved_tail_%d", extra), func(t *testing.T) {
			body := "\u03b1 title\r\nreference.go\r\n"
			source := referenceNode("F1", "report.md", body)
			source.Size = int64(len(body)) + extra
			target := referenceNode("F2", "reference.go", "package reference\n")
			target.Size = int64(len(target.Text))
			graph := knowledgeGraph{Workspace: "W", Nodes: []knowledgeNode{source, target}, Edges: []knowledgeEdge{{From: "F1", To: "F2", Kind: "mention", Line: 2, Column: 1}}}
			result, err := findKnowledgePath(context.Background(), graph, knowledgePathRequest{From: "F1", To: "F2", Revision: "R"})
			if err != nil || !result.Found {
				t.Fatalf("path missing: %+v %v", result, err)
			}
			raw, err := json.Marshal(result.Nodes[0])
			if err != nil {
				t.Fatal(err)
			}
			var node map[string]any
			if err := json.Unmarshal(raw, &node); err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256([]byte(body))
			if node["indexedTextHash"] != fmt.Sprintf("%x", hash) || node["indexedTextBytes"] != float64(len(body)) {
				t.Fatalf("path source position is not bound to exact observed UTF-8/CRLF bytes: hash=%v bytes=%v", node["indexedTextHash"], node["indexedTextBytes"])
			}
			if extra > 0 && node["contentHash"] != nil {
				t.Fatal("indexed prefix falsely labeled as full-file hash")
			}
		})
	}
	source := referenceNode("F1", "source.go", "snippet")
	source.ContentHash = strings.Repeat("a", 64)
	graph := knowledgeGraph{Nodes: []knowledgeNode{source}, Edges: []knowledgeEdge{}}
	result, err := findKnowledgePath(context.Background(), graph, knowledgePathRequest{From: "F1", To: "F1"})
	if err != nil || result.Nodes[0].ContentHash != source.ContentHash {
		t.Fatal("existing full-file identity lost")
	}
}

// ── knowledge_paths_test.go ──
func TestKnowledgePathAPIRevisionIsolation(t *testing.T) {
	a := testApp(t)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	s := &a.knowledgeUpdates
	s.once.Do(func() { s.gate = make(chan struct{}, 1) })
	s.workspace, s.epoch = workspace, epoch
	s.views[0] = &knowledgeUpdateView{revision: "r", graph: knowledgeGraph{Workspace: workspace, Nodes: []knowledgeNode{{ID: "a"}, {ID: "b"}}, Edges: []knowledgeEdge{{From: "a", To: "b", Kind: "mention"}}}}
	q := knowledgePathRequest{Workspace: workspace, Revision: "r", From: "a", To: "b"}
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 200)
	q.Revision = "stale"
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	q.Revision = "r"
	q.Code = true
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	q.Code = false
	q.Workspace = "other"
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	q.Workspace = workspace
	s.epoch++
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	s.epoch = epoch
	s.views[0].failed = true
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 409)
	s.views[0].failed = false
	a.mu.Lock()
	a.settings.UserPasswordHash = "configured"
	a.mu.Unlock()
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", "/api/knowledge-map/paths", q), 423)
	a.mu.Lock()
	a.settings.UserPasswordHash = ""
	a.mu.Unlock()
	body, _ := json.Marshal(q)
	w := httptest.NewRecorder()
	a.knowledgePaths(w, httptest.NewRequest("POST", "/api/knowledge-map/paths", strings.NewReader(string(body)+"{}")))
	requireStatus(t, w, 400)
}

func TestKnowledgePathEvidence(t *testing.T) {
	g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "folder"}}, Edges: []knowledgeEdge{
		{From: "folder", To: "a", Kind: "contains"}, {From: "folder", To: "c", Kind: "contains"},
		{From: "a", To: "b", Kind: "call_typed", Line: 7, Column: 4, Evidence: "go/types", Confidence: "type_binding"},
		{From: "b", To: "c", Kind: "call_candidate", Evidence: "AST name", Confidence: "name_candidate"},
		{From: "c", To: "a", Kind: "mention"}, {From: "a", To: "missing", Kind: "mention"},
	}}
	q := knowledgePathRequest{From: "a", To: "c", Revision: "r"}
	r, err := findKnowledgePath(context.Background(), g, q)
	if err != nil || !r.Found || len(r.Steps) != 2 || r.Steps[0].Edge.Line != 7 || r.Steps[1].Edge.Confidence != "name_candidate" {
		t.Fatalf("%+v %v", r, err)
	}
	q.Undirected = true
	r, err = findKnowledgePath(context.Background(), g, q)
	if err != nil || len(r.Steps) != 1 || !r.Steps[0].Reversed || r.Steps[0].Edge.From != "c" {
		t.Fatalf("%+v %v", r, err)
	}
	q.From = "folder"
	r, err = findKnowledgePath(context.Background(), g, q)
	if err != nil || r.Found {
		t.Fatalf("containment became evidence: %+v %v", r, err)
	}
	q.IncludeStructure = true
	r, err = findKnowledgePath(context.Background(), g, q)
	if err != nil || !r.Found || len(r.Steps) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	q.To = "missing"
	if _, err = findKnowledgePath(context.Background(), g, q); err == nil {
		t.Fatal("unknown node accepted")
	}
}

func TestKnowledgePathLimitsAndCancellation(t *testing.T) {
	g := knowledgeGraph{Nodes: []knowledgeNode{{ID: "a"}, {ID: "b"}}, Edges: []knowledgeEdge{{From: "a", To: "b", Kind: "mention"}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := findKnowledgePath(ctx, g, knowledgePathRequest{From: "a", To: "b"}); err == nil {
		t.Fatal("cancel ignored")
	}
	g.Truncated = true
	g.Warnings = []string{"partial index"}
	r, err := findKnowledgePath(context.Background(), g, knowledgePathRequest{From: "a", To: "a"})
	if err != nil || !r.Found || len(r.Nodes) != 1 || len(r.Steps) != 0 || !r.Truncated || len(r.Warnings) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	chain := knowledgeGraph{}
	for i := 0; i < 131; i++ {
		id := fmt.Sprint(i)
		chain.Nodes = append(chain.Nodes, knowledgeNode{ID: id})
		if i > 0 {
			chain.Edges = append(chain.Edges, knowledgeEdge{From: fmt.Sprint(i - 1), To: id, Kind: "mention"})
		}
	}
	r, err = findKnowledgePath(context.Background(), chain, knowledgePathRequest{From: "0", To: "130"})
	if err != nil || !r.Found || r.Limited || len(r.Steps) != 130 || len(r.Nodes) != 131 {
		t.Fatalf("long trail: %+v %v", r, err)
	}
	q := knowledgePathRequest{From: "0", To: "130", Limit: 64}
	for _, want := range []int{64, 64, 2} {
		page, err := findKnowledgePath(context.Background(), chain, q)
		if err != nil || !page.Found || page.Page == nil || page.Page.Total != 130 || len(page.Steps) != want || page.Nodes[0].ID != fmt.Sprint(q.Offset) {
			t.Fatalf("bad page at %d: %+v %v", q.Offset, page, err)
		}
		if q.Offset+want < 130 {
			if page.Page.NextOffset == nil || *page.Page.NextOffset != q.Offset+want {
				t.Fatalf("invalid continuation at %d: %+v", q.Offset, page.Page)
			}
			q.Offset = *page.Page.NextOffset
		} else if page.Page.NextOffset != nil {
			t.Fatal("unexpected continuation")
		}
	}

}

// ── knowledge_startup_recovery_test.go ──
func recoveredKnowledgeApp(t *testing.T) (*App, string, []byte) {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := defaultWorkspaceConfig()
	cfg.Workspace.Path = "missing"
	cfg.Docs.Path = "missing/docs"
	if err := atomicJSON(filepath.Join(work, wsConfigFile), cfg); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(work, wsConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(work, filepath.Join(base, "reference"), filepath.Join(base, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err := os.WriteFile(filepath.Join(work, "readme.md"), []byte("available workspace"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "missing-other"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "missing-other", "guide.md"), []byte("independent source"), 0600); err != nil {
		t.Fatal(err)
	}
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, Source{ID: "independent", Name: "independent", Type: "local", Enabled: true, Config: SourceConfig{Path: "missing-other"}})
	return a, work, before
}

func TestKnowledgeStartupUnavailableSourceDoesNotRetarget(t *testing.T) {
	a, work, before := recoveredKnowledgeApp(t)
	// Even if a descendant becomes readable, repair must be explicit. A failed
	// workspace must not silently mix its descendants into the temporary workspace.
	if err := os.MkdirAll(filepath.Join(work, "missing", "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "missing", "docs", "old.md"), []byte("old workspace"), 0600); err != nil {
		t.Fatal(err)
	}
	docs, ok := a.findSource(systemDocsSource)
	if !ok {
		t.Fatal("system docs missing")
	}
	if docs.Config.Path != "missing/docs" || !docs.Enabled {
		t.Fatal("saved source binding changed")
	}
	if root, err := a.localSourceRoot(docs); err == nil {
		root.Close()
		t.Fatal("unavailable source was opened instead of requiring repair")
	}
	g, err := a.knowledgeCurrentGraph(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	workspaceSeen, independentSeen, unavailableSeen := false, false, false
	for _, n := range g.Nodes {
		if n.Root == "workspace" && n.Path == "readme.md" {
			workspaceSeen = true
		}
		if n.Source == "independent" {
			independentSeen = true
		}
		if n.Source == systemDocsSource {
			t.Fatal("unavailable source acquired nodes")
		}
	}
	for _, src := range g.Sources {
		if src.ID == systemDocsSource {
			unavailableSeen = src.State == "unavailable" && strings.Contains(src.Message, "修复工作空间")
		}
	}
	if !workspaceSeen || !independentSeen || !unavailableSeen {
		t.Fatalf("availability boundaries lost: workspace=%v independent=%v unavailable=%v", workspaceSeen, independentSeen, unavailableSeen)
	}
	after, _ := os.ReadFile(filepath.Join(work, wsConfigFile))
	if !bytes.Equal(before, after) {
		t.Fatal("startup scan rewrote saved workspace config")
	}
	sibling, _ := a.findSource("independent")
	root, err := a.localSourceRoot(sibling)
	if err != nil {
		t.Fatal("path prefix sibling incorrectly blocked", err)
	}
	root.Close()
	requireStatus(t, request(a, "PUT", "/api/workspace-config", map[string]any{"workspace": map[string]any{"mode": "local", "path": ""}, "docs": map[string]any{"path": "missing-other", "location": "local"}}), 200)
	if a.wsStartupUnavailableRoot.Load() != nil {
		t.Fatal("explicit repair did not clear source recovery boundary")
	}
	docs, _ = a.findSource(systemDocsSource)
	root, err = a.localSourceRoot(docs)
	if err != nil {
		t.Fatal("repaired source remains blocked", err)
	}
	defer root.Close()
	body, err := root.ReadFile("guide.md")
	if err != nil || string(body) != "independent source" {
		t.Fatal("repaired source not readable", err)
	}
}
