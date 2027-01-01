package server

import (
	"context"
	"os"
	"path"
	"sort"
	"time"
)

// A host batch can restore several persisted source catalogues and save a
// timeline. Its deadline is independent of a foreground HTTP request.
const knowledgeHostBatchTimeout = 45 * time.Second

type knowledgeContinuation struct {
	workspace string
	epoch     uint64
	policy    string
}

type knowledgeContinuationContext struct{}

func knowledgeFinishingCycle(ctx context.Context) bool {
	value, _ := ctx.Value(knowledgeContinuationContext{}).(bool)
	return value
}

// A cancelled first response can already own useful discovery/material cursors.
// Resume those too; waiting for a successful first publication would recreate
// the dependency on browser retries for large or slow initial catalogues.
func (a *App) knowledgeContinueFailed(code bool) {
	workspace, epoch, policy := a.knowledgeUpdatesIdentity()
	a.knowledgeQueueContinuation(code, workspace, epoch, policy)
}

func (a *App) knowledgeQueueContinuation(code bool, workspace string, epoch uint64, policy string) {
	if a.bgCtx == nil || a.bgCtx.Err() != nil {
		return
	}
	state := &a.knowledgeUpdates
	mode := 0
	if code {
		mode = 1
	}
	job := &knowledgeContinuation{workspace, epoch, policy}
	if active := state.active[mode].Load(); active != nil && *active == *job {
		return
	}
	for {
		old := state.starting[mode].Load()
		if old != nil && (*old == *job || old.epoch > epoch) {
			return
		}
		if state.starting[mode].CompareAndSwap(old, job) {
			break
		}
	}
	a.background(func() {
		defer state.starting[mode].CompareAndSwap(job, nil)
		ctx, cancel := context.WithTimeout(a.bgCtx, 30*time.Second+knowledgeHostBatchTimeout)
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case state.gate <- struct{}{}:
		}
		defer func() { <-state.gate }()
		currentWorkspace, currentEpoch, currentPolicy := a.knowledgeUpdatesIdentity()
		if ctx.Err() != nil || state.starting[mode].Load() != job || workspace != currentWorkspace || epoch != currentEpoch || policy != currentPolicy {
			return
		}
		// A first code/knowledge request can arrive while the other mode
		// owns the gate, before this mode has any saved view at all.
		batch, stop := context.WithTimeout(ctx, knowledgeHostBatchTimeout)
		view, err := a.knowledgeAcquireViewLocked(batch, code, false)
		stop()
		if err != nil {
			view = state.views[mode]
		}
		if view != nil && (view.failed && view.cache != nil || !view.failed && knowledgeGraphScanning(view.graph)) {
			a.knowledgeContinueLocked(code)
		}
	})
}

// Called with the scan gate held. Finish an explicitly requested progressive
// catalogue independently of HTTP cancellation, Safari timers or paint frames.
// This is a finite job, not a perpetual filesystem watcher.
func (a *App) knowledgeContinueLocked(code bool) {
	if a.bgCtx == nil || a.bgCtx.Err() != nil {
		return
	}
	state := &a.knowledgeUpdates
	mode := 0
	if code {
		mode = 1
	}
	job := &knowledgeContinuation{state.workspace, state.epoch, state.policy}
	if old := state.continuing[mode]; old != nil && *old == *job {
		return
	}
	state.continuing[mode] = job
	state.active[mode].Store(job)
	a.background(func() {
		defer func() {
			state.gate <- struct{}{}
			if state.continuing[mode] == job {
				state.continuing[mode] = nil
				state.active[mode].CompareAndSwap(job, nil)
			}
			<-state.gate
		}()
		ctx, cancel := context.WithTimeout(a.bgCtx, 30*time.Minute)
		defer cancel()
		timer := time.NewTimer(knowledgeProgressiveInterval)
		defer timer.Stop()
		failures, unchanged, revision := 0, 0, ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			select {
			case <-ctx.Done():
				return
			case state.gate <- struct{}{}:
			}
			workspace, epoch, policy := a.knowledgeUpdatesIdentity()
			if ctx.Err() != nil || state.continuing[mode] != job || workspace != job.workspace || epoch != job.epoch || policy != job.policy {
				<-state.gate
				return
			}
			batch, stop := context.WithTimeout(ctx, knowledgeHostBatchTimeout)
			// The job already paces batches. A failed first view has no
			// published coverage yet, so the ordinary 2s refresh throttle
			// must not turn three 350ms retries into three cached failures.
			view, err := a.knowledgeAcquireViewLocked(batch, code, true)
			stop()
			done := false
			if err != nil {
				failures++
			} else {
				failures = 0
				if revision == view.revision {
					unchanged++
				} else {
					unchanged, revision = 0, view.revision
				}
				done = !knowledgeGraphScanning(view.graph)
			}
			<-state.gate
			// Unavailable/limited sources must not spin forever or repeatedly
			// access a broken host. A later live request can retry the job.
			if done || failures >= 3 || unchanged >= 8 {
				return
			}
			timer.Reset(knowledgeProgressiveInterval)
		}
	})
}

