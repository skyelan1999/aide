'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Element {
 constructor(tag,cls='',text=''){this.tag=tag;this.className=cls;this.textContent=text;this.children=[];this.attributes={};this.value='';this.hidden=false;this.listeners={};this.open=false;}
 append(...nodes){for(const n of nodes){this.children.push(n);n.parent=this;}}
 replaceChildren(...nodes){this.children=[];this.append(...nodes);}
 setAttribute(k,v){this.attributes[k]=v;}
 removeAttribute(k){delete this.attributes[k];}
 get classList(){return {add:k=>{this.className+=' '+k;},remove:k=>{this.className=this.className.split(' ').filter(x=>x!==k).join(' ');}};}
 getAttribute(k){return this.attributes[k];}
 addEventListener(k,v){this.listeners[k]=v;}
 showModal(){this.open=true;}
 close(){this.open=false;this.listeners.close?.();}
 remove(){if(this.parent)this.parent.children=this.parent.children.filter(x=>x!==this);}
 focus(){}
 get dataset(){return this.data??={};}
}
const flush=()=>new Promise(r=>setImmediate(r));
async function fixture(privateStatus){
 const ids=Object.fromEntries(['plugin-market','plugin-panel','plugin-mode-installed','plugin-mode-market','plugin-count'].map(id=>[id,new Element('div')]));
 const body=new Element('body'),intervals=[],events={},window={addEventListener:(name,fn)=>{events[name]=fn;}},calls=[],flags={locked:false,failInstall:false,version:'1.0.0',revision:'a'.repeat(40),stale:true,fetched:0,refreshError:'',retryAfter:0,failRefresh:false};
 const plugin={id:'fixture',kind:'plugin',name:'<img src=x onerror=bad()>',description:'<script>bad()</script>',version:'2.0.0',category:'creation',platforms:['macos'],minAideVersion:'0.1.17.0 RC2',license:'MIT',permissions:'Read authorized files',sha256:'b'.repeat(64),bytes:10,trustNotice:'Trusted code executes in host',readme:'<iframe src=x>',source:'https://github.com/skyelan1999/aide',compatible:true,installedVersion:'1.0.0',updateAvailable:true};
 if(privateStatus){plugin.distribution='private';plugin.commerce={status:privateStatus,priceLabel:'价格待公布',publicKeys:{}};plugin.sha256='';plugin.bytes=0;}
 const snapshot=()=>({plugins:[{...plugin,installedVersion:flags.version}],workspace:'ws-a',workspaceRevision:7,revision:flags.revision,stale:flags.stale,fetched:flags.fetched,refreshError:flags.refreshError,retryAfter:flags.retryAfter});
 const api=async(path,o={})=>{calls.push({path,...o});if(path==='/plugin-routing'){if(o.method==='PUT'){const data=JSON.parse(o.body);flags.autoInstall=data.autoInstall;}return {autoInstall:!!flags.autoInstall,generation:1};}if(path.startsWith('/plugin-routing/search?'))return {matches:[{id:'fixture',name:'Fixture',reasons:['test'],installed:false,autoInstallable:true}],autoInstall:!!flags.autoInstall};if(path.startsWith('/plugin-market?')||path==='/plugin-market'){if(flags.failRefresh&&path.includes('refresh=1'))throw Error('Offline fixture');return snapshot();}if(path.endsWith('/install')){if(flags.failInstall)throw Error('Rejected fixture');flags.version='2.0.0';return {ok:true};}throw Error(path);};
 const context={window,document:{getElementById:id=>ids[id],createElement:tag=>new Element(tag),body,activeElement:new Element('button'),addEventListener:(name,fn)=>{events[name]=fn;}},setInterval:(fn,ms)=>{const timer={fn,ms};intervals.push(timer);return timer;},clearInterval:()=>{},setTimeout,AbortController,Blob,URL,URLSearchParams,console};
 vm.runInNewContext(fs.readFileSync('internal/server/web/plugin-install-progress.js','utf8'),context);
 vm.runInNewContext(fs.readFileSync('internal/server/web/plugin-market.js','utf8'),context);
 window.AidePluginMarket.mount({api:async(path,options)=>{const data=await api(path,options);return options?.raw?{headers:{get:()=> 'application/json'},json:async()=>data}:data;},raw:async path=>{calls.push({path});return {ok:false,json:async()=>({error:'Download fixture'})};},t:s=>s,el:(...args)=>new Element(...args),refreshInstalled:async()=>{},paintInstalled:()=>{},blocked:()=>flags.locked});
 ids['plugin-mode-market'].onclick();await flush();return {window,ids,body,flags,calls,plugin,intervals,events};
}
const walk=e=>[e,...e.children.flatMap(walk)];
(async()=>{
 const f=await fixture(),market=f.window.AidePluginMarket;
 assert(market.versionOlder('1.2.0','1.10.0'));assert(market.versionOlder('0.1.17.0 RC2','0.1.17.0 RC10'));assert(!market.versionOlder('1.0.0','1.0.0-beta1'));
 assert.equal(market.stateOf({compatible:false}),'不兼容');assert.equal(market.stateOf({compatible:true,newerInstalled:true}),'已安装较新版本');
 assert.equal(f.ids['plugin-market'].hidden,false);assert.equal(f.ids['plugin-mode-market'].attributes['aria-selected'],'true');
 let nodes=walk(f.ids['plugin-market']);assert(nodes.some(n=>n.textContent===f.plugin.name));assert(!nodes.some(n=>(n.innerHTML||'').includes('onerror')));assert(nodes.some(n=>String(n.textContent).includes('缓存目录')));
 assert(!nodes.some(n=>n.type==='checkbox'),'market must not expose instance settings');const settings=market.renderSettings();await flush();const toggle=walk(settings).find(n=>n.type==='checkbox');assert.equal(toggle.checked,false);toggle.checked=true;await toggle.onchange();assert.equal(f.flags.autoInstall,true);toggle.checked=false;await toggle.onchange();assert.equal(f.flags.autoInstall,false);
 const input=nodes.find(n=>n.type==='search');input.value='no-match';input.oninput();assert(walk(f.ids['plugin-market']).some(n=>n.textContent==='没有匹配的插件'));input.value='fixture';input.oninput();
 assert(!walk(f.ids['plugin-market']).some(n=>n.textContent==='按需求匹配'));
 const category=walk(f.ids['plugin-market']).find(n=>n.tag==='select');
 assert(category.children.some(n=>n.value==='uninstalled'&&n.textContent==='未安装'));
 assert(category.children.some(n=>n.value==='updates'&&n.textContent==='待升级'));
 const cards=()=>walk(f.ids['plugin-market']).filter(n=>n.tag==='article').length;
 category.value='uninstalled';category.onchange();assert.equal(cards(),0);
 category.value='updates';category.onchange();assert.equal(cards(),1);
 input.value='no-match';input.oninput();assert.equal(cards(),0,'text search combines with update filter');
 input.value='fixture';input.oninput();assert.equal(cards(),1);
 market.syncInstalled([]);assert.equal(cards(),0,'uninstall removes update state immediately');
 category.value='uninstalled';category.onchange();assert.equal(cards(),1);
 market.syncInstalled([{id:'fixture',version:'3.0.0'}]);assert.equal(cards(),0,'newer installed version is not uninstalled');
 category.value='updates';category.onchange();assert.equal(cards(),0,'newer local version must not appear as an update');
 category.value='all';category.onchange();assert.equal(cards(),1);

 walk(f.ids['plugin-market']).find(n=>n.textContent==='查看详情').onclick();let modal=f.body.children.at(-1);assert(modal.open);assert(walk(modal).some(n=>n.tag==='pre'&&n.textContent==='<iframe src=x>'));
 f.flags.revision='c'.repeat(40);await market.refresh();
 await walk(modal).find(n=>n.textContent==='下载 ZIP').onclick();
 const download=f.calls.find(n=>n.path.includes('/download?'));
 const downloadQuery=new URL(download.path,'https://localhost').searchParams;
 assert.equal(downloadQuery.get('revision'),'a'.repeat(40),'download preserves reviewed revision');
 assert.equal(downloadQuery.get('version'),f.plugin.version);
 assert.equal(downloadQuery.get('sha256'),f.plugin.sha256);
 assert(walk(modal).some(n=>n.textContent==='Download fixture'));
 f.flags.failInstall=true;await walk(modal).find(n=>n.className==='primary').onclick();
 const sent=f.calls.find(n=>n.path.endsWith('/install'));assert.equal(JSON.parse(sent.body).revision,'a'.repeat(40),'install must keep reviewed catalog snapshot');assert(walk(modal).some(n=>n.textContent==='Rejected fixture'));assert(!walk(modal).find(n=>n.className==='primary').disabled);
 f.flags.failInstall=false;await walk(modal).find(n=>n.className==='primary').onclick();assert.equal(modal.open,false);assert.equal(f.flags.version,'2.0.0');
 f.ids['plugin-mode-installed'].onclick();assert.equal(f.ids['plugin-market'].hidden,true);
 const locate=await fixture(), callsBeforeLocate=locate.calls.length;
 locate.window.AidePluginMarket.showInstalled();
 assert.equal(locate.ids['plugin-market'].hidden,true);
 assert.equal(locate.ids['plugin-mode-installed'].attributes['aria-selected'],'true');
 assert.equal(locate.calls.length,callsBeforeLocate,'opening Installed from a chat receipt should not query the marketplace');
 const paid=await fixture('coming_soon');assert.equal(paid.window.AidePluginMarket.stateOf(paid.plugin),'付费筹备中');walk(paid.ids['plugin-market']).find(n=>n.textContent==='查看详情').onclick();const paidModal=paid.body.children.at(-1);assert(walk(paidModal).some(n=>String(n.textContent).includes('尚未开放销售')));assert(!walk(paidModal).some(n=>n.textContent==='下载 ZIP'||n.textContent==='安装'||n.tag==='input'));
 const licensed=await fixture('available');walk(licensed.ids['plugin-market']).find(n=>n.textContent==='查看详情').onclick();const licensedModal=licensed.body.children.at(-1);assert.equal(walk(licensedModal).filter(n=>n.type==='file').length,2);assert(walk(licensedModal).some(n=>n.textContent==='显示设备授权码'));
 const live=await fixture();
 const catalogCalls=()=>live.calls.filter(c=>c.path.startsWith('/plugin-market')).length;
 const forcedCalls=()=>live.calls.filter(c=>c.path==='/plugin-market?refresh=1').length;
 const seen=catalogCalls();live.ids['plugin-mode-installed'].onclick();live.ids['plugin-mode-market'].onclick();await flush();assert(catalogCalls()>seen,'reopening a market snapshot must ask about freshness');
 live.flags.stale=false;live.flags.fetched=Math.floor(Date.now()/1000);
 const beforeOpen=forcedCalls();await live.window.AidePluginMarket.open();await flush();assert.equal(forcedCalls(),beforeOpen+1,'opening panel checks remote even with a fresh cached catalog');
 live.ids['plugin-mode-installed'].onclick();const beforeInstalledOpen=forcedCalls();await live.window.AidePluginMarket.open();await flush();assert.equal(forcedCalls(),beforeInstalledOpen+1,'opening installed view also refreshes market updates');
 live.ids['plugin-mode-market'].onclick();await flush();
 const periodic=live.intervals.find(i=>i.ms===60000);assert(periodic,'visible marketplace needs a bounded periodic check');const beforePeriodic=catalogCalls();periodic.fn();await flush();assert(catalogCalls()>beforePeriodic);
 live.ids['plugin-mode-installed'].onclick();const hiddenCalls=catalogCalls();periodic.fn();await flush();assert.equal(catalogCalls(),hiddenCalls,'hidden market must not poll');
 live.flags.refreshError='插件下载返回 HTTP 403';live.flags.retryAfter=60;live.flags.fetched=1700000000;live.ids['plugin-mode-market'].onclick();await flush();let current=walk(live.ids['plugin-market']);assert(current.some(n=>String(n.textContent).includes('HTTP 403')));assert(current.some(n=>String(n.textContent).startsWith('上次成功同步：')));assert(current.some(n=>n.textContent===live.plugin.name),'offline fallback keeps the usable catalog');
 const failedAttempts=forcedCalls();await live.window.AidePluginMarket.open();await flush();assert.equal(forcedCalls(),failedAttempts,'panel opening honors failure retryAfter');periodic.fn();await flush();assert.equal(forcedCalls(),failedAttempts,'failed automatic refresh must back off');
 live.flags.failRefresh=true;await live.window.AidePluginMarket.refresh();assert(walk(live.ids['plugin-market']).some(n=>String(n.textContent).includes('Offline fixture')));assert(walk(live.ids['plugin-market']).some(n=>n.textContent===live.plugin.name));
 live.flags.failRefresh=false;live.flags.refreshError='';live.flags.stale=false;live.flags.fetched=Math.floor(Date.now()/1000);live.flags.revision='d'.repeat(40);await live.window.AidePluginMarket.refresh();assert(!walk(live.ids['plugin-market']).some(n=>String(n.textContent).includes('HTTP 403')||String(n.textContent).includes('Offline fixture')));
 live.flags.locked=true;const lockedCalls=catalogCalls();periodic.fn();live.events.online();await live.window.AidePluginMarket.open();await flush();assert.equal(catalogCalls(),lockedCalls,'locked workbench must not refresh');
 console.log('PASS marketplace reopen/visible refresh, offline diagnostics/backoff/recovery, numeric versions, tab/filter states, literal untrusted text, review snapshot, failure retry and successful refresh');
})().catch(e=>{console.error(e);process.exitCode=1;});
