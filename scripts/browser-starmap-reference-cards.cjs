'use strict';
// Real composer and Star Map broadcast handler, with disposable API fixtures.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');

(async () => {
  const dir = 'internal/server/web/';
  const js = fs.readFileSync(dir+'app.js','utf8');
  const cut = (start,end) => {
    const i = js.indexOf(start), j = js.indexOf(end,i+1);
    assert(i >= 0 && j > i, start);
    return js.slice(i,j);
  };
  const app = cut('function sessionQuoteLabel(', 'function timelineClock(')
    + cut('function renderAttachments(', 'function fileListRequestKey(')
    + cut('function starMapComposerReference(', "document.addEventListener('visibilitychange'");
  const browser = await chromium.launch({headless:true,executablePath:process.env.AIDE_CHROMIUM_PATH||undefined,args:['--no-sandbox']});
  try {
    const context = await browser.newContext({viewport:{width:390,height:820}});
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', error => errors.push(String(error)));
    const docText = '<img onerror="not executable">\n'+ '摘录界🧪'.repeat(240) + '\n文档最后一行';
    const sessionText = '会话摘录🧪'.repeat(225) + '会话截断标记';
    const hash = 'a'.repeat(64);
    const html = '<html lang="zh-CN"><body><button id="open-starmap">星图</button><div id="attachment-chips"></div><textarea id="prompt"></textarea><div id="sent"></div><script src="/session-quotes.js"></script><script src="/fixture.js"></script></body></html>';
    const fixture = `
      const $ = id => document.getElementById(id);
      const t = (key, ...args) => args.reduce((s,arg,i)=>s.replace('{'+i+'}',arg),key);
      const el = (tag,cls='',text='') => {const n=document.createElement(tag);n.className=cls;n.textContent=text;return n;};
      const state = {session:{id:'fixture',number:42},attachments:[],promptQuotes:[],pendingSessionId:'',sources:[{id:'docs',name:'设计资料'}]};
      const lockScreen = {locked:false}, sessionSeq = {value:1};
      const PROMPT_MAX_BYTES = 20000, composerByteLength = s=>new TextEncoder().encode(s).length;
      const recoveryScope = ()=>'ws', scheduleChatRecovery=()=>{}, updateSendEnabled=()=>{};
      const hash = ${JSON.stringify(hash)};
      const api = async (url, options) => {
        if (url === '/knowledge-map?id=doc&workspace=ws') return {id:'doc',kind:'file',name:'长文档',root:'source',source:'docs',sourceName:'设计资料',sourceType:'local',origin:'origin',path:'test.md'};
        if (url === '/knowledge-map?id=session&workspace=ws') return {id:'session',kind:'session',name:'历史会话',number:12,origin:'history',text:${JSON.stringify(sessionText)}};
        if (url === '/knowledge-map/documents/reference') {
          const body = JSON.parse(options.body);
          if (body.origin !== 'origin' || body.hash !== hash || body.locator !== '第 2 页' || body.offset !== 0) throw Error('bad request');
          return {id:'doc-ref',locator:body.locator,hash,text:${JSON.stringify(docText)}};
        }
        throw Error('unexpected request '+url);
      };
      ${app}
      window.fixtureWire = () => composerPromptValue();
      window.fixtureSave = () => {localStorage.setItem('wire',composerPromptValue());localStorage.setItem('files',JSON.stringify(state.attachments));};
      const wire=localStorage.getItem('wire');
      if(wire){
        state.attachments=JSON.parse(localStorage.getItem('files'));
        restoreComposerPrompt(wire);
        renderAttachments();
        renderSessionQuoteInput($('sent'),wire,state.session.id,state.attachments);
      }
    `;
    await context.route('https://aide-star-fixture.test/**', route=>{
      const pathname = new URL(route.request().url()).pathname;
      if (pathname==='/fixture.js') return route.fulfill({contentType:'text/javascript',body:fixture});
      if (pathname==='/session-quotes.js') return route.fulfill({contentType:'text/javascript',body:fs.readFileSync(dir+'session-quotes.js','utf8')});
      return route.fulfill({contentType:'text/html; charset=utf-8',body:pathname==='/starmap.html'?'<title>fixture sender</title>':html});
    });
    await page.goto('https://aide-star-fixture.test/');
    await page.locator('#prompt').fill('这是我写的正文');
    async function openSender() {
      const pop = page.waitForEvent('popup');
      await page.locator('#open-starmap').click();
      const sender = await pop;
      await sender.waitForLoadState();
      return sender;
    }
    let sender = await openSender();
    const insert = (id,origin,document) => sender.evaluate(({id,origin,document}) => {
      const bc=new BroadcastChannel('aide-stars-'+new URL(location.href).searchParams.get('channel'));
      return new Promise((resolve,reject)=>{
        const timeout=setTimeout(()=>{bc.close();reject(Error('callback not delivered'));},3000);
        bc.onmessage=e=>{if(e.data?.type==='ack'){clearTimeout(timeout);bc.close();resolve(e.data.message);}};
        bc.postMessage({type:'insert',id,workspace:'ws',origin,document});
      });
    },{id,origin,document});
    const document = {locator:'第 2 页',hash,offset:0};
    assert.match(await insert('doc','origin',document),/尚未发送/);
    assert.match(await insert('doc','origin',document),/尚未发送/);
    assert.match(await insert('session','history'),/尚未发送/);
    const draft = page.locator('#attachment-chips');
    assert.deepEqual(await draft.locator('.quote-tile-details .quote-tile-label').allTextContents(),['星图文档片段','星图会话片段']);
    assert.equal(await draft.locator('.session-file-attachment-icon').count(),1);
    assert.equal(await draft.locator('.session-quote-excerpt').count(),0);
    assert.equal(await page.locator('#prompt').inputValue(),'这是我写的正文');
    const wire = await page.evaluate(()=>window.fixtureWire());
    assert.match(wire, /doc-ref\] 第 2 页 · SHA-256 a{64}/);
    assert.match(wire, /文档最后一行/);
    assert.match(wire, /会话截断标记/);
    await page.evaluate(()=>window.fixtureSave());
    await sender.close();
    await page.reload();
    assert.equal(await page.locator('#prompt').inputValue(),'这是我写的正文');
    assert.equal(await draft.locator('.quote-tile-details .quote-tile-label').count(),2);
    const sent = page.locator('#sent');
    assert.equal((await sent.locator('.session-quote-user-copy').textContent()).trim(),'这是我写的正文');
    assert.equal(await sent.locator('.session-quote-card').count(),3);
    await sent.locator('summary').first().click();
    const excerpt=sent.locator('.session-quote-excerpt');
    await excerpt.waitFor();
    assert((await excerpt.textContent()).endsWith(docText));
    assert.equal(await sent.getByText('返回原文',{exact:true}).count(),0);
    assert.equal(await sent.locator('img,[onerror]').count(),0);
    await draft.locator('.quote-chip-remove').nth(1).click();
    assert.equal(await draft.locator('.quote-tile-details .quote-tile-label').count(),1);
    assert.doesNotMatch(await page.evaluate(()=>window.fixtureWire()),/会话截断标记/);
    sender = await openSender();
    await page.locator('#prompt').fill('x'.repeat(19990));
    assert.match(await insert('session','history'),/长度限制/);
    assert.equal(await draft.locator('.quote-tile-details .quote-tile-label').count(),1);
    assert.deepEqual(errors,[]);
    await context.close();
    console.log('PASS: Star Map broadcast, document and session cards, deduplication, wire/history round-trip, and byte budget');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
