const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

const source = fs.readFileSync('internal/server/web/app.js', 'utf8');
const start = source.indexOf('function renderSystemMaintenance()');
const end = source.indexOf('\n}', start) + 2;
assert.ok(start >= 0 && end > start);

class Element {
  constructor(tag, cls, text) {
    this.tag = tag;
    this.textContent = text || '';
    this.children = [];
    this.disabled = false;
  }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
  setAttribute() {}
}
const settingsPanel = {refreshers: []}, timers = new Map(), calls = [];
let nextTimer = 0, response = {hostReady: true, sourceAvailable: true, gitUpdateAvailable: true}, fail = false;
const context = vm.createContext({
  settingsPanel, JSON, Date,
  el: (tag, cls, text) => new Element(tag, cls, text),
  t: text => text,
  action: fn => fn,
  setTimeout: (fn, delay) => { const id = ++nextTimer; timers.set(id, {fn, delay}); return id; },
  clearTimeout: id => timers.delete(id),
  api: async (path, options) => {
    calls.push({path, options});
    if (fail) throw new Error('offline');
    return options?.method === 'POST' ? {id: 'test-request'} : response;
  },
});
vm.runInContext(source.slice(start, end), context);
const flush = () => new Promise(resolve => setImmediate(resolve));
async function tick() {
  assert.equal(timers.size, 1);
  const [id, {fn}] = timers.entries().next().value;
  timers.delete(id);
  await fn();
  await flush();
}
(async () => {
  const wrap = vm.runInContext('renderSystemMaintenance()', context);
  const rows = wrap.children.slice(0, 6);
  const buttons = rows.map(row => row.children[1]);
  const status = wrap.children[6], checks = wrap.children[7];
  assert.ok(buttons.every(b => b.disabled));
  await flush();
  assert.equal(calls.length, 1, 'navigation must start the connection check immediately');
  assert.ok(buttons.every(b => !b.disabled));
  assert.equal(rows[5].hidden, false);
  assert.match(status.textContent, /已连接/);
  settingsPanel.refreshers[0].apply();
  assert.equal(calls.length, 1, 'reapplying must not duplicate the request');

  await buttons[0].onclick();
  assert.deepEqual(JSON.parse(calls.at(-1).options.body), {action: 'stop'});
  assert.ok(buttons.every(b => b.disabled));
  response = {hostReady: true, sourceAvailable: true, result: {id: 'test-request', state: 'confirming'}};
  await tick();
  assert.match(status.textContent, /确认/);
  response = {hostReady: true, sourceAvailable: true, gitUpdateAvailable: true, result: {id: 'test-request', state: 'cancelled'}};
  await tick();
  assert.match(status.textContent, /取消/);
  assert.ok(buttons.every(b => !b.disabled));

  await buttons[4].onclick();
  assert.deepEqual(JSON.parse(calls.at(-1).options.body), {action: 'verify'});
  response = {hostReady: true, sourceAvailable: false, result: {
    id: 'test-request', action: 'verify', state: 'error', checks: {docker: 'pass', runtime: 'fail'}
  }};
  await tick();
  assert.match(status.textContent, /检查未通过/);
  assert.equal(checks.children.length, 2);
  assert.equal(buttons[3].disabled, true, 'release packages cannot clean and rebuild');
  assert.equal(buttons[4].disabled, false);
  response = {hostReady: true, sourceAvailable: true};
  await tick();
  assert.equal(rows[5].hidden, true, 'source archives without Git must hide the update');
  assert.equal(buttons[5].disabled, true);
  await buttons[3].onclick();
  assert.deepEqual(JSON.parse(calls.at(-1).options.body), {action: 'clean'});
  response = {hostReady: true, sourceAvailable: true, result: {id: 'test-request', action: 'clean', state: 'cancelled'}};
  await tick();

  response = {hostReady: true, sourceAvailable: false, gitUpdateAvailable: false};
  await tick();
  assert.equal(rows[5].hidden, true, 'release packages must hide the update');
  response = {hostReady: true, sourceAvailable: true, gitUpdateAvailable: true};
  await tick();
  assert.equal(rows[5].hidden, false);
  await buttons[5].onclick();
  assert.deepEqual(JSON.parse(calls.at(-1).options.body), {action: 'source-update'});
  response = {hostReady: true, sourceAvailable: true, gitUpdateAvailable: true, result: {
    id: 'test-request', action: 'source-update', state: 'running', message: '主源连接失败，正在从 AtomGit 备份拉取。'
  }};
  await tick();
  assert.match(status.textContent, /AtomGit/);
  response.result.message = 'AtomGit 备份连接失败，正在从 Gitee 备份拉取。';
  await tick();
  assert.match(status.textContent, /Gitee/);
  response.result = {id: 'test-request', action: 'source-update', state: 'error', message: '工作树有已跟踪的未提交改动'};
  await tick();
  assert.match(status.textContent, /未提交/);

  fail = true;
  await tick();
  assert.ok(buttons.every(b => b.disabled));
  fail = false;
  response = {hostReady: false};
  await tick();
  assert.match(status.textContent, /未连接/);
  response = {hostReady: true, sourceAvailable: true, gitUpdateAvailable: true};
  await tick();
  assert.ok(buttons.every(b => !b.disabled));
  settingsPanel.refreshers[0].unsub();
  assert.equal(timers.size, 0, 'closing settings must stop polling');
  console.log('PASS: maintenance connection, navigation, confirmation, cancellation, reconnect and cleanup');
})().catch(error => { console.error(error); process.exitCode = 1; });
