'use strict';

const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');

const {AIDE_TEST_URL: base, AIDE_TEST_DATA: data, AIDE_EVIDENCE_DIR: out} = process.env;
if (!base || !data || !out) throw Error('Set isolated fixture paths');

(async () => {
  fs.mkdirSync(out, {recursive:true});
  const browser = await chromium.launch({headless:true, ...(process.env.AIDE_CHROMIUM_PATH ? {executablePath:process.env.AIDE_CHROMIUM_PATH} : {})});
  try {
    const context = await browser.newContext({viewport:{width:1440,height:960},locale:'zh-CN',ignoreHTTPSErrors:true});
    await context.addInitScript(token=>{
      localStorage.setItem('aide-token', token);
      localStorage.setItem('aide.ui',JSON.stringify({version:1, language:'zh-CN',theme:'dark',palette:'blue',startupAnimation:'off'}));
    },fs.readFileSync(path.join(data,'auth/access-token'),'utf8').trim());
    const page = await context.newPage();
    const writes = [];
    page.on('request', request => {
      if (request.method() === 'POST') writes.push(new URL(request.url()).pathname);
    });
    await page.goto(base, {waitUntil:'domcontentloaded'});
    await page.getByText('Audit fixture', {exact:true}).first().click();
    const audit = page.locator('.grouped-file-audit');
    await audit.getByRole('button',{name:'开启分块审计'}).click();
    const group = (name)=>audit.locator('.grouped-audit-block').filter({has:page.locator('summary').filter({hasText:name})});
    const code=group('代码'), tests=group('测试');
    const ensure = async (area,label) => {await area.locator(':scope > summary').filter({hasText:label}).waitFor();};
    await ensure(code,'待审计');
    await code.locator(':scope > summary').click();
    await code.locator('.grouped-audit-file > summary').click();
    await code.getByText('new code',{exact:true}).waitFor();
    await code.getByRole('textbox',{name:'审计意见'}).fill('Reviewed API');
    await code.getByRole('button',{name:'批准此块'}).click();
    await ensure(code,'已批准');
    await tests.locator(':scope > summary').click();
    await tests.getByRole('textbox',{name:'审计意见'}).fill('Add a boundary case');
    await tests.getByRole('button',{name:'退回此块重改'}).click();
    await ensure(tests,'退回重改');
    const apply = audit.getByRole('button',{name:'仅应用本次已审计的提案'});
    assert(await apply.isDisabled());
    await audit.getByRole('button',{name:'把退回意见填入输入框'}).click();
    assert.match(await page.locator('#prompt').inputValue(), /app_test.go[\s\S]*Add a boundary case/);
    assert(!writes.some(route=>/\/(apply|task|run|steer)(?:\/|$)/.test(route)), 'draft must not submit or apply');
    await page.setViewportSize({width:390,height:850});
    await audit.screenshot({path:path.join(out,'grouped-audit-mobile.png')});
    await page.setViewportSize({width:1440,height:960});
    await page.reload({waitUntil:'domcontentloaded'});
    const selected=page.getByText('Audit fixture',{exact:true}).first(); await selected.click();
    await ensure(tests,'退回重改');
    if (!await tests.getByRole('textbox',{name:'审计意见'}).isVisible()) await tests.locator(':scope > summary').click();
    assert.equal(await tests.getByRole('textbox',{name:'审计意见'}).inputValue(),'Add a boundary case');
    await tests.getByRole('button',{name:'批准此块'}).click();
    await ensure(tests,'已批准');
    await apply.click();
    await page.getByText('✓ 已应用文件修改。命令验证结果以命令面板为准。',{exact:true}).waitFor();
    assert.equal(writes.filter(route=>route.endsWith('/apply')).length,1);
    await context.close();
    console.log('PASS: actual Aide browser audit + HTTP + file application, mobile view, persisted notes, draft-only rework');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
