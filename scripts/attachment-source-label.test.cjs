const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

const source = require('./fixtures/app-source.cjs').readAppSource();
const start = source.indexOf('function renderAttachments() {');
const end = source.indexOf('\nasync function loadFiles', start);
assert.ok(start >= 0 && end > start, 'renderAttachments definition must remain extractable');

const host = {children: [], addEventListener() {}, replaceChildren(...children) { this.children = children; }, append(...children) { this.children.push(...children); }};
const elements = new Map([['attachment-chips', host]]);
const state = {promptQuotes:[], sources: [{id: 'docs-a', name: 'Design docs'}], attachments: [
  {root: 'source', source: 'docs-a', path: '/shared/readme.md'},
  {root: 'source', source: 'missing-source', path: '/shared/readme.md', directory: true},
  {root: 'workspace', path: 'readme.md'},
]};
function el(tag, className, text) {
  return {tag, className, textContent: String(text || ''), attrs: {}, children: [], title: '',
    append(...children) { this.children.push(...children); },
    setAttribute(name, value) { this.attrs[name] = value; }};
}
const fileTile = source.slice(source.indexOf('function fileAttachmentTile('), source.indexOf('function renderSessionQuoteInput('));
const context = {
  document:{createElementNS:(_ns,tag)=>({...el(tag),classList:{add(){}}})},
  state, el, $: id => elements.get(id), action: fn => fn, scheduleChatRecovery() {}, scheduleContextPreview() {},
  t: (key, ...args) => key.replace(/\{(\d+)\}/g, (_match, index) => args[Number(index)] ?? _match),
};
vm.runInNewContext('let attachmentThumbnailQueue=null, attachmentThumbnailKeys=[], attachmentScrollBound=false; function thumbnailService(){return null;} function addAttachmentThumbnail(){}\n' + fileTile + source.slice(start, end) + '\nrenderAttachments();', context);

assert.equal(host.children.length, 3);
const [known, missing, workspace] = host.children;
assert.equal(known.children[0].title,'预览附件 readme.md · 引用源 · Design docs · /shared/readme.md');
assert.equal(known.children[0].children[0].children[1].children[0].textContent,'readme.md');
assert.equal(known.children[1].attrs['aria-label'],'移除附件 引用源 · Design docs · /shared/readme.md');
assert.equal(missing.children[0].title,'浏览附件目录 readme.md · 引用源 · missing-source · /shared/readme.md');
assert.equal(missing.children[0].children[0].children[1].children[1].textContent,'目录 · missing-source');
assert.equal(missing.children[1].attrs['aria-label'],'移除附件 引用源 · missing-source · /shared/readme.md');
assert.equal(workspace.children[0].title,'预览附件 readme.md · readme.md');
console.log('PASS shared attachment tiles retain source identity, names and accessible remove buttons');
