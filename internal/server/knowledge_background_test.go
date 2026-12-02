package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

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
			requireStatus(t, r, 503)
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
