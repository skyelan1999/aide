'use strict';
const {test}=require('node:test'),assert=require('node:assert/strict'),vm=require('node:vm'),fs=require('node:fs'),path=require('node:path');
function fixture(response={protocol:1,url:'/plugin-workbench/'+'a'.repeat(64)}){
 const opened=[],nodes=[],events={},focus={count:0,focus(){this.count++;}};
 function node(tag){const n={tag,contentWindow:{messages:[],postMessage(data,target,ports){this.messages.push({data,target,ports});}},children:[],attributes:{},append(...a){this.children.push(...a);},setAttribute(k,v){this.attributes[k]=v;},focus(){},click(){this.clicked=true;},remove(){this.removed=true;}};nodes.push(n);return n;}
 let themeChange;const root={dataset:{theme:'light',palette:'blue'}};
 let modal=false;const document={querySelector:()=>modal?{}:null,documentElement:root,activeElement:focus,createElement:node,body:node('body'),addEventListener:(k,f)=>events[k]=f};let confirmResult=true;let interval,speechTimeout,blocked=false,scope='one',enabled=true;const errors=[];
 class MessageChannel{constructor(){const make=()=>({received:[],closed:false,start(){},close(){this.closed=true;},postMessage(value){this.other.received.push(value);return this.other.onmessage?.({data:value});}});this.port1=make();this.port2=make();this.port1.other=this.port2;this.port2.other=this.port1;}}
 const urls=new Set();const urlAPI={createObjectURL(){const u='blob:test-'+urls.size;urls.add(u);return u;},revokeObjectURL(u){urls.delete(u);}};
 class MutationObserver{constructor(fn){themeChange=fn;}observe(){}disconnect(){themeChange=null;}}
 let now=Date.now();class TestDate extends Date{static now(){return now;}}
 const window={confirm:()=>confirmResult,open:(...args)=>opened.push(args),addEventListener:(k,f)=>events[k]=f,removeEventListener:k=>delete events[k]},navigator={userActivation:{isActive:false}},ctx={window,navigator,document,Date:TestDate,MutationObserver,getComputedStyle:()=>({getPropertyValue:()=>root.dataset.theme==='light'?'#f2f3f5':'#202328'}),requestAnimationFrame:fn=>(fn(),1),cancelAnimationFrame:()=>{},AbortController,MessageChannel,ArrayBuffer,Blob,TextDecoder,URLSearchParams,encodeURIComponent,URL:urlAPI,crypto:{randomUUID:()=>"speech-session"},setTimeout:(fn,ms)=>{if(ms===20000)speechTimeout=fn;return 1;},clearTimeout:()=>{},setInterval:f=>(interval=f,1),clearInterval:()=>{}};vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/server/web/plugin-workbench.js'),'utf8'),ctx);
 return{activate:(active=true)=>navigator.userActivation.isActive=active,advance:ms=>now+=ms,modal:value=>modal=value,confirm:value=>confirmResult=value,opened,window,root,themeChange:()=>themeChange?.(),controller:window.AidePluginWorkbench,urls,nodes,events,focus,errors,services:{api:async()=>response,t:x=>x,toast:x=>errors.push(x),blocked:()=>blocked,scope:()=>scope,enabled:()=>enabled},tick:()=>interval(),expireSpeech:()=>speechTimeout?.(),block:()=>blocked=true,changeScope:()=>scope='two',disable:()=>enabled=false};
}
const plugin={id:'test',enabled:true,workbench:{protocol:1,title:'Test'}};
test('workbench uses sandbox without same-origin or credentials and close unloads the frame',async()=>{const f=fixture();await f.controller.open(plugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');assert.equal(frame.attributes.sandbox,'allow-scripts allow-downloads');assert.equal(frame.attributes.allow,'fullscreen *');assert.equal(frame.attributes.allowfullscreen,'');assert.equal(frame.src,'/plugin-workbench/'+'a'.repeat(64));f.controller.close();assert.equal(frame.src,'about:blank');assert.equal(f.focus.count,1);});
test('lock, scope changes, disabled plugins and Escape close the active workbench',async()=>{for(const action of ['block','changeScope','disable']){const f=fixture();await f.controller.open(plugin,f.services);f[action]();f.tick();assert.equal(f.nodes.find(n=>n.tag==='iframe').src,'about:blank');}const f=fixture();await f.controller.open(plugin,f.services);f.events.keydown({key:'Escape',preventDefault(){}});assert.equal(f.nodes.find(n=>n.tag==='iframe').src,'about:blank');});
test('Escape dismissing a native help dialog cannot unload its workbench',async()=>{const f=fixture();await f.controller.open(plugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe'),src=frame.src;f.modal(true);f.events.keydown({key:'Escape',preventDefault(){}});assert.equal(frame.src,src);f.modal(false);f.events.keydown({key:'Escape',preventDefault(){}});assert.equal(frame.src,'about:blank');});
test('workbench refuses arbitrary routes returned by a broken API',async()=>{for(const url of ['https://evil.invalid/','/api/config','/plugin-workbench/short']){const f=fixture({protocol:1,url});await f.controller.open(plugin,f.services);assert.equal(f.errors.length,1);assert.equal(f.nodes.find(n=>n.tag==='iframe').src,'about:blank');}});

test('declared static views open in an owned browser popup only after user activation',async()=>{
 const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge,windows:[{id:'report',kind:'static'}]}});
 await f.controller.open(bridgePlugin,f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');
 f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const handshake=frame.contentWindow.messages[0],port=handshake.ports[0];
 assert(handshake.data.capabilities.includes('window.open'));
 f.window.AideNativeWorkbenchWindow={viewerOnly:true,open:()=>assert.fail('viewer-only shell must leave static workbenches on popup path')};
 const route='/plugin-window/'+'c'.repeat(64);
 let requested=0,popup=null;
 f.services.api=async(url,options)=>{
  if(options.method==='DELETE')return {};
  requested++;
  const req=JSON.parse(options.body);assert.equal(req.arguments.view,'report');
  return {requestId:req.requestId,status:'result',result:{protocol:1,url:route}};
 };
 f.window.open=()=>popup={opener:f.window,closed:false,location:{replace(value){popup.route=value;}},close(){this.closed=true;}};
 const send=(id,args)=>port.postMessage({protocol:1,requestId:id,method:'window.open',arguments:args});
 await send('no_gesture',{view:'report'});
 assert.equal(port.received.at(-1).result.windowOpened,false);assert.equal(requested,0);
 f.activate();
 await send('unknown',{view:'unregistered'});
 await send('port',{view:'report',viewerPort:5700});
 assert.equal(requested,0);assert(!popup);
 await send('allowed',{view:'report'});
 assert.equal(requested,1);assert.equal(popup.opener,null);assert.equal(popup.route,route);
 assert.equal(port.received.at(-1).result.windowOpened,true);
 assert(!JSON.stringify(port.received.at(-1)).includes(route));
 f.changeScope();f.tick();
 assert(popup.closed);
});

test('native detached viewer accepts only the scoped route and closes with the workbench',async()=>{
 const response={...bridgeResponse,bridge:{...bridgeResponse.bridge,windows:[{id:'graphics',kind:'viewer'}]}};
 const f=fixture(response);f.activate();
 const handles=[],closed=[];
 f.window.AideNativeWorkbenchWindow={viewerOnly:true,async open(url){handles.push(url);return {id:'native-handle'};},async close(id){closed.push(id);}};
 await f.controller.open({...bridgePlugin,id:'terminal'},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');
 f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const port=frame.contentWindow.messages[0].ports[0];
 const prefix='/plugin-viewer/'+'c'.repeat(64);
 let valid=false;
 f.services.api=async(url,options)=>{
  if(options.method==='DELETE')return {};
  const req=JSON.parse(options.body);
  return {requestId:req.requestId,status:'result',result:{protocol:1,url:prefix+'/window',fallbackUrl:valid?prefix+'/websockify':'/api/config'}};
 };
 const send=id=>port.postMessage({protocol:1,requestId:id,method:'window.open',arguments:{view:'graphics',viewerPort:5700}});
 await send('invalid');
 assert.deepEqual(handles,[]);
 valid=true;await send('valid');
 assert.deepEqual(handles,[prefix+'/window']);
 assert.equal(port.received.at(-1).result.windowOpened,true);
 assert.equal(port.received.at(-1).result.fallbackUrl,undefined);
 f.controller.close();assert.deepEqual(closed,['native-handle']);
});

test('Terminal windows with the same view name are isolated by port, and returned handles close only their own window',async()=>{
 const response={...bridgeResponse,bridge:{...bridgeResponse.bridge,windows:[{id:'graphics',kind:'viewer'}]}};
 const f=fixture(response);f.activate();
 const opened=[],closed=[];
 f.window.AideNativeWorkbenchWindow={viewerOnly:true,async open(url){opened.push(url);return {id:'native-'+opened.length};},async close(id){closed.push(id);}};
 await f.controller.open({...bridgePlugin,id:'terminal'},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');
 f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const handshake=frame.contentWindow.messages[0],port=handshake.ports[0];
 assert(handshake.data.capabilities.includes('terminal.viewer.close'));
 f.services.api=async(url,options)=>{
  if(options.method==='DELETE')return {};
  const req=JSON.parse(options.body);
  assert.equal(req.method,'window.open','window close is not forwarded to the server');
  const prefix='/plugin-viewer/'+(req.arguments.viewerPort===5701?'a':'b').repeat(64);
  return {requestId:req.requestId,status:'result',result:{protocol:1,url:prefix+'/window',fallbackUrl:prefix+'/websockify'}};
 };
 const open=(id,viewerPort)=>port.postMessage({protocol:1,requestId:id,method:'window.open',arguments:{view:'graphics',viewerPort}});
 const close=(id,handle)=>port.postMessage({protocol:1,requestId:id,method:'terminal.viewer.close',arguments:{handle}});
 await open('first',5701);const first=port.received.at(-1).result.terminalViewerHandle;
 await open('second',5702);const second=port.received.at(-1).result.terminalViewerHandle;
 assert(first&&second&&first!==second);
 assert.deepEqual(closed,[]);
 await close('forged','native-2');
 assert.equal(port.received.at(-1).status,'error');
 await close('closeFirst',first);
 assert.deepEqual(closed,['native-1']);
 await close('repeat',first);
 assert.deepEqual(closed,['native-1']);
 f.controller.close();assert.deepEqual(closed,['native-1','native-2']);
});

test('a busy Terminal with a late native bridge reserves a one-use gesture, bound to view and port',async()=>{
 const response={...bridgeResponse,bridge:{...bridgeResponse.bridge,windows:[{id:'graphics',kind:'viewer'}]}};
 const f=fixture(response),opened=[];
 await f.controller.open({...bridgePlugin,id:'terminal'},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');
 f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const handshake=frame.contentWindow.messages[0],port=handshake.ports[0],nonce='1'.repeat(32);
 assert(handshake.data.capabilities.includes('terminal.viewer.intent'));
 const prefix='/plugin-viewer/'+'c'.repeat(64);
 let finish;
 f.services.api=async(url,options)=>{
  if(options.method==='DELETE')return {};
  const req=JSON.parse(options.body);
  assert(!('viewerIntent' in req),'never send viewer intent to API');
  if(req.method==='tool.call')return new Promise(resolve=>{finish=()=>resolve({requestId:req.requestId,status:'result',result:{}});});
  return {requestId:req.requestId,status:'result',result:{protocol:1,url:prefix+'/window',fallbackUrl:prefix+'/websockify'}};
 };
 const reserve=()=>port.postMessage({protocol:1,method:'terminal.viewer.intent',view:'graphics',viewerPort:5700,nonce});
 const send=(id,viewerPort=5700)=>port.postMessage({protocol:1,requestId:id,method:'window.open',arguments:{view:'graphics',viewerPort},viewerIntent:nonce});
 // The native WebView bridge can be installed after the iframe handshake.
 f.activate();await reserve();f.activate(false);
 f.window.AideNativeWorkbenchWindow={viewerOnly:true,async open(route){opened.push(route);return {id:'native'};},async close(){}};
 await send('beforeBridge');
 assert.equal(port.received.at(-1).result.windowOpened,false);
 await reserve();
 await send('withoutGesture');
 assert.equal(port.received.at(-1).result.windowOpened,false);
 f.activate();
 const pending=port.postMessage({protocol:1,requestId:'busy',method:'tool.call',tool:'own_tool'});
 await reserve();
 assert.equal(opened.length,0);
 f.activate(false);
 finish();await pending;
 await send('detach');
 assert.equal(port.received.at(-1).result.windowOpened,true);
 await send('replay');
 assert.equal(port.received.at(-1).result.windowOpened,false);
 f.activate();await reserve();f.activate(false);
 await send('wrongPort',5701);
 assert.equal(port.received.at(-1).result.windowOpened,false);
 await send('cannotReuse');
 assert.equal(port.received.at(-1).result.windowOpened,false);
 f.activate();await reserve();f.activate(false);f.advance(15000);
 await send('expired');
 assert.equal(port.received.at(-1).result.windowOpened,false);
 assert.deepEqual(opened,[prefix+'/window']);
 f.controller.close();
});

const bridgePlugin={...plugin,workbench:{...plugin.workbench,tools:['own_tool']}};
const bridgeResponse={protocol:1,url:'/plugin-workbench/'+'a'.repeat(64),bridge:{protocol:1,instanceId:'a'.repeat(64),tools:['own_tool']}};
test('local speech needs both declarations and a trusted host click before recording',async()=>{
 for(const declared of [false,true]){
  const f=fixture(bridgeResponse),speechPlugin={...bridgePlugin,workbench:{...bridgePlugin.workbench,microphone:true,onDeviceSpeech:declared}},calls=[];
  f.window.AideNativeSpeech=async args=>{calls.push(args);return args.action==='stop'?{text:'已核对的文字'}:{state:'recording'};};
  await f.controller.open(speechPlugin,f.services);
  const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
  const handshake=frame.contentWindow.messages[0],port=handshake.ports[0],start=f.nodes.find(n=>n.textContent==='开始本机录音'),stop=f.nodes.find(n=>n.textContent==='停止本机录音');
  assert.equal(handshake.data.capabilities.includes('speech.local'),declared);
  await port.postMessage({protocol:1,requestId:'speech_1',method:'speech.local',arguments:{action:'prepare',lang:'zh-CN'}});
  assert.equal(port.received.at(-1).status,declared?'result':'error');assert.equal(start.hidden,!declared);assert.equal(calls.length,0);
  if(declared){await start.onclick({isTrusted:false});assert.equal(calls.length,0);await start.onclick({isTrusted:true});assert.equal(calls[0].action,'start');assert.equal(stop.hidden,false);await stop.onclick({isTrusted:true});assert.equal(calls[1].action,'stop');}
  f.controller.close();
 }
});
test('Windows native starting state keeps polling until recording, then stops explicitly',async()=>{
 const f=fixture(bridgeResponse),calls=[];
 f.window.AideNativeSpeech=async args=>{calls.push(args);return {state:args.action==='stop'?'stopped':args.action==='status'&&calls.filter(x=>x.action==='status').length>1?'recording':'starting',text:''};};
 await f.controller.open({...bridgePlugin,workbench:{...bridgePlugin.workbench,microphone:true,onDeviceSpeech:true}},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const port=frame.contentWindow.messages[0].ports[0];await port.postMessage({protocol:1,requestId:'prepare',method:'speech.local',arguments:{action:'prepare',lang:'zh-CN'}});
 await f.nodes.find(n=>n.textContent==='开始本机录音').onclick({isTrusted:true});
 await f.tick();assert.deepEqual(calls.map(x=>x.action),['start','status']);
 await f.tick();assert.deepEqual(calls.map(x=>x.action),['start','status','status']);
 await f.nodes.find(n=>n.textContent==='停止本机录音').onclick({isTrusted:true});
 assert.equal(calls.at(-1).action,'stop');f.controller.close();
});
test('native speech failure never constructs the browser recognizer',async()=>{
 const f=fixture(bridgeResponse),calls=[];let browserStarts=0;
 f.window.SpeechRecognition=class {constructor(){browserStarts++;} start(){browserStarts++;}};
 f.window.AideNativeSpeech=async args=>{calls.push(args);if(args.action==='start')throw Error('Native permission or offline component unavailable');return {state:'stopped'};};
 await f.controller.open({...bridgePlugin,workbench:{...bridgePlugin.workbench,microphone:true,onDeviceSpeech:true}},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 await frame.contentWindow.messages[0].ports[0].postMessage({protocol:1,requestId:'prepare',method:'speech.local',arguments:{action:'prepare',lang:'zh-CN'}});
 await f.nodes.find(n=>n.textContent==='开始本机录音').onclick({isTrusted:true});
 const start=f.nodes.find(n=>n.textContent==='开始本机录音');
 assert.equal(calls[0].action,'start');assert.equal(browserStarts,0);assert.equal(start.hidden,false);
 await start.onclick({isTrusted:true});assert.equal(calls.filter(c=>c.action==='start').length,2);
 f.controller.close();
});

test('native authorization timeout stops the session and permits a fresh retry',async()=>{
 const f=fixture(bridgeResponse),calls=[];
 f.window.AideNativeSpeech=args=>{calls.push(args);return args.action==='start'?new Promise(()=>{}):Promise.resolve({state:'stopped'});};
 await f.controller.open({...bridgePlugin,workbench:{...bridgePlugin.workbench,microphone:true,onDeviceSpeech:true}},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const port=frame.contentWindow.messages[0].ports[0];
 await port.postMessage({protocol:1,requestId:'prepare',method:'speech.local',arguments:{action:'prepare',lang:'zh-CN'}});
 const start=f.nodes.find(n=>n.textContent==='开始本机录音'),pending=start.onclick({isTrusted:true});
 f.expireSpeech();await pending;
 assert.deepEqual(calls.map(c=>c.action),['start','stop']);
 assert.equal(calls[0].session,calls[1].session);assert.equal(start.hidden,false);
 assert.equal(port.received.at(-1).result.state,'error');assert.match(port.received.at(-1).result.message,/超时/);
 f.controller.close();
});
test('closing during native authorization stops a late successful session',async()=>{
 const f=fixture(bridgeResponse),calls=[];let finish;
 f.window.AideNativeSpeech=args=>{calls.push(args);return args.action==='start'?new Promise(resolve=>finish=resolve):Promise.resolve({state:'stopped'});};
 await f.controller.open({...bridgePlugin,workbench:{...bridgePlugin.workbench,microphone:true,onDeviceSpeech:true}},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 await frame.contentWindow.messages[0].ports[0].postMessage({protocol:1,requestId:'prepare',method:'speech.local',arguments:{action:'prepare',lang:'zh-CN'}});
 const pending=f.nodes.find(n=>n.textContent==='开始本机录音').onclick({isTrusted:true});
 f.controller.close();finish({state:'starting'});await pending;
 assert.equal(calls[0].action,'start');assert(calls.slice(1).some(x=>x.action==='stop'&&x.session===calls[0].session));assert.equal(frame.src,'about:blank');
});
test('MessagePort only connects to the active frame and never carries parent instance/auth',async()=>{
 const f=fixture(bridgeResponse);await f.controller.open(bridgePlugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:{},data:{type:'aide.workbench.ready',protocol:1}});assert.equal(frame.contentWindow.messages.length,0);f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const message=frame.contentWindow.messages[0];assert.equal(message.data.type,'aide.workbench.connect');assert(!JSON.stringify(message.data).includes('instanceId'));const port=message.ports[0];const calls=[];f.services.api=async(url,options)=>{calls.push({url,options});return {requestId:'call1',status:'result',result:{ok:true}};};await port.postMessage({protocol:1,requestId:'bad',method:'tool.call',tool:'other'});assert.equal(calls.length,0);assert.equal(port.received.at(-1).status,'error');await port.postMessage({protocol:1,requestId:'call1',method:'tool.call',tool:'own_tool',arguments:{x:1}});assert.equal(calls.length,1);assert.equal(JSON.parse(calls[0].options.body).tool,'own_tool');assert.equal(port.received.at(-1).result.ok,true);await port.postMessage({protocol:1,requestId:'call1',method:'tool.call',tool:'own_tool'});assert.equal(calls.length,1);f.controller.close();assert.equal(port.other.closed,true);assert(port.received.some(x=>x.event==='scope.revoked'));
});
test('closing a workbench drops late tool replies and proposal approval is absent from the port',async()=>{
 const f=fixture(bridgeResponse);await f.controller.open(bridgePlugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const port=frame.contentWindow.messages[0].ports[0];let finish;f.services.api=async(url)=>url.endsWith('/call')?new Promise(resolve=>finish=resolve):{};
 await port.postMessage({protocol:1,requestId:'approve1',method:'approve',proposalId:'x'});assert.equal(port.received.at(-1).status,'error');const pending=port.postMessage({protocol:1,requestId:'late1',method:'tool.call',tool:'own_tool'});f.controller.close();finish({requestId:'late1',status:'result',result:'must drop'});await pending;assert(!port.received.some(x=>x.requestId==='late1'));
});

const exportMessage=(bytes=new ArrayBuffer(3),name='experiment.json',requestId='export_1')=>({type:'aide.workbench.export',protocol:1,pluginId:'test',requestId,name,bytes});
test('workbench export requires actual active frame and a separate parent save click; cleanup revokes data',async()=>{
 const f=fixture();await f.controller.open(plugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:{},data:exportMessage()});assert.equal(f.urls.size,0);
 f.events.message({source:frame.contentWindow,data:exportMessage()});assert.equal(f.urls.size,1);assert.equal(f.nodes.filter(n=>n.tag==='a').length,0);assert.equal(frame.contentWindow.messages.at(-1).data.status,'ready');
 const save=f.nodes.find(n=>n.tag==='button'&&n.textContent?.startsWith('保存文件'));save.onclick();assert(f.nodes.find(n=>n.tag==='a').clicked);assert.equal(frame.contentWindow.messages.at(-1).data.status,'requested');f.controller.close();assert.equal(f.urls.size,0);
});
test('workbench export rejects traversal, foreign plugin, oversized data and replaces pending export; revocation prevents save',async()=>{
 const f=fixture();await f.controller.open(plugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe'),send=data=>f.events.message({source:frame.contentWindow,data});
 for(const name of ['../evil.json','a/b.json','a\\b.json','bad\n.json','.hidden'])send(exportMessage(undefined,name));send({...exportMessage(),pluginId:'other'});send(exportMessage(new ArrayBuffer(16*1024*1024+1)));assert.equal(f.urls.size,0);
 send(exportMessage());send(exportMessage(undefined,'second.json','export_2'));assert.equal(frame.contentWindow.messages.at(-1).data.status,'ready');assert.equal(f.urls.size,1);assert.equal(frame.contentWindow.messages.at(-1).data.requestId,'export_2');
 const save=f.nodes.find(n=>n.tag==='button'&&n.textContent?.startsWith('保存文件'));f.changeScope();save.onclick();assert.equal(f.nodes.filter(n=>n.tag==='a').length,0);f.tick();assert.equal(f.urls.size,0);
});

test('theme follows host only after a bound frame requests it and stops on close',async()=>{
 const f=fixture();await f.controller.open(plugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');
 const ready={type:'aide.workbench.theme.ready',protocol:1};
 f.events.message({source:{},data:ready});assert.equal(frame.contentWindow.messages.length,0);
 f.events.message({source:frame.contentWindow,data:ready});let m=frame.contentWindow.messages.at(-1).data;
 assert.equal(m.theme,'light');assert.equal(m.colors.bg,'#f2f3f5');assert(!JSON.stringify(m).includes('token'));
 f.root.dataset.theme='dark';f.root.dataset.palette='comfort';f.themeChange();m=frame.contentWindow.messages.at(-1).data;assert.equal(m.theme,'dark');assert.equal(m.palette,'comfort');
 f.controller.close();const count=frame.contentWindow.messages.length;f.themeChange();assert.equal(frame.contentWindow.messages.length,count);
});

test('idle renewal supports more than 128 calls without exposing rotated keys or retrying tools',async()=>{
 const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge}});await f.controller.open(bridgePlugin,f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1,requestIds:'monotonic'}});const port=frame.contentWindow.messages[0].ports[0];
 let renewed=0,called=0;
 f.services.api=async(url,options)=>{if(url.endsWith('/renew')){renewed++;return {protocol:1,instanceId:'b'.repeat(64)};}if(url.endsWith('/call')){called++;if(called>100)assert(url.includes('b'.repeat(64)));return {requestId:JSON.parse(options.body).requestId,status:'result',result:{ok:true}};}return {};};
 for(let i=0;i<140;i++)await port.postMessage({protocol:1,requestId:'r_'+(i+1),method:'tool.call',tool:'own_tool'});
 await port.postMessage({protocol:1,requestId:'r_1',method:'tool.call',tool:'own_tool'});assert.equal(called,140);assert.equal(renewed,1);assert(!JSON.stringify(port.received).includes('b'.repeat(64)));
 f.controller.close();
});
test('daemon detach closes the view immediately and drains one dispatched call; revocation still aborts',async()=>{
 for(const force of [false,true]){
  const plugin={...bridgePlugin,daemon:true,workbench:{...bridgePlugin.workbench,closeBehavior:'detach'}};
  const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge}});await f.controller.open(plugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const port=frame.contentWindow.messages[0].ports[0];
  let finish,signal,deleted=0;f.services.api=(url,options)=>{if(url.endsWith('/call')){signal=options.signal;return new Promise(resolve=>finish=resolve);}deleted++;return Promise.resolve({});};
  const pending=port.postMessage({protocol:1,requestId:'pending_detach',method:'tool.call',tool:'own_tool'});
  if(force){f.block();f.tick();}else f.controller.close();
  assert.equal(frame.src,'about:blank');assert.equal(signal.aborted,force);assert.equal(deleted,force?1:0);
  finish({requestId:'pending_detach',status:'result',result:{ok:true}});await pending;await Promise.resolve();assert(signal.aborted);assert.equal(deleted,1);assert(!port.received.some(x=>x.requestId==='pending_detach'));
 }
});




test('page exit revokes its own bridge and unloads the sandbox',async()=>{const f=fixture(bridgeResponse);const calls=[];const api=f.services.api;f.services.api=async(url,options)=>{calls.push({url,options});return api(url,options);};await f.controller.open(bridgePlugin,f.services);f.events.pagehide();assert.equal(f.nodes.find(n=>n.tag==='iframe').src,'about:blank');const deleted=calls.find(c=>c.url.endsWith('/'+ 'a'.repeat(64)));assert.equal(deleted.options.method,'DELETE');assert.equal(deleted.options.keepalive,true);});

test('workbench stays embedded without new-tab controller',async()=>{const f=fixture();assert.equal(f.controller.openTab,undefined);await f.controller.open(plugin,f.services);assert(f.nodes.some(n=>n.tag==='iframe'));f.controller.close();});
test('preload stays hidden, opens no page and the next click reveals the same sandbox',async()=>{
 const f=fixture(),opened=[];let calls=0;const api=f.services.api;f.services.api=async(...args)=>{calls++;return api(...args);};f.services.openPage=(...args)=>opened.push(args);
 assert.equal(await f.controller.preload(plugin,f.services),true);
 const host=f.nodes.find(n=>n.tag==='section'&&n.className==='plugin-workbench'),frame=f.nodes.find(n=>n.tag==='iframe');
 assert.equal(host.hidden,true);assert.equal(frame.src,'/plugin-workbench/'+'a'.repeat(64));assert.equal(opened.length,0);assert.equal(calls,1);
 assert.equal(await f.controller.open(plugin,f.services),true);assert.equal(host.hidden,false);assert.equal(opened.length,0);assert.equal(calls,1);f.controller.close();assert.equal(frame.src,'about:blank');
});
test('preload never replaces a visible workbench or reveals a different plugin',async()=>{
 const f=fixture();await f.controller.open(plugin,f.services);const host=f.nodes.find(n=>n.tag==='section'&&n.className==='plugin-workbench'),frame=f.nodes.find(n=>n.tag==='iframe'),src=frame.src;
 assert.equal(await f.controller.preload({...plugin,id:'other'},f.services),false);assert.equal(host.hidden,false);assert.equal(frame.src,src);assert.equal(f.controller.reveal('other'),false);f.controller.close();
});

test('file selection hints contain only validated source paths and no credentials',async()=>{
 const f=fixture(bridgeResponse);f.services.selection={left:{source:'workspace',path:'docs/a.txt',directory:false,token:'secret'},right:{source:'source:ref',path:'b.txt',directory:false},settings:{password:'secret'}};
 await f.controller.open(bridgePlugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const m=frame.contentWindow.messages[0].data;assert.equal(m.selection.right.source,'source:ref');assert(!JSON.stringify(m).includes('secret'));assert(!JSON.stringify(m).includes('settings'));
 for(const bad of ['../x','/etc/passwd','a\\b','x\n'])assert.equal(f.controller.selection({left:{source:'workspace',path:bad}}),undefined);
 assert.equal(f.controller.selection({left:{source:'https://example.com',path:'a'}}),undefined);f.controller.close();
});

test('file bridge rejects iframe commit; only trusted parent Save publishes and emits saved',async()=>{
 const p={id:'fixture',name:'File viewer',enabled:true,workbench:{protocol:1,title:'Files',tools:[],fileHandler:{extensions:['.obj'],editable:true}}};
 const f=fixture({protocol:1,url:'/plugin-workbench/'+'b'.repeat(64),bridge:{protocol:1,instanceId:'c'.repeat(64),tools:[],document:true}});f.services.document={path:'model.obj',root:'workspace'};f.services.handlers=[p];
 await f.controller.open(p,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const port=frame.contentWindow.messages[0].ports[0],calls=[];
 assert(frame.contentWindow.messages[0].data.capabilities.includes('document.read'));
 f.services.api=async(url,options)=>{calls.push({url,body:JSON.parse(options.body)});return{status:'result',requestId:calls.at(-1).body.requestId,result:calls.at(-1).body.method==='document.save.commit'?{saved:true,version:'new-version'}:{savePending:true}};};
 await port.postMessage({protocol:1,requestId:'attempt',method:'document.save.commit'});assert.equal(calls.length,0);assert.equal(port.received.at(-1).status,'error');
 await port.postMessage({protocol:1,requestId:'ready',method:'document.save.request',arguments:{}});assert.equal(calls.length,1);
 const save=f.nodes.find(n=>n.tag==='button'&&n.textContent==='保存到原文件');assert.equal(save.hidden,false);await save.onclick({isTrusted:false});assert.equal(calls.length,1);await save.onclick({isTrusted:true});assert.equal(calls.length,2);assert.equal(calls.at(-1).body.method,'document.save.commit');assert(port.received.some(v=>v.event==='document.saved'));assert.equal(save.hidden,true);f.controller.close();
});

test('map binding accepts only known map plugins and retains parent-only commit',async()=>{
 for(const id of ['mapcanvas','ros-map-editor','other']){
  const f=fixture(bridgeResponse),p={...bridgePlugin,id},calls=[];
  await f.controller.open(p,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const port=frame.contentWindow.messages[0].ports[0];
  f.services.api=async(url,options)=>{const body=JSON.parse(options.body);calls.push(body);return {requestId:body.requestId,status:'result',result:{source:'context',path:'map.pgm',editable:false}};};
  await port.postMessage({protocol:1,requestId:'bind',method:'map.document.bind',arguments:{source:'context',path:'map.pgm',version:'a'.repeat(64)}});
  assert.equal(calls.length,id==='other'?0:1);
  await port.postMessage({protocol:1,requestId:'begin',method:'document.save.begin',arguments:{size:13,version:'a'.repeat(64)}});
  assert.equal(calls.length,id==='other'?0:2,'only known bound map documents reach server permission checks');
  await port.postMessage({protocol:1,requestId:'commit',method:'document.save.commit'});
  assert.equal(calls.length,id==='other'?0:2,'iframe cannot commit a map write');
  f.controller.close(true);
 }
});
test('leaving a dirty file viewer can be cancelled before removing the frame',async()=>{
 const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge,document:true}});f.services.document={path:'model.obj',root:'workspace'};f.services.handlers=[bridgePlugin];await f.controller.open(bridgePlugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const port=frame.contentWindow.messages[0].ports[0];await port.postMessage({protocol:1,requestId:'dirty',method:'document.dirty',arguments:{dirty:true}});f.confirm(false);assert.equal(f.controller.prepareFileOpen(),false);assert.notEqual(frame.src,'about:blank');f.confirm(true);assert.equal(f.controller.prepareFileOpen(),true);assert.equal(frame.src,'about:blank');
});

test('mobile collection is opt-in and cannot invoke undeclared methods or disclose parent credentials',async()=>{
 for(const enabled of [false,true]){
  const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge,mobileCapture:enabled}});await f.controller.open(bridgePlugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const handshake=frame.contentWindow.messages[0],port=handshake.ports[0],calls=[];assert.equal(handshake.data.capabilities.includes('capture'),enabled);assert(!JSON.stringify(handshake.data).includes('instanceId'));
  f.services.api=async(url,options)=>{calls.push(JSON.parse(options.body));return {requestId:'capture_1',status:'result',result:{id:'synthetic'}};};await port.postMessage({protocol:1,requestId:'capture_1',method:'capture.control',arguments:{action:'status',id:'synthetic'}});assert.equal(calls.length,enabled?1:0);await port.postMessage({protocol:1,requestId:'capture_2',method:'capture.admin'});assert.equal(calls.length,enabled?1:0);f.controller.close();
 }
});

test('employee and location capabilities require an explicit compatible capture protocol',async()=>{
 for(const version of [undefined,2,3]){const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge,mobileCapture:true,mobileCaptureVersion:version}});await f.controller.open(bridgePlugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const caps=frame.contentWindow.messages[0].data.capabilities;assert.equal(caps.includes('capture.locations'),version>=2);assert.equal(caps.includes('capture.person-binding'),version>=3);f.controller.close();}
});

test('review preserves iframe draft and bridge, returns on approved save, and still revokes on scope loss',async()=>{
 const f=fixture(bridgeResponse);let reviewed='';f.services.reviewProposal=async id=>{reviewed=id;};await f.controller.open(bridgePlugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe'),host=f.nodes.find(n=>n.tag==='section');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const port=frame.contentWindow.messages[0].ports[0];f.services.api=async()=>({status:'proposal_pending',proposalId:'save-one',sessionId:'session-one'});await port.postMessage({protocol:1,requestId:'save1',method:'tool.call',tool:'own_tool'});const review=f.nodes.find(n=>n.textContent==='查看待审批提案'),back=f.nodes.find(n=>n.textContent==='返回插件工作台');await review.onclick();assert.equal(reviewed,'session-one');assert.equal(host.hidden,true);assert.equal(back.hidden,false);assert(!port.closed);assert.notEqual(frame.src,'about:blank');f.services.api=async()=>({result:{status:'done',applied:true}});await f.tick();assert.equal(host.hidden,false);assert.equal(back.hidden,true);assert(port.received.some(x=>x.event==='proposal.changed'&&x.result.applied));f.changeScope();await f.tick();assert.equal(frame.src,'about:blank');assert.equal(back.removed,true);
});

test('manual project save writes directly and never permits iframe commit',async()=>{
 const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge}});await f.controller.open(bridgePlugin,f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const port=frame.contentWindow.messages[0].ports[0],calls=[];
 f.services.api=async(url,options)=>{calls.push(JSON.parse(options.body));return {hash:'saved-hash'};};
 await port.postMessage({protocol:1,requestId:'direct_commit',method:'file.save.commit',arguments:{path:'x.pp',content:'bad',hash:''}});assert.equal(calls.length,0);
 await port.postMessage({protocol:1,requestId:'manual_save',method:'file.save',arguments:{path:'x.pp',content:'good',hash:'original'}});
 assert.equal(f.nodes.some(n=>n.className==='plugin-native-save-card'),false);assert.equal(calls.length,1);assert.equal(calls[0].method,'file.save.commit');assert.equal(calls[0].arguments.hash,'original');assert.equal(port.received.at(-1).result.saved,true);assert.equal(port.received.at(-1).result.hash,'saved-hash');
 await port.postMessage({protocol:1,requestId:'manual_save',method:'file.save',arguments:{path:'x.pp',content:'replay',hash:'original'}});assert.equal(calls.length,1);
});

test('a completed staged save clears the pending document notice',async()=>{
 const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge,document:true,fileAccess:true}});
 await f.controller.open({...bridgePlugin,id:'professional-project'},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
 const port=frame.contentWindow.messages[0].ports[0];
 f.services.api=async(url,options)=>{const r=JSON.parse(options.body);return {requestId:r.requestId,status:'result',result:{saved:r.method==='file.save.staged'}};};
 await port.postMessage({protocol:1,requestId:'request',method:'document.save.request',arguments:{}});
 assert(f.nodes.some(n=>n.textContent==='插件已准备修改，请点击保存到原文件'));
 await port.postMessage({protocol:1,requestId:'saved',method:'file.save.staged',arguments:{}});
 assert(f.nodes.some(n=>n.textContent==='文件已保存'));
 assert.equal(f.controller.close(),true);
});

