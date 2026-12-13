'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const {sourceIndex}=require('./fixtures/starmap-source.cjs');
const source=fs.readFileSync('internal/server/web/starmap/starmap.js','utf8');
function fixture(responses) {
 const calls=[], jobs=new Map();let id=0;
 const c=vm.createContext({
  backdropInput:{workspace:'w',motion:true},backdropEpoch:1,backdropRead:undefined,backdropRetry:0,
  backdropRefreshMs:30000,backdropWarmModes:new Set(),backdropScanning:new Set(),backdropCursor:'',backdropJobs:[],backdropBusy:false,codeView:false,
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
 assert.deepEqual(f.calls,['/updates?scope=ai&background=1&published=1&workspace=w&code=0&warm=1&refresh=1','/updates?scope=ai&background=1&published=1&workspace=w&code=1&warm=1']);
 assert.equal(f.c.graph.nodes[0].id,'real-code-node');assert.deepEqual([...f.jobs.values()].map(x=>x.delay),[30000]);
 const g=fixture([update('doc',[],{scanning:true}),update('code'),update('doc-ready',[{id:'newly-published'}])]);await g.start();await g.advance(0);await g.advance(1000);
 assert.equal(g.c.graph.nodes[0].id,'newly-published');assert.deepEqual([...g.jobs.values()].map(x=>x.delay),[30000]);
 const settled=fixture([update('doc'),update('code')]);await settled.start();await settled.advance(0);
 assert.deepEqual([...settled.jobs.values()].map(x=>x.delay),[30000],'authoritatively empty views must only use normal idle cadence');
 const progressing=Array.from({length:12},(_,i)=>update('partial'+i,[{id:'partial'+i}],{scanning:true}));
 const long=fixture([...progressing,update('settled',[{id:'final'}])]);await long.start();
 for(let i=0;i<progressing.length;i++)await long.advance(Math.min(3000,1000*2**i));
 assert.equal(long.c.graph.nodes[0].id,'final','nonempty partial view must not truncate after nine retries');
 assert.deepEqual([...long.jobs.values()].map(x=>x.delay),[30000],'completed view uses only the low-rate refresh');
 assert.ok(long.calls.every(url=>new URLSearchParams(url.split('?')[1]).get('code')==='0'));
 assert.equal(long.calls.filter(url=>url.includes('warm=1')).length,1,'progressive reads do not warm or scan again');
 const staleEmpty=fixture([update('revoked',[],{stale:true}),update('code-ready',[{id:'visible-code-node'}])]);
 staleEmpty.c.graph={workspace:'w',nodes:[{id:'old-node'}]};staleEmpty.c.backdropCursor='old';
 await staleEmpty.start();assert.equal(staleEmpty.c.graph.nodes.length,0,'An AI-scoped empty reset must replace the old graph immediately');
 await staleEmpty.advance(0);assert.equal(staleEmpty.c.graph.nodes[0].id,'visible-code-node');
 const unavailable=Object.assign(Error('index building'),{status:503});
 const conflict=Object.assign(Error('policy changed'),{status:409});
 const busy=fixture([unavailable,update('code-ready',[{id:'ready-despite-503'}])]);
 await busy.start();await busy.advance(0);assert.equal(busy.c.graph.nodes[0].id,'ready-despite-503');
 const accepted=fixture([{workspace:'w',scope:'ai',scanning:true},update('code-ready',[{id:'ready-despite-cold-docs'}])]);
 await accepted.start();await accepted.advance(0);assert.equal(accepted.c.graph.nodes[0].id,'ready-despite-cold-docs');
 assert.ok(!accepted.calls[1].includes('warm=1'),'an accepted document job may peek at code without starting a second cold scan');
 const lateDocs=fixture([update('doc'),conflict,update('doc-ready',[{id:'doc-published-while-code-busy'}])]);
 await lateDocs.start();await lateDocs.advance(0);await lateDocs.advance(1000);
 assert.equal(lateDocs.c.graph.nodes[0].id,'doc-published-while-code-busy');
 const bothBusy=fixture([unavailable,unavailable,update('doc-ready',[{id:'both-were-busy'}])]);
 await bothBusy.start();await bothBusy.advance(0);await bothBusy.advance(1000);
 assert.equal(bothBusy.c.graph.nodes[0].id,'both-were-busy');
 const changed=fixture([update('original',[{id:'first'}]),update('generated',[{id:'later-file'}])]);
 await changed.start();await changed.advance(30000);
 assert.equal(changed.c.graph.nodes[0].id,'later-file');assert.ok(changed.calls[1].includes('refresh=1')&&changed.calls[1].includes('cursor=original'));
 const h=fixture([update('foreign',[{id:'not-this-workspace'}],{workspace:'other'})]);await h.start();
 assert.equal(h.c.graph.nodes.length,0);assert.equal(h.jobs.size,0);
 const j=fixture([update('manual',[{id:'not-ai-visible'}],{scope:'manual'})]);await j.start();
 assert.equal(j.c.graph.nodes.length,0);assert.equal(j.jobs.size,0);
 const k=fixture([Object.assign(Error(),{status:401})]);await k.start();assert.equal(k.jobs.size,0);
 console.log('PASS: AI-only code fallback, delayed index recovery, workspace and scope isolation, auth stop');
})().catch(e=>{console.error(e);process.exitCode=1;});
