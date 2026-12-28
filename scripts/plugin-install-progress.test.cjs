'use strict';
const assert = require('node:assert/strict'), fs = require('node:fs'), vm = require('node:vm');
class Element {
  constructor(tag) {
    this.tag = tag; this.children = []; this.attrs = {}; this.listeners = {}; this.classes = new Set();
    this.classList = {add: x=>this.classes.add(x), remove: x=>this.classes.delete(x)};
  }
  append(...nodes) { for (const n of nodes) { this.children.push(n); n.parent = this; } }
  setAttribute(k,v) { this.attrs[k] = v; }
  removeAttribute(k) { delete this.attrs[k]; if (k === 'value') delete this.value; }
  addEventListener(k,fn) { this.listeners[k] = fn; }
  showModal() { this.open = true; }
  close() { this.open = false; this.listeners.close?.(); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter(x=>x!==this); }
}
const body = new Element('body'), window = {};
const document = {body, createElement: tag=>new Element(tag)};
vm.runInNewContext(fs.readFileSync('internal/server/web/plugin-install-progress.js','utf8'),
  {window, document, TextDecoder, FormData});
const progress = window.AidePluginInstallProgress, t = x=>x;
function response(lines, chunkSize = 7) {
  const bytes = new TextEncoder().encode(lines);
  return new Response(new ReadableStream({start(c) {
    for (let i=0; i<bytes.length; i+=chunkSize) c.enqueue(bytes.slice(i,i+chunkSize));
    c.close();
  }}), {headers:{'Content-Type':'application/x-ndjson'}});
}
const line = obj=>JSON.stringify(obj)+'\n';
// Exercise the actual browser upload adapter with a deterministic XHR.
const runtime = fs.readFileSync('internal/server/web/app-runtime.js','utf8');
const adapterSource = runtime.slice(runtime.indexOf('function pluginUploadResponse('),runtime.indexOf('async function api('));
let lastXHR;
class FakeXHR {
  constructor() { this.upload={}; this.headers={}; lastXHR=this; }
  open(method,path) { this.method=method; this.path=path; }
  setRequestHeader(k,v) { this.headers[k]=v; }
  getAllResponseHeaders() { return 'Content-Type: application/x-ndjson; charset=utf-8\r\n'; }
  send(body) {
    this.body=body;
    queueMicrotask(()=>{
      if(this.aborted)return;
      this.upload.onprogress({loaded:5,total:10,lengthComputable:true});
      this.upload.onload({loaded:10,total:10,lengthComputable:true});
      this.status=200;this.statusText='OK';this.readyState=2;this.responseText='';
      this.onreadystatechange();
      this.responseText=line({type:'progress',stage:'checking',message:'测试😀'}).slice(0,-2);
      this.onprogress();
      this.responseText=line({type:'progress',stage:'checking',message:'测试😀'})+line({type:'result',status:200,data:{id:'zip'}});
      this.onprogress();this.onload();
    });
  }
  abort() { this.aborted=true; this.onabort?.(); }
}
const adapter = vm.runInNewContext(adapterSource+';pluginUploadResponse',
  {XMLHttpRequest:FakeXHR, TextEncoder, ReadableStream, Headers, Response, DOMException});
(async()=>{
  const view = progress.view(new Element('div'), t), [label, bar] = view.element.children;
  view.update({stage:'downloading',bytes:512,total:1024});
  assert.equal(bar.value,37); assert.match(label.textContent,/512 B \/ 1.0 KiB/);
  view.reset(); view.update({stage:'downloading',total:1024});
  assert.equal(bar.value,5,'omitted zero bytes still have a known total');
  view.update({stage:'checking'}); assert.equal(bar.value,92);
  view.update({stage:'staging'}); assert.equal(bar.value,92,'stage order never moves bar backwards');
  view.update({stage:'downloading',bytes:10,total:0}); assert.equal(bar.value,undefined);
  view.fail('校验失败'); assert.equal(bar.hidden,true); assert.equal(label.textContent,'校验失败');
  view.reset(); assert.equal(bar.value,2); assert.equal(bar.hidden,false);
  view.done(); assert.equal(bar.value,100);
  const events = [];
  const result = await progress.request(async(_path,opts)=>{
    assert.equal(opts.raw,true); assert.equal(opts.headers.Accept,'application/x-ndjson');
    return response(line({type:'progress',stage:'checking'})+line({type:'result',status:201,data:{id:'测试'}}),1);
  },'/test',{},e=>events.push(e.stage));
  assert.equal(result.id,'测试'); assert.deepEqual(events,['checking']);
  await assert.rejects(progress.request(async()=>response(line({type:'result',status:409,data:{error:'已恢复原插件'}})),'/test',{}),e=>e.status===409&&e.message==='已恢复原插件');
  await assert.rejects(progress.request(async()=>response(line({type:'progress',stage:'applying'})),'/test',{}),/连接中断/);
  await assert.rejects(progress.request(async()=>response(line({type:'other'})),'/test',{}),/响应无效/);
  await assert.rejects(progress.request(async()=>response(line({type:'result',data:{}})),'/test',{}),/响应无效/);
  assert.equal((await progress.request(async()=>new Response('{"version":"old"}',{headers:{'Content-Type':'application/json'}}),'/test',{})).version,'old');
  let upload;
  await progress.request(async(_path,opts)=>{opts.onUploadProgress(10,20,false);opts.onUploadProgress(20,20,true);return response(line({type:'result',status:200,data:{}}));},'/test',{body:new FormData()},e=>{upload=e.stage;});
  assert.equal(upload,'uploaded');
  const uploadEvents=[], form=new FormData();
  const uploaded=await progress.request(async(_path,opts)=>{
    return adapter('/plugins/bundle',opts,{Authorization:'Bearer fixture',...opts.headers},opts.onUploadProgress);
  },'/plugins/bundle',{method:'POST',body:form},e=>uploadEvents.push(e.stage));
  assert.equal(uploaded.id,'zip');assert.equal(lastXHR.path,'/api/plugins/bundle');
  assert.equal(lastXHR.headers.Authorization,'Bearer fixture');
  assert.deepEqual(uploadEvents,['uploading','uploaded','checking']);
  const abort=new AbortController();abort.abort();
  await assert.rejects(adapter('/plugins/bundle',{signal:abort.signal,body:form},{},()=>{}),e=>e.name==='AbortError');
  const modal = progress.dialog('Upgrade',t), dlg = body.children.at(-1);
  let prevented = false; dlg.listeners.cancel({preventDefault(){prevented=true;}}); assert(prevented);
  modal.finish(); assert.equal(dlg.children.at(-1).disabled,false); modal.close(); assert.equal(body.children.length,0);
  console.log('PASS plugin progress: byte counts, stages, streaming, errors, legacy and upload');
})().catch(e=>{console.error(e);process.exitCode=1;});
