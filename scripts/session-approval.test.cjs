'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { readAppSource, sourceFunction } = require('./fixtures/app-source.cjs');

const app = readAppSource();
const ts = fs.readFileSync(path.join(__dirname, '../internal/server/web/app.ts'), 'utf8');
const runtime = fs.readFileSync(path.join(__dirname, '../internal/server/web/app-runtime.ts'), 'utf8');

test('approval state is isolated to the current session', () => {
  const context = {
    state: {approvalPolicy: {enabled: false}, session: {id: 'one', approvalMode: ''}},
    t: value => value,
  };
  vm.createContext(context);
  for (const name of ['currentSessionApprovalMode', 'composerAutoReview', 'composerApprovalLabel']) {
    vm.runInContext(sourceFunction(app, name), context);
  }
  assert.equal(vm.runInContext('composerAutoReview()', context), false);
  vm.runInContext('state.session.approvalMode="assisted_auto"', context);
  assert.equal(vm.runInContext('composerAutoReview()', context), true);
  assert.equal(vm.runInContext('composerApprovalLabel()', context), '辅助通过 · 本会话');
  vm.runInContext('state.session.approvalMode="full_auto"', context);
  assert.equal(vm.runInContext('composerAutoReview()', context), false);
  assert.equal(vm.runInContext('composerApprovalLabel()', context), '全部通过 · 本会话');
  vm.runInContext('state.session.approvalMode="assisted_reject"', context);
  assert.equal(vm.runInContext('composerAutoReview()', context), true, 'audit-only mode still uses the reviewer');
  assert.equal(vm.runInContext('composerApprovalLabel()', context), '自动拒绝 · 本会话');
  vm.runInContext('state.session.approvalMode="reject_all"', context);
  assert.equal(vm.runInContext('composerAutoReview()', context), false, 'reject all does not use a reviewer');
  assert.equal(vm.runInContext('composerApprovalLabel()', context), '拒绝所有 · 本会话');
  vm.runInContext('state.session={id:"two",approvalMode:""}', context);
  assert.equal(vm.runInContext('composerAutoReview()', context), false, 'a different session must use the global policy');
});