test('Codex host capability requires both the exact plugin and parent grant',async()=>{
 for(const [id,granted,allowed] of [['codex-bridge',true,true],['codex-bridge',false,false],['test',true,false]]){
  const response={...bridgeResponse,bridge:{...bridgeResponse.bridge,hostComponent:granted}};
  const f=fixture(response),p={...bridgePlugin,id};await f.controller.open(p,f.services);
  const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});
  const connect=frame.contentWindow.messages[0];assert.equal(connect.data.capabilities.includes('host.component.codex-bridge'),allowed);
  let calls=0;f.services.api=async()=>{calls++;return {status:'result',result:{available:true}};};
  await connect.ports[0].postMessage({protocol:1,requestId:'host_1',method:'host.component',arguments:{action:'status'}});
  assert.equal(calls,allowed?1:0);f.controller.close();
 }
});

test('launching another workbench delegates to a fresh page without closing the current document or creating a bridge',async()=>{
 const f=fixture();f.services.document={path:'draft.md',root:'workspace'};
 await f.controller.open(plugin,f.services);const frame=f.nodes.find(n=>n.tag==='iframe'),previous=frame.src;
 const pages=[];let apiCalls=0;
 await f.controller.open(plugin,{...f.services,document:undefined,selection:{left:{source:'workspace',path:'a.md'}},api:async()=>{apiCalls++;},openPage:(p,selection)=>(pages.push({p,selection}),true)});
 assert.equal(pages.length,1);assert.equal(pages[0].selection.left.path,'a.md');assert.equal(apiCalls,0);assert.equal(frame.src,previous);
});
test('manual source selection requires the host grant and keeps commit on trusted parent Save',async()=>{
 for(const grant of [false,true]){
  const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge,fileAccess:grant}});await f.controller.open({...bridgePlugin,workbench:{...bridgePlugin.workbench,fileAccess:{protocol:1,extensions:['.pr']}}},f.services);
  const frame=f.nodes.find(n=>n.tag==='iframe');f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1}});const connection=frame.contentWindow.messages[0],port=connection.ports[0],calls=[];assert.equal(connection.data.capabilities.includes('files.select'),grant);assert(!JSON.stringify(connection.data).includes('instanceId'));
  f.services.api=async(url,options)=>{const req=JSON.parse(options.body);calls.push(req);return {requestId:req.requestId,status:'result',result:req.method==='files.select'?{path:'new.pr',source:'workspace',editable:true,version:'',exists:false}:req.method==='document.save.commit'?{saved:true,path:'new.pr',source:'workspace',version:'b'.repeat(64)}:{savePending:true}};};
  await port.postMessage({protocol:1,requestId:'bind',method:'files.select',arguments:{action:'bind',source:'workspace',path:'new.pr',mode:'save',version:''}});assert.equal(calls.length,grant?1:0);
  if(grant){await port.postMessage({protocol:1,requestId:'stage',method:'document.save.request',arguments:{}});const save=f.nodes.find(n=>n.textContent==='保存到所选文件');assert(save&&!save.hidden);const count=calls.length;await port.postMessage({protocol:1,requestId:'forged',method:'document.save.commit',arguments:{}});assert.equal(calls.length,count);await save.onclick({isTrusted:false});assert.equal(calls.length,count);await save.onclick({isTrusted:true});assert.equal(calls.at(-1).method,'document.save.commit');assert.equal(port.received.at(-1).event,'document.saved');}
  f.controller.close(true);
 }
});

