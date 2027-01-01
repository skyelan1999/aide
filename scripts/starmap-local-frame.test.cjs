const createUiContext=require('./fixtures/ui-i18n-context.cjs');
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {sourceIndex,sourceIncludes,sourceMatch}=require('./fixtures/starmap-source.cjs');
const candidate=fs.readFileSync('internal/server/web/starmap/starmap.js','utf8');
function harness(source){
 const c=createUiContext(vm, {window:{},cosmicSceneCache:new Map(),liveStableScenes:new Map(),nodeByID:new Map(),renderEdges:[],graph:{nodes:[],edges:[]},seeded:()=>.5,cosmicTexture:()=>null,cloudTexture:()=>null,mapPalette:{nebula:'#000'},tau:Math.PI*2});
 vm.runInContext(fs.readFileSync('internal/server/web/starmap/starmap-cosmos.js','utf8'),c);
 vm.runInContext(source.slice(sourceIndex(source,'function cosmicData('),sourceIndex(source,'function cosmicPath(')),c);
 return {c,update(nodes,keep=false){
   if(keep)c.liveStableScenes=new Map(c.cosmicSceneCache);
   c.cosmicSceneCache.clear();c.graph.nodes=nodes;c.nodeByID=new Map(nodes.map(n=>[n.id,n]));c.cosmos=c.window.AideStarCosmos.build(nodes,[]);
   return c.cosmicData(c.cosmos.root.key);
 }};
}
const nodes=Array.from({length:30},(_,i)=>({id:'F'+i,name:'file'+i+'.go',path:'pkg/file'+i+'.go',kind:'file',root:'source',source:'fixture',region:'source:fixture',x:.95+(i-15)*.004,y:.4+(i-15)*.003}));
const visible=data=>data.stars.filter(star=>{const x=.57+star.x/star.z,y=.5+star.y/star.z;return x>=.28&&x<=1&&y>=0&&y<=1}).length;
const after=harness(candidate).update(nodes);
assert.equal(visible(after),nodes.length,'framed reference stars must be inside the usable viewport');
const h=harness(candidate);let scene=h.update([]);assert.equal(scene.frame.count,0);
scene=h.update(nodes.slice(0,1),true);assert.equal(scene.stars.length,1);assert.equal(scene.stars[0].x,0);
const first=scene.stars[0],frame=scene.frame;scene=h.update(nodes,true);
assert.strictEqual(scene.frame,frame,'incremental discovery must retain its initial nonempty frame');
assert.equal(scene.stars.find(s=>s.n.id===first.n.id).x,first.x,'existing node position must not jump');
assert.equal(visible(scene),nodes.length,'an empty/one-node first batch must not strand later nodes offscreen');
const positions=new Map(scene.stars.map(s=>[s.n.id,{x:s.x,y:s.y}]));scene=h.update(nodes.slice(0,15),true);
for(const star of scene.stars)assert.deepEqual({x:star.x,y:star.y},positions.get(star.n.id));
const single=harness(candidate).update(nodes.slice(0,1));assert.equal(single.stars[0].x,0);assert.equal(single.stars[0].y,0);
// Exercise the actual reconciliation function: a pending live batch must not
// reuse another source's root-scene frame when the user switches the filter.
const recon=harness(candidate),workspaceNodes=nodes.map(n=>({...n,id:'W'+n.id,x:n.x-1,region:'workspace',root:'workspace',source:''}));
const prior=recon.update(workspaceNodes);
Object.assign(recon.c,{cosmicEnabled:true,locked:false,AideStarCosmos:recon.c.window.AideStarCosmos,graphGeneration:2,layoutGeneration:2,region:'source:fixture',codeView:false,edgeMode:'all',focusCode:false,selected:null,callDepth:'all',cosmicScopeKey:'1|workspace|false|all|false||',liveReconcile:true,cosmicScene:prior.scene,graphFade:null,renderNodes:nodes,cosmicFocusID:'',cosmicHover:'',cosmicSelected:'',syncCosmicNav(){}});
recon.c.graph.nodes=nodes;recon.c.nodeByID=new Map(nodes.map(n=>[n.id,n]));
vm.runInContext(candidate.slice(candidate.indexOf('function cosmicPath('),candidate.indexOf('function cosmicPreferred(')),recon.c);
recon.c.enterCosmic=key=>{recon.c.lastData=recon.c.cosmicData(key)};
vm.runInContext(candidate.slice(candidate.indexOf('function ensureCosmicView('),candidate.indexOf('function cosmicLocate(')),recon.c);
vm.runInContext('ensureCosmicView()',recon.c);
assert.ok(recon.c.lastData,'a source filter change must enter a fresh local scene');assert.equal(visible(recon.c.lastData),nodes.length);
console.log('PASS reference viewport frame, empty/one/many batches, retained positions and source filter reconciliation');

// The startup preview can be the only visible region for several batches.
// It must neither inherit a full map's origin nor anchor the next full map.
{
 const sky=harness(candidate),c=sky.c;
 const sessions=Array.from({length:200},(_,i)=>({id:'S'+(500+i),kind:'session',region:'sessions',name:'Session '+i,x:-.9+(i%10)*.01,y:.15}));
 const files=Array.from({length:1200},(_,i)=>({...nodes[i%nodes.length],id:'F'+i,x:.65+(i%10)*.01}));
 const preview=sky.update(sessions);
 assert.equal(visible(preview),sessions.length);
 const full=sky.update([...sessions,...files],true);
 assert.notStrictEqual(full.frame,preview.frame);
 assert.equal(visible({...full,stars:full.stars.filter(s=>s.n.kind==='file')}),files.length);
 const star=full.starByID.get('S500');
 Object.assign(c,{cosmicKey:c.cosmos.root.key,cosmicEnabled:true,yaw:2,pitch:-.9,zoom:1.3,cosmicFlight:{},interruptCamera(){c.stopped=true},redraw(){},moveCamera(to){Object.assign(c,to)},enterCosmic(){assert.fail('same scene should aim at the star directly')}});
 vm.runInContext(candidate.slice(sourceIndex(candidate,'function cosmicLocate('),sourceIndex(candidate,'function cosmicPick(')),c);
 c.cosmicLocate(star.n);
 assert.ok(c.stopped);assert.equal(c.cosmicFlight,null);
 assert.equal(c.cosmicAimX+star.x+c.yaw*.22,0);assert.equal(c.cosmicAimY+star.y+(c.pitch-.1)*.18,0);assert.equal(c.zoom,1.3);
 c.returnToSkyOverview();
 assert.equal(c.cosmicFocusID,'');assert.equal(c.cosmicAimX,0);assert.equal(c.cosmicAimY,0);assert.equal(c.zoom,1);
 assert.equal(visible(sky.update(sessions,true)),sessions.length);
}
