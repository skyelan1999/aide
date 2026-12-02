'use strict';
const assert=require('node:assert/strict'),fs=require('node:fs/promises'),path=require('node:path');
const {chromium}=require(process.env.AIDE_PLAYWRIGHT_MODULE||'./browser-runtime/node_modules/playwright');
const web=path.resolve(__dirname,'../internal/server/web');
const origin='https://history-fixture.invalid';
const fromLines=['const mode = "关闭";','let count = 12;','const guard = "<b>旧</b>";','const state = "👩🏽‍💻";','stable','old separate','tail'];
const toLines=['const mode = "开启";','let count\t= 12;','const guard = "<b>新</b>";','const state = "👨🏾‍💻";','stable','tail','new separate'];
const before=fromLines.join('\n'),after=toLines.join('\n');
const patch='diff --git a/code.js b/code.js\n--- a/code.js\n+++ b/code.js\n@@ -1 +1 @@\n-const mode = "关闭";\n+const mode = "开启";\n';
const maybeEvidence=process.env.AIDE_COMPONENT_EVIDENCE_DIR;
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.AIDE_CHROMIUM_PATH||undefined});
 const errors=[],access=[],writes=[];let page;
 try {
  const ctx=await browser.newContext({viewport:{width:1280,height:900},locale:'zh-CN'});
  await ctx.addInitScript(()=>{
   localStorage.setItem('aide-token','history-ui-fixture');
   localStorage.setItem('aide.ui',JSON.stringify({version:1,language:'zh-CN',theme:'light',palette:'comfort',startupAnimation:'off'}));
  });
  page=await ctx.newPage();
  page.on('pageerror',e=>errors.push(e.message));
  await page.route('**/*',async route=>{
   const rq=route.request(),u=new URL(rq.url()),q=u.searchParams;
   if(u.origin!==origin)return route.abort();
   if(u.pathname.startsWith('/api/')){
    access.push([u.pathname,rq.method(),q.get('path'),q.get('from'),q.get('to')]);
    if((u.pathname==='/api/file'||u.pathname.startsWith('/api/file/'))&&rq.method()!=='GET')writes.push(rq.method()+' '+u.pathname);
    if(u.pathname==='/api/lock-state')return route.fulfill({json:{locked:false,gen:1,hasPassword:false}});
    if(u.pathname==='/api/config')return route.fulfill({json:{workspaceId:'history-fixture',workspaceDisplay:'/workspace'}});
    if(u.pathname==='/api/profiles')return route.fulfill({json:{profiles:[]}});
    if(u.pathname==='/api/file')return route.fulfill({json:{content:after,hash:'document',workspaceId:'history-fixture'}});
    if(u.pathname==='/api/file/git-history'){
     return route.fulfill({json:q.has('from')
      ? {available:true,before:{exists:true,content:before},after:{exists:true,content:after},diff:patch}
      : {available:true,head:'a'.repeat(40),versions:[]}});
    }
    if(u.pathname==='/api/file/history'){
     return route.fulfill({json:q.has('revision')
      ? {content:before,revision:{assets:[]}}
      : {enabled:true,versions:[{id:'000001',created:'2026-12-02T00:00:00Z'}]}});
    }
    if(u.pathname==='/api/sources')return route.fulfill({json:{sources:[]}});
    if(u.pathname==='/api/sessions'||u.pathname==='/api/files')return route.fulfill({json:[]});
    return route.fulfill({json:{}});
   }
   const file=path.resolve(web,'.'+(u.pathname==='/'?'/index.html':u.pathname));
   if(!file.startsWith(web+path.sep))return route.abort();
   try{await fs.access(file);return route.fulfill({path:file});}catch{return route.fulfill({status:404});}
  });
  await page.goto(origin+'/',{waitUntil:'domcontentloaded'});
  await page.waitForFunction(()=>typeof openFile==='function'&&typeof editorHistory==='object'&&!!state.config?.workspaceId&&window.LockCluster?.snapshot().settled&&!window.LockCluster.snapshot().locked);
  const comparison=page.locator('.md-history-dialog .md-history-comparison:visible');
  const highlights=async(side)=>{
   const loc=comparison.locator('pre').nth(side);
   await loc.locator('.md-history-inline').first().waitFor({state:'visible'});
   return await loc.locator('.md-history-inline').evaluateAll(nodes=>nodes.map(n=>n.textContent));
  };
  const assertPanes=async()=>{
   assert.deepEqual(await highlights(0),['关闭',' ','旧','👩🏽‍💻']);
   assert.deepEqual(await highlights(1),['开启','\t','新','👨🏾‍💻']);
   const panes=await comparison.locator('pre').evaluateAll(pres=>pres.map(pre=>[...pre.children].map(line=>({text:line.textContent,cls:line.className,inline:!!line.querySelector('.md-history-inline')}))));
   assert.deepEqual(panes[0].filter(r=>r.text!=='\u00a0').map(r=>r.text),fromLines);
   assert.deepEqual(panes[1].filter(r=>r.text!=='\u00a0').map(r=>r.text),toLines);
   assert.ok(panes[0].find(r=>r.text==='old separate').cls.includes('-removed'));
   assert.ok(panes[1].find(r=>r.text==='new separate').cls.includes('-added'));
   assert.ok(!panes[0].find(r=>r.text==='old separate').inline&&!panes[1].find(r=>r.text==='new separate').inline);
   assert.equal(await comparison.locator('pre b').count(),0,'file text is never interpreted as HTML');
   const whitespace=comparison.locator('pre').nth(1).locator('.md-history-inline').nth(1);
   const stroke=await whitespace.evaluate(n=>({width:n.getBoundingClientRect().width,border:getComputedStyle(n).borderBottomStyle,tint:getComputedStyle(n).backgroundColor}));
   assert.ok(stroke.width>0 && stroke.border==='solid' && !/rgba\(0, 0, 0, 0\)|transparent/.test(stroke.tint),JSON.stringify(stroke));
  };
  const closeHistory=()=>page.locator('.md-history-dialog header button').click();
  const openEditor=async(file)=>{
   await page.evaluate(file=>openFile(file,{workspace:true}),file);
   await page.locator('#editor-history').click();
  };
  const screenshot=async name=>{
   if(!maybeEvidence)return;
   await fs.mkdir(maybeEvidence,{recursive:true});
   await page.locator('.md-history-dialog').screenshot({path:path.join(maybeEvidence,name+'.png')});
  };

  await openEditor('code.js');
  await assertPanes();
  assert.match(await page.locator('.git-history-status').innerText(),/未保存/);
  await page.locator('.git-history-controls select').nth(1).selectOption('worktree');
  await page.locator('.git-history-controls button[type=submit]').click();
  await assertPanes();
  await page.locator('.git-history-result details summary').click();
  assert.equal(await page.locator('.git-history-patch').textContent(),patch,'raw Git patch remains copyable and unmodified');
  assert.equal(await page.locator('.git-history-patch .md-history-inline').count(),0);
  await screenshot('git-history-inline');
  await closeHistory();
  await page.locator('.md-history-dialog').waitFor({state:'detached'});
  await page.locator('#editor-dialog').evaluate(d=>new Promise(done=>{d.addEventListener('close',()=>done(),{once:true});d.close();}));

  await page.setViewportSize({width:640,height:860});
  await page.evaluate(()=>document.documentElement.dataset.theme='dark');
  await openEditor('notes.md');
  await page.locator('.md-history-layout nav button').first().click();
  await assertPanes();
  await screenshot('markdown-history-inline');
  const editor=await page.locator('#editor').inputValue();
  assert.equal(editor,after);
  assert.ok(access.some(([p,m,f,from,to])=>p==='/api/file/git-history'&&f==='code.js'&&from&&to==='worktree'&&m==='GET'));
  assert.ok(access.some(([p,m,f])=>p==='/api/file/history'&&f==='notes.md'&&m==='GET'));
  assert.deepEqual(writes,[]);
  assert.deepEqual(errors,[]);
  console.log('PASS Mac Chromium production editor and both history entry points (fixture API): paired edits CJK 关闭→开启, space→tab, literal 旧→新, 👩🏽‍💻→👨🏾‍💻, unpaired whole rows, scoped GETs, unchanged raw Git patch');
 }catch(error){
  console.error({errors,access,workbench:await page?.evaluate(()=>({
   dialogs:[...document.querySelectorAll('dialog[open]')].map(d=>[d.id,d.className,d.textContent.slice(-900)]),
   toast:document.querySelector('#toast').textContent,
   blocked:window.LockCluster?.snapshot(),
   file:state.file?.path,
  })).catch(()=>null)});
  throw error;
 }finally{await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1;});
