'use strict';
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path');
const {readAppSource,sourceFunction}=require('./fixtures/app-source.cjs');
const web=path.resolve('internal/server/web'), current='F123456789abc';
const app=readAppSource();
(async()=>{
 const browser=await chromium.launch({executablePath:process.env.CHROMIUM_EXECUTABLE,headless:true,args:['--no-zygote','--single-process','--disable-dev-shm-usage']});
 try {
  const context=await browser.newContext({viewport:{width:1120,height:780}});
  const indexed=(id,name)=>({id,name,path:name+'.md',kind:'file',region:'workspace',root:'workspace'});
  const longNodes=Array.from({length:131},(_,i)=>indexed('L'+i,'Chain '+i));
  const longEdges=longNodes.slice(1).map((n,i)=>({from:'L'+i,to:n.id,kind:'mention'}));
  let reads=0; const requests=[];
  const base={scope:'ai',workspace:current,sources:[],warnings:[],removedNodes:[],removedEdges:[]};
  await context.route('**/*',async route=>{
   const u=new URL(route.request().url());
   if(u.origin!=='https://aide-workbench-fixture.test')return route.abort();
   if(u.pathname==='/api/knowledge-map/updates'){
    if(u.searchParams.get('code')==='1') return route.fulfill({json:{...base,revision:'Along',reset:true,stale:false,nodes:longNodes,edges:longEdges}});
    reads++;requests.push(u.searchParams.toString());
    if(reads===1)return route.fulfill({status:503,json:{error:'fixture index still scanning'}});
    if(reads===2)return route.fulfill({json:{...base,revision:'Afirst',reset:true,stale:true,nodes:[indexed('F1','First')],edges:[]}});
    return route.fulfill({json:{...base,revision:'Aready',reset:true,stale:false,nodes:[indexed('F1','First'),indexed('F2','Second')],edges:[{from:'F1',to:'F2',kind:'contains'}]}});
   }
   if(u.pathname==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:`<!doctype html><meta charset=utf-8>
    <script src="/settings-init.js"></script><link rel="stylesheet" href="/workbench.css">
    <style>:root{--surface:rgb(44,48,52);--surface-alt:rgb(38,40,42);--bubble-bg:rgb(32,34,36);--text:rgb(210,215,220);--text-answer:rgb(210,215,220)}#conversation{height:280px;overflow:auto}.assistant-msg{min-height:45px}</style>
    <main><div id="conversation"><div id="timeline"><div class="chat-answer" id="verifier">Readable reply</div></div></div><div id="settings"></div></main>
    <script>window.aideStarlinkBackgroundSnapshot=()=>({workspace:'${current}',scope:'fixture',uses:[]});</script>
    <script src="/workbench-background.js"></script>
    <script>document.querySelector('#settings').append(AideBackground.renderSettings());</script>`});
   const file=path.join(web,u.pathname);
   if(file.startsWith(web+path.sep)&&fs.existsSync(file)&&fs.statSync(file).isFile())return route.fulfill({path:file});
   return route.fulfill({status:404,body:''});
  });
  await context.addInitScript(()=>{localStorage.setItem('aide-token','synthetic-auth');});
  const page=await context.newPage();
  await page.goto('https://aide-workbench-fixture.test/');
  await page.getByRole('button',{name:'StarLink',exact:true}).click();
  await page.frameLocator('.workbench-starlink-map').locator('#backdrop-trail').waitFor({state:'attached'});
  const frame=page.frames().find(f=>f.url().includes('backdrop=1'));
  assert(frame);
  await frame.waitForFunction(()=>graph.nodes.length===2,undefined,{timeout:10000});
  assert.equal(context.pages().length,1,'the foreground Knowledge Map page was never opened');
  assert.equal(reads,3);assert.match(requests[2],/cursor=Afirst/);
  await page.evaluate(()=>{
   document.documentElement.dataset.motionProfile='minimal';
   window.dispatchEvent(new Event('aide:motion'));
  });
  assert.equal(await frame.evaluate(()=>backdropInput.motion),true);
  await frame.evaluate(()=>{document.documentElement.dataset.motionProfile='minimal';});
  assert.equal(await frame.evaluate(()=>motionReduced()),false);
  const doppler=await frame.evaluate(()=>{
   const restore={stars:cosmicStars,input:backdropInput,route:backdropRoute};
   const {width:w,height:h}=document.querySelector('#backdrop-trail').getBoundingClientRect();
   cosmicStars=[{n:{id:'left',name:'Left'},p:{x:w*.33,y:h*.43}},{n:{id:'right',name:'Right'},p:{x:w*.67,y:h*.43}}];
   backdropInput={...backdropInput,motion:true};
   function sample(phase,reverse=false){
    backdropRoute={ids:reverse?['right','left']:['left','right'],last:1000,elapsed:phase*1050};
    drawBackdropRoute(1000);
    cancelAnimationFrame(backdropFrame);backdropFrame=0;
    const c=document.querySelector('#backdrop-trail'),d=c.getContext('2d').getImageData(0,0,c.width,c.height).data;
    let red=0,rx=0,blue=0,bx=0;
    for(let i=0;i<d.length;i+=4){
     const alpha=d[i+3],x=(i/4)%c.width/c.width;
     if(alpha<11)continue;
     if(d[i]>1.3*d[i+2]){red+=alpha;rx+=x*alpha;}
     if(d[i+2]>1.3*d[i]){blue+=alpha;bx+=x*alpha;}
    }
    return {red,redX:rx/red,blueX:bx/blue};
   }
   try{
    const frames={forward:sample(.45),reverse:sample(.45,true),arrival:sample(.68),fading:sample(.95),clear:sample(1.4)};
    sample(.3);
    drawBackdropRoute(5000);
    return {...frames,stallAdvance:backdropRoute.elapsed-.3*1050};
   }
   finally{cosmicStars=restore.stars;backdropInput=restore.input;backdropRoute=restore.route;redraw();}
  });
  assert(doppler.forward.redX<.5 && doppler.forward.blueX>.5);
  assert(doppler.reverse.redX>.5 && doppler.reverse.blueX<.5);
  assert(doppler.arrival.red>doppler.fading.red && doppler.fading.red>0,'red trail survives arrival and gradually fades');
  assert.equal(doppler.clear.red,0,'no red afterglow remains after the decay window');
  assert(doppler.stallAdvance>0&&doppler.stallAdvance<70,'a renderer stall must not skip the transit itself');
  await page.emulateMedia({reducedMotion:'reduce'});
  await frame.waitForFunction(()=>motionReduced()&&backdropInput.motion===false);
  await page.emulateMedia({reducedMotion:'no-preference'});
  await frame.waitForFunction(()=>!motionReduced()&&backdropInput.motion===true);
  const card=page.locator('#verifier'),before=await card.evaluate(n=>[getComputedStyle(n).backgroundColor,getComputedStyle(n).color,getComputedStyle(n).opacity]);
  const slider=page.locator('input[type=range][aria-label="对话背景透明度"]');
  assert.equal(await slider.count(),1,await page.locator('#settings').innerText());
  await slider.evaluate(input=>{input.value='70';input.dispatchEvent(new Event('input',{bubbles:true}));});
  assert.equal(await slider.getAttribute('aria-valuetext'),'70%');
  const after=await card.evaluate(n=>[getComputedStyle(n).backgroundColor,getComputedStyle(n).color,getComputedStyle(n).opacity]);
  assert.notEqual(after[0],before[0]);assert.equal(after[1],before[1]);assert.equal(after[2],'1');
  assert.equal(await page.evaluate(()=>JSON.parse(localStorage.getItem('aide.ui')).chatSurfaceTransparency),70);
  assert.equal(page.frames().find(f=>f.url().includes('backdrop=1')),frame);
  await page.emulateMedia({forcedColors:'active'});
  assert.doesNotMatch(await card.evaluate(n=>getComputedStyle(n).backgroundColor),/\/ 0\.3/);
  await page.emulateMedia({forcedColors:'none'});
  // Run the production timeline update functions with real Chromium DOM geometry.
  await page.addScriptTag({content:`
   const notices={};
   const state={session:{id:'assistant',kind:'assistant',messages:[],runs:[]}};
   const $=id=>document.getElementById(id), t=s=>s, el=(tag,cls,txt)=>{const n=document.createElement(tag);n.className=cls||'';n.textContent=txt||'';return n;};
   const voiceAssistantDisplayName=()=> 'Assistant', markdownRendererReady=()=>true, assistantMessageRenderSignature=m=>m.content;
   const renderAssistantMessage=m=>el('div','assistant-msg',m.content);
   const loadEarlierSessionHistory=()=>{throw Error('assistant scroll must not fetch history automatically');};
   const action=f=>f, syncAssistantModeControls=()=>{},syncSessionDerivationControls=()=>{},syncComposerApproval=()=>{},setSendMode=()=>{},estimateContext=()=>{},renderQueueBar=()=>{},updateJumpBtn=()=>{};
   for(const id of ['session-title','prompt','welcome']){const n=el('div');n.id=id;document.body.append(n);}
   ${sourceFunction(app,'assistantTimelinePatch')};${sourceFunction(app,'assistantScrollAnchor')};${sourceFunction(app,'renderSession')};
   ${sourceFunction(app,'loadEarlierHistoryNearTop')};
   window.verifyScroll=()=>{
    state.session.messages=Array.from({length:48},(_,i)=>({content:'Note '+i}));state.session.hasOlder=true;
    renderSession();
    const c=$('conversation'),host=$('timeline');
    const keep=[...host.children].find(n=>n.textContent==='Note 21');
    c.scrollTop=keep.offsetTop-c.offsetTop-12;
    const y=keep.getBoundingClientRect().top;
    state.session.messages.push({content:'New reply'});renderSession();
    const afterAppend=keep.getBoundingClientRect().top;
    state.historyScroll=true;state.session.messages.unshift({content:'Older A'},{content:'Older B'});renderSession();
    const afterPrepend=keep.getBoundingClientRect().top;
    c.scrollTop=0;loadEarlierHistoryNearTop();
    return {y,afterAppend,afterPrepend,kept:host.contains(keep),atTop:c.scrollTop};
   };`});
  const scroll=await page.evaluate(()=>verifyScroll());
  assert(scroll.kept);assert.equal(scroll.atTop,0);assert.ok(Math.abs(scroll.y-scroll.afterAppend)<2);assert.ok(Math.abs(scroll.y-scroll.afterPrepend)<2);
  const search={workspace:current,revision:'Aready',codeMode:false,totalMatches:2,
   results:[{node:{id:'F1'},excerpt:'Do not forward'},{node:{id:'F2'},match:{line:8,text:'Do not forward'}}],
   trace:{examined:43,regions:[{region:'workspace',examined:43}],hits:['unreturned','F2','F1']}};
  const long={workspace:current,revision:'Along',codeMode:true,found:true,nodes:[{id:'L0'},{id:'L1'}],
   steps:[{edge:longEdges[0],reversed:false}],page:{offset:0,total:130,nextOffset:1},
   playback:{from:'L0',to:'L130',hops:130,undirected:false,includeStructure:false}};
  const send=uses=>page.evaluate(({workspace,uses})=>{
   window.aideStarlinkBackgroundSnapshot=()=>({workspace,scope:'search-journey',uses});
   window.AideBackground.syncStarlink();
  },{workspace:current,uses:uses.map(([tool,result])=>({tool,result:JSON.stringify(result)}))});
  await send([['starlink_search',search]]);
  await frame.waitForFunction(()=>backdropRoute?.search?.examined===43&&backdropRoute.last!==null);
  assert.deepEqual(await frame.evaluate(()=>backdropRoute.ids),['F2','F1'],'use real scan encounter order, never display unreturned hits');
  await frame.evaluate(()=>{window.searchStageForTest=backdropRoute;});
  await send([['starlink_search',search],['starlink_path',long]]);
  assert.equal(await frame.evaluate(()=>window.searchStageForTest===backdropRoute&&backdropJobs.length===1),true,'a new tool result must queue behind in-flight search');
  await frame.evaluate(()=>{backdropRoute.elapsed=3000;});
  await frame.waitForFunction(()=>backdropRoute?.ids.length===131&&backdropRoute.last!==null);
  assert.deepEqual(await frame.evaluate(()=>[backdropRoute.ids[0],backdropRoute.ids.at(-1)]),['L0','L130']);
  await frame.evaluate(()=>{backdropRoute.elapsed=129.4*backdropHopMs;});
  await frame.waitForFunction(()=>backdropRoute?.framedStep===129);
  assert.equal(await frame.evaluate(()=>backdropRoute.ids.length),131,'late camera window must not truncate the long route');
  await send([]);
  await frame.waitForFunction(()=>!backdropRoute&&!backdropJobs.length);
  console.log('PASS Chromium: one tab, 503 → stale → fresh Canvas, cursor reuse, directional transit colors and fading, persisted background-only transparency, stable assistant scroll anchors, real hit ordering, append-only playback, and a 130-hop evidence route');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
