const createUiContext=require('./fixtures/ui-i18n-context.cjs');
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {sourceIndex,sourceIncludes,sourceMatch}=require('./fixtures/starmap-source.cjs');
const source=fs.readFileSync('internal/server/web/starmap/starmap.js','utf8');
const block=source.slice(sourceIndex(source,'let pathAbort='),sourceIndex(source,'// Store navigation metadata'));
const elements=new Map();
const el=id=>{if(!elements.has(id))elements.set(id,{value:'',checked:false,children:[],disabled:false,textContent:'',append(...children){this.children.push(...children)},replaceChildren(){this.children=[]},addEventListener(){}});return elements.get(id)};
const node={id:'a',name:'入口',path:'main.go',root:'workspace',line:2,endLine:3,contentHash:'hash',origin:'origin'};
const target={id:'b',name:'报告来源',path:'report.md',root:'workspace',origin:'origin'};
let answer,resolve;
const c=createUiContext(vm, {$:el,document:{createElement:()=>({dataset:{},children:[],append(...nodes){this.children.push(...nodes)}})},locked:false,loading:false,liveCursor:'r',graph:{workspace:'w'},codeView:true,selected:node,nodeByID:new Map([['a',node]]),redraw(){},select(){},api:async()=>answer,AbortController,setTimeout,clearTimeout,console});
vm.runInContext(block,c);
const layerContext={window:{}};vm.runInNewContext(fs.readFileSync('internal/server/web/starmap/starmap-structure.js','utf8'),layerContext);
const chainKinds=['dom_event','event_callback','http_request','http_route','route_handler','call_candidate'];
const chainNodes=Array.from({length:7},(_,i)=>({id:'b'+i}));
const chainEdges=chainKinds.map((kind,i)=>({kind,from:'b'+i,to:'b'+(i+1)}));
const layer=layerContext.window.AideStarStructure.build(chainNodes,chainEdges).describe('b0','calls');
assert.equal(layer.levels.get('b6'),6,'call/request view dropped part of the HTTP evidence chain');
(async()=>{
 el('path-set-from').onclick();assert.equal(el('path-from').value,'a');assert.equal(el('path-explorer').open,true);
 el('path-to').value='a';answer={workspace:'w',revision:'r',found:true,nodes:[node],steps:[]};await vm.runInContext('queryEvidencePath()',c);assert.match(el('path-status').textContent,/0 步/);assert.equal(el('path-steps').children.length,1);assert.equal(el('path-run').disabled,false);
 c.nodeByID.set('b',target);vm.runInContext(`renderEvidencePath(${JSON.stringify({workspace:'w',revision:'r',found:true,nodes:[node,target],steps:[{edge:{from:'a',to:'b',kind:'mention',line:2,column:4,evidence:'显式引用：report.md'},reversed:false}]})})`,c);
 const sourceLink=el('path-steps').children[0].children.find(child=>child.textContent==='查看关系源位置 ↗');assert.ok(sourceLink,'mention edges should expose a source-position link');
 const sourceSpec=JSON.parse(decodeURIComponent(sourceLink.href.split('=')[1]));assert.equal(sourceSpec.path,'main.go');assert.equal(sourceSpec.line,2);assert.equal(sourceSpec.endLine,2);assert.equal(sourceSpec.codeHash,'hash');
 for(const [kind,confidence,label]of [['dom_event','dom_selector_candidate','DOM选择器候选'],['event_callback','source_binding','词法绑定'],['http_request','source_template','静态URL模板'],['http_route','http_route_candidate','方法与路径候选'],['route_handler','name_candidate','静态名称候选']]){
  vm.runInContext(`renderEvidencePath(${JSON.stringify({found:true,nodes:[node,target],steps:[{edge:{from:'a',to:'b',kind,confidence,line:2,column:4,evidence:'source evidence'}}]})})`,c);
  const row=el('path-steps').children[0];assert.ok(row.children.some(child=>child.textContent?.includes(label)),kind+' confidence missing');
  const href=row.children.find(child=>child.textContent==='查看关系源位置 ↗').href;assert.equal(JSON.parse(decodeURIComponent(href.split('=')[1])).codeHash,'hash');
 }

 const observed={...node,contentHash:undefined,indexedTextHash:'c'.repeat(64),indexedTextBytes:8192};
 c.nodeByID.set('a',{...node,contentHash:'new-current-file'});
 vm.runInContext(`renderEvidencePath(${JSON.stringify({found:true,nodes:[observed,target],steps:[{edge:{from:'a',to:'b',kind:'mention',line:2,column:4}}]})})`,c);
 const boundLink=el('path-steps').children[0].children.find(child=>child.dataset?.filePreview!==undefined&&child.href?.includes('indexedTextHash'));
 assert.ok(boundLink,'source-position link must use the path snapshot rather than a newer graph node');
 const boundSpec=JSON.parse(decodeURIComponent(boundLink.href.split('=')[1]));assert.equal(boundSpec.indexedTextHash,'c'.repeat(64));assert.equal(boundSpec.indexedTextBytes,8192);assert.equal(boundSpec.codeHash,undefined);assert.equal(boundSpec.line,2);
 c.nodeByID.set('a',node);
 vm.runInContext(`renderEvidencePath(${JSON.stringify(answer)})`,c);
 c.api=async()=>answer;const reconcile=source.slice(sourceIndex(source,' if(initial||update.workspace!==graph.workspace)'),sourceIndex(source,' const differentWorkspace=!!graph.workspace'));
 c.initial=false;c.liveWireNodes=new Map([['a',JSON.stringify(node)]]);c.edgeKey=e=>JSON.stringify([e.from,e.to,e.kind,e.line||0,e.column||0,e.evidence||'',e.confidence||'']);
 c.update={workspace:'w',revision:'r2',nodes:[node],edges:[],reset:true};vm.runInContext(reconcile,c);assert.equal(el('path-steps').children.length,1,'unchanged coverage must preserve route');
 c.update={workspace:'w',revision:'r3',nodes:[],edges:[],reset:true};vm.runInContext(reconcile,c);assert.equal(el('path-steps').children.length,0,'reset omission must invalidate route');
 answer.revision='r';await vm.runInContext('queryEvidencePath()',c);
 c.api=()=>new Promise(r=>resolve=r);const pending=vm.runInContext('queryEvidencePath()',c);vm.runInContext("clearEvidencePath('锁定',true)",c);resolve(answer);await pending;assert.equal(el('path-status').textContent,'锁定');assert.equal(el('path-steps').children.length,0);assert.equal(el('path-from').value,'');
 c.api=async()=>({...answer,revision:'wrong'});await vm.runInContext('queryEvidencePath()',c);assert.match(el('path-status').textContent,/版本不一致/);
 c.api=async()=>({...answer,found:false,nodes:[],steps:[],truncated:true,limited:true});await vm.runInContext('queryEvidencePath()',c);assert.match(el('path-status').textContent,/索引不完整/);assert.match(el('path-status').textContent,/未能遍历完整索引/);
 console.log('PASS: selection, rendering, cancellation, stale response, bounded no-path');
})().catch(e=>{console.error(e);process.exitCode=1});
