'use strict';
const vm = require('node:vm');
const assert = require('node:assert/strict');
const src = require('./fixtures/app-source.cjs').readAppSource();
function fn(name) { const start = src.indexOf('function ' + name + '('); return src.slice(start, src.indexOf('\n}', start) + 2); }
class Node {
  constructor(tag = 'div', cls = '', text = '') { this.tag = tag; this.className = cls; this.textContent = text; this.children = []; this.open = false; this.dataset={}; this.events={}; }
  append(...nodes) { this.children.push(...nodes); }
  setAttribute() {}
  addEventListener(event,callback) { this.events[event]=callback; }
}
const context = {
  el: (...args) => new Node(...args),
  t: (text, ...args) => String(text).replace(/\{(\d+)\}/g, (_, index) => args[index]),
};
vm.createContext(context);
vm.runInContext(['approvalReviewHeadline', 'renderApprovalPurpose', 'renderFileApprovalPurpose', 'renderApprovalReviews'].map(fn).join('\n'), context);
const all = (node, tag) => node.children.flatMap(child => [...(child.tag === tag ? [child] : []), ...all(child, tag)]);
const reviews = [
  {status:'approved', reason:'读取当前目录，不会修改文件。', command:'pwd', source:'model', at:'2026-12-08T08:00:00Z', workspace:'aide', root:{containerAbs:'/workspace/aide'}, approvalPurpose:{goal:'确认工作目录', reason:'避免读取错误路径'}},
  {status:'confirmed', reason:'你已允许这次写入。', command:'printf ok > result.txt', source:'human'},
  {status:'manual', reason:'覆盖现有文件需要你决定。', command:'cp draft.txt final.txt', source:'model'},
  {status:'approved', reason:'按既有授权执行。', command:'git status --short', source:'remembered', ruleId:'rule-123'},
  {status:'declined', reason:'这次命令未执行。', command:'rm unwanted.txt', source:'system'},
];
assert.equal(context.approvalReviewHeadline({status:'confirmed',source:'session_full_auto'}),'已自动放行');
assert.equal(context.approvalReviewHeadline({status:'recommended'}),'我建议应用这些文件修改');
const box = new Node();
context.renderApprovalReviews({id:'r',approvalReviews:reviews}, box);
const outer = box.children[0];
assert.equal(outer.className, 'approval-reviews');
assert.equal(outer.open, false, 'approval history stays collapsed by default');
assert(all(outer, 'summary').some(node => node.textContent === '我帮你把关 · 5 项记录'));
assert.equal(outer.children.length,1,'only summary is built until the user opens approval records');
outer.open=true;outer.events.toggle();outer.events.toggle();
const reopened=context.renderApprovalReviews({id:'r',approvalReviews:reviews},new Node(),new Set([outer.dataset.key]));
assert(reopened.open && all(reopened,'pre').length,'a poll preserves the open log');
assert(all(outer, 'p').some(node => node.textContent === '常规操作我会直接处理；需要你决定时，我会告诉你。'));
const recent = outer.children.filter(node => node.className === 'approval-review');
assert.equal(recent.length, 3, 'only three recent conclusions appear before expanding older history');
assert.equal(recent[0].children[0].textContent, '这次不执行');
assert.equal(recent[1].children[0].textContent, '按你之前的授权执行');
assert.equal(recent[2].children[0].textContent, '这一步需要你确认');
assert(!recent[0].children.some(node => node.tag === 'pre'), 'command is not part of the concise conclusion');
const audit = recent[0].children.find(node => node.className === 'approval-review-detail');
assert(audit && !audit.open, 'operation and audit details are available but collapsed');
assert(all(audit, 'pre').some(node => node.textContent === 'rm unwanted.txt'));
const older = outer.children.find(node => node.className === 'approval-review-older');
assert(older && !older.open);
assert(all(older, 'summary').some(node => node.textContent === '查看更早 2 条记录'));
assert.equal(older.children.filter(node => node.className === 'approval-review').length, 2, 'older records remain accessible');
assert(all(outer, 'small').some(node => node.textContent === '系统'), 'local decisions identify their source');
assert(all(outer, 'code').some(node => node.textContent === 'rule-123'), 'grant identity is preserved in audit details');
assert(all(outer, 'section').some(node => node.className.includes('approval-purpose')), 'operation purpose is preserved in audit details');
assert(all(outer, 'small').some(node => node.textContent === '审批结果不代表操作已成功，执行情况以任务回执为准。'));
console.log('Assisted approval display PASS: friendly status, three recent conclusions, on-demand commands, audit metadata and older history');
