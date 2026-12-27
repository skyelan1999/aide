'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const source=require('./fixtures/app-source.cjs').readAppSource();
function fn(name){const start=source.search(new RegExp('^function '+name+'\\(','m'));assert(start>=0,name);const eol=source.indexOf('\n',start);return source.slice(start,source[eol-1]==='}'?eol:source.indexOf('\n}',start)+2);}
const nodes=new Map();function $(id){if(!nodes.has(id))nodes.set(id,{value:'',hidden:false,dataset:{},attrs:{},querySelector:selector=>selector==='.send-icon-send'?{}:null,classList:{toggle(){}},setAttribute(k,v){this.attrs[k]=v}});return nodes.get(id)}
const run={id:'r',status:'running',canResume:true};const state={session:{id:'s',runs:[run]},attachments:[],busy:true,queueMode:source.match(/queueMode: (true|false)/)[1]==='true'};
const ctx={state,$,stopRequests:new Set(),resumeRequests:new Set(),recoveryScope:()=> 'workspace',t:s=>s,TextEncoder,PROMPT_MAX_BYTES:20000,composerPromptValue:()=>$('prompt').value};vm.createContext(ctx);
vm.runInContext(['isBackgroundApproval','currentSessionApprovalMode','sessionApprovalDenies','currentPauseRun','syncPauseControl','composerControlRun','composerHasDraft','composerByteLength','canAutoAttachComposerPrompt','setSendMode'].map(fn).join('\n'),ctx);
function sync(){ctx.setSendMode(state.busy)}
sync();assert.equal(state.queueMode,true,'fresh page defaults to queued addition');assert.equal($('queue-toggle').attrs['aria-pressed'],'true');assert.equal($('send').dataset.action,'stop');assert($('send').hidden,'empty draft uses the named stop in the task strip');assert(!$('stop-active-run').hidden,'task controls always expose a named stop action');assert(!$('run-controls').hidden);
$('prompt').value='Change direction';sync();assert.equal($('send').dataset.action,'send');assert(!$('send').hidden,'draft reveals Send while named stop remains available');assert.equal($('send').attrs['aria-label'],'排队发送');state.queueMode=false;sync();assert.equal($('send').attrs['aria-label'],'发送插话');assert(!$('stop-active-run').hidden,'a draft must not remove stop capability');
state.queueMode=true;sync();assert.equal($('send').attrs['aria-label'],'排队发送');assert.equal($('queue-toggle').textContent,'排队');
state.previewOverLimit=true;sync();assert(!$('send').disabled,'over-budget text remains sendable for automatic attachment');assert(!$('stop-active-run').disabled,'over-budget input cannot disable stopping');
$('prompt').value='';sync();assert(!$('send').disabled,'over-budget input cannot disable the primary stop');
state.session={id:'empty',runs:[]};state.attachments=[{path:'large.md'}];sync();assert($('send').disabled,'attachment-only overflow has no text to convert');state.attachments=[];state.session={id:'s',runs:[run]};
state.previewOverLimit=false;run.status='awaiting_clarification';sync();assert.equal($('send').dataset.action,'stop');assert($('pause-current-run').hidden);assert.equal($('run-control-status').textContent,'等待你的回答或审批');
run.approvalState='reviewing';run.pendingQuestion={approvalKind:'shell'};$('prompt').value='Preserve this draft';sync();
assert.equal($('run-control-status').textContent,'运行中');
assert.equal($('send').attrs['aria-label'],'排队发送');assert(!$('queue-toggle').disabled);
assert(!$('stop-active-run').hidden);assert.equal($('prompt').value,'Preserve this draft');
run.approvalState='manual';sync();assert.equal($('run-control-status').textContent,'等待你的回答或审批');
delete run.approvalState;delete run.pendingQuestion;$('prompt').value='';
run.status='running';run.pauseRequested=true;sync();assert(!$('send').disabled,'stop may supersede a pending pause');assert($('run-control-more').hidden);
run.pauseRequested=false;ctx.stopRequests.add(JSON.stringify(['workspace','s','r']));sync();assert($('send').disabled);assert.match($('run-control-status').textContent,/停止/);ctx.stopRequests.clear();
for(const status of ['paused','interrupted']){
 run.status=status;sync();assert.equal($('send').dataset.action,'resume');assert.equal($('send').attrs['aria-label'],'继续任务');
 assert(!$('send').hidden);assert($('stop-active-run').hidden);assert($('run-control-more').hidden);
 ctx.resumeRequests.add(JSON.stringify(['workspace','s','r']));sync();assert($('send').disabled);ctx.resumeRequests.clear();
}
state.session={id:'b',runs:[]};sync();assert($('run-controls').hidden);assert.equal($('send').dataset.action,'send');
state.session={id:'s',runs:[run]};run.status='running';state.runPhase={r:{done:true}};sync();assert($('send').disabled);assert.equal($('run-control-status').textContent,'正在同步结果…');state.runPhase={};state.pendingSessionId='b';sync();assert($('run-controls').hidden);assert.equal($('send').dataset.action,'send');

const assistant={state,window:{},document:{querySelectorAll:()=>[]},$:(id)=>({classList:{add(){}},setAttribute(){}})};vm.createContext(assistant);vm.runInContext(fn('syncAssistantModeControls'),assistant);state.mode='chat';state.queueMode=true;assistant.syncAssistantModeControls(true);assistant.syncAssistantModeControls(false);assert.equal(state.queueMode,true,'assistant round trip must preserve queued addition');state.queueMode=false;assistant.syncAssistantModeControls(true);assistant.syncAssistantModeControls(false);assert.equal(state.queueMode,false,'assistant round trip must preserve explicit steering');state.queueMode=true;
state.session.kind='assistant';sync();assert($('queue-toggle').disabled,'composer must not re-enable assistant execution controls');delete state.session.kind;

