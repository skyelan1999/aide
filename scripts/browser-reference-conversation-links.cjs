'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const os = require('node:os');
const net = require('node:net');
const {spawn} = require('node:child_process');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');

// Run against a real disposable Aide binary and its real reference HTTP and
// draw.io viewer, never the running user's workspace or a model endpoint.
const binary = process.env.AIDE_REFERENCE_TEST_BINARY;
assert(binary, 'set AIDE_REFERENCE_TEST_BINARY to an isolated Aide build');
const relative = 'Design Spec/方案B_双相机聚合 #1.drawio';
const href = relative.split('/').map(encodeURIComponent).join('/');
const graph = label => '<mxfile><diagram name="Plan B"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="'+label+'" vertex="1" parent="1"><mxGeometry x="40" y="40" width="240" height="55" as="geometry"/></mxCell></root></mxGraphModel></diagram></mxfile>';
const delay = ms => new Promise(resolve=>setTimeout(resolve,ms));
async function freePort() {
  const server = net.createServer();
  await new Promise((ok,no)=>server.on('error',no).listen(0,'127.0.0.1',ok));
  const {port} = server.address();
  await new Promise((ok,no)=>server.close(e=>e?no(e):ok()));
  return port;
}
(async()=>{
  const tmp = await fs.realpath(await fs.mkdtemp(path.join(os.tmpdir(),'aide-reference-link-')));
  const roots = Object.fromEntries(['home','workspace','context','data'].map(x=>[x,path.join(tmp,x)]));
  let proc, browser, logs = '';
  try {
    await Promise.all(Object.values(roots).map(p=>fs.mkdir(p)));
    const docs = path.join(roots.workspace,'refs');
    for (const [base, marker] of [[docs,'Reference diagram'],[roots.workspace,'Workspace decoy']]) {
      const file = path.join(base,relative);
      await fs.mkdir(path.dirname(file),{recursive:true});
      await fs.writeFile(file,graph(marker));
    }
    const port = await freePort();
    const origin = 'https://127.0.0.1:'+port;
    const fixtureID='referencefixture0001';
    const stamp='2026-12-02T00:00:00Z';
    const sourceReceipt={path:relative,source:'system-docs',targetPath:'/workspace/refs/'+relative,content:'fixture',applied:true};
    const run=(id,links,files)=>({id,workspaceId:'local||',mode:'chat',prompt:'Fixture '+id,status:'completed',created:stamp,
      files,commands:[],toolUses:[],steps:[{name:'chat',status:'completed',content:links}]});
    const session={id:fixtureID,title:'Reference links',number:1,created:stamp,updated:stamp,messages:[],runs:[
      run('origin','[旧相对链接]('+href+') [旧深层链接]('+origin+'/'+href+') [引用限定](/sources/system-docs/'+href+')',[sourceReceipt]),
      run('decoy','[工作区限定](/workspace/'+href+') [重复路径]('+href+')',[sourceReceipt,{path:relative,content:'workspace',applied:true}]),
      run('no-evidence','[无回执深层]('+origin+'/route/example.drawio) [外部](https://example.invalid/'+href+') [API](/api/file?path='+href+')',[]),
    ]};
    await fs.mkdir(path.join(roots.data,'sessions','active'),{recursive:true});
    await fs.writeFile(path.join(roots.data,'sessions','active','session-'+fixtureID+'.json'),JSON.stringify(session));
    proc = spawn(path.resolve(binary),[],{cwd:tmp,env:{
      PATH:process.env.PATH, TMPDIR:tmp, HOME:roots.home, AIDE_ADDR:'127.0.0.1:'+port,
      AIDE_WORKSPACE:roots.workspace,AIDE_CONTEXT:roots.context,AIDE_DATA:roots.data,AIDE_HOST_LOCAL:tmp,
    },stdio:['ignore','pipe','pipe']});
    proc.on('error',error=>{logs+=String(error);});
    proc.stdout.on('data',b=>{logs=(logs+b).slice(-20000);});
    proc.stderr.on('data',b=>{logs=(logs+b).slice(-20000);});
    const auth=path.join(roots.data,'auth/access-token');
    let token='';
    for(let i=0;i<100 && !token && proc.exitCode===null;i++){
      token=await fs.readFile(auth,'utf8').then(x=>x.trim(),()=> '');
      if(!token)await delay(100);
    }
    assert(token,'disposable server did not write its access token');
    browser=await chromium.launch({headless:true,executablePath:process.env.AIDE_CHROMIUM_PATH||undefined});
    const ctx=await browser.newContext({ignoreHTTPSErrors:true, viewport:{width:1250,height:850},locale:'zh-CN'});
    await ctx.addInitScript(({origin,token})=>{
      if(location.origin!==origin)return;
      localStorage.setItem('aide-token',token);
      localStorage.setItem('aide.ui',JSON.stringify({version:1,language:'zh-CN',theme:'light',startupAnimation:'off'}));
    },{origin,token});
    await ctx.route('**/*',route=>new URL(route.request().url()).origin===origin?route.continue():route.abort());
    const page=await ctx.newPage();
    const opened=[], errors=[];
    page.on('pageerror',error=>errors.push(error.message));
    page.on('request',rq=>{
      const u=new URL(rq.url());
      if(u.pathname==='/api/file')opened.push([u.searchParams.get('source'),u.searchParams.get('root'),u.searchParams.get('path')]);
    });
    for(let i=0;i<100;i++){
      try { const resp=await ctx.request.get(origin+'/healthz',{timeout:1000}); if(resp.ok())break; }
      catch(error){if(i===99)throw error;}
      await delay(100);
    }
    await page.goto(origin+'/',{waitUntil:'domcontentloaded'});
    await page.waitForFunction(()=>!!state.config?.workspaceId && state.sources.some(s=>s.id==='system-docs') && markdownRendererReady());
    await page.evaluate(async()=>{
      const existing=await api('/workspace-config');
      await api('/workspace-config',{method:'PUT',body:JSON.stringify({...existing,docs:{location:'local',path:'/workspace/refs'}})});
      await loadSourcesList();
    });
    assert.equal(await page.evaluate(()=>state.sources.find(s=>s.id==='system-docs')?.config.path),'/workspace/refs');
    await page.evaluate(async(fixtureID)=>{
      state.root='context';
      state.source='context'; // Different reference selected throughout the checks.
      await selectSession(fixtureID);
    },fixtureID);
    const link = name=>page.getByRole('link',{name,exact:true});
    const clickAndCheck=async(name,filename,request)=>{
      const last=opened.length;
      await link(name).click();
      await page.frameLocator('#editor-preview iframe').getByText(filename,{exact:true}).first().waitFor({state:'visible',timeout:25000});
      assert.deepEqual(opened.slice(last),[request]);
      await page.waitForFunction(()=>!state.file?.fresh);
      await page.locator('#editor-dialog').evaluate(d=>d.close());
      assert.equal(await page.evaluate(()=>state.source),'context');
    };
    await link('旧相对链接').hover();
    assert.equal(await link('旧相对链接').getAttribute('title'),'/workspace/refs/'+relative);
    const reference = ['system-docs',null,relative];
    await clickAndCheck('旧相对链接','Reference diagram',reference);
    await clickAndCheck('旧深层链接','Reference diagram',reference);
    await link('引用限定').focus();
    assert.equal(await link('引用限定').getAttribute('title'),'/workspace/refs/'+relative);
    await clickAndCheck('引用限定','Reference diagram',reference);
    await clickAndCheck('工作区限定','Workspace decoy',[null,'workspace',relative]);
    const last=opened.length;
    await link('重复路径').click();
    assert.equal(await link('重复路径').getAttribute('title'),null);
    assert.equal(opened.length,last);
    for(const name of ['无回执深层','外部','API']){
      await link(name).hover();
      assert.equal(await link(name).getAttribute('data-internal-link'),null);
      assert.equal(await link(name).getAttribute('title'),null);
    }
    const bad=await page.evaluate(()=>{
      const parse=(s)=>conversationFileTarget(s);
      return [parse('/sources/system-docs/%2E%2E/secret.drawio'),parse(location.origin+'/workspace/../secret.drawio'),
        parse('/sources/system-docs/%5Cother.drawio'),parse('/sources/system-docs/.AIDE-DATA/token.txt')];
    });
    assert.deepEqual(bad,[null,null,null,null]);
    // Reference visibility, disabled sources and changed destination each
    // reject a historical target, never try the workspace decoy.
    for(const kind of ['hidden','disabled','rebound','unconfigured']){
      const snapshot=await page.evaluate(kind=>{
        const source=state.sources.find(s=>s.id==='system-docs');
        const snapshot=structuredClone(source);
        if(kind==='hidden')source.aiVisible=false;
        if(kind==='disabled')source.enabled=false;
        if(kind==='rebound')source.config.path='/workspace/replaced';
        if(kind==='unconfigured')source.config.path='';
        return snapshot;
      },kind);
      await link('旧相对链接').hover();
      assert.equal(await link('旧相对链接').getAttribute('title'),null);
      await link('旧相对链接').click();
      assert.equal(opened.length,last);
      await page.evaluate(snapshot=>Object.assign(state.sources.find(s=>s.id==='system-docs'),snapshot),snapshot);
    }
    // Actual Windows metadata shape: host path can be backslash + slash mixed.
    const actual=await page.evaluate(({relative})=>{
      const receipt=state.session.runs[0].files[0], source=state.sources.find(s=>s.id==='system-docs');
      const saved={root:source.config.path,targetPath:receipt.targetPath};
      source.config.path='R:\\reference-fixtures\\automation-docs';
      receipt.targetPath=source.config.path+'/'+relative;
      return saved;
    },{relative});
    await link('旧相对链接').evaluate(anchor=>anchor.blur());
    await link('旧相对链接').focus();
    assert.equal(await link('旧相对链接').getAttribute('title'),'R:\\reference-fixtures\\automation-docs\\'+relative.replaceAll('/','\\'));
    await page.evaluate(actual=>{
      state.session.runs[0].files[0].targetPath=actual.targetPath;
      state.sources.find(s=>s.id==='system-docs').config.path=actual.root;
    },actual);
    // Source Markdown continues to use its captured viewer source, not the
    // conversation delegation or the active pane.
    const preview=await page.evaluate(()=>{
      const host=document.createElement('div'); document.body.append(host);
      setupMarkdownPreview(host,'[相邻](diagram.drawio)','notes/readme.md',{root:'context',source:'system-docs'});
      const anchor=host.querySelector('a');
      const value={marked:anchor.hasAttribute('data-internal-link'),href:anchor.getAttribute('href')};host.remove();
      return value;
    });
    assert.equal(preview.marked,false);
    assert.deepEqual(JSON.parse(decodeURIComponent(preview.href.split('#file=')[1])),{root:'context',source:'system-docs',path:'notes/diagram.drawio'});
    // The actual recovery record must retain the reference binding, not the
    // other pane selection or the workspace decoy.
    await link('引用限定').click();
    await page.waitForFunction(async(relative)=>{
      const saved=await window.AideContinuity.readTab(recoveryScope(),'scene','workbench');
      return saved?.openFile?.root==='context' && saved.openFile.source==='system-docs' && saved.openFile.path===relative;
    },relative);
    await page.reload({waitUntil:'domcontentloaded'});
    await page.waitForFunction(fixtureID=>recoveryReady && state.session?.id===fixtureID,fixtureID);
    await page.frameLocator('#editor-preview iframe').getByText('Reference diagram',{exact:true}).first().waitFor({state:'visible',timeout:25000});
    assert.deepEqual(await page.evaluate(()=>[state.file.root,state.file.source,state.file.path]),['context','system-docs',relative]);
    assert.deepEqual(errors,[]);
    console.log('PASS real local Aide and Chromium: reference/legacy/explicit routes, visible graph vs workspace decoy, Windows/POSIX tooltip, active pane/Markdown isolation, and unavailable/rebound/ambiguous/traversal guards');
  } catch(error) {
    console.error(logs);
    throw error;
  } finally {
    if(browser)await browser.close();
    if(proc && proc.exitCode===null){
      proc.kill();
      await Promise.race([new Promise(ok=>proc.once('exit',ok)),delay(5000)]);
    }
    await fs.rm(tmp,{recursive:true,force:true});
  }
})().catch(error=>{console.error(error);process.exitCode=1;});
