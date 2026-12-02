'use strict';
// Real workbench backdrop controller and shipped StarMap page; synthetic API.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');
const web = path.resolve('internal/server/web');
const origin = 'https://aide-backdrop-owned.test';
const workspace = 'Fa12345678901';
const detached = process.env.AIDE_BACKDROP_DETACHED === '1';
const fixtureToken = 'owned-fixture-backdrop-token';
const hint = '尚未发现节点，请添加引用或检查工作区';
const node = id => ({id,kind:'file',name:id+'.go',path:id+'.go',region:'workspace',root:'workspace',text:'fixture',size:7});
const codeNodes = [node('visible-a'),node('visible-b')];
const ownerNodes = [node('owner-only')];
const edge = {from:'visible-a',to:'visible-b',kind:'contains'};
const data = (revision, nodes, scope) => ({workspace, revision, reset:true, nodes, edges:revision==='Acode'?[edge]:[], sources:[], warnings:[], ...(scope?{scope}:{})});
const host = `<!doctype html><meta charset="utf-8">
<style>body{margin:0} main{width:100vw;height:100vh} iframe{position:fixed;top:0;height:100vh;border:0}</style>
<main><article>Conversation fixture</article></main>
<script>
window.aideUI={get:k=>k==='background'?'starlink':undefined,subscribe(){}};
window.fixtureSnapshot={workspace:'${workspace}',scope:'receipt:1',uses:[]};
window.aideStarlinkBackgroundSnapshot=()=>({...window.fixtureSnapshot,warm:()=>fetch('/api/knowledge-map/updates?scope=ai&published=1&warm=1&workspace=${workspace}&code=0',{headers:{Authorization:'Bearer ${fixtureToken}'}})});
if(${detached}) Object.defineProperty(document,'hidden',{configurable:true,value:true});
</script><script src="/workbench-background.js"></script>`;

