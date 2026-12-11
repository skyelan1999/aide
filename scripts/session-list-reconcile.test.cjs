'use strict';
// 会话列表 keyed 增量 patch 的行为测试。
// 通过 fixtures/app-source.cjs 的 TypeScript AST 提取真实函数，不做 app.js 文本切片；
// DOM 用一个只实现 insertBefore/replaceChild/removeChild/nextSibling 的最小 shim，
// 精确统计"重建了多少行、移动/替换了多少节点"，而不是只看最终 HTML。
const assert = require('node:assert/strict');
const vm = require('node:vm');
const test = require('node:test');
const {readAppSource, sourceFunction} = require('./fixtures/app-source.cjs');

class FakeNode {
  constructor(name) {
    this.name = name;
    this.parentNode = null;
    this.children = [];
    this.dataset = {};
    this.scrollTop = 0;
    this.clientHeight = 560;
    this.scrollHeight = 0;
    this.onscroll = null;
    this.inserts = 0;
    this.replacements = 0;
    this.removals = 0;
  }
  get firstChild() { return this.children[0] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    return this.parentNode.children[this.parentNode.children.indexOf(this) + 1] || null;
  }
  insertBefore(node, reference) {
    if (node.parentNode) node.parentNode.removeChild(node);
    if (reference == null) this.children.push(node);
    else {
      const index = this.children.indexOf(reference);
      assert.notEqual(index, -1, 'reference node must be a child');
      this.children.splice(index, 0, node);
    }
    node.parentNode = this;
    this.inserts++;
    return node;
  }
  appendChild(node) { return this.insertBefore(node, null); }
  replaceChild(node, old) {
    if (node.parentNode) node.parentNode.removeChild(node);
    const index = this.children.indexOf(old);
    assert.notEqual(index, -1, 'replaced node must be a child');
    this.children[index] = node;
    node.parentNode = this;
    old.parentNode = null;
    this.replacements++;
    return old;
  }
  removeChild(node) {
    const index = this.children.indexOf(node);
    assert.notEqual(index, -1, 'removed node must be a child');
    this.children.splice(index, 1);
    node.parentNode = null;
    this.removals++;
    return node;
  }
  keys() { return this.children.map(child => child.name); }
}

function harness() {
  const source = readAppSource();
  const windowSize = Number(source.match(/SESSION_LIST_WINDOW\s*=\s*(\d+)/)[1]);
  const context = {SESSION_LIST_WINDOW: windowSize, console};
  vm.createContext(context);
  vm.runInContext([
    sourceFunction(source, 'patchSessionList'),
    sourceFunction(source, 'newSessionListPatchState'),
  ].join('\n'), context);
  return {context, windowSize};
}

function scenario(total) {
  const sessions = Array.from({length: total}, (_, index) => ({id: 's' + index, status: 'idle', active: false}));
  let builds = 0;
  const rows = list => list.map(session => ({
    key: 'session:' + session.id,
    signature: JSON.stringify([session.id, session.status, session.active]),
    build: () => { builds++; return new FakeNode('session:' + session.id); },
  }));
  return {sessions, rows, builds: () => builds};
}

