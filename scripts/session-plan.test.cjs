'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

class Node {
  constructor(tag) {
    this.tagName = tag.toUpperCase(); this.children = []; this.dataset = {}; this.style = {};
    this.className = ''; this.textContent = ''; this.isConnected = true; this.value = ''; this.open = false;
  }
  get childNodes() { return this.children; }
  append(...items) { for (const item of items) if (item != null) this.children.push(item); }
  replaceChildren(...items) { this.children = []; this.append(...items); }
  setAttribute(name, value) { this[name] = value; }
  addEventListener(name, fn) { (this.listeners ||= {})[name] = fn; }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  querySelectorAll(selector) {
    if (!selector.startsWith('.')) return [];
    const name = selector.slice(1).split(' ')[0], found = [];
    const visit = node => {
      for (const child of node.children || []) {
        if (String(child.className || '').split(' ').includes(name)) found.push(child);
        visit(child);
      }
    };
    visit(this); return found;
  }
}
function text(node) {
  return [node.textContent || '', ...(node.children || []).map(text)].join(' ');
}
async function mount(plan) {
  const host = new Node('div');
  const session = {id:'session', number:1, title:'Planning', plan, runs:[{id:'ordinary', status:'completed', prompt:'ordinary run'}]};
  const window = {};
  const context = {
    window, document:{createElement:tag=>new Node(tag), querySelector:()=>null},
    setInterval, clearInterval, console,
  };
  vm.runInNewContext(fs.readFileSync('internal/server/web/session-plan.js', 'utf8'), context);
  const mounted = window.AideSessionPlan.sessionOverview(host, {
    session, t:(value,...args)=>String(value).replace(/\{(\d+)\}/g,(_,i)=>args[Number(i)]),
    api:async()=>session, workspaceId:'workspace', blocked:()=>false,
  });
  await mounted.ready;
  await Promise.resolve();
  return {host, mounted};
}

(async()=>{
  const explicit = [
    {id:'task', title:'明确任务', source:'user', status:'in_progress', created:'2026-11-26T00:00:00Z'},
    {id:'step', title:'所属执行步骤', source:'aide', status:'pending', parentId:'task', runId:'planned-run'},
    {id:'orphan', title:'普通对话自我规划', source:'aide', status:'in_progress', runId:'ordinary'},
  ];
  const {host, mounted} = await mount(explicit);
  assert.equal(host.querySelectorAll('.plan-task').length, 1, 'one explicit task card');
  assert.equal(host.querySelectorAll('.plan-steps').length, 1, 'agent steps stay inside their parent task');
  assert.equal(host.querySelectorAll('.plan-advanced').length, 1, 'advanced management is consolidated');
  assert.equal(host.querySelectorAll('.plan-add-box')[0].open, false, 'composer starts closed when tasks exist');
  assert.ok(text(host).includes('明确任务'));
  assert.ok(text(host).includes('所属执行步骤'));
  assert.ok(!text(host).includes('普通对话自我规划'), 'ordinary model planning is not shown');
  assert.ok(!text(host).includes('自然语言'), 'source badges no longer clutter every row');
  mounted.close();

  const empty = await mount([explicit[2]]);
  assert.equal(empty.host.querySelectorAll('.plan-task').length, 0);
  assert.equal(empty.host.querySelectorAll('.plan-add-box')[0].open, true, 'empty state exposes the composer');
  assert.ok(text(empty.host).includes('还没有明确任务'));
  assert.ok(!text(empty.host).includes('普通对话自我规划'), 'legacy orphan planning stays hidden');
  empty.mounted.close();

  const planRail = require('../internal/server/web/session-plan-rail.js');
  const railEntries = planRail.buildEntries({plan:[
    {id:'done-1',title:'历史一',source:'user',status:'completed'},
    {id:'done-2',title:'历史二',source:'user',status:'completed'},
    {id:'live',title:'当前任务',source:'user',status:'in_progress'},
    {id:'next',title:'后续任务',source:'user',status:'pending'},
    {id:'internal',title:'内部步骤',source:'aide',status:'in_progress'},
  ]});
  assert.deepEqual(railEntries.map(item=>item.id), ['done-1','done-2','live','next'], 'rail only shows explicit user tasks');
  const collapsed = planRail.buildView(railEntries, false);
  assert.equal(collapsed.historyCount, 2, 'earlier history collapses into the top ellipsis');
  assert.deepEqual(collapsed.visible.map(item=>item.id), ['live','next']);
  assert.deepEqual(planRail.buildView(railEntries, true).visible.map(item=>item.id), ['done-1','done-2','live','next'], 'ellipsis expands all history');
  const allDone = railEntries.slice(0,2).map(item=>({...item,status:'completed'}));
  assert.deepEqual(planRail.buildView(allDone, false).visible.map(item=>item.id), ['done-2'], 'latest completion remains visible when all tasks finish');
  assert.equal(planRail.glyph('completed'), '✓');
  assert.equal(planRail.glyph('failed'), '✕');
  assert.equal(planRail.glyph('pending'), '');
  const app = fs.readFileSync('internal/server/web/app.ts','utf8');
  assert.ok(app.includes('window.AideSessionPlanRail?.clear()'));
  assert.ok(app.includes('window.AideSessionPlanRail?.render({'));
  assert.ok(app.includes('openSessionPlan();'), 'task circles open the original full plan');
  const html = fs.readFileSync('internal/server/web/index.html','utf8');
  assert.ok(html.includes('/session-plan-rail.css?v=2'));
  assert.ok(html.includes('/session-plan-rail.js?v=3'));
  assert.ok(!html.includes('id="plan-toggle"'), 'the superseded plan side-panel toggle stays reverted');
  const css = fs.readFileSync('internal/server/web/session-plan-rail.css','utf8');
  const generated = fs.readFileSync('internal/server/web/session-plan-rail.js','utf8');
  assert.ok(css.includes('.session-plan-history-dots'));
  assert.ok(css.includes('flex-direction:column'));
  assert.ok(css.includes('.session-plan-history-count'));
  assert.ok(!css.includes('.session-plan-history::after'), 'history count stays centered below the vertical dots');
  assert.ok(generated.includes("className = 'session-plan-history-dots'"));
  assert.ok(generated.includes('index < 3'), 'history control renders exactly three vertical dots');
  assert.ok(css.includes('@media(max-width:720px)'));
  assert.ok(!generated.includes('.innerHTML'), 'task text only enters text nodes');
  assert.ok(!generated.includes('.style.'), 'dynamic positioning uses a constructed stylesheet compatible with CSP');
  console.log('session plan rail PASS: circles, status glyphs, collapsible history and full-plan navigation');
  console.log('session plan PASS: explicit-only tasks, nested steps, legacy orphan filtering, clean empty state');
})().catch(error=>{console.error(error);process.exitCode=1});
