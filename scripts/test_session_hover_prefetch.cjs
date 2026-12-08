const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');

const appPath = 'internal/server/web/app.ts';
const source = fs.readFileSync(appPath, 'utf8');
const generatedSource = fs.readFileSync('internal/server/web/app.js', 'utf8');
const start = generatedSource.indexOf('const sessionWindowRequests =');
const end = generatedSource.indexOf('// Polling can update', start);
assert.ok(start >= 0 && end > start, 'session window implementation must remain discoverable');
const cacheSource = generatedSource.slice(start, end);

function runtime() {
  let now = 1000, nextTimer = 1;
  const timers = new Map(), calls = [], pending = [];
  const state = {historyLimit: 12, token: '', session: null, pendingSessionId: ''};
  const document = {hidden: false};
  const context = {
    console, state, document, window: {},
    Date: {now: () => now},
    setTimeout(fn, delay = 0) {
      const id = nextTimer++;
      timers.set(id, {fn, at: now + delay});
      return id;
    },
    clearTimeout(id) { timers.delete(id); },
    api(url) {
      calls.push(url);
      return new Promise((resolve, reject) => pending.push({url, resolve, reject}));
    },
    $: () => null,
    t: value => value,
    action: fn => fn,
  };
  vm.runInNewContext(cacheSource + `
    this.__test = {
      getSessionWindow, scheduleSessionHoverPrefetch, cancelSessionHoverPrefetch,
      clearSessionWindowCache, releaseSessionPrefetchMemory, storeSessionWindowCache,
      cache: sessionWindowCache,
      stats: () => ({bytes: sessionWindowCacheBytes, revision: sessionWindowCacheRevision}),
    };
  `, context);
  function advance(ms) {
    const target = now + ms;
    while (true) {
      let selectedId = 0, selected = null;
      for (const [id, timer] of timers) {
        if (timer.at <= target && (!selected || timer.at < selected.at)) {
          selectedId = id; selected = timer;
        }
      }
      if (!selected) break;
      now = selected.at;
      timers.delete(selectedId);
      selected.fn();
    }
    now = target;
  }
  return {test: context.__test, state, document, calls, pending, advance};
}

