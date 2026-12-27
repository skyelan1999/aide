'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const review = require('../internal/server/web/session-review.js');

test('uses recorded orchestration timing and preserves the task status', () => {
  const result = review.build({
    id: 'session-1', title: 'Check', created: '2026-11-08T00:00:00Z', updated: '2026-11-08T00:02:00Z',
    runsTotal: 3, sessionUsage: {total: 120},
    runs: [{id: 'run-3', status: 'completed', created: '2026-11-08T00:01:00Z', model: 'test-model',
      workspaceMode: 'local', toolUses: [{}, {}], orchestrationDropped: 4,
      orchestrationEvents: [{kind: 'model_request', stage: 'chat', startedAt: '2026-11-08T00:01:05Z', completedAt: '2026-11-08T00:01:15Z', elapsedMillis: 10000, outcome: 'completed'}],
    }],
  });
  assert.equal(result.total, 3);
  assert.equal(result.turns[0].number, 3);
  assert.equal(result.status, 'completed');
  assert.equal(result.toolsLoaded, 2);
  assert.equal(result.turns[0].lastEvent, Date.parse('2026-11-08T00:01:15Z'));
  assert.equal(result.turns[0].ended, undefined, 'task end must not be inferred from its final event');
  assert.equal(result.turns[0].dropped, 4);
  assert.equal(result.hasOlder, true);
});

test('older request snapshots contribute only metadata, not sensitive bodies', () => {
  const secret = 'a-secret-prompt-and-tool-arguments';
  const result = review.build({runs: [{id: 'old', status: 'failed', created: '2026-11-08T00:00:00Z',
    requestSnapshots: [{purpose: 'chat', at: '2026-11-08T00:00:02Z', completedAt: '2026-11-08T00:00:04Z',
      elapsedMillis: 2000, outcome: 'failed', messages: [{content: secret}], body: secret, tools: [secret]}]}]});
  assert.equal(result.turns[0].events[0].source, 'snapshot');
  assert.equal(result.turns[0].events[0].elapsed, 2000);
  assert.equal(JSON.stringify(result).includes(secret), false);
});

test('empty and running sessions do not acquire fabricated timing', () => {
  const empty = review.build({kind: 'assistant', messages: [{content: 'hello'}]});
  assert.equal(empty.status, 'chat');
  assert.equal(empty.first, null);
  const running = review.build({runs: [{id: 'active', status: 'running', created: '2026-11-08T00:00:00Z'}]});
  assert.equal(running.status, 'running');
  assert.equal(running.turns[0].lastEvent, null);
  assert.equal(running.first, running.last);
});

test('trajectory loads the review module, exposes tabs and keeps raw history Markdown-only', () => {
  const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
  assert.match(html, /session-review\.js\?v=\d+[^]*app\.js\?v=\d+/);
  assert.match(html, /data-view="review"[^>]*data-i18n="运行轨迹"/);
  assert.doesNotMatch(html, /id="traj-fmt-seg"/);
  assert.match(html, /traj-main-seg[^]*原始记录/);
  const app = fs.readFileSync(path.join(__dirname, '../internal/server/web/app.ts'), 'utf8');
  assert.doesNotMatch(app, /trajFmt|buildTrajectoryJSON/);
});

test('execution journal provides dispatch and result order for older calls', () => {
  const run = {id:'run', status:'completed', created:'2026-11-08T00:00:00Z', prompt:'please inspect',
    toolUses:[{tool:'read_file', args:'{"path":"a.md"}', preview:'file contents'}],
    orchestrationEvents:[{kind:'model_request', stage:'chat', startedAt:'2026-11-08T00:00:01Z', completedAt:'2026-11-08T00:00:02Z', elapsedMillis:1000}],
    steps:[{name:'chat', outputSegments:[{content:'done', at:'2026-11-08T00:00:05Z'}]}]};
  const result = review.build({runs:[run]}, {run:{events:[
    {kind:'tool_dispatch', callId:'c1', tool:'read_file', at:'2026-11-08T00:00:03Z'},
    {kind:'tool_result', callId:'c1', tool:'read_file', at:'2026-11-08T00:00:04Z'},
  ]}});
  assert.deepEqual(result.turns[0].flow.map(row => row.type), ['input','model','tool','tool_result','assistant']);
  assert.equal(result.turns[0].flow[3].at, Date.parse('2026-11-08T00:00:04Z'));
  assert.equal(result.turns[0].flow[2].args, '{"path":"a.md"}');
});

