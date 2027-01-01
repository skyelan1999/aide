const createUiContext=require('./fixtures/ui-i18n-context.cjs');
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {sourceIndex,sourceIncludes,sourceMatch}=require('./fixtures/starmap-source.cjs');
const source=fs.readFileSync('internal/server/web/starmap/starmap.js','utf8');
const elements=new Map(),el=id=>{if(!elements.has(id))elements.set(id,{textContent:'A',value:'A',replaceChildren(){this.textContent=''}});return elements.get(id)};
function context(saved,workspace='B'){
 const c=createUiContext(vm, {$:el,params:new URLSearchParams(),motionReduced:()=>false,clearEvidencePath(){},clearTimeout,cacheWriteTimer:0,cacheIdentity:null,stellarLogbook:{connecting(){},interrupted(){}},locked:false,loading:false,stopLive(){},graphGeneration:0,codeView:false,AbortController,syncCodeView(){},say(){},sayIndexFailure(){},api:async path=>path.startsWith('/identity')?({workspace,epoch:'1',policy:'p'}):({workspace,revision:'R',nodes:[],edges:[],sources:[],warnings:[],reset:true}),recoveryInput:0,recoveryAttempt:null,recoveryScopeLoaded:'A',pendingRecoveredView:null,recoveryLoading:false,window:{AideStarmapCache:{read:async()=>null},AideContinuity:{readTab:async()=>saved}},graph:{workspace:'A'},aiAbort:{abort(){c.aborted=true}},aiExplorer:{cancel(){c.aborted=true}},resetDocumentBatch(){c.reset=true},beginGraphTransition(){},applyLiveUpdate(update){c.graph=update},restoreSkyView(value){c.restored=value},liveCursor:'',knowledgeTimeline:{sync(){}},liveFailures:0,redraw(){},scheduleLive(){}});
 vm.runInContext(source.slice(sourceIndex(source,'function defaultSkyView()'),sourceIndex(source,'function restoreSkyView(')),c);
 vm.runInContext(source.slice(sourceIndex(source,'function progressiveSummary('),sourceIndex(source,'function scheduleLive(')),c);
 vm.runInContext(source.slice(sourceIndex(source,'async function load(){'),sourceIndex(source,'function syncMotion()')),c);return c;
}
(async()=>{
 let c=context(null);await vm.runInContext('load()',c);assert.equal(c.restored.query,'');assert.equal(c.restored.retrievalMode,'nodes');assert.equal(c.restored.region,'');assert.equal(c.restored.camera.zoom,1);assert.equal(c.restored.infrared,false);assert.equal(c.aborted,true);assert.equal(c.reset,true);assert.equal(el('question').value,'');
 c=context({version:1,query:'B saved',codeView:false});await vm.runInContext('load()',c);assert.equal(c.restored.query,'B saved');
 c=context(null,'A');await vm.runInContext('load()',c);assert.equal(c.restored,undefined,'same workspace must retain live edits');
 c=context(null);c.api=async()=>{c.recoveryInput++;return {workspace:'B'}};c.window.AideContinuity.readTab=async()=>{c.recoveryInput++;return null};await vm.runInContext('load()',c);assert.equal(c.restored,undefined,'late recovery must not overwrite user input');
 c=context(null);let finishRecovery;c.window.AideContinuity.readTab=()=>new Promise(resolve=>{finishRecovery=resolve});
 const pending=vm.runInContext('load()',c);await new Promise(resolve=>setImmediate(resolve));
 assert.equal(c.graph.workspace,'B','received graph must paint before continuity recovery finishes');
 assert.equal(c.graph.revision,'R');finishRecovery(null);await pending;
 c=context(null);let finishNetwork;c.window.AideStarmapCache.read=async()=>({workspace:'B',revision:'cached',graph:{nodes:[{id:'cached-node'}],edges:[],sources:[]}});
 c.api=async path=>path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:new Promise(resolve=>{finishNetwork=resolve});
 const syncing=vm.runInContext('load()',c);await new Promise(resolve=>setImmediate(resolve));
 assert.equal(c.graph.nodes[0].id,'cached-node','cached nodes must paint while the scan request is pending');
 finishNetwork({workspace:'B',revision:'R',nodes:[],edges:[],sources:[],warnings:[],reset:true});await syncing;
 // A cold server can publish only a session catalogue while the file scan runs.
 for(const hasCache of [true,false]){
  c=context({version:1,query:'README',codeView:false},'B');
  c.graph={};c.recoveryScopeLoaded='';let timeline=0,writes=0;
  c.knowledgeTimeline.sync=()=>timeline++;c.scheduleGraphCache=()=>writes++;
  if(hasCache)c.window.AideStarmapCache.read=async()=>({workspace:'B',revision:'files',cacheScope:'owner',graph:{nodes:[{id:'F1'}],edges:[],sources:[]}});
  c.api=async url=>url.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p',cacheScope:'owner'}:{workspace:'B',cacheScope:'owner',revision:'sessions',nodes:[{id:'S1'}],edges:[],reset:true,provisional:true};
  await vm.runInContext('load()',c);
  assert.equal(c.restored.query,'README');assert.equal(c.graph.nodes[0].id,hasCache?'F1':'S1');
  assert.equal(c.liveCursor,hasCache?'files':'sessions');assert.equal(writes,0);assert.equal(timeline,hasCache?0:1);
 }
 // A user can interact with the cached map before the network has caught up.
 // An older persisted view must not replace those edits when recovery arrives.
 c=context({version:1,region:'workspace',query:'old saved query',codeView:false},'B');
 c.graph={workspace:'B',nodes:[],edges:[]};c.recoveryScopeLoaded='';
 c.window.AideStarmapCache.read=async()=>({workspace:'B',revision:'cached',graph:{nodes:[{id:'cached-node'}],edges:[],sources:[]}});
 c.api=async path=>path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:new Promise(resolve=>{finishNetwork=resolve});
 let live=vm.runInContext('load()',c);await new Promise(resolve=>setImmediate(resolve));
 c.recoveryInput++;c.region='context';el('search').value='new user query';c.zoom=2.3;
 finishNetwork({workspace:'B',revision:'new',nodes:[],edges:[],sources:[],warnings:[],reset:true});await live;
 assert.equal(c.restored,undefined,'cached-map input during network wait must defeat the old saved scene');
 assert.equal(c.region,'context');assert.equal(el('search').value,'new user query');assert.equal(c.zoom,2.3);

 // A delayed cache read may replace an already visible same-workspace graph.
 // Run the initial/reset semantics and generation increment of the real
 // reconciler: edited views need a delta, not a fresh scene initialization.
 c=context(null,'B');c.graph={workspace:'B',nodes:[],edges:[]};c.recoveryScopeLoaded='';
 let finishCache,networkReads=0;
 c.window.AideStarmapCache.read=()=>new Promise(resolve=>{finishCache=resolve});
 c.applyLiveUpdate=(update,initial=false)=>{c.graph=update;if(initial)c.region='';else c.graphGeneration++;};
 c.api=async path=>{if(path.startsWith('/identity'))return {workspace:'B',epoch:'1',policy:'p'};networkReads++;return {workspace:'B',revision:'new',nodes:[],edges:[],sources:[],warnings:[],reset:true};};
 live=vm.runInContext('load()',c);await new Promise(resolve=>setImmediate(resolve));
 c.recoveryInput++;c.region='context';finishCache({workspace:'B',revision:'cached',graph:{nodes:[{id:'cached-node'}],edges:[],sources:[]}});await live;
 assert.equal(c.region,'context','late same-workspace cache must not reset the selected source');
 assert.equal(networkReads,1,'own cache delta must not invalidate the network catch-up');assert.equal(c.liveCursor,'new');

 // The no-cache full response has the same interaction boundary.
 c=context(null,'B');c.graph={workspace:'B',nodes:[],edges:[]};c.recoveryScopeLoaded='B';
 c.applyLiveUpdate=(update,initial=false)=>{c.graph=update;if(initial)c.region='';else c.graphGeneration++;};
 c.api=async path=>path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:new Promise(resolve=>{finishNetwork=resolve});
 live=vm.runInContext('load()',c);await new Promise(resolve=>setImmediate(resolve));c.recoveryInput++;c.region='context';
 finishNetwork({workspace:'B',revision:'new',nodes:[],edges:[],sources:[],warnings:[],reset:true});await live;
 assert.equal(c.region,'context','late full same-workspace response must keep current source edits');

 // A transient startup error must not make the retry treat prior user edits
 // as permission to restore the old saved scene.
 c=context({version:1,region:'workspace',query:'old saved query',codeView:false},'B');
 c.graph={};c.recoveryScopeLoaded='';let failNetwork;
 c.window.AideStarmapCache.read=async()=>({workspace:'B',revision:'cached',graph:{nodes:[{id:'cached-node'}],edges:[],sources:[]}});
 c.applyLiveUpdate=(update,initial=false)=>{c.graph=update;if(initial)c.region='';else c.graphGeneration++;};
 c.api=async path=>path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:new Promise((_resolve,reject)=>{failNetwork=reject});
 live=vm.runInContext('load()',c);await new Promise(resolve=>setImmediate(resolve));
 c.recoveryInput++;c.region='context';el('search').value='user query survives retry';failNetwork(new Error('first request unavailable'));await live;
 c.api=async path=>path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:{workspace:'B',revision:'new',nodes:[],edges:[],sources:[],warnings:[],reset:true};
 await vm.runInContext('load()',c);
 assert.equal(c.restored,undefined,'retry must retain the original interaction boundary');
 assert.equal(c.region,'context','retry cache replacement must keep current source');
 assert.equal(el('search').value,'user query survives retry');assert.equal(c.liveCursor,'new');

 c=context({version:1,region:'workspace',query:'old saved query',codeView:false},'B');c.graph={};c.recoveryScopeLoaded='';
 let failIdentity;c.api=()=>new Promise((_resolve,reject)=>{failIdentity=reject});
 live=vm.runInContext('load()',c);c.recoveryInput++;el('search').value='typed before identity was known';failIdentity(new Error('identity unavailable'));await live;
 c.api=async path=>path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:{workspace:'B',revision:'new',nodes:[],edges:[],sources:[],warnings:[],reset:true};
 await vm.runInContext('load()',c);assert.equal(c.restored,undefined,'identity retry must keep the first input boundary');
 assert.equal(el('search').value,'typed before identity was known');

 for(const transition of ['lock','mode','generation']){
  c=context({version:1,region:'workspace'},'B');c.graph={workspace:'B',nodes:[],edges:[]};c.recoveryScopeLoaded='';
  c.window.AideStarmapCache.read=async()=>({workspace:'B',revision:'cached',graph:{nodes:[{id:'cached-node'}],edges:[],sources:[]}});
  c.api=async path=>path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:new Promise(resolve=>{finishNetwork=resolve});
  live=vm.runInContext('load()',c);await new Promise(resolve=>setImmediate(resolve));
  if(transition==='lock'){c.locked=true;c.recoveryAttempt=null;}
  if(transition==='mode')c.codeView=true;
  if(transition==='generation'){c.graphGeneration++;c.load=()=>{c.reloaded=true};}
  finishNetwork({workspace:'B',revision:'obsolete',nodes:[{id:'must-not-appear'}],edges:[],sources:[],warnings:[],reset:true});await live;
  assert.equal(c.graph.revision,'cached',`${transition} must reject the obsolete network reply`);
  assert.equal(c.restored,undefined,`${transition} must not restore obsolete scene data`);
  if(transition==='generation')assert.equal(c.reloaded,true,'new generation must get its own load');
 }

 // Interaction with the old workspace does not authorize carrying that
 // workspace's scene into the identity returned by the server.
 c=context(null,'B');c.region='private-A';c.api=async path=>{c.recoveryInput++;return path.startsWith('/identity')?{workspace:'B',epoch:'1',policy:'p'}:{workspace:'B',revision:'new',nodes:[],edges:[],sources:[],warnings:[],reset:true};};
 c.applyLiveUpdate=(update,initial=false)=>{c.graph=update;if(initial)c.region='';else c.graphGeneration++;};
 await vm.runInContext('load()',c);assert.equal(c.region,'','workspace boundary must still clear the old source');
 console.log('Star map workspace defaults, saved scene, same scope and input race PASS (source VM)');
})().catch(e=>{console.error(e);process.exitCode=1});

