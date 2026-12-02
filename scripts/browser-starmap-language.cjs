'use strict';
// Test shipped locale, UI and graph rendering against a controlled index.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');
const web = path.resolve('internal/server/web');
const origin = 'https://aide-language-fixture.test';
const workspace = 'fixture-workspace';
const identity = {workspace, epoch:'fixture', policy:'fixture'};
const busy = '资料更新扫描繁忙；尚无可用的完整快照，请稍后重试';
const node = name => ({id:'F'+name,kind:'file',name,path:name,region:'workspace',root:'workspace',size:7});
const sources = [
  {id:'workspace',region:'workspace',name:'工作区',type:'local',state:'partial',nodeCount:1,coverage:{progressive:true,pending:2,materialPending:7,reasons:['material_pending'],textBytesPerFile:8192},message:'分批索引中，未扫描区域保持上一周期快照；7 个条目等待分批复核，未复核区域保留上次观察'},
  {id:'sessions',region:'sessions',name:'会话',type:'session',state:'partial',nodeCount:0,message:'会话数量达到200条索引预算；总会话数未统计 部分旧摘要/消息缺少工作区归属，只纳入可归属当前工作区的正文。'},
  {id:'s-remote',region:'s-remote',name:'保留引用原名',type:'sftp',state:'unavailable',nodeCount:0,message:'来源扫描未完成，保留已发布节点并稍后重试'}
];
const graph = {workspace,revision:'one',reset:true,nodes:[node('中文文件.md')],edges:[],sources,warnings:[]};
(async()=>{
 const browser = await chromium.launch({headless:true});
 try{
  const context=await browser.newContext({locale:'en-US',reducedMotion:'reduce',viewport:{width:1280,height:850}});
  await context.addInitScript(()=>localStorage.setItem('aide-token','starmap-test-token'));
  const page=await context.newPage(),errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  let state='cold';
  await context.route(origin+'/**',async route=>{
   const url=new URL(route.request().url());
   const json=(status,value)=>route.fulfill({status,contentType:'application/json',body:JSON.stringify(value)});
   if(url.pathname==='/lock-cluster.js')return route.fulfill({contentType:'text/javascript',body:'/* unlocked test fixture */'});
   if(url.pathname.endsWith('/identity'))return json(200,identity);
   if(url.pathname.endsWith('/updates'))return state==='cold'||state==='busy'?json(503,{error:busy}):json(200,state==='complete'?{...graph,revision:'two',sources:[],nodes:[...graph.nodes,node('new.md')]}:graph);
   if(url.pathname.startsWith('/api/'))return json(200,{});
   const target=path.resolve(web,'.'+url.pathname);
   if(!target.startsWith(web+path.sep)||!fs.existsSync(target)||!fs.statSync(target).isFile())return route.fulfill({status:404,body:''});
   return route.fulfill({path:target});
  });
  const check=(selector,re)=>page.waitForFunction(({selector,pattern})=>new RegExp(pattern).test(document.querySelector(selector)?.textContent||''),{selector,pattern:re.source},{timeout:12000}).catch(async error=>{throw new Error(selector+' expected '+re+'; got '+await page.locator(selector).textContent()+'; page errors: '+errors.join('; '),{cause:error});});
  const zh=()=>page.evaluate(()=>window.aideUI.set('language','zh-CN'));
  const en=()=>page.evaluate(()=>window.aideUI.set('language','en'));
  await page.goto(origin+'/starmap.html');
  await check('#status',/No snapshot for this view yet/);
  state='progress';
  await check('#cosmic-title',/^Universe$/);
  await check('#status',/7 entries/);
  await check('#counts',/^1 STARS \/ 0 CONNECTIONS$/);
  const tip=region=>page.locator(`#regions [data-region="${region}"]`).getAttribute('title');
  assert.match(await tip('workspace'),/7 items awaiting review/);
  assert.match(await tip('sessions'),/Some older summaries or messages lack a workspace association/);
  assert.match(await tip('s-remote'),/^保留引用原名.*Source scan incomplete/);
  assert.doesNotMatch(await tip('workspace'),/\p{Script=Han}/u);
  await check('#results',/中文文件\.md/);
  await zh();
  await check('#cosmic-title',/^宇宙$/);
  await check('#status',/待复核 7 个条目/);
  assert.match(await tip('workspace'),/未复核区域保留上次观察/);
  await en();
  await check('#cosmic-title',/^Universe$/);
  state='busy';
  await check('#status',/Showing the available star map/);
  await check('#counts',/^1 STARS \/ 0 CONNECTIONS$/);
  await zh();
  await check('#status',/正在显示已有星图/);
  await en();
  await check('#status',/Showing the available star map/);
  state='complete';
  await check('#counts',/^2 STARS \/ 0 CONNECTIONS$/);
  await check('#status',/Synced/);
  assert.deepEqual(errors,[]);
  console.log('PASS: bilingual live switch, scan coverage/tooltips, cold and cached 503 states, user names preserved, live recovery');
 }finally{await browser.close();}
})().catch(err=>{console.error(err);process.exitCode=1;});
