const createUiContext=require('./fixtures/ui-i18n-context.cjs');
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {sourceIndex,sourceIncludes,sourceMatch,sourceRegex}=require('./fixtures/starmap-source.cjs');
const source=fs.readFileSync('internal/server/web/starmap/starmap.js','utf8');
const helper=source.slice(sourceIndex(source,'function cosmicEmptyMessage('),sourceIndex(source,'function cosmicData('));
const c=createUiContext(vm, {region:'source:test',sourceByRegion:new Map(),sourceCatalog:[],loading:false,graph:{nodes:[]}});vm.runInContext(helper,c);
for(const [descriptor,pattern] of [[{state:'disabled'},/停用/],[{state:'unavailable',detached:true},/未报告/],[{state:'unavailable',coverage:{pending:8}},/暂不可用/],[{state:'partial',coverage:{pending:8}},/分批扫描/],[{state:'ready',coverage:{refreshProgress:true}},/分批扫描/],[{state:'ready'},/检查目录/]]){
 c.sourceByRegion.set(c.region,descriptor);assert.match(c.cosmicEmptyMessage(),pattern);
}
c.sourceByRegion.clear();c.region='';assert.match(c.cosmicEmptyMessage(),/添加引用/);c.loading=true;assert.match(c.cosmicEmptyMessage(),/分批扫描/);c.loading=false;c.graph.nodes=[{id:'one',region:'workspace'}];assert.match(c.cosmicEmptyMessage(),/调整聚焦/);
const label=source.slice(sourceIndex(source,'if(!backdropMode&&!cosmicScene.members.length){'),sourceIndex(source,'ctx.restore();projection=data?.projection||[];'));assert.ok(label);
for(const width of [320,390,1324]){const calls=[];const ctx={fillText:(...args)=>calls.push(args)};const v=createUiContext(vm, {backdropMode:false,cosmicScene:{members:[]},ctx,skyText:()=>'',cosmicEmptyMessage:()=> '来源暂不可用，请在星际日志查看原因',width,cx:width*.57,cy:300});vm.runInContext(label,v);assert.equal(ctx.textAlign,'center');assert.equal(calls.length,1);const [,x,,max]=calls[0];assert.ok(x-max/2>=16-1e-9&&x+max/2<=width-16+1e-9);}
vm.runInContext(label,createUiContext(vm,{backdropMode:true,cosmicScene:{members:[]},ctx:{fillText(){throw Error('decorative backdrop emitted guidance');}}}));
const branch=source.slice(sourceIndex(source,'if(!changed.length&&!removed.size&&!edgesChanged){'),sourceIndex(source,'const now=performance.now(),motion=motionEnabled()'));assert.ok(branch);
const summary=source.slice(sourceIndex(source,'function updateSummary('),sourceIndex(source,'function progressiveDelay('));
for(const members of [[],['one']]){
 let redraws=0;const messages=[];
 const v=createUiContext(vm, {changed:[],removed:new Set(),edgesChanged:false,graph:{nodes:[],sources:[]},progressiveSummary:()=>'',say:text=>messages.push(typeof text==='function'?text():text),cosmicScene:{members},redraw:()=>redraws++});
 vm.runInContext(summary+'\nfunction applyMetadata(update){'+branch+'}',v);
 v.applyMetadata({provisional:true,stale:true});
 assert.match(messages.at(-1),/首次索引尚未完成/,'provisional view takes precedence over a stale snapshot');
 v.applyMetadata({stale:true});
 assert.match(messages.at(-1),/上次完整星图/);
 v.applyMetadata({stale:false});
 assert.equal(redraws,members.length?0:3);
 assert.equal(messages.at(-1),'已同步','metadata-only completion settles old scanning status');
}
console.log('PASS source empty/failure/scanning states, bounded labels and empty-scene metadata repaint');

const catalog=createUiContext(vm, {window:{}});vm.runInContext(fs.readFileSync('internal/server/web/locales/en.js','utf8'),catalog);
c.graph.nodes=[];c.aideI18n={t:key=>catalog.window.aideEnglish[key]||key};assert.equal(c.cosmicEmptyMessage(),'No nodes found. Add a reference or check the workspace.');

c.aideI18n=null;c.sourceCatalog=[{state:'unavailable'}];assert.match(c.cosmicEmptyMessage(),/来源暂不可用/);