(async () => {
  {
    const r = runtime();
    r.test.scheduleSessionHoverPrefetch('s1');
    r.advance(199);
    assert.equal(r.calls.length, 0, 'hover must wait for the intent delay');
    r.test.cancelSessionHoverPrefetch('s1');
    r.advance(1);
    assert.equal(r.calls.length, 0, 'mouse leave must cancel an unfired prefetch');
    r.test.scheduleSessionHoverPrefetch('s2');
    r.advance(200);
    assert.deepEqual(r.calls, ['/sessions/s2?limit=12&snapshotMode=metadata']);
    r.test.releaseSessionPrefetchMemory();
  }

  {
    const r = runtime();
    const prefetched = r.test.getSessionWindow('s1', {prefetch: true});
    const value = {id: 's1', messages: [{role: 'assistant', content: 'cached'}], runs: []};
    r.pending.shift().resolve(value);
    assert.equal(await prefetched, value);
    assert.equal(r.test.cache.size, 1, 'successful hover response must enter the cache');
    assert.equal(await r.test.getSessionWindow('s1', {prefetch: true}), value);
    assert.equal(r.calls.length, 1, 'repeated hover must reuse a valid entry');
    let hit = false;
    assert.equal(await r.test.getSessionWindow('s1', {allowCache: true, onCacheHit: () => { hit = true; }}), value);
    assert.equal(hit, true, 'navigation must report a prefetch hit for background reconciliation');
    assert.equal(r.test.cache.size, 0, 'navigation must consume the entry exactly once');
    assert.equal(r.calls.length, 1, 'cache hit must not issue another immediate GET');
    const normal = r.test.getSessionWindow('s1');
    assert.equal(r.calls.length, 2, 'ordinary reads must still fetch fresh content');
    r.pending.shift().resolve(value);
    await normal;
    assert.equal(r.test.cache.size, 0, 'ordinary reads must not populate the prefetch buffer');
  }

  {
    const r = runtime();
    const first = r.test.getSessionWindow('shared');
    const second = r.test.getSessionWindow('shared');
    assert.strictEqual(first, second, 'identical in-flight windows must share one Promise');
    assert.equal(r.calls.length, 1);
    const value = {id: 'shared', messages: [], runs: []};
    r.pending.shift().resolve(value);
    await Promise.all([first, second]);
    const repeat = r.test.getSessionWindow('shared');
    assert.equal(r.calls.length, 2, 'settled non-prefetch reads must not become a stale cache');
    r.pending.shift().resolve(value);
    await repeat;
  }

  {
    const r = runtime();
    const request = r.test.getSessionWindow('expiring', {prefetch: true});
    const value = {id: 'expiring', messages: [], runs: []};
    r.pending.shift().resolve(value);
    await request;
    assert.equal(r.test.cache.size, 1);
    r.advance(12001);
    const fresh = r.test.getSessionWindow('expiring', {allowCache: true});
    assert.equal(r.calls.length, 2, 'expired entries must not be served');
    assert.equal(r.test.cache.size, 0, 'expired entries must release their byte budget');
    r.pending.shift().resolve(value);
    await fresh;
  }

  {
    const r = runtime();
    const revision = r.test.stats().revision;
    const large = () => ({text: 'x'.repeat(10 * 1024 * 1024)});
    r.test.storeSessionWindowCache('a', large(), revision);
    r.test.storeSessionWindowCache('b', large(), revision);
    r.test.storeSessionWindowCache('c', large(), revision);
    assert.equal(r.test.cache.has('a'), false, 'byte pressure must evict the least recently used entry');
    assert.deepEqual([...r.test.cache.keys()], ['b', 'c']);
    assert.ok(r.test.stats().bytes <= 48 * 1024 * 1024);
    r.test.clearSessionWindowCache();
    const nextRevision = r.test.stats().revision;
    for (const key of ['a', 'b', 'c', 'd']) r.test.storeSessionWindowCache(key, {key}, nextRevision);
    assert.equal(r.test.cache.size, 3, 'entry count must stay bounded');
    assert.equal(r.test.cache.has('a'), false);
    r.test.storeSessionWindowCache('oversize', {text: 'x'.repeat(25 * 1024 * 1024)}, r.test.stats().revision);
    assert.equal(r.test.cache.has('oversize'), false, 'an individually oversized snapshot must not be retained');
  }

  {
    const r = runtime();
    const request = r.test.getSessionWindow('changed', {prefetch: true});
    r.test.clearSessionWindowCache();
    r.pending.shift().resolve({id: 'changed', messages: [], runs: []});
    await request;
    assert.equal(r.test.cache.size, 0, 'a response spanning invalidation must not repopulate the cache');
  }

  {
    const r = runtime();
    const request = r.test.getSessionWindow('hidden', {prefetch: true});
    r.test.scheduleSessionHoverPrefetch('delayed');
    r.document.hidden = true;
    r.test.releaseSessionPrefetchMemory();
    r.pending.shift().resolve({id: 'hidden', messages: [], runs: []});
    await request;
    r.advance(1000);
    assert.equal(r.test.cache.size, 0, 'hidden-page responses must not be retained');
    assert.equal(r.calls.length, 1, 'hidden-page cleanup must cancel delayed hover work');
  }

  assert.ok(source.includes("item.addEventListener('mouseenter', () => scheduleSessionHoverPrefetch(s.id))"));
  assert.ok(source.includes("item.addEventListener('mouseleave', () => cancelSessionHoverPrefetch(s.id))"));
  const assistantEntry = source.slice(source.indexOf('function renderAssistantEntry'), source.indexOf('function sessionStatusPresentation'));
  assert.ok(!assistantEntry.includes('scheduleSessionHoverPrefetch'), 'password-gated assistant content must not be prefetched');
  assert.ok(source.includes('clearSessionWindowCache();\n      scheduleSessionsRefresh();'), 'session events must invalidate prefetched snapshots');
  assert.ok(source.includes('if (usedSessionPrefetch) refreshSessionSoon();'), 'cache-hit navigation must reconcile in the background');
  assert.ok(source.includes('if (document.hidden) releaseSessionViewCaches();'), 'hidden pages must release prefetch and Markdown caches');
  console.log('PASS session hover prefetch, one-time consumption, TTL/LRU bounds, invalidation and hidden-page reclamation');
})().catch(error => {
  console.error(error);
  process.exit(1);
});