(async()=>{
 const browser = await chromium.launch({headless:true,...(process.env.AIDE_CHROMIUM_EXECUTABLE?{executablePath:process.env.AIDE_CHROMIUM_EXECUTABLE}:{})});
 let releaseCode;
 try{
  const context=await browser.newContext({viewport:{width:900,height:700},locale:'zh-CN'});
  const errors=[],backdropRequests=[];
  let ownerEmpty=false, codeReady=false, parentWarm=0, final=false;
  const docsBusy=process.env.AIDE_BACKDROP_BUSY_DOCUMENTS==='1';
  await context.addInitScript(token=>{
   localStorage.setItem('aide-token',token);
   const fill=CanvasRenderingContext2D.prototype.fillText;
   window.fixtureCanvasText=[];
   CanvasRenderingContext2D.prototype.fillText=function(text,...args){
    if(this.canvas.id==='sky'&&window.fixtureCanvasText.length<2000)window.fixtureCanvasText.push(String(text));
    return fill.call(this,text,...args);
   };
  },fixtureToken);
  await context.route(origin+'/**', async route=>{
   const req=route.request(),url=new URL(req.url());
   const json=value=>route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(value)});
   if(url.pathname==='/fixture.html')return route.fulfill({contentType:'text/html',body:host});
   if(url.pathname==='/lock-cluster.js')return route.fulfill({contentType:'text/javascript',body:'/* fixture: unlocked */'});
   if(url.pathname.startsWith('/api/')){
    assert.equal(req.method(),'GET');
    assert.equal(req.headers().authorization,'Bearer '+fixtureToken);
    const isBackdrop=req.frame().url().endsWith('?backdrop=1');
    if(!isBackdrop&&url.searchParams.get('published')==='1'){
     parentWarm++;
     assert.equal(url.searchParams.get('warm'),'1');
     assert.equal(url.searchParams.get('workspace'),workspace);
     return json({});
    }
    if(isBackdrop){
     assert.equal(url.pathname,'/api/knowledge-map/updates');
     assert.equal(url.searchParams.get('scope'),'ai');
     assert.equal(url.searchParams.get('background'),'1');
     assert.equal(url.searchParams.get('published'),'1');
     assert.equal(url.searchParams.get('workspace'),workspace);
     if(detached){
      backdropRequests.push(url.searchParams.get('code'));
      return json({...data(final?'Dfinal':'Dpartial',final?codeNodes:codeNodes.slice(0,1),'ai'),scanning:!final});
     }
     const code=url.searchParams.get('code');backdropRequests.push(code);
     if(docsBusy&&backdropRequests.length===2)await req.frame().page().evaluate(()=>{window.fixtureCodeOrSecondDocument=true;});
     if(code==='0')return docsBusy?route.fulfill({status:503,contentType:'application/json',body:JSON.stringify({error:'AI document index still scanning'})}):json(data('Adocs',[],'ai'));
     await req.frame().page().evaluate(()=>{window.fixtureCodeRequest=true;});
     if(!codeReady)await new Promise(resolve=>{releaseCode=()=>{codeReady=true;resolve();};});
     return json(data('Acode',codeNodes,'ai'));
    }
    if(url.pathname.endsWith('/identity'))return json({workspace,epoch:'fixture',policy:'owner'});
    if(url.pathname.endsWith('/updates'))return json(data(ownerEmpty?'Mempty':'Mowner',ownerEmpty?[]:ownerNodes));
    return json({});
   }
   if(url.pathname==='/starmap.js'&&process.env.AIDE_STARMAP_FIXTURE_JS)return route.fulfill({path:process.env.AIDE_STARMAP_FIXTURE_JS,contentType:'text/javascript'});
   if(url.pathname==='/workbench-background.js'&&process.env.AIDE_BACKDROP_FIXTURE_JS)return route.fulfill({path:process.env.AIDE_BACKDROP_FIXTURE_JS,contentType:'text/javascript'});
   const target=path.resolve(web,'.'+url.pathname);
   if(!target.startsWith(web+path.sep)||!fs.existsSync(target)||!fs.statSync(target).isFile())return route.fulfill({status:404,body:''});
   return route.fulfill({path:target});
  });
  const conversation=await context.newPage();conversation.on('pageerror',e=>errors.push(e.message));
  await conversation.goto(origin+'/fixture.html',{waitUntil:'load'});
  if(detached){
   await conversation.waitForFunction(()=>window.AideBackground);
   await conversation.waitForTimeout(120);
   assert.equal(parentWarm,1,'hidden activation still sends one authenticated backend warm-up');
   assert.equal(conversation.frames().length,1,'hidden workbench must not mount a display frame');
   const show=()=>conversation.evaluate(()=>{Object.defineProperty(document,'hidden',{configurable:true,value:false});document.dispatchEvent(new Event('visibilitychange'));});
   await show();
   let frame=await (await conversation.locator('iframe.workbench-starlink-map').elementHandle()).contentFrame();
   await frame.waitForFunction(()=>typeof nodeByID!=='undefined'&&nodeByID.has('visible-a')&&!nodeByID.has('visible-b'));
   await conversation.evaluate(()=>{Object.defineProperty(document,'hidden',{configurable:true,value:true});document.dispatchEvent(new Event('visibilitychange'));});
   await conversation.waitForFunction(()=>!document.querySelector('iframe.workbench-starlink-map'));
   const prior=backdropRequests.length;
   final=true; // The separate Go host regression verifies actual detached scan completion.
   await conversation.waitForTimeout(1200);
   assert.equal(backdropRequests.length,prior,'no mounted/inactive frontend required');
   await show();
   frame=await (await conversation.locator('iframe.workbench-starlink-map').elementHandle()).contentFrame();
   await frame.waitForFunction(()=>typeof nodeByID!=='undefined'&&nodeByID.has('visible-a')&&nodeByID.has('visible-b'));
   const settled=backdropRequests.length;
   await conversation.waitForTimeout(1200);
   assert.equal(backdropRequests.length,settled,'no rapid publication reads when ready');
   assert.equal(parentWarm,1,'visibility changes do not warm from parent again');
   assert.equal(context.pages().length,1,'no independent Star Map tab');
   assert.deepEqual(errors,[]);
   console.log('PASS: only chat tab needed, hidden warm-up, child removed while host publication changes, subframe resumes completed topology and reduces reads');
   return;
  }
  if(docsBusy){
   // Wait without wall-clock races: the old implementation retries docs after
   // one second; code must be chosen by the first queued timer instead.
   await conversation.waitForFunction(()=>window.fixtureCodeOrSecondDocument===true,undefined,{timeout:3000});
   assert.deepEqual(backdropRequests,['0','1']);
  }
  await conversation.waitForFunction(()=>window.fixtureCodeRequest===true);
  const map=conversation.frames().find(f=>f.url().endsWith('?backdrop=1'));
  assert.ok(map);
  await map.waitForFunction(()=>cosmicScene&&!cosmicScene.members.length&&lastPaint!==null);
  assert.equal(await map.evaluate(hint=>window.fixtureCanvasText.includes(hint),hint),false,'standalone help must not paint in the conversation backdrop');
  assert.ok(await map.evaluate(()=>{const c=document.querySelector('#sky');return c.getContext('2d').getImageData(0,0,1,1).data[3]>0;}),'decorative sky still paints');
  assert.ok(await conversation.locator('iframe.workbench-starlink-map').evaluate(frame=>frame.inert));

  const owner=await context.newPage();owner.on('pageerror',e=>errors.push(e.message));
  await owner.goto(origin+'/starmap.html',{waitUntil:'load'});
  await owner.waitForFunction(()=>nodeByID.has('owner-only'));
  assert.ok(!await map.evaluate(()=>nodeByID.has('owner-only')),'manual-only owner node must not render in backdrop');
  assert.deepEqual(backdropRequests,['0','1']);
  assert.equal(typeof releaseCode,'function');
  releaseCode();
  await map.waitForFunction(()=>typeof nodeByID!=='undefined'&&nodeByID.has('visible-a')&&nodeByID.has('visible-b'));
  // Same iframe element, same workspace and payload. A new receiver must
  // receive the initial snapshot again when this child document reloads.
  await conversation.evaluate(()=>{window.fixtureOriginalFrame=document.querySelector('iframe.workbench-starlink-map');});
  await map.goto(map.url(),{waitUntil:'load'});
  assert.ok(await conversation.evaluate(()=>window.fixtureOriginalFrame===document.querySelector('iframe.workbench-starlink-map')));
  await map.waitForFunction(()=>typeof nodeByID!=='undefined'&&nodeByID.has('visible-a')&&nodeByID.has('visible-b'),undefined,{timeout:3000});
  assert.equal(await conversation.evaluate(()=>window.fixtureSnapshot.scope),'receipt:1');
  assert.deepEqual(backdropRequests,['0','1','0','1']);
  await conversation.evaluate(({workspace,edge})=>{
   window.fixtureSnapshot={workspace,scope:'receipt:2',uses:[{tool:'starlink_path',result:JSON.stringify({workspace,revision:'Acode',codeMode:true,found:true,nodes:[{id:'visible-a'},{id:'visible-b'}],steps:[{edge,reversed:false}]})}]};
   window.AideBackground.syncStarlink();
  },{workspace,edge});
  await map.waitForFunction(()=>backdropRoute?.ids.join(',')==='visible-a,visible-b');
  assert.ok(!await map.evaluate(hint=>window.fixtureCanvasText.includes(hint),hint));
  ownerEmpty=true;await owner.reload({waitUntil:'load'});
  await owner.waitForFunction(hint=>window.fixtureCanvasText.includes(hint),hint);
  assert.deepEqual(errors,[]);
  console.log('PASS: shipped backdrop handles '+(docsBusy?'busy 503':'empty')+' AI document scope; separate manual map and verified AI route remain functional');
 }finally{releaseCode?.();await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1;});
