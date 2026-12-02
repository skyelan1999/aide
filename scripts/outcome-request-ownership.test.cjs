'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Element{constructor(tag){this.tagName=tag;this.children=[];this.isConnected=true;this.disabled=false;this.open=false;this.textContent='';}append(...items){this.children.push(...items);}replaceChildren(...items){this.children=items;}setAttribute(){}querySelector(){return null;}scrollIntoView(){}}
const all=root=>[root,...root.children.flatMap(all)],defer=()=>{let resolve,reject;const promise=new Promise((a,b)=>{resolve=a;reject=b});return {promise,resolve,reject}};
const page=(snapshot,offset=0,status='running')=>({snapshot,taskId:'r',goal:'Goal-'+snapshot,status,mode:'chat',outputs:[],summary:{files:0,executions:3},files:[],executions:[{id:'E'+offset,tool:'read_file',digest:snapshot+offset,preview:snapshot+offset}],verification:[],gaps:[],release:{message:'recorded',importJSONBudget:150000},page:{filesMore:false,executionsMore:offset<2,fileNext:0,executionNext:offset+1}});
function setup(){const content=new Element('div'),timers=new Map(),callbacks=[],calls=[],errors=[];let seq=0,respond=async()=>page('A');const c={window:{addEventListener(){}},document:{createElement:t=>new Element(t)},setInterval(fn){timers.set(++seq,fn);callbacks.push(fn);return seq},clearInterval(id){timers.delete(id)},setTimeout(){},encodeURIComponent,TextDecoder,matchMedia:()=>({matches:true})};vm.runInNewContext(fs.readFileSync(process.argv[2]||'internal/server/web/task-outcome.js','utf8'),c);
 const api=async(path,init)=>{calls.push(path);return respond(path,init)};const options={sessionId:'s',runId:'r',api,t:x=>x,blocked:()=>false,error:e=>errors.push(e)};
 return {content,timers,callbacks,calls,errors,c,options,set:fn=>respond=fn,mount:()=>c.window.AideTaskOutcome.mount(content,options),button:text=>all(content).find(e=>e.tagName==='button'&&e.textContent===text),text:()=>all(content).map(e=>e.textContent).join('\n')};}
