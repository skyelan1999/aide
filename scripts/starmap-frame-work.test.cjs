const createUiContext=require('./fixtures/ui-i18n-context.cjs');
'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {sourceIndex,sourceIncludes,sourceMatch}=require('./fixtures/starmap-source.cjs');
const source=fs.readFileSync(process.argv[2]||'internal/server/web/starmap/starmap.js','utf8');
const graph={nodes:Array.from({length:180},(_,i)=>({id:'N'+i,name:'file'+i+'.go',path:'docs/file'+i+'.go',kind:'file',region:'context',root:'context',source:'fixture'})),edges:Array.from({length:179},(_,i)=>({from:'N'+i,to:'N'+(i+1),kind:'mention'}))};
const metrics={drawImage:0,fill:0,arc:0,save:0,restore:0,dustCalls:0,zonesExamined:0,infraredPoints:0};
const ctx=new Proxy({}, {get(t,key){if(key in t)return t[key];return (...args)=>{if(key in metrics)metrics[key]++;if(key==='createRadialGradient'||key==='createLinearGradient')return {addColorStop(){}};};},set(t,k,v){t[k]=v;return true;}});
// This fixture renders the full standalone star map.
const c=createUiContext(vm, {window:{},backdropMode:false,performance,console,graph,ctx,width:1325,height:940,zoom:1,yaw:0,pitch:.1,cosmicAimX:0,cosmicAimY:0,skyFloat:{x:0,y:0},tau:Math.PI*2,clamp:(x,a,b)=>Math.max(a,Math.min(b,x)),easing:x=>x,clusters:[],nodeByID:new Map(),edgeAdjacency:new Map(),highlightedStarIDs:new Set(),structure:null,codeView:false,selected:null,region:'context',edgeMode:'all',focusCode:false,callDepth:'all',searchQuery:'',resultIDs:new Set(),renderNodes:[],renderEdges:[],edgeBatches:[],renderKey:'',renderRevision:1,focusCache:null,focusKey:'',graphGeneration:1,layoutGeneration:0,cosmicEnabled:true,locked:false,liveReconcile:false,liveStableScenes:new Map(),cosmicSceneCache:new Map(),cosmicDustFrameCache:null,cosmicTextureCache:new Map(),cosmicScopeKey:'',cosmicScene:null,cosmicKey:'',cosmos:null,cosmicRecords:[],cosmicStars:[],cosmicStarEdges:[],cosmicLinks:[],cosmicFlight:null,cosmicFocusID:'',cosmicHover:'',cosmicSelected:'',graphFade:null,cosmicLensOwnerByStar:new Map(),cosmicLensHits:[],cosmicLensedStarIDs:new Set(),cosmicLensAssignmentCamera:'',cosmicLensAssignmentScene:null,cosmicLocalHits:[],cosmicGates:[],cosmicCallState:null,projection:[],liveGhosts:[],liveAnimationUntil:0,animate:true,mapPalette:{light:false,highContrast:false,star:'#abcdef',nebula:'#123456',file:'#123456',reference:'#123456',session:'#123456'},glowSprite:()=>({}),cloudTexture:()=>({}),cosmicTexture:()=>null,colors:()=> '#123456',motionEnabled:()=>true,focusIDs:()=>null,updateLayerLabels(){},syncCosmicNav(){},invalidateView(){c.renderRevision++;c.renderKey='';},drawLiveGhosts(){},drawCosmicLocalSystem(){},drawBlackHole(){},drawBlackHoleLensOverlay(){},skyText:()=> '#fff',skyMuted:()=> '#aaa',infrared:{enabled:false,transitioning:false,draw(ctx,points){metrics.infraredPoints+=points.length;}}});
for(const name of ['starmap-physics','starmap-optics','starmap-structure','starmap-cosmos','starmap-gravity','starmap-lensing'])vm.runInContext(fs.readFileSync('internal/server/web/starmap/'+name+'.js','utf8'),c);
c.AideStarCosmos=c.window.AideStarCosmos;
const extract=(from,to)=>vm.runInContext(source.slice(sourceIndex(source,from),sourceIndex(source,to)),c);
extract('function seeded(','function skyHash(');
extract('const stellarBands=','function syncMapPalette(');
extract('function birthAlpha(','function liveReady(');
extract('function cosmicData(','function cosmicPath(');
extract('function cosmicPath(','function cosmicPreferred(');
extract('function ensureCosmicView(','function cosmicLocate(');
extract('function cosmicLensDistance(','function drawCosmicLocalSystem(');
extract('function edgeInView(','function draw(now=');
extract('function layout(','function eligibleEdge(');
extract('function eligibleEdge(','function focusIDs(');
extract('function refreshView(','function updateLayerLabels(');
extract('function drawCosmos(','function relationshipOverview(');
c.enterCosmic=key=>{const data=c.cosmicData(key);c.cosmicKey=key;c.cosmicScene=data.scene;c.cosmicRecords=data.records;c.cosmicStars=data.stars;c.cosmicStarEdges=data.edges;};
let started=performance.now();c.layout(true);c.refreshView();c.ensureCosmicView();const setupMs=performance.now()-started;
const labels=[];let measured=0;
ctx.measureText=text=>{measured++;return {width:text.length*7};};
ctx.fillText=(text,x,y,max)=>labels.push({text,x,y,end:x+Math.min(max,text.length*7)});
const original=c.cosmicDustTransmission;c.cosmicDustTransmission=(x,y,z,index)=>{metrics.dustCalls++;metrics.zonesExamined+=(index?.cells.get(Math.floor(y/index.cellSize))?.get(Math.floor(x/index.cellSize))||[]).length;return original(x,y,z,index);};

