package server

import (
	"context"
	"time"
)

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
		ctx, cancel := context.WithTimeout(a.bgCtx, 30*time.Second)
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
		batch, stop := context.WithTimeout(ctx, 10*time.Second)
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
			batch, stop := context.WithTimeout(ctx, 10*time.Second)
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