// A backdrop is a consumer of the same publication as the interactive map.
// Warm-up queues one finite host job; subsequent reads never take the scan gate
// or use the caller's HTTP context for filesystem work.
const knowledgeBackdropRefreshInterval = 30 * time.Second

func (a *App) knowledgeBackdropView(expected string, code, warm, refresh bool) (*knowledgePublishedView, bool, error) {
	workspace, epoch, policy := a.knowledgeUpdatesIdentity()
	if expected == "" || workspace != expected {
		return nil, false, knowledgeSyncFailure{409, "工作区已切换，请重新同步星图"}
	}
	if a.bgCtx != nil && a.bgCtx.Err() != nil {
		return nil, false, knowledgeSyncFailure{503, "工作台正在关闭，请稍后重新打开星图"}
	}
	state := &a.knowledgeUpdates
	state.once.Do(func() { state.gate = make(chan struct{}, 1) })
	mode := 0
	if code {
		mode = 1
	}
	valid := func(p *knowledgePublishedView) bool {
		return p != nil && p.workspace == workspace && p.epoch == epoch && p.policy == policy
	}
	matches := func(owner *knowledgeContinuation) bool {
		return owner != nil && owner.workspace == workspace && owner.epoch == epoch && owner.policy == policy
	}
	isActive := func() bool { return matches(state.active[mode].Load()) }
	published := state.published[mode].Load()
	newPass := refresh && valid(published) && time.Since(published.view.checked) >= knowledgeBackdropRefreshInterval
	resumePass := warm && (!valid(published) || knowledgeGraphScanning(published.view.graph))
	if !isActive() && (newPass || resumePass) {
		a.knowledgeQueueContinuation(code, workspace, epoch, policy)
	}
	// Check starting before ownership: the starter transfers ownership before
	// clearing starting. Acquire the final snapshot after both to avoid
	// returning a stale partial snapshot just as its final batch publishes.
	starting := matches(state.starting[mode].Load())
	active := isActive()
	published = state.published[mode].Load()
	if !valid(published) {
		if starting || active {
			return nil, true, nil // Accepted; no publication bytes yet.
		}
		return nil, false, knowledgeSyncFailure{503, "后台索引尚未发布，请稍后重试"}
	}
	// The old publication may still be partial after a bounded host failure.
	// Only live workers warrant refreshes; never spin on a settled partial.
	return published, active || starting, nil
}

// ── knowledge_material_queue.go ──
// These are observations and fair queue positions, not cached OS errors. A
// failed body is physically retried when its bounded queue turn comes again.
type knowledgeMaterialGap struct {
	Stamp knowledgeFileStamp
	Kind  string
}
type knowledgeMaterialProgress struct {
	Cycle               int
	FileAfter, DirAfter string
	Validated           map[string]knowledgeFileStamp
	Unavailable         map[string]knowledgeMaterialGap
}

func (m knowledgeMaterialProgress) clone() knowledgeMaterialProgress {
	c := m
	c.Validated = make(map[string]knowledgeFileStamp, len(m.Validated))
	c.Unavailable = make(map[string]knowledgeMaterialGap, len(m.Unavailable))
	for k, v := range m.Validated {
		c.Validated[k] = v
	}
	for k, v := range m.Unavailable {
		c.Unavailable[k] = v
	}
	return c
}
func (v *knowledgeDiscoveryView) prepareMaterial() {
	if v.Material.Cycle != v.Cycle || v.Material.Validated == nil {
		v.Material.Cycle = v.Cycle
		v.Material.Validated = map[string]knowledgeFileStamp{}
	}
	if v.Material.Unavailable == nil {
		v.Material.Unavailable = map[string]knowledgeMaterialGap{}
	}
}
func (v *knowledgeDiscoveryView) pruneMaterial() {
	for p := range v.Material.Validated {
		if _, ok := v.Published[p]; !ok {
			delete(v.Material.Validated, p)
		}
	}
	for p := range v.Material.Unavailable {
		if _, ok := v.Published[p]; !ok {
			delete(v.Material.Unavailable, p)
		}
	}
}
func (v *knowledgeDiscoveryView) materialPending() int {
	n := 0
	for p, e := range v.Published {
		if stamp, ok := v.Material.Validated[p]; !ok || stamp != knowledgeStamp(e.Info) {
			n++
		}
	}
	return n
}
func materialQueue(paths []string, after string, limit int) []string {
	if len(paths) == 0 {
		return nil
	}
	start := sort.Search(len(paths), func(i int) bool { return paths[i] > after })
	result := make([]string, 0, min(len(paths), max(1, limit)))
	for i := 0; i < min(len(paths), max(1, limit)); i++ {
		result = append(result, paths[(start+i)%len(paths)])
	}
	return result
}
func (v *knowledgeDiscoveryView) dropMaterialTree(rel string) {
	v.Cursor.removeTree(rel)
	for p := range v.Published {
		if p == rel || rel == "." || len(p) > len(rel) && p[:len(rel)+1] == rel+"/" {
			delete(v.Published, p)
			delete(v.Material.Validated, p)
			delete(v.Material.Unavailable, p)
		}
	}
}

