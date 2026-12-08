const assert = require('assert/strict');
const fs = require('fs');
const rail = require('../internal/server/web/session-summary-rail.js');

const t = (key, ...args) => key.replace(/\{(\d+)\}/g, (_, index) => String(args[Number(index)]));

const cleaned = rail.excerpt('## 标题\n[链接](https://example.com) ![图片](x.png) <b>正文</b> `code`', 200);
assert.ok(cleaned.includes('标题'));
assert.ok(cleaned.includes('链接'));
assert.ok(!cleaned.includes('https://'));
assert.ok(!cleaned.includes('<b>'));
assert.equal(rail.excerpt('x'.repeat(1000000), 360).length, 360, 'summary source copies and output must stay bounded');

const session = {
  runs: [
    {
      id: 'r1', prompt: '# 修复会话摘要\n第二行', status: 'completed', created: '2026-12-08T01:00:00Z', toolUses: [{id: 'call'}],
      steps: [
        {content: '较早回答'},
        {outputSegments: [{content: '中间回答'}, {content: '**最终回答**：已完成并验证。'}]},
      ],
    },
    {id: 'r2', prompt: '无正文任务', status: 'failed', toolUses: [{id: 'a'}, {id: 'b'}], steps: []},
    {id: 'r3', prompt: '', status: 'running', steps: []},
  ],
  messages: [],
};
const entries = rail.buildEntries(session, t);
assert.equal(entries.length, 3);
assert.equal(entries[0].title, '修复会话摘要');
assert.ok(entries[0].body.includes('最终回答：已完成并验证。'), 'latest answer should drive the summary');
assert.ok(!entries[0].body.includes('中间回答'));
assert.equal(entries[1].body, '未返回回答（已完成 2 次工具调用）');
assert.equal(entries[1].status, 'failed');
assert.equal(entries[2].title, '第 3 轮');
assert.equal(entries[2].body, '暂无文字输出');
assert.deepEqual(entries.map(entry => entry.targetIndex), [0, 1, 2], 'entries must retain their timeline article mapping');

const many = rail.buildEntries({runs: Array.from({length: 131}, (_, index) => ({id: `run-${index}`, prompt: `任务 ${index}`, steps: [{content: `回答 ${index}`}]}))}, t);
assert.equal(many.length, rail.MAX_ENTRIES, 'large sessions must keep a bounded navigation model');
assert.equal(many[0].title, '任务 0');
assert.equal(many.at(-1).title, '任务 130', 'sampling must retain the latest turn');

const app = fs.readFileSync('internal/server/web/app.ts', 'utf8');
assert.ok(app.includes('window.AideSessionSummaryRail?.render({'));
assert.ok(app.includes("c.scrollTo({top: Math.max(0, top), behavior: 'instant'})"), 'long-distance summary navigation must arrive before its highlight expires');
assert.ok(app.includes('state.autoScroll = false;'), 'summary navigation must cancel automatic bottom following');
assert.ok(app.includes("article.classList.add('summary-target')"));
const html = fs.readFileSync('internal/server/web/index.html', 'utf8');
assert.ok(html.includes('/session-summary-rail.css?v=2'));
assert.ok(html.includes('/session-summary-rail.js?v=2'));
const css = fs.readFileSync('internal/server/web/session-summary-rail.css', 'utf8');
assert.ok(css.includes('@media(max-width:720px)'));
assert.ok(css.includes('margin:0 auto'), 'summary bars must stay centered in their rail');
assert.ok(css.includes('opacity:var(--summary-depth,.36)'), 'unselected bars must use distance-based color depth');
const source = fs.readFileSync('internal/server/web/session-summary-rail.ts', 'utf8');
assert.ok(source.includes('const maxDistance = Math.max(next, markers.length - 1 - next, 1)'));
assert.ok(source.includes("marker.style.setProperty('--summary-depth', depth.toFixed(3))"), 'selection changes must refresh the depth gradient');
const generated = fs.readFileSync('internal/server/web/session-summary-rail.js', 'utf8');
assert.ok(!generated.includes('.innerHTML'), 'conversation content must only enter text nodes, never new HTML');
console.log('PASS session summary excerpts, latest-answer selection, bounded navigation and safe rendering');