// Execute the actual camera snapshot/restore functions, including transition
// destinations and wheel targets. Numeric proof is separate from Safari proof.
const widgets=new Map(),widget=id=>{if(!widgets.has(id))widgets.set(id,{value:'nodes',options:[{value:'all'},{value:'nodes'}],scrollTop:0,setAttribute(){}});return widgets.get(id)};
const searchPanel={scrollTop:81};widget('detail').scrollTop=131;widget('detail-text').scrollTop=870;
let snapshot;
const sky=createUiContext(vm, {clearTimeout,backdropMode:false,locked:false,loading:false,recoveryLoading:false,recoveryTimer:0,recoveryWarning:false,
 window:{AideContinuity:{enabled:()=>true}},AideContinuity:{writeTab:async(scope,kind,id,value)=>{snapshot=structuredClone(value)}},
 graph:{workspace:'W'},cameraTween:{to:{yaw:1.2,pitch:-.25,zoom:1.7}},wheelZoom:{target:2.1},yaw:0,pitch:0,zoom:1,
 codeView:false,region:'workspace',edgeMode:'all',callDepth:'all',focusCode:false,skyTime:170,driftTime:220,
 document:{querySelector:()=>searchPanel},$:widget,cosmicScene:{group:{key:'deep'}},cosmicPath:()=>[{key:'root'},{key:'deep'}],
 selected:null,animate:false,infrared:{enabled:true,set(v){this.enabled=v}},say(){},
 currentSources:()=>[{region:'workspace'}],search(){},nodeByID:new Map(),invalidateView(){},refreshView(){},ensureCosmicView(){},
 cosmos:{find:k=>k==='root'||k==='deep'},enterCosmic(k){sky.entered=k},interruptCamera(){sky.cameraTween=null;sky.wheelZoom=null},
 clamp:(v,a,b)=>Math.max(a,Math.min(b,v)),skyFloat:{x:0,y:0},motionReduced:()=>false,syncMotion(){},syncCodeView(){},syncGraphChrome(){},syncCosmicNav(){},redraw(){}});
