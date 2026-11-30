'use strict';
const assert = require('node:assert/strict');
const { chromium } = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');
(async () => {
  const base = process.env.AIDE_TEST_URL, token = process.env.AIDE_TEST_TOKEN;
  assert(base && token, 'requires an isolated test server and token');
  const browser = await chromium.launch({headless:true,
    executablePath:process.env.AIDE_CHROMIUM_PATH || undefined,
    args:['--no-sandbox','--disable-dev-shm-usage']});
  try {
    const context=await browser.newContext({viewport:{width:1440,height:960},locale:'zh-CN'});
    await context.addInitScript(value=>{
      localStorage.setItem('aide-token',value);
      localStorage.setItem('aide.ui',JSON.stringify({version:1,theme:'light',palette:'comfort',language:'zh-CN',startupAnimation:'off',motion:'reduced'}));
    },token);
    const page = await context.newPage();
    const errors=[]; page.on('pageerror',error=>errors.push(error.message));
    const select=async name=>{
      const item=page.locator('.session-item[data-session-id="'+name+'"]');
      await item.click();
      await page.waitForFunction(id=>state.session?.id===id&&!state.pendingSessionId,name);
    };
    const source=page.locator('article[data-run="quote-source"]');
    const draft=page.locator('#prompt');
    await page.goto(base);
    await select('quote-session');
    await draft.fill('请比较以下三条。');
    await source.locator(':scope > .user-message:not(.steer-message) .session-quote-action').click();
    await source.locator('.steer-message .session-quote-action').click();
    await source.locator('.stage-output .session-quote-action').click();
    const chips=page.locator('#attachment-chips .composer-quote-chip');
    assert.equal(await draft.inputValue(),'请比较以下三条。');
    assert.equal(await chips.count(),3);
    for(const expected of ['Original user source','Submitted interjection','第二行 🧪'])assert((await chips.allTextContents()).join(' ').includes(expected),expected);
    assert((await source.locator('.session-quote-action svg').count()) >= 3);
    assert((await source.getByRole('button', {name:'在会话中引用', exact:true}).count()) >= 3);
    assert.equal(await source.locator('.session-quote-action-label').first().textContent(), '在会话中引用');
    await chips.nth(1).getByRole('button',{name:/移除引用/}).click();
    assert.equal(await chips.count(),2);
    await source.locator('.steer-message .session-quote-action').click();
    await source.locator('.steer-message .session-quote-action').click();
    assert.equal(await chips.count(),3);
    await select('quote-other');
    assert.equal(await draft.inputValue(),'');
    assert.equal(await chips.count(),0);
    assert.equal(await page.locator('[data-quote-source*="quote-source"]').count(),0);
    await select('quote-session');
    assert.equal(await draft.inputValue(),'请比较以下三条。');
    assert.equal(await chips.count(),3);
    await page.locator('#task-form').evaluate(form=>form.requestSubmit());
    const quotedStage=page.locator('.session-quote-card').filter({hasText:'第二行 🧪'});
    await quotedStage.waitFor();
    await page.waitForFunction(()=>!!state.session.runs.find(r=>r.prompt.includes('请比较以下三条。')&&r.status==='completed'));
    assert.equal(await page.locator('.session-quote-card').count(),3);
    const attachments = page.getByRole('group',{name:'会话附件',exact:true});
    assert.equal(await attachments.locator('.session-quote-card').count(),3);
    assert.equal(await attachments.locator('details[open]').count(),0);
    assert.equal(await attachments.locator('.session-quote-excerpt:visible').count(),0);
    assert.equal((await page.locator('.session-quote-user-copy').last().textContent()).trim(),'请比较以下三条。');
    assert.equal(await attachments.locator('.session-quote-user-copy').count(),0);
    assert.equal(await attachments.locator('.session-quote-excerpt').count(),0);
    assert.equal(await quotedStage.locator('img,[onerror]').count(),0);
    await page.reload();
    await select('quote-session');
    await quotedStage.waitFor();
    await quotedStage.locator('summary').click();
    await quotedStage.locator('.session-quote-excerpt').waitFor();
    assert.match(await quotedStage.locator('.session-quote-excerpt').textContent(),/<img onerror=void\(0\)>/);
    await quotedStage.getByRole('button',{name:'返回原文'}).click();
    await page.waitForFunction(()=>document.activeElement?.dataset.quoteSource?.endsWith(':stage:quote-stage'));
    assert.equal(await source.count(),1,'older source was restored');
    await page.setViewportSize({width:390,height:840});
    await page.evaluate(()=>window.aideUI.setAppearance('blue','dark'));
    const layout = await quotedStage.evaluate(node=>{
      const card=node.getBoundingClientRect(), bubble=node.closest('.user-message').getBoundingClientRect();
      return {cardWidth:card.width,cardLeft:card.left,cardRight:card.right,bubbleLeft:bubble.left,bubbleRight:bubble.right,innerWidth};
    });
    assert(layout.cardWidth>0 && layout.cardLeft>=layout.bubbleLeft && layout.cardRight<=layout.bubbleRight, JSON.stringify(layout));
    assert(layout.cardRight<=layout.innerWidth+1, JSON.stringify(layout));
    assert.deepEqual(errors,[]);
    await context.close();
    console.log('PASS: actual Aide composer and authenticated loopback history, three source types, scope-isolated drafts, saved plain-text excerpts, jump after reload, narrow dark layout.');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
