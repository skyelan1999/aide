'use strict';
const assert=require('node:assert/strict'),fs=require('node:fs');
const {chromium}=require(process.env.AIDE_PLAYWRIGHT_MODULE||'./browser-runtime/node_modules/playwright');
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.AIDE_CHROMIUM_PATH||undefined});
 try{
  const page=await browser.newPage({viewport:{width:390,height:844},reducedMotion:'reduce'});
  const web='internal/server/web/';
  const html=fs.readFileSync(web+'index.html','utf8');
  const progress=html.match(/<aside id="startup-progress"[^>]*>.*?<\/aside>/s)[0];
  await page.setContent(progress+'<dialog id="login-dialog"></dialog><dialog id="lock-screen" hidden></dialog>');
  await page.addStyleTag({content:fs.readFileSync(web+'experience.css','utf8')});
  await page.addScriptTag({content:fs.readFileSync(web+'startup-progress.js','utf8')});
  const app=fs.readFileSync(web+'app.js','utf8');
  const init=app.slice(app.indexOf('async function initialize()'),app.indexOf('\ninitialize()'));
  assert(init.includes('finishStartup'));
  await page.addScriptTag({content:`
   const gate = type => new Promise(ok => window[type]=ok);
   const state={config:{hasPassword:true}};
   const syncPanelButtons=()=>{};
   const refreshConfig=()=>gate('connected');
   const LockCluster=window.LockCluster={onReady:()=>gate('securityChecked'),effectiveLocked:()=>false};
   const showJoiningVeil=()=>{};const applyLockVisual=()=>{};const releaseLockVisual=()=>{};
   const loadSessions=()=>gate('sessionListLoaded');
   const loadProfiles=()=>{};const loadWorkspaceConfig=()=>{};const loadSourcesList=()=>{};
   const recoveryScope=()=>'';const loadInitialFilePanel=()=>gate('sceneRestored');
   const refreshChatDraftChoices=()=>{};const setupGlobalEvents=()=>{};const resetIdleTimer=()=>{};
   const openRoutedPluginWorkbench=()=>gate('routeOpened');let recoveryReady=false;
   const el=()=>null,t=x=>x;
   ${init}
   window.initRun=initialize().then(finishStartup);`});
  const meter=page.getByRole('progressbar');
  const check=async(value,msg)=>{
   await page.waitForFunction(text=>document.querySelector('#startup-progress-label').textContent===text,msg);
   assert.equal(await meter.evaluate(n=>n.value),value);
  };
  await check(0,'正在连接 Aide…');
  await page.evaluate(()=>{window.connected();});
  await check(1,'正在确认安全状态…');
  await page.evaluate(()=>{window.securityChecked();});
  await check(2,'正在加载工作区与会话…');
  await page.evaluate(()=>{window.sessionListLoaded();});
  await check(3,'正在恢复工作台…');
  await page.evaluate(()=>{window.sceneRestored();});
  await check(3,'正在恢复工作台…');
  await page.evaluate(()=>{window.routeOpened();return window.initRun;});
  await page.locator('#startup-progress').waitFor({state:'hidden'});
  await page.evaluate(()=>{window.AideStartupProgress.begin();window.AideStartupProgress.advance(1);window.AideStartupProgress.fail();});
  await page.waitForFunction(()=>document.querySelector('#startup-progress-label').textContent==='初始化未完成，请重新加载。');
  await page.getByRole('button',{name:'重新加载'}).waitFor();
  assert.equal(await page.locator('#startup-progress-meter').evaluate(n=>n.value),1);
  await page.evaluate(()=>document.querySelector('#login-dialog').showModal());
  await page.locator('#startup-progress').waitFor({state:'hidden'});
  console.log('PASS Chromium: actual 4-step initialization, waits for routed workbench, no fake completion on error, and authentication takes precedence.');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
