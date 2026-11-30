'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, '../internal/server/web/usage-analytics.js'), 'utf8');

class Element {
  constructor(tagName) {
    this.tagName = tagName;
    this.children = [];
    this.listeners = {};
    this.style = { setProperty() {} };
    this.isConnected = true;
    this.value = '';
  }
  get textContent() { return this.value + this.children.map(child => child.textContent).join(' '); }
  set textContent(value) { this.value = value; this.children = []; }
  setAttribute() {}
  append(...elements) { this.children.push(...elements); }
  insertBefore(element, next) { this.children.splice(this.children.indexOf(next), 0, element); }
  replaceChildren() { this.children = []; }
  addEventListener(event, handler) { this.listeners[event] = handler; }
  click() { if (!this.disabled) this.listeners.click(); }
}

test('storage snapshot remains visible throughout live progress and failed rescan', async () => {
  const calls = [];
  const timers = [];
  const window = {};
  const context = vm.createContext({
    window, queueMicrotask,
    setTimeout(callback) { timers.push(callback); return callback; },
    clearTimeout(callback) { const i = timers.indexOf(callback); if (i !== -1) timers.splice(i, 1); },
  });
  vm.runInContext(source, context);
  context.document = { createElement: tag => new Element(tag) };
  const old = { generatedAt: '2026-11-30T08:00:00Z', data: { files: 1, logicalBytes: 44 }, workspace: { files: 2, logicalBytes: 88 } };
  const newer = { ...old, generatedAt: '2026-11-30T08:01:00Z', workspace: { files: 4, logicalBytes: 512 } };
  const responses = [
    { snapshot: old, scan: { state: 'idle' } },
    { snapshot: old, scan: { state: 'running', phase: 'aide-data', files: 17, logicalBytes: 40 } },
    { snapshot: old, scan: { state: 'running', phase: 'current-workspace', files: 35, logicalBytes: 59, completedData: { files: 8, logicalBytes: 47 } } },
    { snapshot: old, scan: { state: 'failed' } },
    { snapshot: newer, scan: { state: 'idle' } },
  ];
  const tick = () => new Promise(resolve => setImmediate(resolve));
  const panel = window.AideUsageAnalytics.renderStorage({
    async api(endpoint, options = {}) {
      assert.equal(endpoint, '/storage-usage');
      calls.push(options.method || 'GET');
      return options.method ? { accepted: true } : responses.shift();
    },
    t: (template, ...args) => template.replace(/\{(\d+)\}/g, (_, index) => args[index]),
  });
  const button = panel.children[0].children[0];
  await tick();
  assert.deepEqual(calls, ['GET']);
  assert.match(panel.textContent, /上次扫描完成于/);
  assert.match(panel.textContent, /88 B/);
  button.click();
  await tick();
  assert.equal(button.disabled, true);
  assert.match(panel.textContent, /已读取 17 个文件/);
  assert.match(panel.textContent, /88 B/);
  timers.shift()();
  await tick();
  assert.match(panel.textContent, /已读取 35 个文件/);
  assert.match(panel.textContent, /Aide 数据已扫描：8 个文件，47 B/);
  assert.match(panel.textContent, /88 B/);
  timers.shift()();
  await tick();
  assert.equal(timers.length, 0);
  assert.equal(button.disabled, false);
  assert.match(panel.textContent, /仍显示上次扫描快照/);
  assert.match(panel.textContent, /88 B/);
  button.click();
  await tick();
  assert.equal(button.disabled, false);
  assert.match(panel.textContent, /512 B/);
  assert.doesNotMatch(panel.textContent, /88 B/);
});
