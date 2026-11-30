'use strict';

const assert = require('node:assert/strict');
const { chromium } = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');

(async () => {
  const { AIDE_TEST_URL: base, AIDE_TEST_TOKEN: token } = process.env;
  assert(base && token, 'requires an isolated test server and token');
  const browser = await chromium.launch({headless:true, executablePath:process.env.CHROMIUM_PATH || undefined, args:['--no-sandbox','--disable-dev-shm-usage']});
  try {
    const context = await browser.newContext({viewport:{width:1440,height:960},locale:'zh-CN'});
    await context.addInitScript(value=>{
      localStorage.setItem('aide-token',value);
      localStorage.setItem('aide.ui',JSON.stringify({version:1,theme:'light',palette:'comfort',language:'zh-CN',startupAnimation:'off',motion:'reduced'}));
    }, token);
    const page = await context.newPage();
    page.setDefaultTimeout(8000);
    let posts = 0;
    page.on('request', req => {
      if (new URL(req.url()).pathname === '/api/storage-usage' && req.method() === 'POST') posts++;
    });
    async function openStorage() {
      const brand = page.locator('#brand-button:visible, #brand-mini:visible').first();
      await brand.click();
      await page.locator('.settings-nav-list').getByRole('button',{name:'数据分析',exact:true}).click();
      await page.locator('.settings-subnav').getByRole('tab',{name:'存储使用分析',exact:true}).click();
    }
    await page.goto(base);
    await openStorage();
    await page.getByText('暂无存储快照。选择「重新扫描」生成第一份。',{exact:true}).waitFor();
    assert.equal(posts,0,'opening settings must not trigger a full walk');
    await page.getByRole('button',{name:'重新扫描',exact:true}).click();
    await page.getByText(/上次扫描完成于/).waitFor();
    await page.getByText('多磁盘占比',{exact:true}).waitFor();
    assert.equal(posts,1);
    await page.getByRole('button',{name:'关闭设置',exact:true}).click();
    await page.reload();
    await openStorage();
    await page.getByText(/上次扫描完成于/).waitFor();
    assert.equal(posts,1,'reload must return the previous scan without walking');

    // Control just the subsequent reporting path so a fast fixture still
    // exposes observable running and failed states in the real settings UI.
    let simulatedPost = false;
    let reads = 0;
    await page.route('**/api/storage-usage', async route=>{
      if (route.request().method()==='POST') {
        simulatedPost=true;
        return route.fulfill({status:202,json:{accepted:true}});
      }
      assert(simulatedPost);
      const sample = await route.fetch();
      const current = await sample.json();
      current.scan = reads++ === 0
        ? {state:'running',phase:'current-workspace',files:35,logicalBytes:59,completedData:{files:8,logicalBytes:47,categories:[{id:'sessions',files:3,logicalBytes:12}]}}
        : {state:'failed'};
      return route.fulfill({response:sample,json:current});
    });
    await page.getByRole('button',{name:'重新扫描',exact:true}).click();
    await page.getByText(/已读取 35 个文件.*Aide 数据已扫描：8 个文件/).waitFor();
    assert(await page.getByText('多磁盘占比',{exact:true}).isVisible());
    await page.getByText('本次扫描预览：Aide 数据主要分类（最多 8 项）',{exact:true}).click();
    await page.getByText(/3 个文件，12 B/).waitFor();
    await page.getByText('本次存储扫描未完成，仍显示上次扫描快照。',{exact:true}).waitFor();
    assert(await page.getByText('多磁盘占比',{exact:true}).isVisible());
    console.log('PASS: real Aide settings, initial empty state, explicit backend scan, persisted reload and simulated live/error progress over prior snapshot');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
