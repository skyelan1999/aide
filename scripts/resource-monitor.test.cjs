'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname, '../internal/server/web/resource-monitor.js'), 'utf8');
const window = {};
vm.runInNewContext(source, {window});
const {measure} = window.AideResourceMonitor;

test('host ticks, memory and byte counters use observed time, including true zero', () => {
  const a = {atMs: 1000, cpuBusy: 70, cpuTotal: 100, readBytes: 20, writeBytes: 80};
  const b = {atMs: 3500, cpuBusy: 90, cpuTotal: 180, memoryUsed: 3, memoryTotal: 4, readBytes: 1020, writeBytes: 80};
  assert.equal(measure(a).cpu, undefined);
  assert.equal(measure(a).read, undefined);
  assert.deepEqual({...measure(b, a)}, {atMs:3500, cpu:25, memory:75, read:400, write:0});
});

test('fractional allocation, missing metrics, device changes and reset counters', () => {
  const a = {atMs: 1000, cpuUsec: 600000, cpuCores: .5, readBytes: 200, writeBytes: 50, diskCount: 1};
  const b = {...a, atMs: 3000, cpuUsec: 1100000, memoryUsed: 1024, readBytes: 300, writeBytes: 80};
  assert.equal(measure(b, a).cpu, 50);
  assert.equal(measure(b, a).memory, undefined);
  assert.equal(measure({...b, cpuCores: 2}, a).cpu, undefined);
  assert.equal(measure({...b, cpuUsec: 20}, a).cpu, undefined);
  assert.equal(measure({...b, cpuUsec: 1610000}, a).cpu, 100);
  assert.equal(measure({...b, diskCount: 2}, a).read, undefined);
  assert.equal(measure({...b, writeBytes: 0}, a).write, undefined);
  for (const atMs of [0, 1000, 14000]) assert.equal(measure({...b, atMs}, a).read, undefined);
});

class Element {
  constructor(tag) { this.tag = tag; this.children = []; this.isConnected = true; }
  append(...nodes) { this.children.push(...nodes); }
  setAttribute(name, value) { this[name] = value; }
}
const tick = () => new Promise(resolve => setImmediate(resolve));

test('switching scope discards stale native data and pause, hide, lock and disposal stop reads', async () => {
  const listeners = new Map(), timers = new Map();
  let cleanup, blocked = false, calls = 0, resolveHost, signal;
  const document = {
    createElement: tag => new Element(tag), createElementNS: (_,tag) => new Element(tag),
    addEventListener: (event,cb) => listeners.set(event,cb),
    removeEventListener: (event,cb) => { if (listeners.get(event) === cb) listeners.delete(event); }
  };
  const window = {
    AideUsageAnalytics:{formatBytes: n => n+' B'},
    webkit:{messageHandlers:{aideResourceUsage:{postMessage: () => new Promise(resolve => { resolveHost = resolve; })}}},
    setTimeout: fn => { timers.set(fn,fn); return fn; }
  };
  const next = async () => {
    assert.equal(timers.size,1);
    const fn = timers.keys().next().value; timers.delete(fn); fn(); await tick();
  };
  vm.runInNewContext(source, {window,document,queueMicrotask,performance,AbortController,clearTimeout: key => timers.delete(key)});
  const root = window.AideResourceMonitor.render({
    api: async (url, opts) => {
      assert.equal(url, '/resource-usage'); calls++; signal = opts.signal;
      return {atMs: calls * 2000, cpuUsec: calls * 500000, cpuCores: 1, memoryUsed: 2 * 1024 ** 3, memoryTotal: 5 * 1024 ** 3};
    },
    t: (key,...args) => key.replace(/\{(\d+)\}/g, (_, i) => args[i]), blocked: () => blocked, onCleanup: fn => { cleanup = fn; }
  });
  await tick();
  const [toolbar, grid] = root.children;
  const [scopes, status, pause] = toolbar.children;
  const value = index => grid.children[index].children[0].children[0].textContent;
  scopes.children[1].onclick(); await tick();
  resolveHost({atMs: 5000, memoryUsed: 4, memoryTotal: 5}); await tick();
  assert.equal(value(1), '40.0%'); assert.equal(value(0), '—');
  assert.equal(grid.children[1].children[1].textContent,'已用 2 GiB / 5 GiB');
  await next(); assert.equal(value(0), '25.0%');
  pause.onclick(); assert.equal(timers.size,0); assert.equal(status.textContent,'已暂停采样');
  pause.onclick(); await tick(); assert.equal(value(0),'—');
  document.hidden = true; listeners.get('visibilitychange')(); assert.equal(timers.size,0);
  document.hidden = false; listeners.get('visibilitychange')(); await tick();
  const before = calls; blocked = true; await next(); assert.equal(calls,before);
  blocked = false; await next(); assert.equal(calls,before+1);
  cleanup(); assert.equal(signal.aborted,true); assert.equal(timers.size,0); assert.equal(listeners.size,0);
});