// Bound filesystem work independently of catalogue size. Reconstruction below
// can retain older verified material without reopening every known path.
func (a *App) knowledgeMaterialStep(ctx context.Context, cache *knowledgeScanCache, root *os.Root, ar knowledgeArea, v *knowledgeDiscoveryView, files, dirs int, includeCode bool, codeCount, codeSize int) error {
	v.prepareMaterial()
	filePaths, dirPaths := []string{}, []string{}
	for p, e := range v.Published {
		if e.Info.IsDir() {
			dirPaths = append(dirPaths, p)
		} else {
			filePaths = append(filePaths, p)
		}
	}
	sort.Strings(filePaths)
	sort.Strings(dirPaths)
	wantCode := map[string]bool{}
	for _, p := range filePaths {
		e := v.Published[p]
		if gap, ok := v.Material.Unavailable[p]; ok && gap.Stamp == knowledgeStamp(e.Info) {
			continue
		}
		if includeProgressiveCode(p, e.Info, codeCount, codeSize, includeCode) {
			wantCode[p] = true
			codeCount++
			codeSize += int(e.Info.Size())
		}
	}
	checked := map[string]bool{}
	dirErrors := map[string]error{}
	var firstErr error
	var validateDir func(string) (bool, error)
	validateDir = func(p string) (bool, error) {
		if err := a.knowledgeContextErr(ctx); err != nil {
			return false, err
		}
		if err := dirErrors[p]; err != nil {
			return false, err
		}
		if value, ok := checked[p]; ok {
			return value, nil
		}
		if err := a.knowledgeContextErr(ctx); err != nil {
			return false, err
		}
		info, err := root.Lstat(p)
		if os.IsNotExist(err) || err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			v.dropMaterialTree(p)
			checked[p] = false
			return false, nil
		}
		if err != nil {
			dirErrors[p] = err
			return false, err
		}
		checked[p] = true
		if _, ok := v.Published[p]; ok {
			v.Published[p] = knowledgeDiscoveryEntry{p, info}
			v.Material.Validated[p] = knowledgeStamp(info)
			if _, seen := v.Cursor.Entries[p]; seen {
				v.Cursor.Entries[p] = knowledgeDiscoveryEntry{p, info}
			}
		}
		return true, nil
	}
	started := time.Now()
	for i, p := range materialQueue(filePaths, v.Material.FileAfter, files) {
		if i > 0 && time.Since(started) >= knowledgeBatchDuration {
			break
		}
		if err := a.knowledgeContextErr(ctx); err != nil {
			return err
		}
		v.Material.FileAfter = p
		allowed := true
		for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
			ok, err := validateDir(parent)
			if err != nil {
				if a.knowledgeContextErr(ctx) != nil {
					return err
				}
				if firstErr == nil {
					firstErr = err
				}
				allowed = false
				break
			}
			if !ok {
				allowed = false
				break
			}
		}
		if !allowed {
			continue
		}
		if err := a.knowledgeContextErr(ctx); err != nil {
			return err
		}
		info, err := root.Lstat(p)
		if os.IsNotExist(err) || err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
			v.dropMaterialTree(p)
			continue
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		v.Published[p] = knowledgeDiscoveryEntry{p, info}
		if _, seen := v.Cursor.Entries[p]; seen {
			v.Cursor.Entries[p] = knowledgeDiscoveryEntry{p, info}
		}
		_, _, err = cache.material(root, ar.location, p, info, wantCode[p])
		if stopped := a.knowledgeContextErr(ctx); stopped != nil {
			return stopped
		}
		v.Material.Validated[p] = knowledgeStamp(info)
		if err != nil {
			cache.err = nil
			key := ar.location + "\x00" + p
			delete(cache.files, key)
			delete(cache.previous, key)
			v.Material.Unavailable[p] = knowledgeMaterialGap{knowledgeStamp(info), localReadFailureKind(err)}
		} else {
			delete(v.Material.Unavailable, p)
		}
	}
	started = time.Now()
	for i, p := range materialQueue(dirPaths, v.Material.DirAfter, dirs) {
		if i > 0 && time.Since(started) >= knowledgeBatchDuration {
			break
		}
		v.Material.DirAfter = p
		if _, err := validateDir(p); err != nil {
			if a.knowledgeContextErr(ctx) != nil {
				return err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
