'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const vm=require('node:vm');
const fs=require('node:fs');
const {randomUUID}=require('node:crypto');
const path=require('node:path');

function fixture(){
 const channels=new Map();
 class Channel{
  constructor(name){this.name=name;this.closed=false;if(!channels.has(name))channels.set(name,new Set());channels.get(name).add(this);}
  postMessage(data){for(const other of channels.get(this.name)||[])if(other!==this&&!other.closed)queueMicrotask(()=>{if(!other.closed)other.onmessage?.({data});});}
  close(){this.closed=true;channels.get(this.name)?.delete(this);}
 }
 const opened=[],window={open:url=>{opened.push(url);return {opener:{}};}};
 const context={window,location:{origin:'https://localhost',pathname:'/',search:'',hash:''},
  navigator:{userActivation:{isActive:true}},BroadcastChannel:Channel,crypto:{randomUUID},
  URL,URLSearchParams,setTimeout,clearTimeout,setInterval:()=>0,clearInterval,console};
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/server/web/workbench-markdown.js'),'utf8'),context);
 return {api:window.AideWorkbenchMarkdown,Channel,opened};
}
const flush=()=>new Promise(resolve=>setImmediate(resolve));

test('temporary pages validate scope, version and explicit application',async()=>{
 const f=fixture(),events=[];let valid=true,closed=false;
 const session=f.api.create({title:'Document',markdown:'# One',scope:'workspace',valid:()=>valid,
  emit:e=>events.push(e),fallback:()=>assert.fail('unexpected fallback'),closed:()=>closed=true});
 const client=new f.Channel('aide-workbench-markdown-'+session.id),messages=[];
 client.onmessage=e=>messages.push(e.data);
 try{
  assert.equal(session.opened,true);assert.equal(f.opened.length,1);
  assert(!f.opened[0].includes('One'));assert.match(f.opened[0],/^https:\/\/localhost\/workbench-markdown\/#workbenchMarkdown=[a-f0-9]{32}$/);
  client.postMessage({type:'hello',scope:'other'});await flush();assert.equal(messages.pop().type,'unavailable');
  client.postMessage({type:'hello',scope:'workspace'});await flush();assert.equal(messages.pop().markdown,'# One');
  const request='a'.repeat(32);
  client.postMessage({type:'apply',scope:'workspace',request,version:9,markdown:'# Two'});await flush();
  assert.equal(messages.pop().ok,false);assert.equal(events.length,0);
  client.postMessage({type:'apply',scope:'workspace',request,version:0,markdown:'# Two'});await flush();
  assert.equal(events[0].markdown,'# Two');assert.equal(session.reply('b'.repeat(32),true,''),false);
  assert.equal(session.reply(request,true,''),true);await flush();assert.equal(messages.pop().version,1);
  client.postMessage({type:'hello',scope:'workspace'});await flush();assert.equal(messages.pop().markdown,'# Two');
  valid=false;client.postMessage({type:'ping',scope:'workspace'});await flush();assert.equal(messages.pop().type,'closed');assert(closed);
 }finally{session.close();client.close();}
});

test('large documents open without truncation and invalid sessions are rejected',async()=>{
 const f=fixture(),markdown='方案'.repeat(700000),base={title:'Document',markdown,scope:'workspace',valid:()=>true,fallback:()=>{}};
 assert.throws(()=>f.api.create({...base,markdown:null}));
 assert.throws(()=>f.api.create({...base,valid:()=>false}));
 const session=f.api.create(base),client=new f.Channel('aide-workbench-markdown-'+session.id);
 let state;client.onmessage=e=>state=e.data;
 try{client.postMessage({type:'hello',scope:'workspace'});await flush();assert.equal(state.markdown,markdown);}
 finally{session.close();client.close();}
});

test('attachment operations stay in the authorized session and reject traversal',async()=>{
 const f=fixture(),events=[],session=f.api.create({title:'Root',path:'architecture.md',markdown:'# Root',assets:true,
  scope:'workspace',valid:()=>true,emit:e=>events.push(e),fallback:()=>{}});
 const client=new f.Channel('aide-workbench-markdown-'+session.id),messages=[];
 client.onmessage=e=>messages.push(e.data);
 const request='a'.repeat(32);
 try{
  client.postMessage({type:'asset',scope:'other',request,arguments:{op:'begin',path:'architecture.assets/a.png',size:8}});
  await flush();assert.equal(events.length,0);
  client.postMessage({type:'asset',scope:'workspace',request,arguments:{op:'begin',path:'../secret',size:8}});
  await flush();assert.equal(messages.pop().error,'Invalid attachment path');assert.equal(events.length,0);
  client.postMessage({type:'asset',scope:'workspace',request,arguments:{op:'begin',path:'architecture.assets/a.png',size:8}});
  await flush();assert.equal(events[0].event,'markdown.asset');
  assert.equal(session.assetReply('b'.repeat(32),{}),false);
  assert.equal(session.assetReply(request,{id:'x'}),true);await flush();
  assert.equal(messages.pop().result.id,'x');assert.equal(session.assetReply(request,{}),false);
 }finally{session.close();client.close();}
});

test('the editor route is available before app startup',()=>{
 const html=fs.readFileSync(path.join(__dirname,'../internal/server/web/index.html'),'utf8');
 const editor=html.indexOf('src="/workbench-markdown.js?');
 const app=html.indexOf('src="/app.js?');
 assert(editor>=0&&app>editor);
});

test('linked documents resolve within the bundle and apply independently',async()=>{
 const f=fixture(),events=[];
 const docs=[{path:'architecture.md',title:'Root',markdown:'# Root'},
  {path:'modules/gateway/README.md',title:'Gateway',markdown:'# Gateway'}];
 const session=f.api.create({title:'Root',markdown:'# Root',path:'architecture.md',documents:docs,scope:'workspace',
  valid:()=>true,emit:e=>events.push(e),fallback:()=>{}});
 const client=new f.Channel('aide-workbench-markdown-'+session.id),messages=[];
 client.onmessage=e=>messages.push(e.data);
 try{
  assert.equal(f.api.resolveDocumentLink('modules/gateway/README.md','../../architecture.md#overview').path,'architecture.md');
  for(const href of ['../../../secret.md','https://example.com/a.md','//host/a.md','%2e%2e/%2e%2e/%2e%2e/x.md','file:///x.md','a%5cb.md'])
   assert.equal(f.api.resolveDocumentLink('modules/gateway/README.md',href),null,href);
  client.postMessage({type:'hello',scope:'workspace'});await flush();assert.equal(messages.pop().documents.length,2);
  const request='c'.repeat(32);
  client.postMessage({type:'apply',scope:'workspace',request,version:0,documentPath:'other.md',markdown:'bad'});
  await flush();assert.equal(messages.pop().ok,false);assert.equal(events.length,0);
  client.postMessage({type:'apply',scope:'workspace',request,version:0,documentPath:docs[1].path,markdown:'# Updated'});
  await flush();assert.equal(events[0].documentPath,docs[1].path);
  assert(session.reply(request,true,''));await flush();assert.equal(messages.pop().version,1);
  client.postMessage({type:'hello',scope:'workspace'});await flush();const state=messages.pop();
  assert.equal(state.markdown,'# Root');assert.equal(state.documents[1].markdown,'# Updated');
 }finally{session.close();client.close();}
});

test('linked bundles reject duplicate, unsafe and mismatched paths',()=>{
 const f=fixture(),base={title:'Root',markdown:'# Root',path:'architecture.md',scope:'workspace',valid:()=>true,fallback:()=>{}};
 const doc={path:'architecture.md',title:'Root',markdown:'# Root'};
 for(const documents of [[doc,doc],[{...doc,path:'../architecture.md'}],[{...doc,markdown:'other'}]])
  assert.throws(()=>f.api.create({...base,documents}));
});
