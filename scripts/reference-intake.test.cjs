'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');
const code = fs.readFileSync('internal/server/web/reference-intake.js','utf8');
const prefix = 'aide://reference/add#';
const pp = {v:1, type:'pp365', mode:'read', name:'方案 1.pp',
  url:'https://pp.example.org/share/'+'a'.repeat(32)+'#handoff='+'b'.repeat(64)+'&cert='+'c'.repeat(64)+'&aide=1'};
const link = {v:1, type:'link', url:'https://www.example.org/help'};
const encode = r => new URLSearchParams(r).toString();
const flush = () => new Promise(resolve => setImmediate(resolve));

function fixture(hash = '') {
  let dialog, blocked = true, scope = 'local';
  const calls = [], notices = [], selected = [];
  const window = {addEventListener() {}};
  window.top = window;
  const location = new URL('https://localhost:9999/'+hash);
  const history = {replaceState(_, __, path) {location.href = new URL(path, location).href;}};
  const document = {
    addEventListener(){}, querySelector(){return dialog?.open ? dialog : null;},
    body:{append(d){dialog = d;}},
    createElement(tag) {
      return {tag, children:[], setAttribute(){}, append(...children){this.children.push(...children);},
        showModal(){this.open=true;}, close(value){this.open=false;this.returnValue=value;this.onclose();},
        remove(){if (this === dialog) dialog=undefined;}};
    }
  };
  vm.runInNewContext(code, {window,document,history,location,URL,URLSearchParams,TextEncoder});
  const route = window.AideReferenceIntake;
  route.mount({t:x=>x, workspace:()=>scope, display:()=>scope, blocked:()=>blocked,
    notice:text=>notices.push(text), show:id=>selected.push(id), api:async(path,options)=>{
      calls.push([path,options && JSON.parse(options.body)]);
      if (path === '/sources') return {workspace:'local',workspaceRevision:42};
      return {source:{id:'new'}};
    }});
  return {route,calls,location,notices,selected,
    dialog:()=>dialog, buttons:()=>dialog.children.at(-1).children,
    change:()=>{scope='another';}, unlock:async()=>{blocked=false;route.resume();await flush();},
    lock:async()=>{blocked=true;route.suspend();await flush();}};
}

test('public pp365 entry scrubs the fragment, waits for unlock and appends once after consent', async()=>{
  const f = fixture('#aide-reference=1&'+encode(pp));
  assert.equal(f.location.hash, '');
  assert.deepEqual(f.calls, []);
  await f.unlock();
  assert.equal(f.calls.length, 1);
  assert.doesNotMatch(JSON.stringify(f.dialog()), /handoff=|cert=|access=/);
  assert.match(JSON.stringify(f.dialog()), /pp.example.org/);
  assert.equal(f.route.open(prefix+encode(pp)),true);
  const add = f.buttons()[1];
  add.onclick();add.onclick();await flush();
  const {v, ...request} = pp;
  assert.deepEqual(f.calls[1],['/sources/import',{...request,workspace:'local',workspaceRevision:42}]);
  assert.deepEqual(f.selected,['new']);
  assert.equal(f.dialog(),undefined);
});

test('cancel, lock, stale workspace and a separate read-only link',async()=>{
  const f=fixture();
  f.route.open(prefix+encode(pp));f.route.open(prefix+encode(link));
  await f.unlock();await f.lock();
  assert.equal(f.dialog(),undefined);
  await f.unlock();f.buttons()[0].onclick();await flush();
  assert.match(JSON.stringify(f.dialog()), /www.example.org/);
  f.change();f.buttons()[1].onclick();await flush();
  assert.ok(f.calls.every(([path])=>path==='/sources'));
  const ok=fixture();
  ok.route.open(prefix+encode(link));await ok.unlock();ok.buttons()[1].onclick();await flush();
  assert.equal(ok.calls[1][1].mode,'read');
  assert.equal(ok.calls[1][1].type,'link');
});

test('reject opaque actions, durable grants, spoofed names and mixed routes',async()=>{
  const f=fixture('#aide-reference=1&token=not-a-token&'+encode(link));
  await f.unlock();
  assert.equal(f.location.hash,'');assert.equal(f.calls.length,0);
  for (const r of [{...link,type:'local'},{...link,type:'mcp'},{...link,mode:'write'},
    {...link,url:'http://www.example.org/'},{...link,url:'https://user@example.org/'},
    {...link,url:'https://localhost/test'},{...link,url:link.url+'?secret=test'},
    {...link,name:'abc\u202e.txt'},{...link,token:'secret'},{...pp,name:'a'.repeat(64)},
    {...pp,url:pp.url.replace('handoff=','access=')},{...pp,url:pp.url+'x'},{...link,v:2}]) {
    assert.equal(f.route.open(prefix+encode(r)),false);
  }
  assert.equal(f.route.open(prefix+encode(link)+'&type=pp365'),false);
  assert.equal(f.route.open('aide://other/add#'+encode(link)),false);
  assert.equal(f.calls.length,0);
});
