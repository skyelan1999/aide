'use strict';
const assert=require('node:assert/strict'),vm=require('node:vm'),fs=require('node:fs');
const source=fs.readFileSync('internal/server/web/workbench-background.js','utf8');
const settings=fs.readFileSync('internal/server/web/settings-init.js','utf8');
const flush=async()=>{for(let i=0;i<10;i++)await Promise.resolve();};
class Node {
 constructor(tag='div'){this.tagName=tag.toUpperCase();this.dataset={};this.attrs={};this.style={};this.children=[];this.isConnected=true;this.files=[];this.paused=true;this.plays=0;this.pauses=0;}
 setAttribute(k,v){this.attrs[k]=String(v);}removeAttribute(k){delete this.attrs[k];}hasAttribute(k){return k in this.attrs;}
 toggleAttribute(k,on){on?this.setAttribute(k,''):this.removeAttribute(k);}
 append(...n){this.children.push(...n);}prepend(n){this.children.unshift(n);}replaceChildren(...n){this.children=n;}
 addEventListener(){}contains(node){return node===this||this.children.some(c=>c?.contains?.(node));}
 remove(){this.isConnected=false;}play(){this.plays++;this.paused=false;return Promise.resolve();}pause(){this.pauses++;this.paused=true;}load(){}
 set src(v){this.setAttribute('src',v);}get src(){return this.attrs.src;}
}
function setup(initial='off'){
 const root=new Node(),body=new Node(),listeners={},subscriptions=[],urls=[],revoked=[],events={};
 root.style={setProperty:(key,value)=>root.attrs[key]=value};
 let strength=22, remind=true, transparency=0;
 let now=0,id=0;
 const timers=new Map();
 function advance(ms){
  const target=now+ms;
  while(timers.size){
   const [key,entry]=[...timers].reduce((earliest,next)=>next[1].at<earliest[1].at?next:earliest);
   if(entry.at>target)break;
   now=entry.at;timers.delete(key);entry.run();
  }
  now=target;
 }
 let mode=initial,asset,fail=false,locked=false;
 const mediaQuery={matches:false,addEventListener(){}}, forcedColors={matches:false,addEventListener(){}};
 const document={documentElement:root,body,hidden:false,createElement:t=>new Node(t),createElementNS:(_,t)=>new Node(t),querySelector:()=>locked?{}:null,querySelectorAll:()=>[],addEventListener:(k,f)=>listeners[k]=f};
 const database={transaction(){const tx={objectStore(){return {
  get(){const q={};queueMicrotask(()=>{q.result=asset;tx.oncomplete();});return q;},
  put(value){const q={};queueMicrotask(()=>{if(fail){tx.error=new Error('quota');tx.onabort();}else{asset=value;tx.oncomplete();}});return q;},
  delete(){const q={};queueMicrotask(()=>{asset=undefined;tx.oncomplete();});return q;}
 };}};return tx;},close(){}};
 const indexedDB={open(){const request={};queueMicrotask(()=>{request.result=database;request.onsuccess();});return request;}};
 const window={indexedDB,matchMedia:q=>q.includes('forced-colors')?forcedColors:mediaQuery,addEventListener:(k,f)=>events[k]=f,aideUI:{get:key=>key==='backgroundStrength'?strength:key==='chatSurfaceTransparency'?transparency:key==='eyeRestReminder'?remind:mode,set:(key,value)=>{if(key==='backgroundStrength')strength=value;else if(key==='chatSurfaceTransparency')transparency=value;else if(key==='eyeRestReminder')remind=value;else mode=value;subscriptions.forEach(f=>f());},subscribe:f=>subscriptions.push(f)}};
 const sandbox={window,document,indexedDB,performance:{now:()=>now},setTimeout:(run,delay)=>{timers.set(++id,{run,at:now+delay});return id;},clearTimeout:key=>timers.delete(key),URL:{createObjectURL:b=>{const u='blob:'+urls.length;urls.push(u);return u;},revokeObjectURL:u=>revoked.push(u)},MutationObserver:class{constructor(f){this.callback=f;}observe(){}},console};
 vm.runInNewContext(source,sandbox);
 return {root,body,window,document,events,listeners,urls,revoked,mediaQuery,advance,set asset(v){asset=v;},get asset(){return asset;},set fail(v){fail=v;},set locked(v){locked=v;},setMode:v=>window.aideUI.set('background',v),layer:()=>body.children[0],render:()=>window.AideBackground.renderSettings(),update:()=>subscriptions.forEach(f=>f())};
}
(async()=>{
 let h=setup();assert.equal(h.root.dataset.background,'off');const unset=setup(null);assert.equal(unset.root.dataset.background,'studio');assert.equal(unset.layer().children.length,3);assert.equal(h.urls.length,0);assert.equal(h.body.children.length,1);
 // The bundled choice works without browser storage and does not replace the user's uploaded asset.
 const bundled=setup('studio');assert.equal(bundled.layer().children.length,3);assert.equal(bundled.urls.length,0);
 bundled.asset={blob:{size:10},name:'keep.webm',type:'video/webm'};
 bundled.document.hidden=true;bundled.listeners.visibilitychange();assert.ok(bundled.root.hasAttribute('data-background-paused'));
 bundled.document.hidden=false;bundled.locked=true;bundled.update();assert.ok(bundled.root.hasAttribute('data-background-paused'));
 bundled.locked=false;bundled.setMode('local');await flush();assert.equal(bundled.asset.name,'keep.webm');
 bundled.setMode('studio');assert.deepEqual(bundled.revoked,['blob:0']);assert.equal(bundled.layer().children.length,3);
 await bundled.render().children[3].onclick();assert.equal(bundled.asset,undefined);assert.equal(bundled.root.dataset.background,'studio');
 h.setMode('studio');assert.equal(h.root.dataset.background,'studio');assert.equal(h.urls.length,0);
 const glows=h.layer().children.slice();assert.equal(glows.length,3);h.update();assert.deepEqual(h.layer().children,glows,'preference refresh must not accumulate background layers');
 h.document.hidden=true;h.listeners.visibilitychange();assert.ok(h.root.hasAttribute('data-background-paused'));h.document.hidden=false;h.listeners.visibilitychange();assert.equal(h.root.hasAttribute('data-background-paused'),false);
 h.asset={blob:{},name:'clip.webm',type:'video/webm'};h.setMode('local');await flush();let video=h.layer().children[0];assert.equal(video.tagName,'VIDEO');assert.equal(video.muted,true);assert.ok(video.src);assert.ok(video.plays>0);
 const strengthPanel=h.render(),range=strengthPanel.children[6].children[1],plays=video.plays;
 range.value='40';range.oninput();await flush();assert.equal(h.root.attrs['--wb-background-strength'],'0.4');assert.equal(h.layer().children[0],video);assert.equal(h.urls.length,1);assert.equal(strengthPanel.children[6].children[2].textContent,'40%');
 h.events.pageshow();await flush();assert.equal(h.layer().children[0],video,'initial pageshow preserves the installed media');assert.equal(video.plays,plays,'unrelated preference refreshes do not restart playback');
 h.document.hidden=true;h.listeners.visibilitychange();assert.ok(video.pauses>0);assert.ok(h.root.hasAttribute('data-background-paused'));
 h.document.hidden=false;h.locked=true;h.update();assert.ok(h.root.hasAttribute('data-background-paused'));
 h.locked=false;h.root.dataset.motion='reduced';h.events['aide:motion']();assert.ok(h.root.hasAttribute('data-background-paused'));
 h.root.dataset.motion='full';h.events['aide:motion']();assert.equal(h.root.hasAttribute('data-background-paused'),false);
 h.setMode('off');assert.equal(h.layer().children.length,0);assert.equal(video.src,undefined);assert.deepEqual(h.revoked,['blob:0']);
 // Fast switch must not attach a late IndexedDB read to another mode.
 h.setMode('local');h.setMode('studio');await flush();assert.deepEqual(h.layer().children.map(node=>node.tagName),['SPAN','SPAN','SPAN'],'late local media must not attach over the studio background');
 // A video loaded while locked receives its source and can resume when unlocked.
 h.locked=true;h.setMode('local');await flush();video=h.layer().children[0];assert.ok(video.src);assert.equal(video.plays,0);
 h.locked=false;h.update();assert.ok(video.plays>0);
 // GIFs are actually unloaded when reduced motion is active.
 h.setMode('off');h.asset={blob:{},name:'motion.gif',type:'image/gif'};h.setMode('local');await flush();let image=h.layer().children[0];assert.ok(image.src);
 h.mediaQuery.matches=true;h.update();assert.equal(image.src,undefined);h.mediaQuery.matches=false;h.update();assert.ok(image.src);
 const images=setup();
 images.root.dataset.motionProfile='minimal';
 for(const [type,tag,animated] of [['image/png','acTL',true],['image/png','IDAT',false],['image/webp','VP8X',true],['image/webp','VP8L',false]]){
  images.setMode('off');
  const header=Buffer.alloc(32);
  header.write(tag,12,'ascii');
  if(tag==='VP8X')header[20]=2;
  images.asset={type,blob:new Blob([header]),name:tag};
  images.setMode('local');await flush();
  assert.equal(images.root.dataset.backgroundMedia,animated?'animated':'image');
  assert.equal(images.layer().children[0].hasAttribute('src'),!animated,'minimal profile preserves only still media');
 }
 h.events.pagehide();assert.equal(h.layer().children.length,0);h.events.pageshow();await flush();assert.equal(h.layer().children.length,1);
 // Save failure retains the old media/preference; invalid/oversized types never write.
 const panel=h.render(),picker=panel.children[2].children[1];h.fail=true;const oldAsset=h.asset;
 picker.files=[{name:'new.webm',type:'video/webm',size:10}];await picker.onchange();assert.equal(h.asset,oldAsset);assert.equal(h.root.dataset.background,'local');assert.match(panel.children[4].textContent,/原素材/);
 picker.files=[{type:'image/svg+xml',size:10}];await picker.onchange();assert.equal(h.asset,oldAsset);
 picker.files=[{type:'video/mp4',size:31*1024*1024}];await picker.onchange();assert.equal(h.asset,oldAsset);
 h.fail=false;picker.files=[{name:'new.webm',type:'video/webm',size:10}];await picker.onchange();await flush();assert.equal(h.asset.name,'new.webm');assert.equal(h.layer().children.length,1);
 await panel.children[3].onclick();assert.equal(h.asset,undefined);assert.equal(h.root.dataset.background,'off');assert.equal(h.layer().children.length,0);
 panel.isConnected=false;const nextPanel=h.render();panel.children[4].textContent='detached';h.setMode('studio');assert.equal(panel.children[4].textContent,'detached');assert.equal(nextPanel.children[1].children[1].attrs['aria-pressed'],'true');
 assert.equal(nextPanel.children[1].children.some(button=>button.dataset.value==='aurora'),false,'retired aurora choice must not render');
 // Eye Comfort has one local light layer. Reduced motion pauses it without disabling breaks.
 const eyes=setup('eye-comfort'),minute=60_000;
 assert.deepEqual(eyes.layer().children.map(child=>child.className),['workbench-eye-glow']);
 assert.equal(eyes.urls.length,0);
 eyes.advance(9*minute);
 eyes.document.hidden=true;eyes.listeners.visibilitychange();eyes.advance(40*minute);
 assert.equal(eyes.body.children.length,1);
 eyes.document.hidden=false;eyes.listeners.visibilitychange();
 eyes.advance(7*minute);
 eyes.locked=true;eyes.update();eyes.advance(20*minute);
 assert.equal(eyes.body.children.length,1);
 eyes.locked=false;eyes.root.dataset.motion='reduced';eyes.events['aide:motion']();
 assert.ok(eyes.root.hasAttribute('data-background-paused'));
 eyes.advance(4*minute);
 const eyeNotice=eyes.body.children[1], [primary,snooze]=eyeNotice.children[1].children;
 assert.match(eyeNotice.children[0].textContent,/远眺休息时间/);
 snooze.onclick();assert.equal(eyeNotice.hidden,true);
 eyes.advance(5*minute);assert.equal(eyeNotice.hidden,false);
 eyes.root.dataset.motion='full';eyes.events['aide:motion']();
 primary.onclick();assert.equal(snooze.hidden,true);assert.ok(eyes.root.hasAttribute('data-background-paused'));
 eyes.advance(19_999);assert.equal(eyeNotice.hidden,false);
 eyes.advance(1);assert.equal(eyeNotice.hidden,true);assert.equal(eyes.root.hasAttribute('data-background-paused'),false);
 eyes.window.aideUI.set('eyeRestReminder',false);eyes.advance(20*minute);assert.equal(eyeNotice.hidden,true);
 eyes.render().children[7].children[2].onclick();assert.equal(eyeNotice.hidden,false);
 eyes.setMode('off');assert.equal(eyeNotice.hidden,true);assert.equal(eyes.layer().children.length,0);
 // StarLink mounts only one inert map, and feeds it validated node/edge identifiers.
 const star=setup('starlink'), workspace='F123456789abc', session={workspace,scope:'session-a:run-a',uses:[]};
 const updates=[], connect=frame=>{frame.contentWindow={AideStarMapBackdrop:input=>updates.push(JSON.parse(JSON.stringify(input)))};star.window.AideBackground.syncStarlink();};
 const route={workspace,revision:'AI-index',codeMode:false,found:true,nodes:[{id:'Ffirst',name:'Do not forward'},{id:'Fsecond',text:'Do not forward'}],steps:[{edge:{from:'Fsecond',to:'Ffirst',kind:'mention',evidence:'Do not forward'},reversed:true}]};
 star.window.aideStarlinkBackgroundSnapshot=()=>session;
 assert.equal(star.layer().children.length,0,'no authenticated workspace, no frame');
 star.update();const iframe=star.layer().children[0];connect(iframe);
 assert.equal(iframe.tagName,'IFRAME');assert.equal(iframe.src,'/starmap.html?backdrop=1');
 assert.equal(iframe.tabIndex,-1);assert.equal(iframe.inert,true);assert.equal(star.layer().attrs['aria-hidden'],'true');
 assert.deepEqual(updates.at(-1),{workspace,scope:session.scope,route:null,motion:true});
 session.uses=[{tool:'starlink_status',get result(){throw Error('unrelated result read')}},
  {tool:'run_shell',get result(){throw Error('unrelated result read')}},
  {tool:'starlink_path',result:JSON.stringify(JSON.stringify(route))}];
 star.window.AideBackground.syncStarlink();
 assert.deepEqual(updates.at(-1).route,{code:false,nodes:['Ffirst','Fsecond'],edges:[{from:'Fsecond',to:'Ffirst',kind:'mention'}]});
 const len=updates.length;
 for(const profile of ['balanced','minimal']){
  star.root.dataset.motionProfile=profile;star.events['aide:motion']();
  assert.equal(star.root.hasAttribute('data-background-paused'),false,'StarLink keeps all motion under adaptive pressure');
  assert.equal(updates.length,len,'pressure cannot interrupt or restart an existing route');
 }
 star.update();assert.equal(updates.length,len,'normal refresh must not replay the same route');
 const [ , chatSlider, chatPercent] = star.render().children[8].children;
 assert.equal(chatSlider.attrs['aria-label'],'对话背景透明度');
 chatSlider.value='55';chatSlider.oninput();
 assert.equal(chatPercent.textContent,'55%');
 assert.equal(star.root.attrs['--wb-chat-surface-weight'],'45%');
 assert.equal(star.root.attrs['--wb-background-strength'],'0.22');
 assert.equal(star.layer().children[0],iframe,'dragging does not reload the graph');
 assert.equal(updates.length,len,'dragging does not replay the path');
 session.scope='session-b:run-b';session.uses=[{tool:'starlink_path',result:JSON.stringify({...route,steps:[{...route.steps[0],reversed:false}]})}];
 star.update();assert.equal(updates.at(-1).route,null,'invalid direction cannot produce a route');
 session.uses=[{tool:'starlink_path',result:JSON.stringify({...route,workspace:'F987654321000'})}];
 star.update();assert.equal(updates.at(-1).route,null,'a route from another workspace is ignored');
 session.uses=[{tool:'starlink_node',result:JSON.stringify({workspace,revision:'AI-index',codeMode:true,node:{id:'Cn1'}})}];star.update();
 assert.deepEqual(updates.at(-1).route,{code:true,nodes:['Cn1'],edges:[]});
 star.mediaQuery.matches=true;star.update();assert.deepEqual(updates.at(-1),{workspace,scope:session.scope,route:null,motion:false});
 star.document.hidden=true;star.listeners.visibilitychange();assert.equal(iframe.isConnected,false);
 star.document.hidden=false;star.listeners.visibilitychange();
 const reopened=star.layer().children.at(-1);assert.notEqual(reopened,iframe);connect(reopened);
 session.workspace='F987654321000';star.update();assert.equal(reopened.isConnected,false);
 const other=star.layer().children.at(-1);connect(other);assert.equal(updates.at(-1).route,null);
 star.locked=true;star.update();assert.equal(other.isConnected,false);
 star.setMode('off');assert.equal(star.layer().children.length,0);
 // Persisted settings, invalid defaults, and cross-tab normalization use aideUI.
 const attrs={},store={'aide.ui':JSON.stringify({background:'aurora',theme:'light'})},ws={localStorage:{getItem:k=>store[k]??null,setItem:(k,v)=>store[k]=v,removeItem:k=>delete store[k]},navigator:{language:'en'},matchMedia:()=>({matches:false,addEventListener(){}}),dispatchEvent(){},addEventListener:(k,f)=>ws[k]=f};
 vm.runInNewContext(settings,{window:ws,document:{documentElement:{setAttribute:(k,v)=>attrs[k]=v}},Event:class{}});
 assert.equal(ws.aideUI.get('background'),'off');assert.equal(JSON.parse(store['aide.ui']).background,'off','legacy aurora preference migrates to off');ws.aideUI.set('background','nonsense');assert.equal(ws.aideUI.get('background'),'studio');
 ws.aideUI.set('background','whale');assert.equal(ws.aideUI.get('background'),'studio');assert.equal(JSON.parse(store['aide.ui']).background,'studio');
 ws.storage({key:'aide.ui',newValue:JSON.stringify({background:'whale'})});assert.equal(ws.aideUI.get('background'),'studio');
 assert.equal(ws.aideUI.get('backgroundStrength'),22);ws.aideUI.set('backgroundStrength',90);assert.equal(ws.aideUI.get('backgroundStrength'),50);ws.aideUI.set('backgroundStrength',NaN);assert.equal(ws.aideUI.get('backgroundStrength'),22);ws.aideUI.set('backgroundStrength',-1);assert.equal(ws.aideUI.get('backgroundStrength'),10);
 ws.storage({key:'aide.ui',newValue:JSON.stringify({background:'local',backgroundStrength:36})});assert.equal(ws.aideUI.get('backgroundStrength'),36);
 ws.storage({key:'aide.ui',newValue:JSON.stringify({background:'local'})});assert.equal(ws.aideUI.get('background'),'local');ws.storage({key:'aide.ui',newValue:'{}'});assert.equal(ws.aideUI.get('background'),'studio');
 // Platform styling must work before first paint, including WebView2 without client hints.
 for(const [navigator,expected] of [
  [{userAgentData:{platform:'Windows'}},'windows'],[{platform:'Win32'},'windows'],
  [{userAgentData:{platform:'Linux'},platform:'Win32'},undefined],[{platform:'MacIntel'},undefined],[{},undefined]
 ]){
  const attributes={};
  vm.runInNewContext(settings,{window:{navigator,matchMedia:ws.matchMedia,addEventListener(){},dispatchEvent(){}},document:{documentElement:{setAttribute:(k,v)=>attributes[k]=v}},Event:class{}});
  assert.equal(attributes['data-platform'],expected);
 }
 // Fresh defaults, preserved explicit background choices and system-owned motion.
 for(const background of [undefined,'off','studio','starlink','eye-comfort','local'])for(const motion of ['full','reduced','system']){
  const values={'aide.ui':JSON.stringify({background,motion,theme:'dark'})},attributes={},queries={};
  const browser={localStorage:{getItem:k=>values[k]??null,setItem:(k,v)=>values[k]=v,removeItem:k=>delete values[k]},navigator:{language:'zh-CN'},dispatchEvent(){},
   matchMedia:query=>(queries[query]={matches:false,addEventListener:(kind,fn)=>queries[query].change=fn}),addEventListener:(kind,fn)=>browser[kind]=fn};
  vm.runInNewContext(settings,{window:browser,document:{documentElement:{setAttribute:(k,v)=>attributes[k]=v}},Event:class{}});
  assert.equal(browser.aideUI.get('background'),background??'studio');assert.equal(JSON.parse(values['aide.ui']).background,background??'studio');
  assert.equal(browser.aideUI.get('motion'),'system');assert.equal(attributes['data-motion'],'full');
  assert.equal(browser.aideUI.set('motion','reduced'),'system');assert.equal(attributes['data-motion'],'full');
  browser.storage({key:'aide.ui',newValue:JSON.stringify({background:background??'studio',motion:'reduced'})});
  assert.equal(browser.aideUI.get('motion'),'system');assert.equal(attributes['data-motion'],'full');
  const system=queries['(prefers-reduced-motion: reduce)'];system.matches=true;system.change();assert.equal(attributes['data-motion'],'reduced');
  system.matches=false;system.change();assert.equal(attributes['data-motion'],'full');
 }
 assert.equal(ws.aideUI.get('chatSurfaceTransparency'),0);
 assert.equal(ws.aideUI.set('chatSurfaceTransparency',100),85);
 assert.equal(JSON.parse(store['aide.ui']).chatSurfaceTransparency,85);
 assert.equal(ws.aideUI.set('chatSurfaceTransparency',NaN),0);
 ws.storage({key:'aide.ui',newValue:JSON.stringify({chatSurfaceTransparency:59.5})});
 assert.equal(ws.aideUI.get('chatSurfaceTransparency'),60);
 ws.aideUI.set('eyeRestReminder',false);assert.equal(JSON.parse(store['aide.ui']).eyeRestReminder,false);
 ws.storage({key:'aide.ui',newValue:JSON.stringify({background:'eye-comfort',eyeRestReminder:false})});
 assert.equal(ws.aideUI.get('background'),'eye-comfort');assert.equal(ws.aideUI.get('eyeRestReminder'),false);
 const schema=JSON.parse(fs.readFileSync('internal/server/web/settings-schema.json','utf8'));
 assert(!schema.sections.find(s=>s.id==='appearance').controls.some(c=>c.id==='motion'),'manual motion choice removed from appearance');
 assert(!nextPanel.children[1].children.some(button=>button.dataset.value==='modern'),'retired Modern light field must not render');
 ws.storage({key:'aide.ui',newValue:JSON.stringify({theme:'light',palette:'modern',paletteVersion:3,background:'modern'})});
 assert.equal(ws.aideUI.get('background'),'studio');assert.equal(ws.aideUI.get('palette'),'modern');
 console.log('PASS background lifecycle, stale reads, local save/rollback, validation, release, motion, lock and preference persistence');
})().catch(e=>{console.error(e);process.exitCode=1;});
