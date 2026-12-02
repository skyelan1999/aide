'use strict';
const assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm');
const history=fs.readFileSync('internal/server/web/markdown-history.js','utf8');
function element(tag){
 return {tag,children:[],text:'',append(node){this.children.push(node);},set textContent(v){this.text=String(v);this.children=[];},
  get textContent(){return this.text+this.children.map(n=>n.textContent).join('');}};
}
const document={createElement:element,createTextNode:text=>({tag:'#text',textContent:text})};
const context=vm.createContext({document});
vm.runInContext(history.slice(history.indexOf(' function lineDiff('),history.indexOf(' function bind(')),context);
const compare=(a,b)=>JSON.parse(JSON.stringify(context.lineDiff(a,b)));
const edits=(row,side)=>row.inline?.[side].filter(p=>p.changed).map(p=>p.text);
let rows=compare('温度:冷; 状态:关\n保持','温度:暖; 状态:开\n保持');
assert.deepEqual(edits(rows[0],'before'),['冷','关']);
assert.deepEqual(edits(rows[0],'after'),['暖','开']);
assert.equal(rows[1].kind,'equal');
assert.equal(rows[1].inline,undefined);
rows=compare('a = 1','a\t= 1');
assert.deepEqual(edits(rows[0],'before'),[' ']);
assert.deepEqual(edits(rows[0],'after'),['\t']);
rows=compare('API=v1.2','API=v12');
assert.deepEqual(edits(rows[0],'before'),['.']);
assert.deepEqual(edits(rows[0],'after'),[]);
rows=compare('keep\nremoved','keep');
assert.equal(rows[1].kind,'removed');
assert.equal(rows[1].inline,undefined);
rows=compare('keep','keep\nadded');
assert.equal(rows[1].kind,'added');
assert.equal(rows[1].inline,undefined);
rows=compare('A👩🏽‍💻éB','A👨🏾‍💻öB');
assert.deepEqual(edits(rows[0],'before'),['👩🏽‍💻é']);
assert.deepEqual(edits(rows[0],'after'),['👨🏾‍💻ö']);
rows=compare('<i>旧</i>','<i>新</i>');
const pre=element('pre');
context.renderDiff(pre,rows,'before');
assert.equal(pre.textContent,'<i>旧</i>');
assert.equal(pre.children[0].className,'md-history-line md-history-line-changed');
assert.deepEqual(pre.children[0].children.map(n=>n.tag),['#text','span','#text']);
assert.equal(pre.children[0].children[1].className,'md-history-inline md-history-inline-removed');
const over='a'.repeat(5000);
rows=compare(over+'x',over+'y');
assert.equal(rows[0].inline,undefined);
assert.equal(rows[0].before,over+'x');
rows=compare('a'.repeat(400),'b'.repeat(400));
assert.equal(rows[0].inline,undefined,'single-row matrix cap');
rows=compare('a'.repeat(230)+'\n'+('a'.repeat(230)+'\n').repeat(23),('b'.repeat(230)+'\n').repeat(24));
assert.ok(rows.some(r=>r.inline));
assert.ok(rows.some(r=>r.kind==='changed'&&!r.inline),'shared comparison matrix cap');
assert.equal(rows.filter(r=>r.kind==='changed').length,24);
rows=compare(('a a a a a a\n').repeat(1000),('b b b b b b\n').repeat(1000));
const parts=rows.flatMap(r=>r.inline?[...r.inline.before,...r.inline.after]:[]).length;
assert.ok(parts>11000&&parts<=12000,'inline DOM respects its own budget');
assert.ok(rows.some(r=>r.kind==='changed'&&!r.inline),'unprocessed rows remain readable');
const left=('old\n').repeat(505)+'same tail',right=('new\n').repeat(500)+'same tail';
rows=compare(left,right);
assert.equal(rows.filter(r=>r.kind!=='added').map(r=>r.before).join('\n'),left);
assert.equal(rows.filter(r=>r.kind!=='removed').map(r=>r.after).join('\n'),right);

// Reconstruct exact input and identical common subsequences for a mixed case.
for(const [a,b] of [['a😀, 甲!','a😎,\t甲?'],[' prefix','prefix'],['left','left\nextra'],['A👩🏽‍💻B','A👨🏾‍💻B']]){
 for(const row of compare(a,b)){
  if(!row.inline)continue;
  for(const side of ['before','after'])assert.equal(row.inline[side].map(x=>x.text).join(''),row[side]);
  assert.equal(...['before','after'].map(side=>row.inline[side].filter(x=>!x.changed).map(x=>x.text).join('')));
 }
}
console.log('History inline diff: exact snippets, grapheme clusters, whitespace, punctuation, unpaired rows, escaped rendering and work caps passed');
