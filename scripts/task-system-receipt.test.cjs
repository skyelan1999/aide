'use strict';
const {readFileSync}=require('node:fs');
const vm=require('node:vm');
const assert=require('node:assert/strict');
const test=require('node:test');

class Node {
  children=[];
  dataset={};
  attributes={};
  textContent='';
  setAttribute(key,value){this.attributes[key]=value;}
  append(...children){this.children.push(...children);}
}
const sandbox={window:{addEventListener(){}},document:{createElement:()=>new Node()}};
vm.runInNewContext(readFileSync('internal/server/web/task-outcome.js','utf8'),sandbox);
const {renderReceipt}=sandbox.window.AideTaskOutcome;
const t=(key,...args)=>key.replace(/\{(\d+)\}/g,(_,i)=>args[i]??'');
const options={t,openDetails:new Set(),openOutcome(){}};
const texts=(node)=>[node.textContent,...node.children.flatMap(texts)].filter(Boolean).join(';');

test('ordinary model claims produce no system receipt',()=>{
  assert.equal(renderReceipt({id:'r',status:'completed',steps:[{name:'chat',content:'已写入、测试通过并交付'}]},options),null);
});

test('pending, per-file application, history, and report state stay separate',()=>{
  const run={id:'r',status:'awaiting_approval',files:[{applied:true,historyPending:true},{}],
    commands:['not run'],delivery:{state:'pending_approval'}};
  assert.match(texts(renderReceipt(run,options)),/待审批或应用.*已记录写入 1\/2 个文件.*历史快照待补录.*无验证报告.*等待审批应用/);
  const dismissed=texts(renderReceipt({...run,status:'cancelled',approvalState:'declined',delivery:{state:'missing'}},options));
  assert.match(dismissed,/已忽略此提案.*已记录写入 1\/2 个文件/);
  assert.doesNotMatch(dismissed,/待审批或应用|等待审批应用/);
  const silent=texts(renderReceipt(run,{...options,backgroundApproval:true}));
  assert.doesNotMatch(silent,/待审批或应用|等待审批应用/);
  assert.match(silent,/已记录写入 1\/2 个文件/);
  run.status='completed';
  run.applied=true;
  run.toolUses=[{tool:'record_verification',result:'ignored'}];
  assert.match(texts(renderReceipt(run,options)),/逐文件回执不完整.*有 1 条验证报告调用，不代表通过/);
});

test('command result is distinct from test verdict; delivery requires artifact record',()=>{
  const run={id:'r',status:'completed',delivery:{state:'delivered',artifacts:[]},
    toolUses:[{tool:'run_shell',result:'Test prose could claim pass'},{tool:'run_shell'}]};
  assert.match(texts(renderReceipt(run,options)),/有 1 条命令工具返回，未判定测试结果.*未记录可核对的制品/);
  run.delivery.artifacts=['fixture.pdf'];
  assert.match(texts(renderReceipt(run,options)),/系统已核验交付制品/);
});

test('historical read-back failures stay separate and evidence navigation stays scoped by the caller',()=>{
  const run={id:'r',status:'completed',steps:[{name:'file_application_receipt',status:'failed',content:'not a current read-back'}]};
  let clicked=0;
  const root=renderReceipt(run,{...options,openDetails:new Set(['r:system-file-receipt:0']),openOutcome:()=>clicked++});
  assert.equal(root.attributes['aria-label'],'任务系统回执');
  assert.match(texts(root),/系统应用回执（有失败）.*not a current read-back/);
  assert.equal(root.children.at(-1).open,true);
  root.children.find(node=>node.type==='button').onclick();
  assert.equal(clicked,1);
});

test('manual dismissal persists the rendered snapshot once, keeps failed actions available and respects session switches', async()=>{
  const app=readFileSync('internal/server/web/app.js','utf8');
  const start=app.indexOf("if (run.status === 'awaiting_approval' && !run.fileAudit) {");
  const end=app.indexOf('else if (run.applied)',start);
  assert(start>0 && end>start);
  const run={id:'r',status:'awaiting_approval',approvalState:'manual'};
  const session={id:'s',runs:[run],runRevisions:[{id:'r',ignoreSnapshot:'snapshot'}]};
  const state={session}, proposal=new Node(), requests=[], refreshed=[], errors=[];
  proposal.isConnected=true;
  let release;
  const view={run,proposal,runIndex:0,state,receiptSessionId:'s',ignoreSnapshot:'snapshot',backgroundApproval:false,
    t,el:(tag,cls,label)=>Object.assign(new Node(),{textContent:label}),approvalValidityPicker:()=>({node:new Node()}),
    sessionApprovalDenies:()=>false,isBackgroundApproval:()=>false,selectSession:id=>refreshed.push(id),toast:err=>errors.push(err),
    api:(path,options)=>{requests.push([path,options.method,JSON.parse(options.body)]);return new Promise(resolve=>{release=resolve;});}};
  vm.runInNewContext(app.slice(start,end),view);
  const ignore=proposal.children.find(button=>button.textContent==='忽略此提案');
  const apply=proposal.children.find(button=>button.textContent==='仅本次应用');
  session.runRevisions[0].ignoreSnapshot='stale';
  await ignore.onclick();
  assert.equal(requests.length,0);
  session.runRevisions[0].ignoreSnapshot='snapshot';
  const first=ignore.onclick();
  await ignore.onclick();
  await apply.onclick();
  assert.deepEqual(requests,[['/sessions/s/runs/r/ignore','POST',{snapshot:'snapshot'}]]);
  state.session={id:'switched'};
  release();
  await first;
  assert.deepEqual(refreshed,[]);
  state.session=session;
  view.api=async()=>{throw new Error('save error');};
  await ignore.onclick();
  assert.equal(ignore.disabled,false);
  assert.deepEqual(errors,['save error']);
  assert.equal(run.status,'awaiting_approval');
  view.api=async()=>({ignored:true});
  await ignore.onclick();
  assert.deepEqual(refreshed,['s']);
});
