'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {readAppSource,sourceIndex}=require('./fixtures/app-source.cjs');
const source=process.argv[2]?fs.readFileSync(process.argv[2],'utf8'):readAppSource();
function excerpt(start,end){const a=sourceIndex(source,start),b=sourceIndex(source,end,a);return source.slice(a,b);}
function deferred(){let resolve,reject;const promise=new Promise((a,b)=>{resolve=a;reject=b;});return {promise,resolve,reject};}
function findNode(root,predicate){
 if(predicate(root))return root;
 for(const child of root.children){
  const found=findNode(child,predicate);
  if(found)return found;
 }
 return null;
}
function node(tag='div',cls='',text=''){
 const classes=new Set(cls.split(' '));return {tag,children:[],parentNode:null,dataset:{},attributes:{},style:{},textContent:text,classList:{contains:c=>classes.has(c),toggle(c,value){if(value===undefined)value=!classes.has(c);if(value)classes.add(c);else classes.delete(c);return value;}},
 get firstChild(){return this.children[0]||null;},get nextSibling(){if(!this.parentNode)return null;const siblings=this.parentNode.children,index=siblings.indexOf(this);return index>=0?siblings[index+1]||null:null;},
 contains(target){return !!target && !!findNode(this,child=>child===target);},
 append(...items){for(const item of items){const children=item.tag==='fragment'?[...item.children]:[item];for(const child of children){if(child.parentNode)child.parentNode.removeChild(child);child.parentNode=this;this.children.push(child);}if(item.tag==='fragment')item.children=[];}},
 insertBefore(item,reference){const children=item.tag==='fragment'?[...item.children]:[item];let index=reference?this.children.indexOf(reference):this.children.length;if(index<0)throw new Error('reference node is not a child');for(const child of children){if(child.parentNode){const previous=child.parentNode;const previousIndex=previous.children.indexOf(child);if(previousIndex>=0){previous.children.splice(previousIndex,1);if(previous===this&&previousIndex<index)index--;}}child.parentNode=this;this.children.splice(index++,0,child);}if(item.tag==='fragment')item.children=[];return item;},
 removeChild(child){const index=this.children.indexOf(child);if(index<0)throw new Error('node is not a child');this.children.splice(index,1);child.parentNode=null;return child;},
 replaceChild(replacement,old){const index=this.children.indexOf(old);if(index<0)throw new Error('node is not a child');if(replacement.parentNode)replacement.parentNode.removeChild(replacement);const current=this.children.indexOf(old);this.children[current]=replacement;replacement.parentNode=this;old.parentNode=null;return old;},
 addEventListener(){},replaceChildren(...items){this.paints=(this.paints||0)+1;for(const child of this.children)child.parentNode=null;this.children=[];this.append(...items);},setAttribute(k,v){this.attributes[k]=v;},removeAttribute(k){delete this.attributes[k];},focus(){this.focused=true;}};
}
async function settings(){
 const nodes=Object.fromEntries(['settings-sheet','settings-backdrop','settings-sheet-close','settings-content','settings-nav'].map(k=>[k,node()]));let request=deferred(),requests=0,renders=0,frames=[];
 const c={flushSettingsAutosaves:async()=>{},cleanupSettingsRefreshers(){},settingsPanel:{schema:null,refreshers:[],trigger:null},$:id=>nodes[id],document:{querySelectorAll:()=>[]},closeTrajectory(){},t:x=>x,el:node,fetch:()=>{requests++;return request.promise;},renderSettingsSheet(){renders++;},requestAnimationFrame:fn=>frames.push(fn)};vm.createContext(c);
 vm.runInContext(excerpt('async function loadSettingsSchema() {','function renderSegmentedControl('),c);vm.runInContext(excerpt('function setSettingsOpen(open) {','function bindSettingsTrigger('),c);
 const first=c.openSettingsSheet();assert.equal(nodes['settings-sheet'].classList.contains('open'),true,'settings must open before schema download');assert.equal(nodes['settings-content'].attributes['aria-busy'],'true');assert.equal(renders,0);
 c.closeSettingsSheet();const second=c.openSettingsSheet();assert.equal(requests,1,'overlapping opens share one schema fetch');request.resolve({ok:true,json:async()=>({sections:[]})});await Promise.all([first,second]);assert.equal(renders,1,'closed predecessor cannot render into a newer opening');assert.equal(nodes['settings-content'].attributes['aria-busy'],undefined);
 c.closeSettingsSheet();for(const fn of frames)fn();await c.openSettingsSheet();assert.equal(requests,1,'cached schema opens without new network');assert.equal(renders,2);
 c.settingsPanel.schema=null;c.closeSettingsSheet();request=deferred();const failed=c.openSettingsSheet();request.resolve({ok:false});await assert.rejects(failed);assert.equal(nodes['settings-sheet'].classList.contains('open'),true);assert.equal(nodes['settings-content'].attributes['aria-busy'],undefined);request=deferred();const retry=c.openSettingsSheet();request.resolve({ok:true,json:async()=>({sections:[]})});await retry;assert.equal(requests,3,'failed schema download can be retried');
 console.log('PASS settings immediate visibility, loading/failure, fetch deduplication, close/reopen ownership and cached opening');
}
async function sessions(){
 const list=node(),header=node(),requests=[];let scope='A',reply=null,prefill='';const state={token:'test',session:{id:'main',title:'新会话'},pendingSessionId:''};
 const doc={activeElement:null,body:node(),querySelectorAll:()=>[],documentElement:{lang:'zh-CN'},createDocumentFragment:()=>node('fragment'),getElementById:id=>findNode(list,child=>child.id===id)};
 const c={state,recoveryScope:()=>scope,subGroupState:{},$:id=>id==='session-title'?header:list,el:node,t:(s,n)=>s.replace('{0}',n),renderAssistantEntry(){},renderSessionCompactionIndicators(){},action:fn=>fn,document:doc,window:{innerWidth:800,innerHeight:600,prompt:(_label,value)=>{prefill=value;return reply;}},leaveUISurface(){},setTimeout(){},api:(url,options)=>{const d=deferred();requests.push({url,options,...d});return d.promise;}};vm.createContext(c);
 vm.runInContext(excerpt('function sessionStatusPresentation','let sessionListRequest='),c);
 vm.runInContext(excerpt('let sessionListRequest=','// 全局 SSE（#60）'),c);
 const active=[{id:'main',number:42,title:'Main',preview:'Latest request',status:'completed',checked:true}],archived=Array.from({length:5},(_,i)=>({id:'sub'+i,parentId:'main',title:i?'Child '+i:'',autoArchived:true}));
 const first=c.loadSessions();requests[0].resolve(active);requests[1].resolve(archived);await first;
 const mainItem=list.children[0],preview=findNode(mainItem,n=>n.textContent==='Latest request');
 assert.equal(header.textContent,'Main');
 assert.ok(preview,'session rows expose the bounded recent prompt preview');
 assert.equal(doc.getElementById('session-select-main').attributes['aria-label'],'#42 Main','virtualized title has an explicit accessible name');
 assert.equal(doc.getElementById('session-select-sub0').attributes['aria-label'],'未命名会话','unnumbered untitled row remains named');
 const toggle=()=>list.children.find(n=>n.children.some(child=>child.textContent.startsWith('子会话'))),more=()=>list.children.find(n=>n.children.some(child=>child.textContent.startsWith('展开全部')));
 assert.equal(list.children.length,6);const before=requests.length;
 doc.activeElement=toggle();toggle().onclick();
 assert.equal(requests.length,before,'collapse must not fetch two lists');assert.equal(list.children.length,2,'collapse paints synchronously');
 assert.ok(toggle().focused,'keyboard focus follows the rebuilt disclosure');
 assert.equal(toggle().attributes['aria-expanded'],'false');
 doc.activeElement=node();toggle().onclick();assert.equal(list.children.length,6);
 assert.equal(toggle().focused,undefined,'external focus stays outside the list');
 more().onclick({stopPropagation(){}});assert.equal(list.children.length,8,'show all children without waiting for network');
 const paints=list.paints;let offset=requests.length;const unchanged=c.loadSessions();requests[offset].resolve(active);requests[offset+1].resolve(archived);await unchanged;assert.equal(list.paints,paints,'identical snapshots preserve existing DOM');
 offset=requests.length;const stale=c.loadSessions(),fresh=c.loadSessions();requests[offset+2].resolve([{...active[0],title:'潮汐来信分集剧本',preview:'做了吗'}]);requests[offset+3].resolve([]);await fresh;const current=list.children[0];requests[offset].resolve(active);requests[offset+1].resolve(archived);await stale;assert.equal(list.children[0],current,'out-of-order response cannot replace newest list');
 assert.equal(header.textContent,'潮汐来信分集剧本','late server title reaches the open header independently of the latest prompt');
 assert.equal(state.session.title,header.textContent);
 assert.equal(current.dataset.sessionTitle,header.textContent);
 assert.ok(findNode(current,n=>n.textContent==='做了吗'),'latest follow-up remains a preview');
 offset=requests.length;const other=c.loadSessions();scope='B';requests[offset].resolve(active);requests[offset+1].resolve(archived);await other;assert.equal(list.children[0],current,'old workspace response discarded');
 offset=requests.length;const oldToken=c.loadSessions();state.token='replacement';requests[offset].resolve(active);requests[offset+1].resolve(archived);await oldToken;assert.equal(list.children[0],current,'old token response discarded');
 state.pendingSessionId='sub1';header.textContent='另一会话';
 offset=requests.length;const crossing=c.loadSessions();requests[offset].resolve(active);requests[offset+1].resolve(archived);await crossing;
 assert.equal(header.textContent,'另一会话','a list response cannot replace the incoming session heading');
 assert.equal(state.session.title,'潮汐来信分集剧本');
 state.pendingSessionId='';
 offset=requests.length;const rename=c.loadSessions();state.session.title='手工项目名';header.textContent=state.session.title;
 requests[offset].resolve(active);requests[offset+1].resolve(archived);await rename;
 assert.equal(header.textContent,'手工项目名','a newer detail rename survives an older list request');
 offset=requests.length;const archivedSelection=c.loadSessions();requests[offset].resolve([]);requests[offset+1].resolve([{id:'main',title:'文档目录清单',preview:'list_files'}]);await archivedSelection;
 assert.equal(state.session.title,'文档目录清单','archived selections receive the same server title');
 const renameButton=()=>{
   const more=doc.getElementById('session-menu-button-main');more.getBoundingClientRect=()=>({right:48,bottom:80,top:56});
   more.onclick({stopPropagation(){}});
   return findNode(doc.body.children.at(-1),n=>n.textContent==='重命名');
 };
 offset=requests.length;const listAgain=c.loadSessions();requests[offset].resolve(active);requests[offset+1].resolve(archived);await listAgain;
 offset=requests.length;await renameButton().onclick();assert.equal(prefill,'Main');assert.equal(requests.length,offset,'cancel does not send a rename');
 reply=' ';await assert.rejects(renameButton().onclick(),/120/);assert.equal(requests.length,offset,'blank name is rejected before sending');
 reply=' 手工项目名 ';const saved=renameButton().onclick();assert.deepEqual(requests[offset].options.method,'PATCH');
 assert.deepEqual(JSON.parse(requests[offset].options.body),{title:'手工项目名'});requests[offset].resolve({});
 await new Promise(resolve=>setImmediate(resolve));
 requests[offset+1].resolve([{...active[0],title:'手工项目名'}]);requests[offset+2].resolve([]);await saved;
 assert.equal(header.textContent,'手工项目名');
 const many=Array.from({length:254},(_,i)=>({id:'s'+i,number:i+1,title:'Session '+(i+1),preview:'preview',status:'paused'}));
 offset=requests.length;const windowed=c.loadSessions();requests[offset].resolve(many);requests[offset+1].resolve([]);await windowed;
 assert.equal(list.children.length,40,'a large workspace mounts only the first sidebar window');
 assert.equal(list.dataset.sessionTotal,'254','windowing retains the full session count');
 list.clientHeight=600;list.scrollTop=3500;list.scrollHeight=4000;list.onscroll();
 assert.equal(list.children.length,80,'approaching the lower edge mounts the next window');
 list.onscroll();assert.equal(list.children.length,120,'further scrolling keeps existing rows and appends more');
 assert.ok(doc.getElementById('session-select-s119'),'newly mounted rows remain fully interactive');
 doc.activeElement=doc.getElementById('session-select-s119');
 offset=requests.length;const refreshed=c.loadSessions();requests[offset].resolve(many.map((s,i)=>i?s:{...s,title:'Updated first'}));requests[offset+1].resolve([]);await refreshed;
 assert.equal(list.children.length,120,'background refreshes preserve the mounted range instead of remounting all 254 rows');
 assert.ok(doc.getElementById('session-select-s119').focused,'background refreshes preserve focus inside the mounted range');
 while(list.children.length<254)list.onscroll();
 assert.ok(doc.getElementById('session-select-s253'),'every offscreen session remains reachable by scrolling');
 assert.equal(list.onscroll,null,'the scroll listener is released after all rows are mounted');
 console.log('PASS local group expansion, bounded sidebar mounting, scroll expansion, atomic list paint and latest request ownership');
}
async function sessionEvents(){
 let timer=null,managementRefreshes=0;const requests=[],listeners={};
 class FakeEventSource{constructor(url){this.url=url;}addEventListener(name,fn){listeners[name]=fn;}close(){}}
 const c={state:{token:'test',session:{id:'current'}},lockScreen:{locked:false},
  window:{AideManagement:{refresh:async()=>{managementRefreshes++;}},AideTaskOutcome:{refreshSession(){}},addEventListener(){}},
  EventSource:FakeEventSource,action:fn=>fn,clearSessionWindowCache(){},
  loadSessions:()=>{const d=deferred();requests.push(d);return d.promise;},
  setTimeout:(fn,delay)=>{assert.equal(delay,300);timer=fn;return 1;},clearTimeout:()=>{timer=null;},
  refreshApprovalPolicy:async()=>{},recoveryScope:()=>'workspace',sessionSeq:{value:0},
  getSessionWindow:async()=>({}),sessionRevision:()=>'',renderSession(){},renderSessionCompactionIndicators(){},
  refreshSessionSoon(){}};
 vm.createContext(c);
 vm.runInContext(excerpt('let sessionsEv','/* ── 小秘系统会话密码门'),c);
 c.setupGlobalEvents();
 listeners['sessions-changed']({data:JSON.stringify({sessionId:'one'})});
 assert.equal(requests.length,0);assert.equal(managementRefreshes,0,'session activity must not poll management proposals');
 assert.ok(timer,'the first event schedules a refresh');
 const firstRun=timer();timer=null;
 assert.equal(requests.length,1);
 for(let i=0;i<30;i++)listeners['sessions-changed']({data:JSON.stringify({sessionId:'one'})});
 assert.equal(requests.length,1,'an event burst must not overlap full-list requests');
 requests[0].resolve([]);await firstRun;
 assert.ok(timer,'one trailing refresh preserves events received during the request');
 const trailingRun=timer();timer=null;assert.equal(requests.length,2);
 requests[1].resolve([]);await trailingRun;assert.equal(timer,null);
 listeners['sessions-changed']({data:JSON.stringify({sessionId:''})});
 assert.equal(managementRefreshes,1,'management-wide changes retain immediate refresh');
 console.log('PASS session event burst coalescing, single-flight refresh and management refresh scoping');
}
(async()=>{if(!process.argv[3]||process.argv[3]==='settings')await settings();if(!process.argv[3]||process.argv[3]==='sessions'){await sessions();await sessionEvents();}})().catch(error=>{console.error(error);process.exitCode=1;});