async function oldPollAfterReload(){const h=setup();await h.mount();h.set(async()=>page('A',1));await h.button('加载更多成果记录').onclick();const old=defer();h.set(()=>old.promise);const poll=h.callbacks[0]();h.set(async()=>{const e=Error('changed');e.status=409;throw e});await h.button('加载更多成果记录').onclick();h.set(async()=>page('C',0,'completed'));await h.button('重新加载成果记录').onclick();assert.equal(h.button('加载更多成果记录').disabled,false,'reload must restore pagination control');old.resolve(page('B'));await poll;assert.ok(h.text().includes('Goal-C'),'old in-flight poll cannot roll refreshed C back to B');assert.ok(!h.text().includes('Goal-B'));assert.equal(h.timers.size,0);}
async function oldMoreAfterReload(){const h=setup();await h.mount();h.set(async()=>page('A',1));await h.button('加载更多成果记录').onclick();const old=defer();h.set(()=>old.promise);const more=h.button('加载更多成果记录').onclick();h.set(async()=>page('B'));await h.callbacks[0]();h.set(async()=>page('C',0,'completed'));await h.button('重新加载成果记录').onclick();old.resolve(page('A',2));await more;assert.ok(h.text().includes('Goal-C'));assert.equal(h.button('导出成果 JSON').disabled,false,'old page cannot mark fresh C stale');}
async function oldMoreAfterFirstPagePoll(error){const h=setup();await h.mount();const old=defer();h.set(()=>old.promise);const more=h.button('加载更多成果记录').onclick();h.set(async()=>page('B'));await h.callbacks[0]();if(error){const e=Error('changed');e.status=409;old.reject(e)}else old.resolve(page('A',1));await more;assert.ok(h.text().includes('Goal-B'));assert.equal(h.button('导出成果 JSON').disabled,false,'discard obsolete page, preserve current first-page snapshot');}
async function duplicatePage(){const h=setup();await h.mount();const old=defer();h.set(()=>old.promise);const more=h.button('加载更多成果记录').onclick();const n=h.calls.length;const duplicate=h.button('加载更多成果记录').onclick();assert.equal(h.calls.length,n,'one page request at a time');await duplicate;old.resolve(page('A',1));await more;assert.equal(h.button('加载更多成果记录').disabled,false,'next page becomes available after response');assert.equal(all(h.content).filter(e=>e.className==='outcome-execution').length,2);}
async function evidenceAfterReload(){const h=setup();await h.mount();const old=defer();h.set(()=>old.promise);const evidence=h.button('查看原始证据').onclick();h.set(async()=>{const e=Error('changed');e.status=409;throw e});await h.button('加载更多成果记录').onclick();h.set(async()=>page('C',0,'completed'));await h.button('重新加载成果记录').onclick();old.resolve({tool:'read_file',args:'old arguments',result:'OLD-EVIDENCE',digest:'A0'});await evidence;assert.ok(!h.text().includes('OLD-EVIDENCE'),'raw evidence belongs to its requested snapshot');}
async function ownedClose(){const h=setup();const first=await h.mount();const second=await h.mount();first.close();assert.equal(h.timers.size,1,'old mounted handle closes only its own view');h.set(async()=>page('C',0,'completed'));await h.callbacks[1]();assert.ok(h.text().includes('Goal-C'));second.close();}
async function disconnectedTimer(){const h=setup();await h.mount();h.content.isConnected=false;const n=h.calls.length;await h.callbacks[0]();assert.equal(h.calls.length,n);assert.equal(h.timers.size,0,'disconnect clears timer rather than spinning');}
async function oldPollCannotReleaseNewOwner(){const h=setup();await h.mount();h.set(async()=>page('A',1));await h.button('加载更多成果记录').onclick();const old=defer();h.set(()=>old.promise);const oldPoll=h.callbacks[0]();h.set(async()=>{const e=Error('changed');e.status=409;throw e});await h.button('加载更多成果记录').onclick();h.set(async()=>page('C'));await h.button('重新加载成果记录').onclick();const newer=defer();h.set(()=>newer.promise);const newPoll=h.callbacks[1]();old.resolve(page('B'));await oldPoll;const count=h.calls.length;await h.callbacks[1]();assert.equal(h.calls.length,count,'old finally cannot clear a newer polling owner');newer.resolve(page('D',0,'completed'));await newPoll;assert.ok(h.text().includes('Goal-D'));}
async function closedReloadCannotFetch(){const h=setup();await h.mount();h.set(async()=>{const e=Error('changed');e.status=409;throw e});await h.button('加载更多成果记录').onclick();const oldReload=h.button('重新加载成果记录');h.set(async()=>page('C'));await h.mount();const count=h.calls.length;await oldReload.onclick();assert.equal(h.calls.length,count,'detached reload control cannot fetch old records');assert.ok(h.text().includes('Goal-C'));}
async function formattedReleaseReceipt(){
 const h=setup();let posted=null;
 h.set(async(path,init)=>{if(path.endsWith('/releases')){posted=JSON.parse(init.body);return {recorded:true};}return page(posted?'B':'A',0,'completed');});
 await h.mount();
 const input=all(h.content).find(e=>e.tagName==='input'&&e.type==='file');
 const receipt={schema:1,name:'中文 \\ " escaped  spaces'};
 const raw=JSON.stringify(receipt).replace('{','{\n'+' '.repeat(300000)); // Raw formatting may exceed even the normalized JSON budget.
 input.files=[new Blob([raw])];
 await input.onchange();
 assert.equal(h.errors.length,0);
 assert.equal(posted,null,'file selection must not cause a POST');
 await h.button('确认导入发布记录').onclick();
 assert.deepEqual(posted,{snapshot:'A',receipt},'preserve whitespace inside strings and UTF-8 data');
}
async function invalidOrOversizedReleaseReceipt(){
 const h=setup();h.set(async()=>page('A',0,'completed'));await h.mount();
 const input=all(h.content).find(e=>e.tagName==='input'&&e.type==='file');
 input.files=[new Blob(['{"schema":1 2}'])];
 await input.onchange();
 assert.equal(h.errors.length,1,'whitespace normalization cannot join malformed tokens');
 input.files=[new Blob(['{"schema":1,"junk":"','x'.repeat(256*1024),'"}'])];
 await input.onchange();
 assert.equal(h.errors.at(-1),'发布记录的 JSON 数据超过处理预算');
 assert.equal(h.button('确认导入发布记录'),undefined);
 assert.ok(!h.calls.some(path=>path.endsWith('/releases')));
}
const tests={formattedReleaseReceipt,invalidOrOversizedReleaseReceipt,closedReloadCannotFetch,oldPollCannotReleaseNewOwner,oldPollAfterReload,oldMoreAfterReload,oldPage:()=>oldMoreAfterFirstPagePoll(false),old409:()=>oldMoreAfterFirstPagePoll(true),duplicatePage,evidenceAfterReload,ownedClose,disconnectedTimer};
(async()=>{for(const [name,test]of Object.entries(tests)){if(process.argv[3]&&process.argv[3]!==name)continue;await test();console.log('PASS',name)}})().catch(e=>{console.error(e);process.exitCode=1});
