package server

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Probe the payload walk directly, without sleeps or a production test hook.
type knowledgeLocalLockProbe struct {
	knowledgeLocalInfo
	probe func()
}

func (p knowledgeLocalLockProbe) Size() int64 {
	p.probe()
	return p.knowledgeLocalInfo.Size()
}

func TestKnowledgeLocalCommitRechecksAfterPreparation(t *testing.T) {
	for _, change := range []string{"none", "cancel", "epoch", "workspace", "lock", "key"} {
		t.Run(change, func(t *testing.T) {
			a := &App{dataPath: t.TempDir(), token: "fixture", wsRevision: 1}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a.mu.Lock()
			area := a.knowledgeAreasLocked(a.wsID(), "", "")[0]
			a.mu.Unlock()
			policy := defaultKnowledgeIndexPolicy()
			view := &knowledgeDiscoveryView{Cursor: newKnowledgeDiscovery(8), Cycle: 1}
			cache := newKnowledgeScanCache(nil)
			cache.localCheckpoints = []knowledgeLocalCheckpoint{{Area: area, Policy: knowledgeLocalDiscoveryRevision(policy), View: view}}
			file := knowledgeLocalCursorFile(a.dataPath, area, false)
			if err := a.knowledgeLocalCommit(ctx, cache, area.epoch); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			observed := false
			probe := func() {
				if !a.mu.TryLock() {
					t.Fatal("checkpoint payload built while holding app lock")
				}
				defer a.mu.Unlock()
				observed = true
				switch change {
				case "cancel":
					cancel()
				case "epoch":
					a.wsRevision++
				case "workspace":
					a.wsConfig.Workspace.Path = "other"
				case "lock":
					a.settings.UserPasswordHash = "configured"
					path := lockStatePath(a.dataPath)
					if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
						t.Fatal(err)
					}
					if err := atomicJSON(path, LockStateFile{Locked: true}); err != nil {
						t.Fatal(err)
					}
				case "key":
					a.token = "new-fixture"
				}
			}
			view.Cursor.Entries["item"] = knowledgeDiscoveryEntry{Path: "item", Info: knowledgeLocalLockProbe{probe: probe}}
			err = a.knowledgeLocalCommit(ctx, cache, area.epoch)
			if !observed {
				t.Fatal("payload probe not reached")
			}
			if change == "none" {
				if err != nil {
					t.Fatal(err)
				}
				restored := newKnowledgeScanCache(nil)
				if err := a.knowledgeLocalResume(restored, area, policy, false, 10, 10); err != nil {
					t.Fatal(err)
				}
				if v := restored.discovery[knowledgeDiscoveryKey(area)]; v == nil || v.Cursor.Entries["item"].Path != "item" {
					t.Fatal("committed checkpoint did not resume")
				}
				return
			}
			if err == nil {
				t.Fatal("invalidated checkpoint committed")
			}
			if after, err := os.ReadFile(file); err != nil || !bytes.Equal(before, after) {
				t.Fatal("previous checkpoint was changed", err)
			}
		})
	}
}
