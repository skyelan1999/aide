package server

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func TestKnowledgeTimelineCommitRequiresUnchangedScopeAndTarget(t *testing.T) {
	a := testApp(t)
	workspace, epoch, binding := a.knowledgeUpdatesIdentity()
	gen := a.readLockState().Gen
	file, key := knowledgeTimeFile(a.dataPath, workspace, false), knowledgeTimeKey(a.token)
	defer zeroBytes(key)
	g := knowledgeGraph{Workspace: workspace, Nodes: []knowledgeNode{{ID: "x", Text: "first"}}}
	if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
		t.Fatal(err)
	}
	previous, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	store, err := loadKnowledgeTime(file, workspace, false, key)
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].Text = "candidate"
	store, compressed, err := prepareKnowledgeTime(store, g, nil, time.Now())
	if err != nil || compressed == nil {
		t.Fatal("missing candidate", err)
	}
	defer zeroBytes(compressed)
	raw, err := encodeKnowledgeTime(compressed, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.commitKnowledgeTime(file, store, raw, binding, gen+1); err != nil {
		t.Fatal(err)
	}
	if actual, err := os.ReadFile(file); err != nil || !bytes.Equal(actual, previous) {
		t.Fatal("lock generation changed but history was modified")
	}
	g.Nodes[0].Text = "newer"
	if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
		t.Fatal(err)
	}
	if err := a.commitKnowledgeTime(file, store, raw, binding, gen); err == nil {
		t.Fatal("stale candidate replaced a newer history")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := a.commitKnowledgeTime(file, store, raw, binding, gen); err == nil {
		t.Fatal("stale candidate resurrected cleared history")
	}
	store.originalFile = nil
	a.mu.Lock()
	a.wsRevision++
	a.mu.Unlock()
	if err := a.commitKnowledgeTime(file, store, raw, binding, gen); err == nil {
		t.Fatal("stale candidate accepted after epoch change")
	}
}