test('approval records form their own timed flow category without inventing timestamps', () => {
  const result = review.build({runs:[{id:'run', status:'completed', created:'2026-11-08T00:00:00Z',
    approvalReviews:[
      {status:'declined', kind:'shell', command:'rm -f fixture', reason:'operator rejected', at:'2026-11-08T00:00:03Z'},
      {status:'approved', kind:'read', command:'read fixture'},
    ]}]});
  const approvals = result.turns[0].flow.filter(row => row.type === 'approval');
  assert.equal(approvals.length, 2);
  assert.equal(approvals[0].at, Date.parse('2026-11-08T00:00:03Z'));
  assert.equal(approvals[0].id, 'approval-0');
  assert.match(approvals[0].preview, /人工未批准/);
  assert.match(approvals[0].content, /operator rejected/);
  assert.equal(approvals[1].at, null);
  assert.equal(approvals[1].legacy, true);
});


test('review attributes automatic confirmations and rejections correctly',()=>{
  const turn=review.build({runs:[{id:'r',status:'completed',approvalReviews:[
    {status:'confirmed',source:'session_full_auto'},
    {status:'declined',source:'session_assisted_reject'},
    {status:'declined',source:'human'},
  ]}]}).turns[0];
  const approvals=turn.flow.filter(row=>row.type==='approval');
  assert.match(approvals[0].preview,/已自动放行/);
  assert.match(approvals[1].preview,/已自动拒绝/);
  assert.match(approvals[2].preview,/人工未批准/);
});

test('review displays complete flow with search and collapsible turns', () => {
  class Node {
    constructor(tag) { this.tag = tag; this.children = []; this.style = {}; this.attributes = {}; this.className = ''; this.textContent = ''; this.scrollLeft = 0; }
    append(...children) { this.children.push(...children); }
    replaceChildren(...children) { this.children = children; }
    setAttribute(name, value) { this.attributes[name] = value; }
  }
  const previousDocument = global.document;
  global.document = {createElement: tag => new Node(tag)};
  try {
    const host = new Node('div');
    const result = review.mount(host, {id: 'session-1', title: 'Review', runs: [
      {id: 'one', status: 'completed', created: '2026-11-08T00:00:00Z', approvalReviews:[
        {status:'confirmed', kind:'shell', command:'printf fixture', at:'2026-11-08T00:00:06Z'},
      ], orchestrationEvents: [
        {kind: 'model_request', stage: 'chat', startedAt: '2026-11-08T00:00:01Z', completedAt: '2026-11-08T00:00:05Z', elapsedMillis: 4000, outcome: 'completed'},
      ]},
      {id: 'two', status: 'failed', created: '2026-11-08T00:01:00Z', orchestrationEvents: [
        {kind: 'step', stage: 'run_shell', startedAt: '2026-11-08T00:01:02Z', completedAt: '2026-11-08T00:01:03Z', elapsedMillis: 1000, outcome: 'failed'},
      ]},
    ]}, {t: (text, ...args) => text.replace(/\{(\d+)\}/g, (_, index) => String(args[Number(index)]))});
    const find = (node, className) => {
      if (node.className.split(' ').includes(className)) return node;
      for (const child of node.children) { const hit = find(child, className); if (hit) return hit; }
      return null;
    };
    assert.equal(result.turns.length, 2);
    assert.ok(find(host, 'sr-status-failed'));
    assert.equal(find(host, 'sr-flow-overview').children.length, 5);
    assert.ok(find(host, 'sr-flow-mark-approval'));
    const transcript = find(host, 'sr-transcript');
    assert.equal(transcript.children.length, 2);
    const firstRows = transcript.children[0].children[1];
    const latestRows = transcript.children[1].children[1];
    assert.equal(firstRows.hidden, true, 'older turns start collapsed');
    assert.equal(latestRows.hidden, false, 'latest turn starts expanded');
    const collapse = find(host, 'sr-toolbar').children[2];
    collapse.onclick();
    assert.equal(firstRows.hidden, false, 'expand all reveals older turns');
    collapse.onclick();
    assert.equal(firstRows.hidden, true, 'collapse all hides every turn');
    assert.equal(latestRows.hidden, true);
    const search = find(host, 'sr-search');
    search.value = 'run_shell';
    search.oninput();
    assert.equal(transcript.children.length, 1);
    assert.equal(find(host, 'sr-turn-title').textContent, '未命名任务');
    assert.equal(find(host, 'sr-turn-rows').hidden, false, 'search reveals matching events');
  } finally {
    global.document = previousDocument;
  }
});
