'use strict';
const assert=require('node:assert/strict'),fs=require('node:fs');
const {chromium}=require(process.env.AIDE_PLAYWRIGHT_MODULE||'./browser-runtime/node_modules/playwright');
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.AIDE_CHROMIUM_PATH||undefined});
 try{
  const page=await browser.newPage({viewport:{width:390,height:844}});
  await page.setContent('<main class="composer"><div class="input-wrap"><textarea aria-label="Message"></textarea><div class="input-actions"><button id="call" aria-label="电话">☎</button></div></div></main>');
  await page.addStyleTag({content:fs.readFileSync('internal/server/web/assistant-memory.css','utf8')});
  await page.addScriptTag({content:fs.readFileSync('internal/server/web/assistant-memory.js','utf8')});
  await page.evaluate(()=>{
   window.events=[];window.valid=true;window.engine='mixsoul';
   const record=(kind,text)=>({kind,text,id:kind,recordedAt:'2026-11-30',status:'active',importance:0.5,retention:0.4,sourceCount:1});
   window.panel=AideAssistantMemory.create({
    valid:()=>window.valid,session:()=>window.valid?'fixture':'elsewhere',engine:()=>window.engine,
    api:async(_,q)=>{
     window.events.push(q);
     const records=q.kind==='emotion'?[record('emotion','示例：交付结束后松了一口气')]:[record('fact','示例：偏好把结论放在第一句')];
     return {storage:{records:2,limit:20,queueDepth:0},total:records.length,records};
    }
   });
   document.body.prepend(window.panel.element);
   document.querySelector('.input-actions').prepend(window.panel.entry);
   return window.panel.sync();
  });
  const entry=page.getByRole('button',{name:'情感与记忆',exact:true});
  assert(await page.locator('.input-actions > button').first().evaluate(node=>node.classList.contains('assistant-memory-start')));
  await entry.click();
  const dialog=page.getByRole('dialog');
  await dialog.getByText('示例：交付结束后松了一口气',{exact:true}).waitFor();
  assert.equal(await dialog.getByRole('button',{name:'情感',exact:true}).getAttribute('aria-pressed'),'true');
  await dialog.getByRole('button',{name:'记忆',exact:true}).click();
  await dialog.getByText('示例：偏好把结论放在第一句',{exact:true}).waitFor();
  assert(!await dialog.getByText('示例：交付结束后松了一口气',{exact:true}).count());
  const bounds=await dialog.boundingBox();assert(bounds.x>=0 && bounds.x+bounds.width<=390);
  await page.keyboard.press('Escape');await dialog.waitFor({state:'hidden'});
  await page.evaluate(async()=>{window.engine='builtin';await window.panel.sync();});
  await entry.click();await dialog.getByText('当前助理未启用长期记忆。',{exact:true}).waitFor();
  assert.deepEqual(await page.evaluate(()=>window.events),[{operation:'status'},{operation:'list',offset:0,kind:'emotion'},{operation:'list',offset:0}]);
  await page.evaluate(async()=>{window.valid=false;await window.panel.sync();});
  await entry.waitFor({state:'hidden'});await dialog.waitFor({state:'hidden'});
  console.log('PASS Chromium: icon left of call, saved emotional records, memory view, keyboard close, narrow dialog, no writes, session invalidation.');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
