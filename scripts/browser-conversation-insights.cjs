'use strict';
const assert = require('node:assert/strict');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');
(async () => {
  const {AIDE_TEST_URL: base, AIDE_TEST_TOKEN: token, AIDE_CHROMIUM_EXECUTABLE: executablePath} = process.env;
  assert(base && token, 'requires an isolated test server and token');
  const browser = await chromium.launch({headless:true, executablePath, args:['--no-sandbox','--disable-dev-shm-usage']});
  try {
    const context = await browser.newContext({viewport:{width:1440,height:960},locale:'zh-CN'});
    await context.addInitScript(value => {
      localStorage.setItem('aide-token',value);
      localStorage.setItem('aide.ui',JSON.stringify({version:1,theme:'light',palette:'comfort',language:'zh-CN',startupAnimation:'off',motion:'reduced'}));
    }, token);
    const page = await context.newPage();
    await page.goto(base);
    await page.locator('#brand-button:visible, #brand-mini:visible').first().click();
    await page.locator('.settings-nav-list').getByRole('button',{name:'数据分析',exact:true}).click();
    await page.locator('.settings-subnav').getByRole('tab',{name:'会话分析',exact:true}).click();
    const grid = page.locator('.conversation-insights-grid');
    await grid.getByRole('list',{name:'热门话题前 10'}).getByText('Git 与版本管理',{exact:true}).waitFor();
    await grid.getByRole('list',{name:'用户输入前 10'}).getByText('git 代码',{exact:true}).waitFor();
    await grid.getByRole('list',{name:'Aide 输出前 10'}).getByText('先看工作区',{exact:true}).waitFor();
    await page.setViewportSize({width:390,height:850});
    await page.getByRole('button',{name:'重新分析',exact:true}).click();
    await grid.getByRole('list',{name:'Aide 输出前 10'}).waitFor();
    const withinViewport=await grid.evaluate(el=>el.getBoundingClientRect().right<=innerWidth && el.scrollWidth<=el.clientWidth);
    assert(withinViewport,'ranking has no horizontal overflow on a narrow device');
    console.log('PASS: real Aide settings tab, three lists, refresh and narrow UI');
  } finally { await browser.close(); }
})().catch(error => { console.error(error);process.exitCode=1; });