test('Terminal output reaches the frame while the regular input call is pending',async()=>{
 const response={...bridgeResponse,bridge:{...bridgeResponse.bridge,terminalOutput:true}};
 const f=fixture(response),terminal={...bridgePlugin,id:'terminal'};
 await f.controller.open(terminal,f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');
 f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1,requestIds:'monotonic'}});
 const handshake=frame.contentWindow.messages[0],port=handshake.ports[0],session='a'.repeat(24);
 assert(handshake.data.capabilities.includes('terminal.output'));
 assert(!JSON.stringify(handshake.data).includes(response.bridge.instanceId));
 let streamOptions,finishInput;
 const wire=new TextEncoder().encode(JSON.stringify({output:{id:session,start:1,data:'YQ==',offset:2,reset:false,more:false}})+'\n');
 const chunks=[wire.slice(0,19),wire.slice(19)];
 f.services.api=(url,options)=>{
  if(url.endsWith('/call'))return new Promise(resolve=>finishInput=resolve);
  if(options.method==='DELETE')return Promise.resolve();
  assert.equal(url,'/plugins/terminal/workbench/'+response.bridge.instanceId+'/terminal-output?session='+session+'&offset=1');
  assert.equal(options.raw,true);assert.equal(options.redirect,'error');streamOptions=options;
  return Promise.resolve({headers:{get:()=> 'application/x-ndjson; charset=utf-8'},body:{getReader:()=>({
   read:()=>chunks.length?Promise.resolve({value:chunks.shift()}):new Promise(resolve=>options.signal.addEventListener('abort',()=>resolve({done:true}),{once:true})),
   cancel:()=>Promise.resolve(),
  })}});
 };
 const pending=port.postMessage({protocol:1,requestId:'r_1',method:'tool.call',tool:'own_tool'});
 await port.postMessage({protocol:1,requestId:'r_2',method:'terminal.output.start',arguments:{id:session,offset:1,subscription:5}});
 await new Promise(resolve=>setImmediate(resolve));
 const output=port.received.find(value=>value.event==='terminal.output');
 assert.equal(output.subscription,5);assert.equal(output.output.data,'YQ==');
 assert(!port.received.some(value=>value.requestId==='r_1'));
 await port.postMessage({protocol:1,requestId:'r_3',method:'terminal.output.stop',arguments:{subscription:5}});
 assert(streamOptions.signal.aborted);assert(!port.received.some(value=>value.event==='terminal.output.end'));
 finishInput({requestId:'r_1',status:'result',result:{}});await pending;
 f.controller.close();
});

