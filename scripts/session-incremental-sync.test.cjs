'use strict';
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {readAppSource,sourceIndex}=require('./fixtures/app-source.cjs');
const source=readAppSource();
function excerpt(start,end,from=0){const a=sourceIndex(source,start,from);const b=sourceIndex(source,end,a);return source.slice(a,b);}

async function pollingProtocol(){
  const requests=[];
  const state={historyLimit:12,token:'token',session:null};
  const oldOne={id:'one',status:'completed',steps:[{content:'old'}]};
  const oldTwo={id:'two',status:'running',steps:[{content:'old'}]};
  const messages=[{role:'assistant',content:'private'}];
  const revisions=[{id:'one',revision:'r1'},{id:'two',revision:'r2'}];
  state.session={id:'session',syncRevision:'sync-1',runRevisions:revisions,messageRevisions:['m1'],runs:[oldOne,oldTwo],messages};
  const context={state,console,URLSearchParams,Promise,
    sessionWindowRequests:new Map(),sessionWindowCacheRevision:0,
    lookupSessionWindowCache(){return null;},storeSessionWindowCache(){},
    api:async url=>{requests.push(url);throw new Error('unexpected request: '+url);},
  };
  vm.createContext(context);
  vm.runInContext(excerpt('function getSessionWindow(','// Polling can update one active run'),context);

  context.api=async url=>{requests.push(url);return {...state.session,syncView:true,runs:null,messages:null};};
  const unchanged=await context.getSessionWindowForPolling('session');
  assert.strictEqual(unchanged,state.session,'unchanged polling must retain the current object');
  assert.deepEqual(requests,['/sessions/session?limit=12&snapshotMode=metadata&view=sync']);

  requests.length=0;
  const newTwo={id:'two',status:'completed',steps:[{content:'new'}]};
  context.api=async url=>{
    requests.push(url);
    if(url.includes('view=sync'))return {...state.session,syncRevision:'sync-2',runRevisions:[revisions[0],{id:'two',revision:'r2-new'}],runs:null,messages:null,syncView:true};
    if(url.includes('runIds=two'))return {...state.session,syncRevision:'sync-2',runRevisions:[revisions[0],{id:'two',revision:'r2-new'}],runs:[newTwo],messages:null,partialRuns:true};
    throw new Error('unexpected full fetch: '+url);
  };
  const changed=await context.getSessionWindowForPolling('session');
  assert.strictEqual(changed.runs[0],oldOne,'unchanged run object must be reused');
  assert.strictEqual(changed.runs[1],newTwo,'changed run must come from the delta');
  assert.strictEqual(changed.messages,messages);
  assert.equal(changed.partialRuns,false);
  assert.deepEqual(requests,[
    '/sessions/session?limit=12&snapshotMode=metadata&view=sync',
    '/sessions/session?limit=12&snapshotMode=metadata&runIds=two',
  ]);
  state.session=changed;

  requests.length=0;
  context.api=async url=>{requests.push(url);return {...changed,syncRevision:'sync-3',runs:null,messages:null,syncView:true};};
  const metadataOnly=await context.getSessionWindowForPolling('session');
  assert.strictEqual(metadataOnly.runs[0],oldOne);
  assert.strictEqual(metadataOnly.runs[1],newTwo);
  assert.equal(requests.length,1,'metadata-only changes must not fetch run bodies');

  requests.length=0;
  state.session={...metadataOnly,runRevisions:[revisions[1],revisions[0]],runs:[newTwo,oldOne]};
  context.api=async url=>{
    requests.push(url);
    if(url.includes('view=sync'))return {...state.session,syncRevision:'sync-4',runRevisions:revisions,runs:null,messages:null,syncView:true};
    return {...state.session,syncRevision:'sync-4',runRevisions:revisions,runs:[oldOne,newTwo]};
  };
  const reordered=await context.getSessionWindowForPolling('session');
  assert.equal(requests.length,2,'run-order changes must use one full fallback');
  assert.equal(requests[1],'/sessions/session?limit=12&snapshotMode=metadata');
  assert.notEqual(reordered.partialRuns,true);
}

function timelineReuse(){
  const context={};vm.createContext(context);
  vm.runInContext(excerpt('function appendSessionTimelineNode(','function paintSessionSelection('),context);
  const host={children:[],inserts:0,
    get firstChild(){return this.children[0]||null;},
    insertBefore(node,cursor){
      this.inserts++;
      const old=this.children.indexOf(node);if(old>=0)this.children.splice(old,1);
      const index=cursor?this.children.indexOf(cursor):this.children.length;
      this.children.splice(index<0?this.children.length:index,0,node);
    },
  };
  const one={id:'one'},two={id:'two'},three={id:'three'};
  host.children=[one,two,three];for(const [index,node] of host.children.entries())node.nextSibling=host.children[index+1]||null;
  let cursor=host.firstChild;
  cursor=context.appendSessionTimelineNode(host,one,cursor);
  cursor=context.appendSessionTimelineNode(host,two,cursor);
  cursor=context.appendSessionTimelineNode(host,three,cursor);
  assert.equal(host.inserts,0,'unchanged timeline order must not detach or reinsert cached nodes');
  assert.strictEqual(cursor,null);

  const run={id:'two'};
  const previous=new Map([['two',{node:two,signature:'same'}]]);
  const appended=[];const target={append:node=>appended.push(node)};
  assert.equal(context.appendCachedSessionRun(run,'same',previous,target),true);
  assert.strictEqual(appended[0],two,'cache hit must reuse the original article element');
  assert.equal(context.appendCachedSessionRun(run,'changed',previous,target),false);

  const renderStart=sourceIndex(source,'function renderSession() {');
  const renderEnd=sourceIndex(source,'function renderQueueBar()',renderStart);
  const render=source.slice(renderStart,renderEnd);
  assert(!render.includes('host.replaceChildren()'),'ordinary session render must not clear the whole timeline');
  assert(/appendSessionTimelineNode\(host,\s*node,\s*timelineCursor\)/.test(render));
  assert(render.includes('nextTimelineNodes.has(node)'),'stale-only removal must remain');
  assert(render.includes('sessionRunRenderRevision(run, runIndex'),'run rendering must consume server revisions');
}

(async()=>{await pollingProtocol();timelineReuse();console.log('PASS: lightweight session polling, run deltas, full fallbacks and stable timeline DOM');})().catch(error=>{console.error(error);process.exitCode=1;});
