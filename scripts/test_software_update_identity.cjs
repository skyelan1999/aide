#!/usr/bin/env node
'use strict';

// Run the actual rendered update control in a disposable headless Chromium tab.
// Set AIDE_TEST_CHROME to a Chrome or Chromium executable.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { spawnSync } = require('node:child_process');
const vm = require('node:vm');

const root = path.resolve(__dirname, '..');
const app = fs.readFileSync(path.join(root, 'internal/server/web/app.js'), 'utf8');
const start = app.indexOf('function renderSoftwareUpdates() {');
const end = app.indexOf('function renderLanguageControl() {', start);
assert.ok(start >= 0 && end > start, 'generated update control is missing');
const source = app.slice(start, end);
const css = fs.readFileSync(path.join(root, 'internal/server/web/style.css'), 'utf8');
const styles = css.split('\n').filter(line => line.includes('.software-update-identity') || line.includes('.software-updates')).join('\n');
const chrome = process.env.AIDE_TEST_CHROME;
const script = [
  'const state={config:{buildVersion:"0.1.19.0 RC6",buildCommit:"a".repeat(40)+"-dirty."+"b".repeat(64)}};',
  'let resultMode="ok";',
  'const t=(text,...args)=>text.replace(/\\{(\\d+)\\}/g,(_,i)=>args[i]);',
  'const el=(tag,cls,text)=>{const n=document.createElement(tag);if(cls)n.className=cls;if(text)n.textContent=text;return n};',
  'const action=fn=>async(...args)=>await fn(...args);',
  'const renderMarkdown=value=>value;',
  'const api=async route=>{',
  '  if(route==="/updates/slots")return {runtimeMode:"source"};',
  '  if(route==="/updates"){if(resultMode==="offline")throw Error("offline");return {currentVersion:"0.1.19.0 RC6",latestVersion:"0.1.19.0-RC6",runtimeMode:"source",releaseURL:"https://github.com/skyelan1999/aide/releases",assets:[]};}',
  '  if(route==="/plugins")return {plugins:[{id:"starlink",name:"StarLink",version:"0.1.6"},{id:"private",name:"Private",version:"1.0.0"}]};',
  '  if(route==="/plugin-market?refresh=1"){if(resultMode==="marketError")throw Error("market offline");return {stale:resultMode==="stale",plugins:[{id:"starlink",version:"0.1.7",compatible:false,incompatibility:"host upgrade required"}]};}',
  '  throw Error("unexpected route "+route);',
  '};',
  source,
  '(async()=>{',
  '  const assert=(value,message)=>{if(!value)throw Error(message);};',
  '  const panel=renderSoftwareUpdates();document.body.append(panel);await Promise.resolve();',
  '  const check=Array.from(panel.querySelectorAll("button")).find(n=>n.textContent==="检查更新");',
  '  const fact=label=>Array.from(panel.querySelectorAll("dt")).find(n=>n.textContent===label).nextElementSibling.textContent;',
  '  assert(fact("运行构建提交")===state.config.buildCommit,"built SHA/digest lost");',
  '  assert(fact("运行来源")==="源码构建","runtime source label missing");',
  '  assert(fact("公开安装包")==="尚未核对","public installer was guessed");',
  '  await check.onclick();',
  '  assert(fact("公开安装包")==="v0.1.19.0-RC6","public version missing");',
  '  assert(panel.querySelector(".software-update-status").textContent.includes("请核对提交"),"same version/source claimed up-to-date");',
  '  assert(panel.textContent.includes("StarLink：本机 0.1.6，市场 0.1.7 · host upgrade required"),"plugin comparison missing");',
  '  assert(panel.textContent.includes("Private：本机 1.0.0，市场 不在此目录快照中"),"local-only plugin omitted");',
  '  resultMode="stale";await check.onclick();',
  '  assert(panel.textContent.includes("显示已校验的目录快照"),"stale market declared current");',
  '  resultMode="marketError";await check.onclick();',
  '  assert(panel.textContent.includes("StarLink：本机 0.1.6，市场 不可核对"),"market failure hid installed plugins");',
  '  resultMode="offline";await check.onclick();',
  '  assert(fact("公开安装包")==="当前无法核对公开安装包","failed refresh retained unqualified public version");',
  '  if (!globalThis.aideNoLayout) assert(panel.scrollWidth<=panel.clientWidth,"narrow panel overflows");',
  '  document.body.dataset.test="passed";',
  '})().catch(error=>{document.body.dataset.test="failed";document.body.append(error.message);});',
].join('\n');

if (!chrome) {
  // Fast contract check for CI without a browser; never claims layout coverage.
  class Element {
    constructor(tag) { this.tag = tag; this.children = []; this.dataset = {}; this.style = {}; this.text = ''; }
    append(...nodes) { for (const node of nodes) { if (typeof node !== 'string') node.parent = this; this.children.push(node); } }
    setAttribute() {}
    replaceChildren(...nodes) { this.children = []; this.text = ''; this.append(...nodes); }
    set textContent(value) { this.children = []; this.text = String(value); }
    get textContent() { return this.text + this.children.map(n => typeof n === 'string' ? n : n.textContent).join(''); }
    get nextElementSibling() { return this.parent.children[this.parent.children.indexOf(this) + 1]; }
    querySelectorAll(selector) {
      const result = [];
      for (const child of this.children) {
        if (typeof child === 'string') continue;
        if (selector.startsWith('.') ? (child.className || '').split(' ').includes(selector.slice(1)) : child.tag === selector) result.push(child);
        result.push(...child.querySelectorAll(selector));
      }
      return result;
    }
    querySelector(selector) { return this.querySelectorAll(selector)[0]; }
  }
  const document = {body: new Element('body'), createElement: tag => new Element(tag)};
  Promise.resolve(vm.runInNewContext(script, {document, aideNoLayout: true}, {timeout: 2000})).then(() => {
    assert.equal(document.body.dataset.test, 'passed', document.body.textContent);
    console.log('PASS: generated update panel contract (simulated DOM; layout not tested)');
  }).catch(error => { console.error(error); process.exitCode = 1; });
} else {
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aide-update-ui-'));
const fixture = path.join(dir, 'index.html');
try {
  fs.writeFileSync(fixture, '<!DOCTYPE html><meta charset="utf-8"><style>body{width:310px;margin:0}.muted{color:#555}' + styles + '</style><body><script>' + script + '</script></body>');
  const r = spawnSync(chrome, [
    '--headless', '--disable-gpu', '--disable-background-networking', '--disable-component-update',
    '--no-first-run', '--no-default-browser-check', '--user-data-dir=' + path.join(dir, 'profile'),
    '--window-size=360,600', '--dump-dom', pathToFileURL(fixture).href,
  ], { encoding: 'utf8', timeout: 45000 });
  if (r.error) throw r.error;
  assert.equal(r.status, 0, r.signal + ': ' + r.stderr);
  assert.match(r.stdout, /<body data-test="passed">/, r.stdout.slice(-3500));
  console.log('PASS: generated update panel; source identity, local/market separation, stale/failure, narrow layout');
} finally {
  fs.rmSync(dir, { recursive: true, force: true });
}
}