test('Terminal output resumes at the forwarded offset when the previous reader ends during renewal',async()=>{
 const first='a'.repeat(64),second='b'.repeat(64),session='d'.repeat(24);
 const f=fixture({...bridgeResponse,bridge:{...bridgeResponse.bridge,instanceId:first,terminalOutput:true}});
 await f.controller.open({...bridgePlugin,id:'terminal'},f.services);
 const frame=f.nodes.find(n=>n.tag==='iframe');
 f.events.message({source:frame.contentWindow,data:{type:'aide.workbench.ready',protocol:1,requestIds:'monotonic'}});
 const port=frame.contentWindow.messages[0].ports[0],streams=[];
 let finishRenewal;
 f.services.api=(url,options)=>{
  if(url.endsWith('/renew'))return new Promise(resolve=>finishRenewal=resolve);
  if(url.endsWith('/call'))return Promise.resolve({requestId:JSON.parse(options.body).requestId,status:'result',result:{}});
  if(options.method==='DELETE')return Promise.resolve();
  streams.push({url,signal:options.signal});
  const start=streams.length===1?0:1;
  const line={output:{id:session,start,data:start?'Yg==':'YQ==',offset:start+1,reset:false,more:false}};
  let chunk=new TextEncoder().encode(JSON.stringify(line)+'\n');
  return Promise.resolve({headers:{get:()=> 'application/x-ndjson'},body:{getReader:()=>({
   read(){if(chunk){const value=chunk;chunk=null;return Promise.resolve({value});}return new Promise(resolve=>options.signal.addEventListener('abort',()=>resolve({done:true}),{once:true}));},
   cancel:()=>Promise.resolve(),
  })}});
 };
 await port.postMessage({protocol:1,requestId:'r_1',method:'terminal.output.start',arguments:{id:session,offset:0,subscription:3}});
 for(let i=2;i<102;i++)await port.postMessage({protocol:1,requestId:'r_'+i,method:'tool.call',tool:'own_tool'});
 const pending=port.postMessage({protocol:1,requestId:'r_102',method:'tool.call',tool:'own_tool'});
 assert(streams[0].signal.aborted);
 await new Promise(resolve=>setImmediate(resolve));
 assert(!port.received.some(value=>value.event==='terminal.output.end'));
 finishRenewal({protocol:1,instanceId:second});await pending;
 await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(streams.map(stream=>stream.url),[
  '/plugins/terminal/workbench/'+first+'/terminal-output?session='+session+'&offset=0',
  '/plugins/terminal/workbench/'+second+'/terminal-output?session='+session+'&offset=1',
 ]);
 assert.deepEqual(port.received.filter(value=>value.event==='terminal.output').map(value=>[value.subscription,value.output.data]),[[3,'YQ=='],[3,'Yg==']]);
 assert(!port.received.some(value=>value.event==='terminal.output.end'));
 f.controller.close();
});
