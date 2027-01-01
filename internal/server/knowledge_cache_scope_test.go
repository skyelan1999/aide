package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func readKnowledgeCacheScope(t *testing.T, a *App, path string) knowledgeUpdateResponse {
	t.Helper()
	r := request(a, "GET", "/api/knowledge-map/"+path, nil)
	requireStatus(t, r, 200)
	var out knowledgeUpdateResponse
	if strings.HasPrefix(path, "identity") {
		var id struct {
			CacheScope string `json:"cacheScope"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &id); err != nil {
			t.Fatal(err)
		}
		out.CacheScope = id.CacheScope
	} else if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(path, "scope=ai") && out.CacheScope == "" {
		t.Fatal("missing manual cache scope")
	}
	return out
}

func TestKnowledgeCacheScopeRestartAndModes(t *testing.T) {
	a := testApp(t)
	base := readKnowledgeCacheScope(t, a, "identity").CacheScope
	restarted, err := New(a.workPath, a.refPath, a.dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if readKnowledgeCacheScope(t, restarted, "identity").CacheScope != base {
		t.Fatal("unchanged configuration lost its cache on restart")
	}
	for _, query := range []string{"?code=0", "?code=1"} {
		scope := readKnowledgeCacheScope(t, a, "identity"+query).CacheScope
		if (scope == base) != (query == "?code=0") {
			t.Fatal("mode not bound to cache scope")
		}
		full := readKnowledgeCacheScope(t, a, "updates"+query)
		delta := readKnowledgeCacheScope(t, a, "updates"+query+"&cursor="+full.Revision)
		if full.Provisional || full.CacheScope != scope || delta.Reset || delta.CacheScope != scope {
			t.Fatal("identity, publication and unchanged delta disagree")
		}
	}
	for _, endpoint := range []string{"identity", "updates"} {
		if readKnowledgeCacheScope(t, a, endpoint+"?scope=ai").CacheScope != "" {
			t.Fatal("manual cache scope reached an AI response")
		}
	}
}

func TestKnowledgeCacheScopeBusyRevocation(t *testing.T) {
	a := sourceActionFixture(t)
	full := readKnowledgeCacheScope(t, a, "updates")
	state := &a.knowledgeUpdates
	state.gate <- struct{}{}
	defer func() { <-state.gate }()
	busy := readKnowledgeCacheScope(t, a, "updates?cursor="+full.Revision)
	if busy.Reset || !busy.Stale || busy.CacheScope != full.CacheScope {
		t.Fatal("busy scan lost valid publication")
	}
	// No epoch bump. Neither an old publication nor a session-only cursor
	// survives a configuration or grant change while the scan gate is busy.
	for _, change := range []func(){
		func() { a.sourceSecrets.Secrets["readonly-actions"] = sourceSecretEntry{Password: "fixture-secret"} },
		func() { a.sourceRegistry.Sources[1].Enabled = false },
		func() { a.sourceRegistry.Sources = a.sourceRegistry.Sources[:1] },
		func() { a.wsConfig.Workspace.Username = "another-account" },
		func() { a.wsRevision++ },
	} {
		a.mu.Lock()
		change()
		a.mu.Unlock()
		id := readKnowledgeCacheScope(t, a, "identity")
		next := readKnowledgeCacheScope(t, a, "updates?cursor="+busy.Revision)
		if id.CacheScope == busy.CacheScope || next.CacheScope != id.CacheScope || !next.Provisional || !next.Reset || len(next.Edges) != 0 {
			t.Fatal("changed access scope reused a publication or a provisional cursor")
		}
		for _, node := range next.Nodes {
			if node.Kind != "session" {
				t.Fatal("previous source survived in bootstrap")
			}
		}
		busy = next
	}
}

func TestKnowledgeCacheScopeDeterministicBootstrap(t *testing.T) {
	a := testApp(t)
	a.mu.Lock()
	for i := 210; i > 0; i-- {
		id := fmt.Sprintf("session-%03d", i)
		a.sessions[id] = &Session{ID: id, Number: i, Title: id}
	}
	a.mu.Unlock()
	quick := a.knowledgeBootstrapView(false)
	if quick == nil || len(quick.view.graph.Nodes) != 200 {
		t.Fatal("expected bounded bootstrap")
	}
	full := readKnowledgeCacheScope(t, a, "updates")
	if full.Provisional || full.CacheScope != quick.view.cacheScope || len(full.Nodes) < 200 {
		t.Fatal("full snapshot unavailable or in a different scope")
	}
	var sessions []string
	for _, node := range full.Nodes {
		if node.Kind == "session" {
			sessions = append(sessions, node.Session)
		}
	}
	for i, node := range quick.view.graph.Nodes {
		if i >= len(sessions) || sessions[i] != node.Session {
			t.Fatalf("bootstrap and full scan disagree at %d", i)
		}
	}
}

func TestKnowledgeCacheScopeColdPreview(t *testing.T) {
	a := backgroundKnowledgeFixture(t)
	quick := readKnowledgeCacheScope(t, a, "updates?background=1&preview=1")
	if !quick.Provisional || !quick.Reset || !quick.Scanning || !quick.Stale {
		t.Fatal("cold preview should serve the bounded catalogue before scanning")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		p := a.knowledgeUpdates.published[0].Load()
		if p != nil && !knowledgeGraphScanning(p.view.graph) {
			full := readKnowledgeCacheScope(t, a, "updates?background=1&preview=1&cursor="+quick.Revision)
			if full.Provisional || full.CacheScope != quick.CacheScope || full.Revision == quick.Revision || progressiveFileCount(knowledgeGraph{Nodes: full.Nodes}) != 170 {
				t.Fatal("host scan did not replace the session-only preview with real files")
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("cold preview never scheduled a full publication")
}

func TestKnowledgeCacheScopeEdgeOrder(t *testing.T) {
	left := knowledgeEdge{From: "F1", To: "F2", Kind: "link", Evidence: "A"}
	right := left
	right.Evidence = "B"
	graph := knowledgeGraph{Edges: []knowledgeEdge{right, left, right}}
	rev := knowledgeGraphRevision(&graph)
	if len(graph.Edges) != 2 || graph.Edges[0] != left || graph.Edges[1] != right || len(rev.edges) != 2 {
		t.Fatal("edge key ordering or deduplication changed")
	}
	other := knowledgeGraph{Edges: []knowledgeEdge{left, right}}
	if knowledgeGraphRevision(&other).id != rev.id {
		t.Fatal("edge sequence must not affect revision")
	}
}
