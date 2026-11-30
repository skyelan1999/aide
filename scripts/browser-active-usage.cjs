'use strict';
const assert = require('node:assert/strict');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');

(async () => {
  const {AIDE_TEST_URL: base, AIDE_TEST_TOKEN: token} = process.env;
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
    await page.clock.install({time: new Date('2026-11-30T06:35:00Z')});
    await page.goto(base);
    await page.bringToFront();
    await page.locator('#brand-button:visible, #brand-mini:visible').first().click();
    const nav = page.locator('.settings-nav-list');
    const tabs = page.locator('.settings-subnav');
    await nav.getByRole('button',{name:'系统',exact:true}).click();
    assert.equal(await tabs.getByRole('tab',{name:'消耗统计'}).count(),0);
    await nav.getByRole('button',{name:'数据分析',exact:true}).click();
    await tabs.getByRole('tab',{name:'消耗统计',exact:true}).click();
    await page.locator('.token-stats').waitFor();
    await tabs.getByRole('tab',{name:'使用时长',exact:true}).click();
    await page.getByRole('table',{name:'每日使用时长'}).waitFor();
    await page.clock.runFor(11000);
    const seconds=()=>page.evaluate(()=>window.AideUsageAnalytics.activeDays(localStorage,'7').at(-1).seconds);
    const first = await seconds();
    assert(first >= 5, 'trusted foreground interaction contributes time');
    const slider = page.getByRole('slider',{name:'查看某日使用时长'});
    const today = (await slider.getAttribute('aria-valuetext')).slice(0,10);
    await page.locator('.analytics-toolbar').getByRole('button',{name:'刷新',exact:true}).click();
    assert.match(await slider.getAttribute('aria-valuetext'), /今日（截至当前）/);
    assert.equal(await slider.getAttribute('max'),'6');
    assert.equal(await page.locator('.active-usage-y span').last().textContent(),'0 分钟 0 秒');
    assert.equal(await page.locator('.active-usage-line.is-partial').count(),1);
    await slider.focus();
    await page.keyboard.press('ArrowLeft');
    assert.doesNotMatch(await slider.getAttribute('aria-valuetext'), /今日（截至当前）/);
    assert.notEqual((await slider.getAttribute('aria-valuetext')).slice(0,10),today);
    await page.keyboard.press('End');
    assert.match(await slider.getAttribute('aria-valuetext'),/今日（截至当前）/);
    await page.evaluate(()=>{
      window.dispatchEvent(new Event('blur'));
      Object.defineProperty(document,'hasFocus',{configurable:true,value:()=>false});
    });
    const atBlur=await seconds();
    await page.clock.runFor(15000);
    assert.equal(await seconds(),atBlur,'background time is not recorded');
    await page.evaluate(()=>{
      Object.defineProperty(document,'hasFocus',{configurable:true,value:()=>true});
      document.getElementById('lock-screen').hidden=false;
    });
    await page.clock.runFor(15000);
    assert.equal(await seconds(),atBlur,'locked time is not recorded');
    await page.evaluate(()=>document.getElementById('lock-screen').hidden=true);
    await page.setViewportSize({width:390,height:850});
    await page.getByRole('button',{name:'近 30 天',exact:true}).click();
    assert.equal(await page.locator('.active-usage-table tbody tr').count(),30);
    assert.equal(await slider.getAttribute('max'),'29');
    assert(await page.locator('.active-usage-table').evaluate(node=>node.getBoundingClientRect().right<=innerWidth));
    assert(await page.locator('.active-usage-trend').evaluate(node=>node.getBoundingClientRect().right<=innerWidth));
    await page.getByRole('button',{name:'全部',exact:true}).click();
    assert.equal(await slider.getAttribute('max'),'89');
    assert.equal(await page.locator('.active-usage-table tbody tr').count(),90);
    await page.evaluate(()=>document.documentElement.dataset.theme='dark');
    assert(await page.locator('.active-usage-trend').evaluate(node=>getComputedStyle(node).backgroundColor!=='rgba(0, 0, 0, 0)'));
    console.log('PASS: real Aide settings, trend/range/keyboard, background/lock exclusions and narrow view');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
