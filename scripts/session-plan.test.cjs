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
  removeAttribute(name) { delete this[name]; }
  insertBefore(child, before) {
    child.remove();
    child.parentNode = this;
    this.children.splice(before ? this.children.indexOf(before) : this.children.length, 0, child);
  }
  remove() {
    if (this.parentNode) this.parentNode.children = this.parentNode.children.filter(n=>n!==this);
    this.parentNode = null;
  }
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
async function mount(plan, runs=[{id:'ordinary', status:'completed', prompt:'ordinary run'}]) {
  const host = new Node('div');
  const session = {id:'session', number:1, title:'Planning', plan, runs};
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
  assert.equal(host.querySelectorAll('.plan-task').length, 2, 'explicit task and ordinary run each have a plan card');
  assert.equal(host.querySelectorAll('.plan-steps').length, 1, 'agent steps stay inside their parent task');
  assert.equal(host.querySelectorAll('.plan-advanced').length, 1, 'advanced management is consolidated');
  assert.equal(host.querySelectorAll('.plan-add-box')[0].open, false, 'composer starts closed when tasks exist');
  assert.ok(text(host).includes('明确任务'));
  assert.ok(text(host).includes('所属执行步骤'));
  assert.ok(text(host).includes('普通对话自我规划'), 'ordinary run steps are available in the task view');
  assert.ok(!text(host).includes('自然语言'), 'source badges no longer clutter every row');
  mounted.close();

  const empty = await mount([]);
  assert.equal(empty.host.querySelectorAll('.plan-task').length, 0);
  assert.equal(empty.host.querySelectorAll('.plan-add-box')[0].open, true, 'empty state exposes the composer');
  assert.ok(text(empty.host).includes('还没有任务规划'));
  assert.ok(text(empty.host).includes('历史任务没有保存计划记录'), 'history without saved steps explains why no plan is shown');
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
  // A cancelled turn must not bleed into a later one, even if its plan is
  // unfinished, interleaved with the new steps, or the new plan is not here yet.
  const plan = [
    {id:'fail',title:'早先失败',runId:'old',source:'aide',status:'failed'},
    {id:'first',title:'已检查',runId:'now',source:'aide',status:'completed'},
    {id:'old-live',title:'早先中断',runId:'old',source:'aide',status:'in_progress'},
    {id:'second',title:'执行中',runId:'now',source:'aide',status:'in_progress'},
    {id:'third',title:'准备核验',runId:'now',source:'aide',status:'pending'},
    {id:'nested',title:'子步骤',runId:'now',source:'aide',status:'pending',parentId:'third'},
  ];
  const run = {id:'now',status:'running'};
  const session = {id:'s',runs:[{id:'old',status:'cancelled'},run],plan};
  const entries = planRail.buildEntries(session);
  assert.deepEqual(planRail.buildView(entries,false,run).visible.map(i=>i.id), ['first','second','third']);
  assert.deepEqual(planRail.buildView(entries,false,{id:'later'}).visible, []);
  assert.deepEqual(planRail.buildView(entries,true,run).visible.map(i=>i.id), ['fail','old-live','first','second','third']);
  assert.deepEqual(planRail.buildView(railEntries,false,{id:'manual',planTaskId:'live'}).visible.map(i=>i.id), ['live']);

  const doc = new Node('document');
  doc.body = new Node('body');
  doc.createElement = tag => new Node(tag);
  doc.createElementNS = (namespaceURI, tag) => Object.assign(new Node(tag), {namespaceURI});
  const win = new Node('window');
  vm.runInNewContext(fs.readFileSync('internal/server/web/session-plan-rail.js','utf8'), {
    document:doc,window:win,requestAnimationFrame:()=>1,cancelAnimationFrame(){},
  });
  let opened;
  const refresh = () => win.AideSessionPlanRail.render({session,conversation:doc,t:(k,n)=>k.replace('{0}',n),open:item=>opened=item});
  const ids = () => doc.body.querySelectorAll('.session-plan-marker').map(node=>node.dataset.planId);
  refresh();
  const toggle = doc.body.querySelector('.session-plan-history');
  assert.equal(toggle['aria-expanded'],'false');
  assert.equal(toggle['aria-label'],'展开 2 项历史任务');
  assert.deepEqual(ids(), ['first','second','third']);
  const live = doc.body.querySelector('.current');
  assert.equal(live['aria-current'],'step');
  assert.equal(live.dataset.planId,'second');
  toggle.listeners.click();
  refresh();
  assert.equal(toggle['aria-expanded'],'true');
  assert.deepEqual(ids(), ['fail','old-live','first','second','third']);
  assert.equal(doc.body.querySelectorAll('.current').length,1);
  assert.equal(doc.body.querySelector('.current'),live, 'same-turn refresh keeps the current node');
  doc.body.querySelector('.historical').onclick();
  assert.equal(opened.id,'fail');
  toggle.listeners.click();
  assert.deepEqual(ids(),['first','second','third']);
  toggle.listeners.click();
  plan[3].status = 'completed';
  plan[4].status = 'completed';
  run.status = 'completed';
  refresh();
  assert.equal(toggle['aria-expanded'],'true', 'ending this run is not a new turn');
  assert.equal(live['aria-current'],undefined);
  assert.equal(live.children[0].children[0].tagName,'SVG');
  const changedIcon = live.children[0];
  refresh();
  assert.equal(live.children[0],changedIcon,'a poll must not restart the checkmark animation');
  session.runs.push({id:'new',status:'running'});
  refresh();
  assert.equal(toggle['aria-expanded'],'false');
  assert.deepEqual(ids(),[],'no previous steps while the new plan is loading');
  session.plan.push({id:'next-turn',title:'新一轮',runId:'new',source:'aide',status:'pending'});
  refresh();
  assert.deepEqual(ids(),['next-turn']);
  toggle.listeners.click();
  session.id='s2';
  refresh();
  assert.equal(toggle['aria-expanded'],'false','changing sessions also resets history');
  win.AideSessionPlanRail.clear();
  assert.deepEqual(ids(),[]);
  const app = fs.readFileSync('internal/server/web/app.ts','utf8');
  assert.ok(app.includes('window.AideSessionPlanRail?.clear()'));
  assert.ok(app.includes('window.AideSessionPlanRail?.render({'));
  assert.ok(app.includes('openSessionPlan();'), 'task circles open the original full plan');
  const html = fs.readFileSync('internal/server/web/index.html','utf8');
  assert.ok(html.includes('/session-plan-rail.css?v=3'));
  assert.ok(html.includes('/session-plan-rail.js?v=5'));
  assert.ok(html.includes('/conversation.css?v=32'));
  assert.ok(html.includes('/workbench.css?v=context-30'));
  assert.ok(!html.includes('id="plan-toggle"'), 'the superseded plan side-panel toggle stays reverted');
  const composerStart = html.indexOf('<form id="task-form"');
  const composerToolbar = html.indexOf('<div class="composer-toolbar">', composerStart);
  const runControls = html.indexOf('<div id="run-controls"');
  const actionSlot = html.indexOf('<div id="run-action-content"');
  assert.ok(html.indexOf('id="queue-bar"') < runControls && runControls < actionSlot && actionSlot < composerStart && composerStart < composerToolbar,
    'actions sit above the composer in the original control row');
  assert.ok(html.slice(runControls, actionSlot).includes('id="stop-active-run"'));
  assert.ok(html.slice(runControls, actionSlot).includes('id="run-control-more"'));
  assert.equal(html.match(/id="run-controls"/g).length,1);
  assert.ok(!html.includes('id="resume-active-run"'), 'resume uses the send position only');
  assert.ok(html.includes('id="run-control-task" class="quiet sr-only"'),
    'the run title remains an accessible label without a visible card');
  const css = fs.readFileSync('internal/server/web/session-plan-rail.css','utf8');
  const generated = fs.readFileSync('internal/server/web/session-plan-rail.js','utf8');
  assert.ok(css.includes('.session-plan-history-dots'));
  assert.ok(css.includes('flex-direction:column'));
  assert.ok(css.includes('border-right:0') && css.includes('translateX(-100%)'), 'arc meets the right edge');
  assert.ok(css.includes('stroke-width:3.8'));
  assert.ok(css.includes('@media(prefers-reduced-motion:reduce)'));
  assert.ok(generated.includes("className = 'session-plan-history-dots'"));
  assert.ok(generated.includes('index < 3'), 'history control renders exactly three vertical dots');
  assert.ok(css.includes('@media(max-width:720px)'));
  assert.ok(!css.includes('.session-plan-live-step'), 'the composer-adjacent current-step card styles stay removed');
  assert.ok(!generated.includes('drawLivePlan'), 'the trajectory rail does not inject a card above the composer');
  assert.ok(!generated.includes('.innerHTML'), 'task text only enters text nodes');
  assert.ok(!generated.includes('.style.'), 'dynamic positioning uses a constructed stylesheet compatible with CSP');
  const uiCSS = fs.readFileSync('internal/server/web/style.css','utf8');
  assert.match(uiCSS, /\.sidebar-resizer::after\{[^}]*background:color-mix\(/, 'left and right resize markers stay subtly visible');
  assert.ok(!uiCSS.includes('.sidebar-resizer::after{content:"";position:absolute;left:3px;top:calc(50% - 20px);width:2px;height:40px;border-radius:2px;background:transparent'), 'resize markers are not hidden at rest');
  const composerCSS = fs.readFileSync('internal/server/web/conversation.css','utf8') +
    fs.readFileSync('internal/server/web/workbench.css','utf8');
  assert.match(composerCSS, /\.composer-run-controls\{[^}]*border:0[^}]*background:transparent/,
    'run controls stay unboxed above the composer');
  const verbosePrompt = '# ' + '数学任务标题'.repeat(20) + '\n\n超长正文不应作为卡片标题显示。';
  const concise = await mount([{id:'auto',title:'',source:'aide',status:'in_progress',runId:'run'}], [
    {id:'run',number:7,status:'completed',prompt:verbosePrompt},
  ]);
  const heading = concise.host.querySelectorAll('.plan-run-heading')[0];
  assert.ok(heading, 'ordinary run has a readable trajectory heading');
  assert.ok(text(heading.children[0]).length <= 72, 'trajectory heading is concise instead of rendering the full prompt');
  assert.ok(!text(heading.children[0]).includes('超长正文'), 'trajectory heading omits the rest of the raw prompt');
  concise.mounted.close();
  console.log('session plan rail PASS: circles, status glyphs, collapsible history and full-plan navigation');
  console.log('session plan PASS: explicit tasks, ordinary-run steps, concise headings, nested steps and clean empty state');
})().catch(error=>{console.error(error);process.exitCode=1});
