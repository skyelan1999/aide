'use strict';
const assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm');
const src=fs.readFileSync('internal/server/web/desktop-capture.js','utf8');
(async()=>{
 let scope='a',unlocked=true,attached=[],notices=[],focused=0,files;
 const ctx={window:{},Date,crypto:require('node:crypto').webcrypto,Uint8Array,File,atob};vm.createContext(ctx);vm.runInContext(src,ctx);
 const api=ctx.window.AideDesktopCapture;
 api.install({available:()=>unlocked,scope:()=>scope,t:s=>s,notify:s=>notices.push(s),focus:()=>focused++,attach:async(f,options)=>{files=f;attached.push(options);return {added:2};}});
 const png=Buffer.from([137,80,78,71,13,10,26,10,0]).toString('base64');
 const payload=ticket=>({ticket,imageBase64:png,app:'Test App',bundleId:'local.test',windowTitle:'A <window> title',capturedAt:'2026-11-08T00:00:00Z',pixelWidth:1,pixelHeight:1});
 let ticket=api.prepare();assert(ticket);assert(await api.receive(payload(ticket)));assert.equal(files[0].type,'image/png');
 const context=JSON.parse(await files[1].text());assert.equal(context.app,'Test App');assert.equal(context.windowTitle,'A <window> title');assert.equal(focused,1);
 assert.equal(await api.receive(payload(ticket)),false,'gesture ticket is one-use');
 ticket=api.prepare();scope='b';assert.equal(await api.receive(payload(ticket)),false,'session changed before delivery');assert.equal(attached.length,1);
 ticket=api.prepare();unlocked=false;assert.equal(await api.receive(payload(ticket)),false,'locked before delivery');assert.equal(api.prepare(),null);unlocked=true;
 ticket=api.prepare();assert.equal(await api.receive({...payload(ticket),imageBase64:'bad-data'}),false);assert(notices.length>0);assert.equal(attached.length,1);
 ticket=api.prepare();await api.receive(payload(ticket));scope='c';assert.equal(attached.at(-1).active(),false,'upload callback is revoked on navigation');
 class FakeNode {
  constructor(tag){this.tag=tag;this.children=[];this.textContent='';this.attrs={};}
  append(...children){this.children.push(...children);}
  replaceChildren(){this.children=[];}
  setAttribute(key,value){this.attrs[key]=value;}
 }
 ctx.document={createElement:tag=>new FakeNode(tag),createTextNode:text=>text};
 const turn=()=>new Promise(resolve=>setImmediate(resolve));
 const render=()=>api.render({t:s=>s});
 const find=(tree,fn)=>[tree,...tree.children.filter(x=>typeof x==='object').flatMap(n=>[n,...n.children.filter(x=>typeof x==='object')])].find(fn);
 let body;
 for(const [platform,alt,valid] of [[undefined,'command',true],['windows','control',true],['linux','control',true],['linux','control',false]]){
  ctx.window.AideNativeCapture=async request=>{body=request;return {platform,supported:valid,accessibility:true,screenRecording:true,enabled:false,modifier:'shift'};};
  const tree=render();await turn();
  const input=find(tree,n=>n.tag==='input'),select=find(tree,n=>n.tag==='select'),permission=find(tree,n=>n.tag==='button');
  assert.deepEqual(select.children.map(x=>x.value),['shift',alt]); assert.equal(input.disabled,!valid);
  assert.equal(permission.hidden,Boolean(platform));
  if(!valid)assert.match(find(tree,n=>n.attrs.role==='status').textContent,/Wayland/);
  else{input.checked=true;select.value=alt;input.onchange();await turn();assert.equal(body.action,'configure');assert.equal(body.modifier,alt);}
 }
 delete ctx.window.AideNativeCapture;
 assert.match(render().children.at(-1).textContent,/原生桌面端/);
 console.log('PASS desktop capture: draft PNG/context, one-use ticket, IME-independent delivery, lock/navigation rejection, invalid data and upload scope');
})().catch(e=>{console.error(e);process.exitCode=1;});
