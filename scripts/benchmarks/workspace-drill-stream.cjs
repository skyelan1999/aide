'use strict';
const assert=require('node:assert/strict');
const { chromium }=require(process.env.AIDE_PLAYWRIGHT_MODULE || 'playwright');
(async()=>{
 const base=process.env.AIDE_TEST_URL, token=process.env.AIDE_TEST_TOKEN;
 assert.match(base,/^https:\/\/127\.0\.0\.1:[0-9]+$/,'use only the private runner’s loopback instance');
 assert.match(process.env.AIDE_TEST_SPKI || '',/^[A-Za-z0-9+/]{43}=$/,'require the isolated certificate pin');
 const browser=await chromium.launch({executablePath:process.env.AIDE_CHROMIUM_PATH || undefined,headless:true,args:['--single-process','--no-zygote','--disable-gpu','--ignore-certificate-errors-spki-list='+process.env.AIDE_TEST_SPKI]});
 try{
  const page=await browser.newPage({viewport:{width:1280,height:850}});
  await page.route('**/*',r=>new URL(r.request().url()).origin===base ? r.continue() : r.abort());
  let events=0;
  page.on('request',r=>{if(new URL(r.url()).pathname.endsWith('/events'))events++;});
  await page.addInitScript(t=>localStorage.setItem('aide-token',t),token);
  await page.goto(base,{waitUntil:'domcontentloaded'});
  await page.waitForFunction(()=>document.querySelector('#sessions')?.querySelector('button'),null,{timeout:15000});
  await page.evaluate(()=>selectSession('drill000001'));
  await page.waitForFunction(()=>state.session?.id==='drill000001'&&document.querySelector('#timeline article.run'),null,{timeout:15000});
  assert.equal(await page.evaluate(()=>state.config?.model),'qa-fixture','real or different model configured; refusing to send');
  await page.locator('#prompt').fill('模拟流式滚动验证，不要使用任何工具。');
  await page.locator('#send').click({timeout:7000});
  await page.waitForFunction(()=>Object.values(state.live||{}).some(v=>typeof v==='string'&&v.includes('QA')),null,{timeout:11000});
  const old=await page.evaluate(()=>{const c=document.querySelector('#conversation');c.scrollTop=Math.round(c.scrollHeight*.35);c.dispatchEvent(new Event('scroll'));return c.scrollTop;});
  assert(old>0,'large conversation must actually scroll');
  await page.waitForTimeout(870);
  const still=await page.evaluate(()=>({top:document.querySelector('#conversation').scrollTop,live:Object.values(state.live||{}).some(v=>typeof v==='string'&&v.includes('QA'))}));
  assert(still.live&&Math.abs(still.top-old)<5,'scrolling back during live output must not jump');
  await page.locator('#jump-bottom').click({timeout:6000});
  await page.waitForFunction(()=>Array.from(document.querySelectorAll('#timeline .chat-answer')).some(n=>n.innerText.includes('这不是真实 AI 推理。')),null,{timeout:16000});
  await page.waitForFunction(()=>state.session?.runs?.at(-1)?.status==='completed',null,{timeout:10000});
  const res=await page.evaluate(()=>{const c=document.querySelector('#conversation');return {gap:c.scrollHeight-c.scrollTop-c.clientHeight,last:state.session.runs.at(-1).status}});
  assert(res.gap<80,'conversation should stay near bottom when following');
  assert(events>0,'real EventSource must have been opened');
  const saved=await page.evaluate(async t=>{
   const r=await fetch('/api/sessions/drill000001?limit=2',{headers:{Authorization:'Bearer '+t}});
   if(!r.ok)throw Error('isolated saved history could not be read');
   const run=(await r.json()).runs.at(-1);
   return {status:run.status,text:run.steps.find(s=>s.name==='chat')?.content};
  },token);
  assert.equal(saved.status,'completed');
  assert.equal(saved.text,'【QA 模拟对话】已验证浏览器、Go API 与模型适配器之间的请求链路；这不是真实 AI 推理。');
  console.log(JSON.stringify({SSE:'pass',streamObserved:true,oldScroll:old,oldScrollDuringStream:still.top,followBottomGap:res.gap,completion:res.last,fullTextPersisted:true,network:'isolated mock provider only'}));
 } finally {await browser.close();}
})().catch(e=>{console.error(String(e));process.exitCode=1;});
