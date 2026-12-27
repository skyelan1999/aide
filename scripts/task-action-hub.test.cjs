'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const src=require('./fixtures/app-source.cjs').readAppSource();
const conversationCSS=fs.readFileSync(require('node:path').join(__dirname,'../internal/server/web/conversation.css'),'utf8');
assert.doesNotMatch(conversationCSS,/assisted-approval-live/);
function fn(name){const a=src.indexOf('function '+name+'(');return src.slice(a,src.indexOf('\n}',a)+2)}
class Node {
 constructor(tag='div',cls='',text=''){this.tag=tag;this.className=cls;this.textContent=text;this.children=[];this.dataset={};this.hidden=false;this.disabled=false;}
 append(...nodes){this.children.push(...nodes)} replaceChildren(...nodes){this.children=nodes} get childElementCount(){return this.children.length}
 setAttribute(){} remove(){this.removed=true} querySelectorAll(selector){return this.children.flatMap(n=>[...(['button','input','select'].includes(n.tag)?[n]:[]),...n.querySelectorAll(selector)])}
 querySelector(){return this.querySelectorAll('')[0]} scrollIntoView(){} focus(){}
}
const nodes=new Map(),$=id=>{if(!nodes.has(id))nodes.set(id,new Node());return nodes.get(id)};
const run={id:'r',prompt:'生成汽车模型',status:'awaiting_clarification',pendingQuestion:{type:'confirm',approvalKind:'shell',command:'printf safe\n'.repeat(200),approvalPurpose:{goal:'校验车身模型的关键尺寸',reason:'确认图纸要求的轴距已经实现'},questionId:'q1',approvalRound:'round1'}};
const state={session:{id:'s',runs:[run]},runPhase:{}};let calls=[];
const ctx={state,$,el:(...a)=>new Node(...a),t:(s,...a)=>s.replace(/\{(\d+)\}/g,(_,i)=>a[i]),document:{querySelectorAll:()=>[]},clarificationSubmissions:new Set(),toast(){},refreshSessionSoon(){},schedulePoll(){},refreshConfig:async()=>{},api:async(path,args)=>calls.push({path,body:JSON.parse(args.body)})};vm.createContext(ctx);vm.runInContext(['composerControlRun','isBackgroundApproval','currentSessionApprovalMode','postApplyFullAutoException','sessionApprovalDenies','shellApprovalExecutionIntentForUI','renderApprovalPurpose','renderApprovalIntent','approvalValidityPicker','renderClarification','syncTaskActionHub'].map(fn).join('\n'),ctx);
const all=(n,tag)=>n.children.flatMap(c=>[...(c.tag===tag?[c]:[]),...all(c,tag)]);
(async()=>{
 const worker = {...run, autoReview:true, approvalState:'reviewing', pendingQuestion:{...run.pendingQuestion, approvalKind:'environment-shell', executionIntent:{workingDirectory:'/tmp/worker/work'}}};
 const slot=$('run-action-content');
 for(const kind of ['shell','environment-shell','browser-action','browser-site','computer-action','computer-app','trial_mcp']){
  for(const approvalState of ['reviewing','approved','applying','recommended','declined']){
   const question={...worker.pendingQuestion,approvalKind:kind};
   const auto={...worker,approvalState,autoReview:approvalState==='reviewing',pendingQuestion:kind==='shell'?JSON.stringify(question):question};
   const timeline=new Node(),direct=new Node();
   ctx.renderClarification(auto,timeline);
   ctx.renderClarification(auto,direct,true);
   ctx.syncTaskActionHub(auto);
   assert.equal(timeline.childElementCount,0,'no false pending-task link');
   assert.equal(direct.childElementCount,0,'no live review overlay');
   assert.equal(slot.childElementCount,0);assert.equal(slot.hidden,true);
  }
 }
 for(const approvalState of ['manual','aborted','']){
   const fallback={...worker,approvalState};
   ctx.syncTaskActionHub(fallback);
   assert(!slot.hidden && all(slot,'button').length,'human fallback stays accessible even with assisted mode enabled');
 }
 ctx.syncTaskActionHub({...worker,pendingQuestion:{type:'confirm',question:'Continue?'}});
 assert(!slot.hidden && all(slot,'button').length,'a plain clarification is not an approval');
 const manual = new Node();
 ctx.renderClarification({...worker, autoReview:false, approvalState:'manual'}, manual, true);
 assert(all(manual,'button').some(n=>n.textContent==='确认，继续'));
 assert(!all(manual,'button').some(n=>n.textContent==='记住并允许'));
 // During first paint the selected session is loaded but its controls are
 // still disabled. The timeline must not cache a second set of approvals.
 state.pendingSessionId='s';
 assert.equal(ctx.composerControlRun(),null);
 const history=new Node();ctx.renderClarification(run,history);
 assert.equal(history.children[0].className,'quiet task-action-link');
 state.pendingSessionId='';
 assert.equal(all(history,'button').length,1);assert.equal(all(history,'pre').length,0,'history is a locator, not duplicate actions');
 ctx.syncTaskActionHub(run);
 const staleDuringReview=all(slot,'button').find(b=>b.textContent==='仅本次允许');
 run.approvalState='reviewing';
 ctx.syncTaskActionHub(run);assert(slot.hidden);assert.equal(slot.childElementCount,0);
 await staleDuringReview.onclick();assert.equal(calls.length,0,'cannot post a stale manual action while reviewing the same question');
 run.approvalState='manual';
 ctx.syncTaskActionHub(run);const card=slot.children[0],command=all(card,'details').find(n=>all(n,'pre').length);assert.equal(card.className,'clarify-card shell-approval-card');assert.equal(all(card,'pre')[0].textContent,run.pendingQuestion.command);assert(!command.open,'full command is available on demand');
 assert(all(card,'p').some(n=>n.textContent==='目的：校验车身模型的关键尺寸'));
 assert(all(card,'p').some(n=>n.textContent==='原因：确认图纸要求的轴距已经实现'));
 assert(!all(card,'details').find(n=>n.className==='approval-intent-details').open,'long risk explanation stays collapsed');
 command.open=true;ctx.syncTaskActionHub(run);assert.equal(slot.children[0],card,'polling retains command disclosure and input state');assert(command.open);
 const allow=all(card,'button').find(b=>b.textContent==='仅本次允许');await allow.onclick();assert.equal(calls.length,1);assert.equal(calls[0].body.questionId,'q1');assert.equal(calls[0].body.round,'round1');assert.equal(calls[0].body.remember,false);await allow.onclick();assert.equal(calls.length,1,'double click cannot duplicate a decision');
 run.pendingQuestion={...run.pendingQuestion,questionId:'q2'};ctx.syncTaskActionHub(run);const stale=all(slot,'button').find(b=>b.textContent==='仅本次允许');run.pendingQuestion={...run.pendingQuestion,questionId:'q3'};await stale.onclick();assert.equal(calls.length,1,'in-place question updates invalidate old actions');
 ctx.syncTaskActionHub(run);const switched=all(slot,'button').find(b=>b.textContent==='仅本次允许');state.session={id:'other',runs:[]};await switched.onclick();assert.equal(calls.length,1,'cross-session stale buttons never post');ctx.syncTaskActionHub(null);assert(slot.hidden);assert.equal(slot.children.length,0);
 state.session={id:'s',runs:[run]};run.status='running';run.parallelism=10;state.runPhase.r={tools:[{tool:'read_file',status:'running'}]};ctx.syncTaskActionHub(run);assert.match($('run-control-activity').textContent,/read_file.*10/);assert(slot.hidden);
 run.status='awaiting_clarification';
 for(const [label,answer] of [['仅本次允许','确认'],['记住并允许','记住并允许'],['拒绝执行','拒绝']]){
   run.pendingQuestion={type:'confirm',approvalKind:'computer-app',question:'允许 TextEdit？',app:'TextEdit',appRule:'bundle:com.apple.TextEdit',questionId:'app-'+answer,approvalRound:'3'};
   const box=new Node();ctx.renderClarification(run,box,true);
   const buttons=all(box,'button');assert.deepEqual(buttons.map(b=>b.textContent),['仅本次允许','记住并允许','拒绝执行']);
   await buttons.find(b=>b.textContent===label).onclick();
   assert.equal(calls.at(-1).body.answer,answer);assert.equal(calls.at(-1).body.remember,false);
 }
 for(const [label,answer] of [['仅本次允许','确认'],['记住并允许','记住并允许'],['拒绝执行','拒绝']]){
   const url='https://github.com/skyelan1999/aide?tab=readme';
   run.pendingQuestion={type:'confirm',approvalKind:'browser-site',question:'允许读取？',host:'github.com',url,questionId:'site-'+answer,approvalRound:'4'};
   const box=new Node();ctx.renderClarification(run,box,true);
   assert.equal(all(box,'pre')[0].textContent,url,'approval card displays the exact requested URL');
   assert(!all(box,'p').some(n=>n.textContent==='模型未提供这一步的目的说明'),'approval cards omit missing-purpose fallback text');
   const buttons=all(box,'button');assert.deepEqual(buttons.map(b=>b.textContent),['仅本次允许','记住并允许','拒绝执行']);
   await buttons.find(b=>b.textContent===label).onclick();
   assert.equal(calls.at(-1).body.answer,answer);assert.equal(calls.at(-1).body.questionId,'site-'+answer);
 }
 const neverPost=calls.length;
 run.pendingQuestion={type:'confirm',approvalKind:'computer-app',question:'允许 TextEdit？',app:'TextEdit',appRule:'bundle:com.apple.TextEdit',questionId:'new-scope',approvalRound:'5'};
 state.session.approvalMode='';
 ctx.syncTaskActionHub(run);
 const cachedAllow=all(slot,'button').find(b=>b.textContent==='仅本次允许');
 assert(cachedAllow,'normal policy still exposes its manual control');
 for(const mode of ['assisted_reject','reject_all']){
   state.session.approvalMode=mode;
   await cachedAllow.onclick();
   assert.equal(calls.length,neverPost,'old manual controls cannot submit after entering a reject mode');
   ctx.syncTaskActionHub(run);
   assert.deepEqual(all(slot,'button'),[],'only changing the policy invalidates cached manual controls');
   assert(slot.hidden && !slot.childElementCount,'policy rejections leave the overlay empty');
 }
 run.pendingQuestion={type:'input',question:'Which file?',questionId:'clarify',approvalRound:'6'};
 ctx.syncTaskActionHub(run);
 assert(all(slot,'input').length===1 && all(slot,'button').some(b=>b.textContent==='发送'),'ordinary clarification still has an answer action');
 console.log('Task action hub PASS: unique decision UI, exact command, stable disclosure, scoped approval, dedupe, session switch and live activity');
})().catch(e=>{console.error(e);process.exitCode=1});
