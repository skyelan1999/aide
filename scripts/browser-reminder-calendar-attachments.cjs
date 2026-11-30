'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');
(async () => {
  const dir = 'internal/server/web/';
  const js = fs.readFileSync(dir+'app.js','utf8');
  const calendar = js.slice(js.indexOf('let calendarMode = false'),js.indexOf('async function refreshBadge()',js.indexOf('let calendarMode = false')));
  const quotes = js.slice(js.indexOf('function sessionQuoteLabel('),js.indexOf('function timelineClock(',js.indexOf('function sessionQuoteLabel(')));
  assert.ok(calendar.includes('function renderReminderCalendar') && quotes.includes('function renderSessionQuoteInput'));
  const browser = await chromium.launch({headless:true,executablePath:process.env.AIDE_CHROMIUM_PATH||undefined,args:['--no-sandbox']});
  try {
    const context=await browser.newContext({locale:'zh-CN',timezoneId:'Asia/Shanghai',viewport:{width:390,height:850}});
    const page=await context.newPage();
    await page.clock.setFixedTime(new Date('2026-12-01T08:00:00+08:00'));
    await page.setContent('<html lang="zh-CN"><body><button id="reminder-calendar-toggle" aria-pressed="false">日历视图</button><input id="reminder-search"><div id="reminder-items"></div><div id="timeline"><div id="sent"></div></div></body></html>');
    await page.addStyleTag({content:fs.readFileSync(dir+'style.css','utf8')+fs.readFileSync(dir+'conversation.css','utf8')+'body{display:block;width:100%;padding:8px} #timeline{width:100%;max-width:100%}'});
    await page.addScriptTag({content:fs.readFileSync(dir+'session-quotes.js','utf8')});
    await page.addScriptTag({content:`
      const $ = id=>document.getElementById(id), state={sources:[{id:'docs',name:'设计资料'}]};
      const t = (key,...args)=>key.replace(/\\{(\\d+)\\}/g,(m,i)=>args[i]??m);
      const el = (tag,cls='',text='')=>{ const n=document.createElement(tag);n.className=cls;n.textContent=text;return n; };
      const list=$('reminder-items');
      const filterArea='all',filterStatus='pending';
      const api=async url=>{
        if(url!=='/reminders?status=pending')throw new Error('unexpected request '+url);
        return {items:[
          {title:'晚些会议',description:'会议说明',status:'pending',dueAt:'2026-12-01T05:00:00Z'},
          {title:'跨 UTC 日期的早会',status:'pending',dueAt:'2026-11-30T18:00:00Z'},
          {title:'无日期待办',status:'pending'}]};
      };
      ${calendar}
      ${quotes}
      const token=AideSessionQuotes.key('sample','run','prompt','source');
      const wire=AideSessionQuotes.insert(token,'引用','引用原文 '.repeat(85)+'<img onerror=test>尾部');
      renderSessionQuoteInput($('sent'),'这是用户正文\\n\\n'+wire,'sample',[
        {root:'source',source:'docs',path:'notes/report.txt'},
        {root:'workspace',path:'image.png'},
        {root:'workspace',path:'folder',directory:true}]);
    `});
    await page.getByRole('button',{name:'日历视图'}).click();
    await page.locator('#reminder-calendar-day-1').waitFor();
    const day=page.locator('#reminder-calendar-day-1');
    assert.equal(await day.getAttribute('aria-pressed'),'true');
    assert.match(await day.getAttribute('aria-label'),/2 条提醒/);
    assert.deepEqual(await page.locator('.reminder-calendar-event strong').allTextContents(),['跨 UTC 日期的早会','晚些会议']);
    assert.equal(await page.getByText('无日期待办',{exact:true}).count(),0);
    await page.locator('#reminder-calendar-next').click();
    assert.equal(await page.locator('.reminder-calendar-event').count(),0);
    await page.locator('#reminder-calendar-today').click();
    assert.equal(await page.locator('.reminder-calendar-event').count(),2);
    assert.equal(await page.locator('.reminder-calendar-detail button').count(),0);
    const attachments=page.getByRole('group',{name:'会话附件'});
    assert.equal(await attachments.locator('.session-quote-card').count(),4);
    assert.equal(await attachments.locator('.session-file-attachment-icon').count(),3);
    assert.equal(await attachments.locator('.session-quote-excerpt').count(),0);
    assert.equal((await page.locator('.session-quote-user-copy').textContent()).trim(),'这是用户正文');
    assert((await attachments.locator('.quote-tile-summary .quote-tile-preview').first().textContent()).length<80);
    await attachments.locator('summary').click();
    assert.match(await attachments.locator('.session-quote-excerpt').textContent(),/尾部$/);
    assert.equal(await attachments.locator('img,[onerror]').count(),0);
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
    await context.close();
    console.log('PASS: reminder calendar, local date boundaries, collapsed mixed attachments, and separate plain-text body');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