vm.runInContext(source.slice(sourceIndex(source,'function persistSkyView(active=()=>!locked){'),sourceIndex(source,'function scheduleSkyRecovery()')),sky);
vm.runInContext(source.slice(sourceIndex(source,'function restoreSkyView(value){'),sourceIndex(source,"addEventListener('scroll'")),sky);
vm.runInContext('persistSkyView()',sky);
assert.deepEqual(snapshot.camera,{yaw:1.2,pitch:-.25,zoom:2.1});
assert.equal(snapshot.scroll.detailText,870,'save the independently scrolling node text, not just its outer panel');
widget('detail-text').scrollTop=0;
sky.saved=snapshot;vm.runInContext('restoreSkyView(saved)',sky);
assert.equal(sky.yaw,1.2);assert.equal(sky.pitch,-.25);assert.equal(sky.zoom,2.1);
assert.equal(sky.skyTime,170);assert.equal(sky.driftTime,220);assert.equal(sky.entered,'deep');
assert.equal(searchPanel.scrollTop,81);assert.equal(widget('detail').scrollTop,131);assert.equal(sky.infrared.enabled,true);
assert.equal(widget('detail-text').scrollTop,870,'restore nonzero node text scroll after selection');
const legacy=structuredClone(snapshot);delete legacy.scroll.detailText;sky.legacy=legacy;
vm.runInContext('restoreSkyView(legacy)',sky);assert.equal(widget('detail-text').scrollTop,0,'older scene snapshots remain compatible');
sky.cosmos.find=k=>k==='root';vm.runInContext('restoreSkyView(saved)',sky);assert.equal(sky.entered,'root');
console.log('Star map tab-scoped snapshot, camera/wheel targets, motion phase, panel scroll and ancestor fallback PASS (source VM)');

const retry=createUiContext(vm, {liveTimer:1,liveReady:()=>true,scheduleLive(){},liveAbort:null,graph:{},recoveryScopeLoaded:'',load(){retry.loads=(retry.loads||0)+1}});
vm.runInContext(source.slice(sourceIndex(source,'async function pollLive(){'),sourceIndex(source,'const retrievalMode=')),retry);
(async()=>{
 await vm.runInContext('pollLive()',retry);assert.equal(retry.loads,1);
 retry.graph={workspace:'W'};await vm.runInContext('pollLive()',retry);assert.equal(retry.loads,2);
 console.log('Initial failure and un-restored workspace retry full restoration before delta polling PASS (source VM)');
})().catch(e=>{console.error(e);process.exitCode=1});
