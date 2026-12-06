'use strict';
const assert = require('node:assert/strict');
const {createRefreshGate} = require('../internal/server/web/workspace-diff.js');
const deferred = () => { let resolve, reject; const promise = new Promise((res, rej) => {resolve = res; reject = rej;}); return {promise, resolve, reject}; };
const flush = async () => { await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); };
(async () => {
  let active = true;
  const loads = [], rendered = [];
  const gate = createRefreshGate(() => {const next = deferred(); loads.push(next); return next.promise;}, () => active, value => rendered.push(value), error => {throw error;});
  assert.equal(gate.request(), true);
  assert.equal(gate.request(), false);
  assert.equal(loads.length, 1);
  assert.deepEqual(gate.state(), {generation:1, busy:true, queued:true});
  loads[0].resolve('first'); await flush();
  assert.equal(loads.length, 2, 'one trailing refresh should start');
  loads[1].resolve('second'); await flush();
  assert.deepEqual(rendered, ['first', 'second']);
  assert.equal(gate.state().busy, false);

  gate.request();
  const stale = loads[2];
  gate.invalidate();
  stale.resolve('stale'); await flush();
  assert.deepEqual(rendered, ['first', 'second'], 'invalidated response must be discarded');
  active = false;
  assert.equal(gate.request(), false, 'hidden panels do not load');
  console.log('workspace diff refresh gate: ok');
})().catch(error => {console.error(error); process.exitCode = 1;});
