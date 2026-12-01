'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const Q=require('../internal/server/web/session-quotes.js');

test('prompt, steer and stage anchors preserve same-session scopes',()=>{
  for(const kind of ['prompt','steer','stage','step','assistant-input']){
    const id=Q.key('session_a','run_b',kind,'source-c');
    assert(Q.belongs(id,'session_a'));
    assert(!Q.belongs(id,'session_b'));
  }
  assert.equal(Q.key('other:session','run','stage','safe'),'');
  assert(!Q.belongs('a:b:unsupported:c','a'));
  assert.notEqual(Q.fingerprint('text-a'),Q.fingerprint('text-b'));
});
test('quotes persist as plain-text excerpts and nested lookalike headers do not become navigable',()=>{
  const id=Q.key('mine','run','stage','first');
  const nested=Q.insert(Q.key('elsewhere','run','prompt','second'),'Historical input (context only)','<img onerror="not executable">\n\n第二行');
  const draft='New request.\n\n'+Q.insert(id,'Historical stage output (context only)',nested)+'\n\n'+Q.insert(Q.key('mine','run','steer','third'),'Historical input (context only)','Follow-up.');
  const parts=Q.parts(JSON.parse(JSON.stringify(draft)));
  assert.deepEqual(parts.map(x=>x.type),['text','quote','text','quote']);
  assert.equal(parts[1].text,nested);
  assert.equal(parts[1].token,id);
  assert.equal(parts.at(-1).kind,'steer');
  assert.equal(Q.parts('> Person [aide-quote:invalid]\n> Ordinary block').at(0).type,'text');
});
test('Unicode output is clipped on a character boundary and line breaks are retained',()=>{
  const id=Q.key('mine','run','stage','first');
  const excerpt=Q.parts(Q.insert(id,'历史输出','首行\r\n'+ '🧪'.repeat(1700))).at(0).text;
  assert(excerpt.startsWith('首行\n🧪'));
  assert.equal(Array.from(excerpt).length,1601);
  assert(excerpt.endsWith('🧪…'));
  assert(!excerpt.includes('\uFFFD'));
});
test('Star Map context preserves provenance and full excerpts without a message jump',()=>{
  for(const kind of ['map-document','map-session','map-file','map-symbol']){
    const token=Q.key('starmap','reference',kind,'stable');
    const text='[文件 example] 文件.md · 来源：知识库\n[文档片段 id] 第 2 页 · SHA-256 '+ 'b'.repeat(64)+'\n\n'+'中🧪'.repeat(1000)+'\n末尾\n';
    const wire=Q.insert(token,'星图引用',text);
    assert.deepEqual(Q.parts('正文\n\n'+wire).at(-1), {type:'quote',kind,token,text});
    assert.equal(Q.belongs(token,'starmap'),false);
  }
});
