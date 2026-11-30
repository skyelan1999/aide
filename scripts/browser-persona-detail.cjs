'use strict';
const assert = require('node:assert/strict');
const { chromium } = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');

(async () => {
  const { AIDE_TEST_URL: base, AIDE_TEST_TOKEN: token } = process.env;
  assert(base && token, 'requires an isolated test server and token');
  const browser = await chromium.launch({headless:true, executablePath:process.env.CHROMIUM_PATH || undefined, args:['--no-sandbox','--disable-dev-shm-usage']});
  try {
    const context=await browser.newContext({viewport:{width:1440,height:960},locale:'zh-CN'});
    await context.addInitScript(value=>{
      localStorage.setItem('aide-token',value);
      localStorage.setItem('aide.ui',JSON.stringify({version:1,theme:'light',palette:'comfort',language:'zh-CN',startupAnimation:'off',motion:'reduced'}));
    }, token);
    const page=await context.newPage();
    page.setDefaultTimeout(8000);
    await page.goto(base);
    await page.locator('#brand-button:visible, #brand-mini:visible').first().click();
    await page.locator('.settings-nav-list').getByRole('button',{name:'助理与语音',exact:true}).click();
    await page.locator('.settings-subnav').getByRole('tab',{name:'aide 性格',exact:true}).click();
    const panel=page.locator('.personality-panel');
    const editor=panel.getByRole('textbox');
    const button=panel.getByRole('button',{name:'立即优化'});
    await page.getByText(/aide 不再随聊天或上下文压缩自动改写性格/).waitFor();
    await panel.getByText(/已优化 0 次 · .*4000 字符/).waitFor();
    const before=await editor.inputValue();
    assert(before.includes('\n- 先答重点'));
    await page.setViewportSize({width:390,height:810});
    await button.click();
    await panel.getByText(/已优化 1 次 · .*4000 字符/).waitFor();
    const after=await editor.inputValue();
    assert(after.startsWith(before+'\n\n'));
    assert(after.includes('排障交付时按已确认、未确认和下一步报告'));
    assert(await panel.getByRole('checkbox').isChecked());
    assert(await editor.evaluate(node=>node.getBoundingClientRect().right<=innerWidth));
    console.log('PASS: actual Aide persona setting, disclosure, manual refinement, exact original, status and narrow view');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