// A terminal SSE event must keep polling persistence without reopening a stream
// that immediately emits done again. A slow/failed GET cannot create a hot loop.
const pollRun={id:'pending-final',status:'running'};let streamOpens=0,timers=0;
const pollContext={state:{session:{id:'p',runs:[pollRun]},runPhase:{'pending-final':{done:true}},stream:null},clearTimeout(){},setTimeout(){timers++;return 1},openStream(){streamOpens++},closeStream(){},Date};
vm.createContext(pollContext);vm.runInContext(fn('schedulePoll'),pollContext);pollContext.schedulePoll();assert.equal(streamOpens,0);assert.equal(timers,1,'terminal reconciliation keeps the polling fallback');
for (const approvalState of ['reviewing','recommended','approved','applying']) {
 const before=timers;pollRun.status='awaiting_approval';pollRun.approvalState=approvalState;
 pollContext.schedulePoll();assert.equal(timers,before+1,'background file review keeps polling until handoff');assert.equal(streamOpens,0);
}
pollRun.approvalState='manual';const previous=timers;pollContext.schedulePoll();assert.equal(previous,timers,'manual file review waits for the user');
pollRun.status='running';delete pollRun.approvalState;
pollContext.state.runPhase['pending-final'].done=false;pollContext.schedulePoll();assert.equal(streamOpens,1,'a live task still reconnects normally');

class ES{constructor(){this.events={}}addEventListener(k,v){this.events[k]=v}emit(k,v){this.events[k]({data:JSON.stringify(v)})}close(){}}
(async()=>{
 let resolveSnapshot;let polls=0;const liveRun={id:'live',status:'running',mode:'chat',steps:[{name:'chat'}]};
 const st={session:{id:'s',runs:[liveRun]},live:{},liveStable:{},liveRound:{},liveTool:{},liveReasoning:{},runPhase:{}};
 const stream={sessionSeq:{value:1},state:st,EventSource:ES,window:{},ensureRunPhase:id=>st.runPhase[id]={tools:[]},closeStream:()=>st.stream=null,avatarRunFeedback(){},touchRunActivity(){},refreshSessionSoon(){},renderRunStatus(){},scheduleLiveRender(){},schedulePoll(){polls++},reconcileAvatarRun(){},renderSession(){},loadSessions:async()=>{},loadFiles:async()=>{},api:async()=>{},scheduleTitleSync(){},maybeAutoNarrate(){},voice:{awaitingReply:false},getSessionWindow:()=>new Promise(r=>resolveSnapshot=r),adoptSessionIfChanged:s=>{st.session=s;return true},action:fn=>()=>stream.pending=fn(),Date,Math,encodeURIComponent};
 vm.createContext(stream);const start=source.indexOf('function openStream('),end=source.indexOf('// 流式渲染节流：',start);vm.runInContext(source.slice(start,end),stream);stream.openStream(liveRun);const es=st.stream;
 es.emit('intent',{callId:'one',tool:'read_file'});es.emit('intent',{callId:'one',tool:'read_file'});assert.equal(st.runPhase.live.tools.length,1,'same intent has one card');
 es.emit('tool',{callId:'unknown',ok:true});assert.equal(st.runPhase.live.tools[0].status,'running','a mismatched result cannot complete another call');
 es.emit('tool',{callId:'one',ok:true});es.emit('intent',{callId:'one',tool:'read_file'});assert.equal(st.runPhase.live.tools[0].status,'done');assert.equal(st.runPhase.live.tools.length,1);
 es.emit('intent',{callId:'one',round:1,tool:'read_file'});assert.equal(st.runPhase.live.tools.length,2,'same provider ID in a later model round is a new invocation');es.emit('tool',{callId:'one',ok:true});assert.equal(st.runPhase.live.tools[1].status,'done','result settles the latest matching invocation');
 es.emit('step',{step:'review',status:'running'});es.emit('intent',{callId:'one',tool:'read_file'});es.emit('intent',{callId:'one',tool:'read_file'});assert.equal(st.runPhase.live.tools.length,3,'same ID in another workflow step is new, while duplicate events remain idempotent');es.emit('tool',{callId:'one',ok:true});assert.equal(st.runPhase.live.tools[2].status,'done');
 es.emit('delta',{round:0,text:'Visible partial output'});es.emit('done',{status:'cancelled'});
 assert.equal(st.live.live,'Visible partial output','done must not blank the answer before the snapshot');assert.equal(st.runPhase.live.done,true);assert(polls>0);
 resolveSnapshot({id:'s',runs:[{...liveRun,status:'cancelled',steps:[{name:'chat',content:'Visible partial output'}]}]});await stream.pending;
 assert.equal(st.live.live,undefined);assert.equal(st.runPhase.live,undefined,'terminal persistence replaces transient state');
 const newerRun={id:'newer-run',status:'running',mode:'chat',steps:[]};st.session={id:'s',runs:[newerRun]};stream.openStream(newerRun);st.stream.emit('done',{status:'completed'});const current={id:'s',runs:[{id:'latest',status:'running'}]};st.session=current;stream.sessionSeq.value++;
 resolveSnapshot({id:'s',runs:[{...newerRun,status:'completed'}]});await stream.pending;assert.equal(st.session,current,'late final snapshot cannot replace a newer selection of the same conversation');
 st.stream={another:true};es.emit('intent',{callId:'late',tool:'write_file'});assert.equal(st.runPhase.live,undefined,'closed stream cannot recreate a card');
 console.log('Session run controls PASS: draft send/stop, queue, waiting, pause escalation, budget, scope, intent dedupe, terminal snapshot handoff');
})().catch(e=>{console.error(e);process.exitCode=1});