const data=c.cosmicSceneCache.get(c.cosmicKey);assert.equal(c.cosmicStars.length,graph.nodes.length,'all nodes stay in scene');assert.ok(data.gas.length>0,'fixture exercises real gas');
function frame(now=10000){c.drawCosmos(now,now);}
frame();const firstDust=metrics.dustCalls;assert.ok(firstDust>0);
frame(10034);assert.equal(metrics.dustCalls,firstDust,'stationary frame reuses actual dust samples');
assert.ok(c.cosmicStars.some(star=>c.cosmicDustFrame(data).samples[star.dustSlot]>=0&&c.cosmicDustFrame(data).samples[star.dustSlot]<.999),'fixture has nontrivial absorption');
const firstIndex=c.cosmicDustFrame(data).index,firstPaint=c.cosmicStars[0].paint,firstBins=data.batches[0].bins;
const saves=metrics.save;
frame(10050);assert.strictEqual(c.cosmicDustFrame(data).index,firstIndex);assert.equal(metrics.infraredPoints,0,'disabled infrared allocates no points');
assert.ok(firstPaint&&firstBins);
assert.strictEqual(c.cosmicStars[0].paint,firstPaint);
assert.strictEqual(data.batches[0].bins,firstBins);
assert.ok(metrics.save-saves<graph.nodes.length/2,'bloom pass no longer saves canvas state per star');
c.infrared.enabled=true;frame(10068);assert.equal(metrics.infraredPoints,c.cosmicStars.length,'enabled infrared sees every source');
c.infrared.enabled=false;c.infrared.transitioning=true;frame(10102);assert.equal(metrics.infraredPoints,c.cosmicStars.length*2,'fade-out retains all inputs');c.infrared.transitioning=false;
// Independent all-zone Gaussian integration, without the cell index or cache.
function transmission(x,y,z,cx,cy){let tau=0;for(const zone of data.gas){const zx=cx+(zone.x+c.cosmicAimX+c.yaw*.22)*c.width*c.zoom/zone.z,zy=cy+(zone.y+c.cosmicAimY+(c.pitch-.1)*.18)*c.height*c.zoom/zone.z,sx=Math.max(22,zone.spread*c.width*3.1*c.zoom/zone.z*.25),sy=Math.max(16,sx*.54),r2=((x-zx)/sx)**2+((y-zy)/sy)**2;if(z>zone.z+.008&&r2<9)tau+=zone.opticalDepth*Math.exp(-.5*r2);}return c.window.AideCosmicPhysics.beerLambert(tau);}
for(const key of ['width','height','zoom','yaw','pitch','cosmicAimX','cosmicAimY']){const old=c[key],prior=c.cosmicDustFrame(data);c[key]=old+(key==='width'||key==='height'?17:.13);frame(10200);const next=c.cosmicDustFrame(data);assert.notStrictEqual(next,prior,key+' invalidates samples');const cx=c.width*(.57+c.skyFloat.x),cy=c.height*(.5+c.skyFloat.y);for(const star of c.cosmicStars){const sampled=c.cosmicDustSample(next,star,star.p.x,star.p.y,star.z,cx,cy);assert.ok(Math.abs(sampled-transmission(star.p.x,star.p.y,star.z,cx,cy))<1e-11,key+' matches uncached optical integration');}c[key]=old;}
frame(10300);const prior=c.cosmicDustFrame(data),beforeDrift=metrics.dustCalls;c.skyFloat.x=.03;c.skyFloat.y=-.04;frame(10334);assert.strictEqual(c.cosmicDustFrame(data),prior,'common sky drift preserves index');assert.equal(metrics.dustCalls,beforeDrift,'common drift preserves samples');
for(const star of c.cosmicStars){const cx=c.width*(.57+c.skyFloat.x),cy=c.height*(.5+c.skyFloat.y);assert.ok(Math.abs(c.cosmicDustSample(prior,star,star.p.x,star.p.y,star.z,cx,cy)-transmission(star.p.x,star.p.y,star.z,cx,cy))<1e-11,'drift matches direct physics');}
assert.notStrictEqual(c.cosmicDustFrame({...data}),prior,'new scene identity invalidates');const priorGas=c.cosmicDustFrame(data);data.gas=[...data.gas];assert.notStrictEqual(c.cosmicDustFrame(data),priorGas,'rebuilt gas invalidates');
// Isolate the selected-edge pass: hierarchy batches are intentionally absent
// in large scenes, so inactive edges must not populate the dust cache.
data.batches=[];c.cosmicDustFrameCache=null;c.selected=null;frame(10380);
const visibleStars=c.cosmicStars.filter(star=>star.p.onScreen).length;
assert.equal(c.cosmicDustFrame(data).samples[c.cosmicStarEdges[0].dustSlot],-1,'inactive edge pass does not sample relations');
const relation=c.cosmicStarEdges.find(edge=>c.edgeInView(edge));assert.ok(relation);c.selected=c.nodeByID.get(relation.from);
const beforeActive=metrics.dustCalls,beforeParticles=metrics.arc;frame(10400);
assert.ok(metrics.dustCalls>beforeActive,'active incident relation gets its own transmission');assert.ok(metrics.arc-beforeParticles>visibleStars,'selected particles draw in addition to every visible star');
const afterActive=metrics.dustCalls;frame(10434);assert.equal(metrics.dustCalls,afterActive,'selected edge samples reuse');
assert.equal(c.cosmicStars.length,graph.nodes.length);assert.equal(c.cosmicStarEdges.length,graph.edges.length);
assert.ok(data.starByID.get(c.selected.id).paint.chosen);
assert.ok(data.style.incident.every(e=>e.from===c.selected.id||e.to===c.selected.id));
// The last hit is outside the candidate budget. It must still be labelled first.
const last=c.cosmicStars.at(-1);
c.selected=last.n;c.searchQuery='file';for(const n of graph.nodes)n.match=true;
labels.length=0;frame(10500);
assert.ok(labels.length>1&&labels.length<=24);
assert.equal(labels[0].text,last.n.drawLabel);
for(const [i,b] of labels.entries()){
 assert.ok(b.x>=8&&b.end<=c.width-8&&b.y>=12&&b.y<=c.height-12);
 assert.ok(!labels.slice(0,i).some(a=>Math.abs(a.y-b.y)<19&&a.end+8>b.x&&b.end+8>a.x),'label boxes do not intersect');
}
const widths=measured;frame(10532);assert.equal(measured,widths,'reuse measured label widths');
labels.length=0;c.backdropMode=true;frame(10564);assert.equal(labels.length,0,'no backdrop annotations');c.backdropMode=false;
const previousPaint=last.paint;c.mapPalette={...c.mapPalette,light:true};frame(10600);assert.notStrictEqual(last.paint,previousPaint);
c.mapPalette={...c.mapPalette,highContrast:true};for(const n of graph.nodes)c.applyStellarColor(n);frame(10634);assert.equal(last.paint.color,c.mapPalette.star);
const realCosmos=c.AideStarCosmos;let builds=0;
c.AideStarCosmos=c.window.AideStarCosmos={build(...args){builds++;return realCosmos.build(...args);}};
graph.nodes.at(-1).region='elsewhere';c.layout();const firstScene=c.cosmicScene;
assert.equal(c.cosmicStars.length,graph.nodes.length-1);assert.equal(c.cosmicStarEdges.length,graph.edges.length-1);
c.refreshView();c.ensureCosmicView();assert.equal(builds,1);assert.strictEqual(c.cosmicScene,firstScene);
// A large, stable scene is composited from distinct core and bloom surfaces.
// Count real projected cores on the surface, not just main-canvas paint calls.
let allocations=0,baked=0;
c.document={createElement:()=>{allocations++;return {getContext:()=>({save(){},restore(){},setTransform(){},drawImage(){},beginPath(){},arc(){baked++;},fill(){}})};}};
Object.assign(c,{pixelRatio:1.5,searchQuery:'',skyFloat:{x:0,y:0}});
while(graph.nodes.length<=1200){
 const id='star'+graph.nodes.length;
 graph.nodes.push({id,name:id,path:'docs/'+id,kind:'file',region:'context',root:'context',source:'fixture'});
}
c.layout();frame();frame();assert.equal(allocations,0);
frame();assert.equal(allocations,2);assert.equal(baked,1200);
const point=c.cosmicStars[0].p,old=point.x,arcs=metrics.arc;
c.skyFloat.x=.02;frame();assert.ok(Math.abs(point.x-old-.02*c.width)<1e-9);
assert.equal(metrics.arc,arcs,'rigid drift composites cached pixels with live positions');
assert.equal(baked,1200);
c.selected=c.cosmicStars[0].n;frame();assert.ok(metrics.arc>=arcs+1200,'selection invalidates both layers');
frame();frame();assert.equal(allocations,4);
c.zoom=1.05;const priorZoom=metrics.arc;frame();assert.ok(metrics.arc>priorZoom,'zoom invalidates raster');
c.liveAnimationUntil=13000;frame();frame();frame();assert.equal(allocations,4,'never bake during node birth');
c.liveAnimationUntil=0;c.pixelRatio=4;frame();frame();frame();assert.equal(allocations,4,'bounded raster allocation');
c.pixelRatio=1;c.document.createElement=()=>({getContext:()=>null});frame();frame();const beforeFallback=metrics.arc;frame();
assert.ok(metrics.arc>beforeFallback,'missing backing store still draws the graph');
const texture=vm.createContext({mapPalette:{light:true},document:{createElement:()=>({getContext:()=>({createImageData:(w,h)=>({data:new Uint8ClampedArray(4*w*h)}),putImageData(){}})})}});
vm.runInContext(source.slice(sourceIndex(source,'function skyHash('),sourceIndex(source,'const colors=')),texture);
const light=texture.nebulaField();assert.strictEqual(texture.nebulaField(),light);
texture.mapPalette.light=false;assert.notStrictEqual(texture.nebulaField(),light);
extract('function syncMapPalette(','const easing=');
const beforeTheme=c.cosmicScene;
Object.assign(c,{readMapPalette:()=>({...c.mapPalette,highContrast:false,light:false}),glowCache:new Map(),cloudCache:new Map(),makeSky(){},redraw(){}});
c.syncMapPalette();frame();
assert.notStrictEqual(c.cosmicScene,beforeTheme,'theme changes must rebuild lens ownership');
assert.strictEqual(c.cosmicScene,c.cosmicSceneCache.get(c.cosmicKey).scene);
assert.strictEqual(c.cosmicLensAssignmentScene,c.cosmicScene);
assert.ok((source.replace(/\s+/g,'').match(/cosmicSceneCache\.clear\(\);cosmicDustFrameCache=null;/g)||[]).length>=6,'scene clear paths, including lock, drop samples');
console.log('starmap frame work PASS: actual draw; all sources/edges, idle reuse, camera/scene/gas invalidation, optical equivalence, drift, active particles and infrared fade');
