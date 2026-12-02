'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {sourceIndex}=require('./fixtures/starmap-source.cjs');
const source=fs.readFileSync('internal/server/web/starmap.js','utf8');
function fixture(responses) {
 const calls=[], jobs=new Map();let id=0;
 const c=vm.createContext({
  backdropInput:{workspace:'w',motion:true},backdropEpoch:1,backdropRead:undefined,backdropRetry:0,
  backdropEmptyRefreshMs:15000,backdropCursor:'',backdropJobs:[],backdropBusy:false,codeView:false,
  graph:{nodes:[]},document:{hidden:false},AbortController,
  setTimeout:(fn,delay)=>{jobs.set(++id,{fn,delay});return id;},clearTimeout:i=>jobs.delete(i),
  startBackdropJob:()=>{},progressiveSummary:()=>'',resetBackdropGraph:()=>{c.graph={nodes:[]};},
  api:async (url)=>{calls.push(url);assert.ok(responses.length,'unexpected graph request');const r=responses.shift();if(r instanceof Error)throw r;return r;},
  applyLiveUpdate:(u)=>{c.graph=u;},
 });
 const a=sourceIndex(source,'function loadBackdropGraph('),b=sourceIndex(source,'function resetBackdropGraph(',a);
 vm.runInContext(source.slice(a,b),c);
 const settle=async()=>{await Promise.resolve();await Promise.resolve();};
 return {c,calls,jobs,start:async()=>{c.loadBackdropGraph();await settle();},advance:async delay=>{const entry=[...jobs].find(([,job])=>job.delay===delay);assert.ok(entry,'expected retry delay '+delay);jobs.delete(entry[0]);entry[1].fn();await settle();}};
}
const update=(revision,nodes=[],meta={})=>({workspace:'w',scope:'ai',revision,reset:true,nodes,edges:[],...meta});
(async()=>{
 const f=fixture([update('doc',null,{edges:null}),update('code',[{id:'real-code-node'}])]);await f.start();await f.advance(0);
 assert.deepEqual(f.calls,['/updates?scope=ai&background=1&code=0','/updates?scope=ai&background=1&code=1']);
 assert.equal(f.c.graph.nodes[0].id,'real-code-node');assert.equal(f.jobs.size,0);
 const g=fixture([update('doc'),update('code'),update('doc-ready',[{id:'newly-published'}])]);await g.start();await g.advance(0);await g.advance(15000);
 assert.equal(g.c.graph.nodes[0].id,'newly-published');assert.equal(g.jobs.size,0);
 const staleEmpty=fixture([update('revoked',[],{stale:true}),update('code-ready',[{id:'visible-code-node'}])]);
 staleEmpty.c.graph={workspace:'w',nodes:[{id:'old-node'}]};staleEmpty.c.backdropCursor='old';
 await staleEmpty.start();assert.equal(staleEmpty.c.graph.nodes.length,0,'An AI-scoped empty reset must replace the old graph immediately');
 await staleEmpty.advance(0);assert.equal(staleEmpty.c.graph.nodes[0].id,'visible-code-node');
 const unavailable=Object.assign(Error('index building'),{status:503});
 const conflict=Object.assign(Error('policy changed'),{status:409});
 const busy=fixture([unavailable,update('code-ready',[{id:'ready-despite-503'}])]);
 await busy.start();await busy.advance(0);assert.equal(busy.c.graph.nodes[0].id,'ready-despite-503');
 const lateDocs=fixture([update('doc'),conflict,update('doc-ready',[{id:'doc-published-while-code-busy'}])]);
 await lateDocs.start();await lateDocs.advance(0);await lateDocs.advance(1000);
 assert.equal(lateDocs.c.graph.nodes[0].id,'doc-published-while-code-busy');
 const bothBusy=fixture([unavailable,unavailable,update('doc-ready',[{id:'both-were-busy'}])]);
 await bothBusy.start();await bothBusy.advance(0);await bothBusy.advance(1000);
 assert.equal(bothBusy.c.graph.nodes[0].id,'both-were-busy');
 const h=fixture([update('foreign',[{id:'not-this-workspace'}],{workspace:'other'})]);await h.start();
 assert.equal(h.c.graph.nodes.length,0);assert.equal(h.jobs.size,0);
 const j=fixture([update('manual',[{id:'not-ai-visible'}],{scope:'manual'})]);await j.start();
 assert.equal(j.c.graph.nodes.length,0);assert.equal(j.jobs.size,0);
 const k=fixture([Object.assign(Error(),{status:401})]);await k.start();assert.equal(k.jobs.size,0);
 console.log('PASS: AI-only code fallback, delayed index recovery, workspace and scope isolation, auth stop');
})().catch(e=>{console.error(e);process.exitCode=1;});