test('high-risk menu requires explicit risk confirmation and bound master authorization', () => {
  for (const mode of ['assisted_auto', 'full_auto']) {
    assert.match(ts, new RegExp("strategyMenuOption\\('sessionApproval', '" + mode + "'"));
  }
  assert.match(ts, /我熟知并已确认风险/);
  assert.match(ts, /authBody: \{approvalSessionId: sessionID, approvalMode: mode\}/);
  assert.match(ts, /approvalGrant/);
  assert.match(ts, /riskConfirmation: grant \? '我熟知并已确认风险' : ''/);
  const change = sourceFunction(app, 'setSessionApprovalMode');
  assert.doesNotMatch(change, /api\('\/approval-policy'/, 'session mode must not modify the global policy');
  assert.match(change, /'\/sessions\/' \+ encodeURIComponent\(sessionID\) \+ '\/approval-mode'/);
  assert.match(runtime, /\.\.\.\(authBody \|\| \{\}\)/);
  assert.match(runtime, /done\(authBody \? result : pw\)/);
  assert.match(runtime, /done\(authBody \? result : 'success'\)/);
  assert.match(runtime, /approvalCredentialMissing = !!authBody\?\.approvalMode && !state\.config\?\.hasPassword && !hasCred/);
  assert.match(runtime, /高风险审批需要先设置账户密码或绑定指纹/);
});

test('risk dialog distinguishes file handoff from automatic refusal and full auto', () => {
  const dialog = sourceFunction(app, 'confirmSessionApprovalRisk');
  assert.match(dialog, /文件提案被明确拒绝时不写入.*由你确认/);
  assert.match(dialog, /命令、浏览器和电脑操作未获批准时自动拒绝/);
  assert.match(dialog, /不再经过辅助审核或人工确认/);
  assert.match(dialog, /只对当前会话生效/);
  assert.match(dialog, /密码或指纹授权/);
});

test('only the current manual file decision shows a reason next to the proposal', () => {
  const context = {el: (tag, cls, text) => ({tag, cls, text}), t: text => text};
  vm.createContext(context);
  vm.runInContext(sourceFunction(app, 'renderFileReviewReason'), context);
  const review = {kind: 'files', status: 'manual', reason: '核对 PP 变更范围'};
  const run = {status: 'awaiting_approval', approvalState: 'manual', approvalReviews: [review]};
  const displayed = [];
  const proposal = {append: (...nodes) => displayed.push(...nodes.map(node => node.text))};
  context.renderFileReviewReason(proposal, run);
  context.renderFileReviewReason(proposal, {...run, status: 'completed'});
  context.renderFileReviewReason(proposal, {...run, approvalState: 'reviewing'});
  context.renderFileReviewReason(proposal, {...run, approvalReviews: [review, {...review, kind: 'shell'}]});
  context.renderFileReviewReason(proposal, {...run, approvalReviews: [review, {...review, status: 'approved'}]});
  assert.deepEqual(displayed, ['这一步需要你确认', review.reason]);
  assert.match(ts, /renderFileReviewReason\(proposal, run\)/);
});

test('restrictive session menu explicitly consents to pending refusals', () => {
  for (const [mode,label] of [['assisted_reject','审批自动拒绝'],['reject_all','拒绝所有']]) {
    assert.ok(ts.includes("strategyMenuOption('sessionApproval', '"+mode+"', t('"+label+"')"));
  }
  const setter=sourceFunction(app,'setSessionApprovalMode');
  assert.match(setter,/approval_pending_confirmation/);
  assert.match(setter,/尚未获批的请求/);
  assert.match(setter,/已经获批的操作不会撤回/);
  assert.match(setter,/await change\(false\)/);
  assert.match(setter,/await change\(true\)/);
});

test('verification after apply explains the full-auto exception at both approval entry points', () => {
  const context = {state: {session: {approvalMode: 'full_auto'}}};
  vm.createContext(context);
  for (const name of ['currentSessionApprovalMode', 'postApplyFullAutoException']) {
    vm.runInContext(sourceFunction(app, name), context);
  }
  assert.equal(vm.runInContext('postApplyFullAutoException({fileAppliedFrom:"parent"})', context), true);
  assert.equal(vm.runInContext('postApplyFullAutoException({id:"ordinary"})', context), false);
  vm.runInContext('state.session.approvalMode="assisted_auto"', context);
  assert.equal(vm.runInContext('postApplyFullAutoException({fileAppliedFrom:"parent"})', context), false);
  assert.match(sourceFunction(app, 'confirmSessionApprovalRisk'), /系统核验不继承自动通过/);
  assert.match(sourceFunction(app, 'renderClarification'), /q\.approvalKind && postApplyFullAutoException\(run\)/);
  assert.match(ts, /run.status === 'awaiting_approval' && !backgroundApproval\) \{\s*if \(postApplyFullAutoException\(run\)\)/);
});

function firstApprovalFixture(options = {}) {
  const calls = [], states = [];
  const state = {session: null, token: 'test', pendingSessionId: '', attachments: [{name:'draft.txt'}]};
  const choice = {model:'draft-model', strategy:'manual'};
  const ctx = {
    state, sessionSeq: {value:0}, chatRecoveryEpoch: 0, lockScreen: {locked:false},
    t: s => s, toast: s => calls.push(['note', s]),
    recoveryScope: () => 'workspace-a',
    syncComposerApproval() {}, updateSendEnabled() {states.push(state.approvalModeBusy);},
    sessionModelPreferences(session) {assert.equal(session,null); return choice;},
    scheduleChatRecovery() {calls.push(['draft',state.session.id]);},
    refreshChatDraftChoices() {}, renderSession() {}, loadSessions: async () => [],
    schedulePoll() {}, selectSession: async () => {},
    window: {AideSessionModelSelection: {
      async applyDraft(session, value) {assert.equal(value,choice);calls.push(['model',session.id]);},
    }},
    confirmSessionApprovalRisk: async () => {calls.push(['risk']); return options.confirm !== false;},
    requestMasterAuth: async ({authBody}) => {
      assert.equal(state.approvalModeBusy,true); calls.push(['auth',authBody.approvalSessionId,authBody.approvalMode]);
      if (options.auth) return options.auth(ctx);
      return {approvalGrant:'once'};
    },
    api: async (url, request) => {
      assert.equal(state.approvalModeBusy,true); calls.push([request.method,url]);
      if (url === '/sessions') {
        assert.equal(request.method,'POST');
        if (options.onCreate) options.onCreate(ctx);
        return {id:'new',runs:[],approvalMode:''};
      }
      const body = JSON.parse(request.body);
      assert.equal(url,'/sessions/new/approval-mode');
      if (body.mode === 'assisted_auto') {
        assert.equal(body.grant,'once'); assert.equal(body.riskConfirmation,'我熟知并已确认风险');
      } else assert.equal(body.grant,'');
      return options.save ? options.save(body) : {ok:true,mode:body.mode};
    },
  };
  vm.createContext(ctx);
  for (const fn of ['currentSessionApprovalMode','sessionApprovalDenies','setSessionApprovalMode']) vm.runInContext(sourceFunction(app,fn),ctx);
  return {ctx, state, calls, states};
}

test('first-send approval creates an empty session, saves its model and binds authorization before unblocking send', async () => {
  const {ctx,state,calls,states}=firstApprovalFixture();
  await ctx.setSessionApprovalMode('assisted_auto');
  assert.deepEqual(calls.slice(0,6),[['risk'],['POST','/sessions'],['model','new'],['draft','new'],['auth','new','assisted_auto'],['PUT','/sessions/new/approval-mode']]);
  assert.deepEqual(states,[true,false]);
  assert.equal(state.session.approvalMode,'assisted_auto');
  assert.deepEqual(state.session.runs,[]);
  assert.deepEqual(state.attachments,[{name:'draft.txt'}]);
});

test('first-send restrictive approval uses no elevated grant', async () => {
  const {ctx,state,calls}=firstApprovalFixture();
  await ctx.setSessionApprovalMode('reject_all');
  assert.equal(state.session.approvalMode,'reject_all');
  assert.equal(calls.some(([action])=>['auth','risk'].includes(action)),false);
});

test('risk cancellation does not create a session; credential cancellation leaves normal mode on empty session', async () => {
  const refused=firstApprovalFixture({confirm:false});
  await refused.ctx.setSessionApprovalMode('assisted_auto');
  assert.deepEqual(refused.calls,[['risk']]);
  assert.equal(refused.state.session,null);
  const cancelled=firstApprovalFixture({auth:()=>null});
  await cancelled.ctx.setSessionApprovalMode('assisted_auto');
  assert.equal(cancelled.state.session.approvalMode,'');
  assert.equal(cancelled.calls.some(([action])=>action==='PUT'),false);
});

test('changing session during risk authorization or creation never applies the mode to another session', async () => {
  for (const options of [
    {auth:ctx=>{ctx.sessionSeq.value++;ctx.state.session={id:'another',approvalMode:''};return {approvalGrant:'once'};}},
    {onCreate:ctx=>{ctx.sessionSeq.value++;ctx.state.session={id:'another',approvalMode:''};}},
  ]) {
    const {ctx,state,calls}=firstApprovalFixture(options);
    await ctx.setSessionApprovalMode('assisted_auto');
    assert.equal(state.session.id,'another');
    assert.equal(state.session.approvalMode,'');
    assert.equal(calls.some(([action])=>action==='PUT'),false);
  }
});

test('failed persistence is not shown as selected', async () => {
  const {ctx,state}=firstApprovalFixture({save:()=>{throw new Error('disk');}});
  await assert.rejects(ctx.setSessionApprovalMode('reject_all'),/disk/);
  assert.equal(state.session.approvalMode,'');
  assert.equal(state.approvalModeBusy,false);
});
