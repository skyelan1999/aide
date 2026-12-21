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

test('invalid or oversized documents cannot open a page',()=>{
 const f=fixture(),base={title:'Document',markdown:'',scope:'workspace',valid:()=>true,fallback:()=>{}};
 assert.throws(()=>f.api.create({...base,markdown:'x'.repeat(131073)}));
 assert.throws(()=>f.api.create({...base,valid:()=>false}));
 assert.equal(f.opened.length,0);
});

test('the editor route is available before app startup',()=>{
 const html=fs.readFileSync(path.join(__dirname,'../internal/server/web/index.html'),'utf8');
 const editor=html.indexOf('src="/workbench-markdown.js?');
 const app=html.indexOf('src="/app.js?');
 assert(editor>=0&&app>editor);
});
