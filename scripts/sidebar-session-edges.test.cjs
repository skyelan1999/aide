'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync('internal/server/web/app-sidebar.js', 'utf8');
const start = source.indexOf('function initSessionListEdges()');
const end = source.indexOf('initSessionListEdges();', start);
assert.ok(start >= 0 && end > start);
const code = source.slice(start, end + 'initSessionListEdges();'.length);

function mount(available = true) {
  const events = {}, frames = [], observers = {};
  const viewport = { dataset: {} };
  const list = {
    scrollHeight: 300, clientHeight: 100, scrollTop: 0,
    addEventListener(name, fn) { events[name] = fn; }
  };
  const observer = name => class {
    constructor(fn) { observers[name] = fn; }
    observe(target) { assert.equal(target, list); }
  };
  const window = {
    requestAnimationFrame(fn) { frames.push(fn); return frames.length; },
    addEventListener(name, fn) { events[name] = fn; }
  };
  const document = {
    getElementById(id) { return available ? (id === 'sessions' ? list : viewport) : null; }
  };
  vm.runInNewContext(code, { window, document, ResizeObserver: observer('resize'), MutationObserver: observer('mutation') });
  const flush = () => { while (frames.length) frames.shift()(); };
  return { viewport, list, events, observers, frames, flush };
}
const m = mount();
m.flush();
assert.deepEqual(m.viewport.dataset, { scrollable: 'true', scrollTop: 'false', scrollBottom: 'true' });
m.list.scrollTop = 50;
m.events.scroll(); m.events.scroll();
assert.equal(m.frames.length, 1, 'scroll updates are coalesced');
m.flush();
assert.deepEqual(m.viewport.dataset, { scrollable: 'true', scrollTop: 'true', scrollBottom: 'true' });
m.list.scrollTop = 200; m.events.scroll(); m.flush();
assert.deepEqual(m.viewport.dataset, { scrollable: 'true', scrollTop: 'true', scrollBottom: 'false' });
m.list.scrollHeight = 100; m.list.scrollTop = 0; m.observers.mutation(); m.flush();
assert.deepEqual(m.viewport.dataset, { scrollable: 'false', scrollTop: 'false', scrollBottom: 'false' });
m.list.scrollHeight = 150; m.observers.resize(); m.flush();
assert.equal(m.viewport.dataset.scrollBottom, 'true');
m.events.resize(); m.flush();
const missing = mount(false);
assert.equal(missing.frames.length, 0);
console.log('PASS: sidebar session scroll edges');