test('1000 sessions render only the visible window, then grow without rebuilding rows', () => {
  const {context, windowSize} = harness();
  const {sessions, rows, builds} = scenario(1000);
  const container = new FakeNode('sessions');
  const patch = context.newSessionListPatchState();
  let afterPaints = 0;
  const paint = list => context.patchSessionList(container, rows(list), patch, () => { afterPaints++; });

  paint(sessions);
  assert.equal(container.children.length, windowSize, 'first paint mounts one window, not 1000 rows');
  assert.equal(builds(), windowSize);
  assert.equal(container.dataset.sessionTotal, '1000');
  assert.equal(container.dataset.sessionRendered, String(windowSize));
  assert.equal(typeof container.onscroll, 'function', 'more rows are reachable by scrolling');

  // 滚到底部反复扩窗，直到全部挂载。
  for (let guard = 0; container.onscroll && guard < 100; guard++) {
    container.scrollHeight = container.children.length * 56;
    container.scrollTop = container.scrollHeight - container.clientHeight + 1;
    container.onscroll();
  }
  assert.equal(container.children.length, 1000, 'scrolling eventually mounts every session');
  assert.equal(container.onscroll, null, 'scroll handler is released when the list is complete');
  assert.equal(builds(), 1000, 'each session row is built exactly once');
  assert.deepEqual(container.keys(), sessions.map(s => 'session:' + s.id), 'mount order follows server order');

  const before = {inserts: container.inserts, replacements: container.replacements, removals: container.removals};
  const identity = new Map(container.children.map(node => [node.name, node]));
  paint(sessions);
  assert.equal(builds(), 1000, 'an identical refresh builds nothing');
  assert.deepEqual(
    {inserts: container.inserts, replacements: container.replacements, removals: container.removals},
    before, 'an identical refresh touches no DOM node');
  for (const [key, node] of identity) assert.equal(container.children.find(n => n.name === key), node);
  assert.equal(afterPaints > 0, true, 'post-paint hooks (compaction indicators) still run');

  // 切换选中：只有选中态发生变化的行重建，且原位替换，不移动其它行。
  sessions[3].active = true;
  paint(sessions);
  assert.equal(builds(), 1001, 'only the newly selected row is rebuilt');
  assert.equal(container.replacements, before.replacements + 1, 'selection patches in place');
  assert.equal(container.inserts, before.inserts, 'selection does not move other rows');
  assert.equal(container.removals, before.removals, 'selection does not drop rows');
  sessions[3].active = false;
  sessions[7].active = true;
  paint(sessions);
  assert.equal(builds(), 1003, 'old and new selection each rebuild once');
  assert.deepEqual(container.keys(), sessions.map(s => 'session:' + s.id), 'selection never reorders');

  // 运行状态刷新：三处不连续的状态变化只替换三行。
  const stable = new Map(container.children.map(node => [node.name, node]));
  for (const index of [5, 500, 999]) sessions[index].status = 'running';
  paint(sessions);
  assert.equal(builds(), 1006);
  assert.equal(container.replacements, before.replacements + 6, 'status badges patch in place');
  for (const [key, node] of stable) {
    if (['session:s5', 'session:s500', 'session:s999'].includes(key)) continue;
    assert.equal(container.children.find(n => n.name === key), node, key + ' keeps its DOM node and listeners');
  }

  // 置顶：顺序变化只移动一个节点，不重建任何行。
  const buildsBeforePin = builds(), insertsBeforePin = container.inserts;
  const pinned = sessions.splice(500, 1)[0];
  sessions.unshift(pinned);
  paint(sessions);
  assert.equal(builds(), buildsBeforePin, 'reordering reuses row DOM instead of rebuilding');
  assert.equal(container.inserts, insertsBeforePin + 1, 'one row moves to the top');
  assert.equal(container.children[0].name, 'session:' + pinned.id, 'pinned session leads the list');
  assert.deepEqual(container.keys(), sessions.map(s => 'session:' + s.id), 'pin keeps the rest of the order');

  // 归档一行：只删除该节点。
  const removalsBeforeArchive = container.removals;
  const archived = sessions.splice(10, 1)[0];
  paint(sessions);
  assert.equal(container.removals, removalsBeforeArchive + 1, 'archiving removes exactly one node');
  assert.equal(container.keys().includes('session:' + archived.id), false);
  assert.equal(container.dataset.sessionTotal, '999');

  // 新会话进入顶部：只新增一行，既有行不重建。
  const buildsBeforeCreate = builds();
  sessions.unshift({id: 'fresh', status: 'running', active: true});
  paint(sessions);
  assert.equal(builds(), buildsBeforeCreate + 1);
  assert.equal(container.children[0].name, 'session:fresh');
  assert.equal(container.children.length, 1000);
});

test('collapsing the visible set removes stale nodes and a later expansion rebuilds only what is missing', () => {
  const {context, windowSize} = harness();
  const {sessions, rows, builds} = scenario(60);
  const container = new FakeNode('sessions');
  const patch = context.newSessionListPatchState();
  const paint = list => context.patchSessionList(container, rows(list), patch);
  paint(sessions);
  assert.equal(container.children.length, 40);
  // 模拟分组收起：目标序列只剩 10 行。
  paint(sessions.slice(0, 10));
  assert.equal(container.children.length, 10, 'rows outside the target sequence are removed');
  assert.deepEqual(container.keys(), sessions.slice(0, 10).map(s => 'session:' + s.id));
  const buildsBeforeExpand = builds();
  paint(sessions.slice(0, windowSize));
  assert.equal(container.children.length, windowSize);
  assert.equal(builds(), buildsBeforeExpand + (windowSize - 10), 'only the re-expanded rows are rebuilt');
});

test('renderSessionList is wired to the keyed patcher and signs every visual input', () => {
  const renderer = sourceFunction(readAppSource(), 'renderSessionList');
  // tsc 打印时会重排空白，比较一律在去掉空白后进行，避免绑定具体排版。
  const compact = renderer.replace(/\s+/g, '');
  assert.ok(compact.includes('patchSessionList(sessionsNode,rows,sessionListPatch'), 'list mounting goes through the incremental patcher');
  assert.ok(!compact.includes('sessionsNode.replaceChildren'), 'no wholesale rebuild of the sidebar remains');
  // 签名必须覆盖所有影响行外观的输入，否则会复用到过期的 DOM。
  for (const field of ['s.pinned', 's.status', 's.title', 's.preview', 's.checked', 's.autoArchived', 's.archived', 'activeId===s.id', 'state.pendingSessionId===s.id', 'lang']) {
    assert.ok(compact.includes(field), 'row signature must include ' + field);
  }
  assert.ok(compact.includes('sessionListPatch=newSessionListPatchState()'), 'workspace switch resets the row cache');
});
