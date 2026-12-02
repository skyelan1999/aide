'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');

// Load the real embedded assets in a background browser. API results are
// synthetic; this does not send model requests, apply real changes, or enable a plugin.
(async () => {
  const browser = await chromium.launch({headless:true, executablePath:process.env.AIDE_CHROMIUM_PATH || undefined});
  try {
    const context=await browser.newContext({viewport:{width:1280,height:850},locale:'zh-CN'});
    await context.addInitScript(()=>{
      localStorage.setItem('aide.ui',JSON.stringify({version:1,language:'zh-CN',theme:'light',palette:'comfort',startupAnimation:'off'}));
    });
    const page=await context.newPage();
    const root=path.resolve(__dirname,'../internal/server/web');
    await page.route('**/*',async route=>{
      const url=new URL(route.request().url());
      if(url.origin!=='https://receipt.invalid') return route.abort();
      if(url.pathname==='/api/profiles') return route.fulfill({json:{profiles:[]}});
      if(url.pathname.startsWith('/api/')) return route.fulfill({json:{}});
      const file=path.resolve(root,'.'+(url.pathname==='/'?'/index.html':url.pathname));
      if(!file.startsWith(root+path.sep)) return route.abort();
      try {
        await fs.access(file);
        return route.fulfill({path:file});
      } catch { return route.fulfill({status:404}); }
    });
    await page.goto('https://receipt.invalid/',{waitUntil:'domcontentloaded'});
    await page.evaluate(()=>{
      window.fixture={
        id:'receipt-run',mode:'chat',created:'2026-12-02T00:00:00Z',
        prompt:'Synthetic artifact',status:'awaiting_approval',
        steps:[{name:'chat',status:'completed',content:'声称已经测试通过并交付。'}],
        files:[{path:'fixture.pdf',before:'',content:'fixture'}],
        commands:['suggestion-only'],toolUses:[],
        delivery:{state:'pending_approval'}
      };
      state.session={id:'receipt-session',title:'Receipt lifecycle',runs:[window.fixture],messages:[]};
      renderSession();
    });
    const card=page.getByRole('region',{name:'任务系统回执'});
    const read=()=>card.innerText();
    assert.match(await read(), /待审批或应用/);
    assert.match(await read(), /已记录写入 0\/1 个文件/);
    assert.match(await read(), /无验证报告/);
    assert.doesNotMatch(await read(), /已经测试通过并交付/);
    assert.equal(await page.locator('article.run').getByText('声称已经测试通过并交付。').count(),1);
    await page.evaluate(()=>{
      const run=window.fixture;
      run.status='completed';run.files[0].applied=true;run.files[0].historyPending=true;
      run.delivery={state:'pending_execution',reason:'Synthetic delivery gap'};
      run.toolUses=[{tool:'record_verification',result:'report returned'}];
      run.steps.push({name:'file_application_receipt',status:'completed',content:'Synthetic actual write receipt'});
      renderSession();
    });
    assert.match(await read(), /已记录写入 1\/1 个文件/);
    assert.match(await read(), /历史快照待补录/);
    assert.match(await read(), /有 1 条验证报告调用，不代表通过/);
    assert.match(await read(), /待生成或核验制品/);
    await card.getByText('系统应用回执',{exact:true}).click();
    await card.getByText('Synthetic actual write receipt',{exact:true}).waitFor();
    assert.equal(await page.locator('article.run').getByText('声称已经测试通过并交付。').count(),1);
    // Delivery is a separate update: no model text, files, or other task fields change.
    await page.evaluate(()=>{
      window.fixture.delivery={state:'delivered',artifacts:['fixture.pdf']};
      renderSession();
    });
    assert.match(await read(), /系统已核验交付制品/);
    await card.getByText('Synthetic actual write receipt',{exact:true}).waitFor();
    await page.setViewportSize({width:390,height:850});
    assert(await card.evaluate(el=>el.scrollWidth<=el.clientWidth && el.getBoundingClientRect().right<=innerWidth));
    await card.getByRole('button',{name:'查看任务证据'}).focus();
    await page.keyboard.press('Enter');
    assert(await page.locator('#trajectory-sheet').evaluate(el=>el.classList.contains('open')));
    await page.evaluate(()=>{
      window.fixture.files=[];window.fixture.steps.length=1;window.fixture.toolUses=[];window.fixture.commands=[];delete window.fixture.delivery;
      renderSession();
    });
    assert.equal(await card.count(),0,'ordinary model prose does not generate system evidence');
    console.log('PASS: actual Aide run renderer in headless Chromium, synthetic approval/application/delivery transitions, scope and history semantics, narrow viewport, evidence navigation');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
