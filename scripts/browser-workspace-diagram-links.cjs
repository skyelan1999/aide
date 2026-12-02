'use strict';
const assert = require('node:assert/strict'), fs = require('node:fs'), path = require('node:path');
const acorn = require('../internal/server/code_analysis/acorn.cjs');
const {chromium} = require(process.env.AIDE_PLAYWRIGHT_MODULE || './browser-runtime/node_modules/playwright');
const web = path.resolve('internal/server/web');
const source = fs.readFileSync(path.join(web, 'app.js'), 'utf8');
const ast = acorn.parse(source, {ecmaVersion:'latest'});
const extract = name => {
  const node = ast.body.find(n => n.type === 'FunctionDeclaration' && n.id.name === name);
  assert(node, name);
  return source.slice(node.start, node.end);
};
const clickStart = source.lastIndexOf("document.addEventListener('click'", source.indexOf('// md 相对路径链接：在 aide 内部打开'));
const clickEnd = source.indexOf('/* ── 手动压缩', clickStart);
const handlers = source.slice(clickStart, clickEnd);
const begin = source.indexOf('function conversationFileTarget(');
const links = source.slice(begin, source.indexOf('function renderMarkdown(', begin));
const head = '<?xml version="1.0" encoding="UTF-8"?>\n<mxfile host="app.diagrams.net">\n  <diagram name="Page-1" id="page1">\n';
const graphStart = '    <mxGraphModel dx="800" dy="600" grid="1" gridSize="10" guides="1" tooltips="1" connect="1" arrows="1" fold="1" page="1" pageScale="1" pageWidth="1169" pageHeight="827">\n      <root>\n        <mxCell id="0"/>\n        <mxCell id="1" parent="0"/>\n';
const graphEnd = '\n      </root>\n    </mxGraphModel>\n  </diagram>\n</mxfile>';
const model = '<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" vertex="1" parent="1" value="双相机 diagram"><mxGeometry x="40" y="40" width="180" height="60" as="geometry"/></mxCell></root></mxGraphModel>';
const legacy = head + graphStart + head + model + '</diagram></mxfile>' + graphEnd;
const mime = {'.js':'application/javascript','.html':'text/html','.css':'text/css','.svg':'image/svg+xml','.png':'image/png','.gif':'image/gif','.xml':'application/xml'};
(async()=>{
  const browser = await chromium.launch({executablePath:process.env.AIDE_CHROMIUM || undefined,args:['--no-sandbox']});
  try {
    const page = await browser.newPage();
    const errors=[];
    page.on('pageerror', err => errors.push(err.message));
    await page.route('**/*', route => {
      const u = new URL(route.request().url());
      if (u.origin !== 'https://workspace-fixture.test') return route.abort();
      if (u.pathname === '/') return route.fulfill({contentType:'text/html',body:'<!doctype html><meta charset="utf-8"><div id="links"></div><main id="preview"></main>'});
      const file = path.resolve(web, '.' + decodeURIComponent(u.pathname) + (u.pathname.endsWith('/')?'index.html':''));
      if (!file.startsWith(web + path.sep) || !fs.existsSync(file) || !fs.statSync(file).isFile()) return route.fulfill({status:404,body:''});
      return route.fulfill({contentType:mime[path.extname(file)] || 'application/octet-stream',body:fs.readFileSync(file)});
    });
    await page.goto('https://workspace-fixture.test/');
    await page.addScriptTag({url:'/vendor/marked.min.js'});
    const setup = `
      const state={root:'context',source:'a-reference',token:'fixture',config:{workspaceDisplay:'C:\\\\workstation\\\\AMR'}};
      const t=s=>s, toast=()=>{},closeGlobalSearch=()=>{},decorateGeneratedMedia=()=>{};
      const sanitizeHtml=html=>new DOMParser().parseFromString(html,'text/html').body;
      const fixCjkEmphasis=text=>({text,restore:x=>x});
      const opened=[], lockScreen={locked:false}, chatRecoveryEpoch=0;
      let fileOpenRequest=0;
      const $=()=>({open:false}), recoveryScope=()=> 'fixture', persistWorkspaceScene=async()=>{};
      const isImagePath=()=>false, isStlPath=()=>false, isStepPath=()=>false, isPdfPath=()=>false,
        isCadDrawingPath=()=>false,isDocxPath=()=>false,isPresentationPath=()=>false,
        isXlsxPath=()=>false,isSqlitePath=()=>false,isZipPath=()=>false;
      const api=async route=>{opened.push(route);return {content:window.legacy};};
      function showEditor(){setupDrawioFrame(document.querySelector('#preview'),state.file.content,undefined,'owned');}
      ` + links + extract('renderMarkdown') + extract('openFile') + extract('setupDrawioFrame') + handlers;
    await page.addScriptTag({content:setup});
    await page.evaluate(value => {
      window.legacy=value;
      const file=encodeURIComponent('双相机 #1.drawio');
      document.querySelector('#links').innerHTML=renderMarkdown(
        '[旧链接]('+location.origin+'/'+file+') [新链接](/workspace/docs/'+file+') [相对]('+file+') [外部](https://example.test/'+file+') [API](/api/file/raw?path='+file+')');
    },legacy);
    const old = page.getByRole('link',{name:'旧链接'});
    await old.hover();
    assert.equal(await old.getAttribute('title'),'C:\\workstation\\AMR\\双相机 #1.drawio');
    await old.click();
    const result = await page.evaluate(()=>({
      opened, explicit:conversationFileTarget('/workspace/docs/'+encodeURIComponent('双相机 #1.drawio'))?.path,
      relative:conversationFileTarget(encodeURIComponent('双相机 #1.drawio'))?.path,
      traversal:conversationFileTarget('/workspace/%2E%2E/secret.drawio'),
      external:document.querySelector('a[href^="https://example.test"]').hasAttribute('data-internal-link'),
      api:document.querySelector('a[href^="/api"]').hasAttribute('data-internal-link'),
      posix:conversationAbsoluteFilePath('docs/example.drawio','/home/aide/project/'),
    }));
    assert.deepEqual(result,{opened:['/file?root=workspace&path='+encodeURIComponent('双相机 #1.drawio')],explicit:'docs/双相机 #1.drawio',
      relative:'双相机 #1.drawio',traversal:null,external:false,api:false,posix:'/home/aide/project/docs/example.drawio'});
    const figure = page.frameLocator('iframe').getByText('双相机 diagram',{exact:true}).first();
    await figure.waitFor({state:'visible',timeout:25000});
    if(process.env.AIDE_COMPONENT_EVIDENCE_DIR) {
      fs.mkdirSync(process.env.AIDE_COMPONENT_EVIDENCE_DIR,{recursive:true});
      await page.screenshot({path:path.join(process.env.AIDE_COMPONENT_EVIDENCE_DIR,'workspace-diagram-links.png')});
    }
    assert.deepEqual(errors,[]);
    console.log('PASS Chromium conversation hover, local open, origin boundary, and visible legacy draw.io graph');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1;});
