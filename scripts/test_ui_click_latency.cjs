'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const {readAppSource,sourceFunction,sourceIndex}=require('./fixtures/app-source.cjs');
const source=readAppSource();
function excerpt(start, end) {
  const a=sourceIndex(source,start);
  const b=sourceIndex(source,end,a);
  return source.slice(a,b);
}
function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return {promise, resolve, reject};
}
function node(id = '') {
  const classes = new Set();
  return {
    dataset: {sessionId: id, sessionTitle: id},
    classList: {
      add(c) { classes.add(c); }, remove(c) { classes.delete(c); },
      toggle(c, on) { if (on) classes.add(c); else classes.delete(c); },
      contains(c) { return classes.has(c); },
    },
    attributes: {}, setAttribute(k, v) { this.attributes[k] = v; },
    focus() { this.focused = true; }, textContent: '', value: '',
  };
}

async function testSessionSelection() {
  const s1 = node('s1'), s2 = node('s2'), s3 = node('s3');
  const assistant = node('assistant');
  const nodes = {'assistant-entry': assistant, conversation: node(), 'session-title': node(), prompt: node()};
  const requests = [], gets = new Map();
  const state = {session: {id:'s1',title:'s1'}, sessionJSON:'', pendingSessionId:'', live:{}, liveStable:{}, liveRound:{}, liveTool:{}, liveReasoning:{}, runPhase:{}, attachments:[]};
  const context = {
    state, $: id => nodes[id], window: {addEventListener() {}},
    persistChatDraft() {}, refreshChatDraftChoices() {}, renderAttachments() {}, restoreChatSelection() {}, scheduleChatRecovery() {},
    document: {querySelectorAll: selector => {
      assert.equal(selector, '.session-item[data-session-id]'); return [s1,s2,s3];
    }},
    api(url, options) {
      requests.push([url, options?.method || 'GET']);
      if (options?.method === 'PATCH') return Promise.resolve({});
      const d = deferred(); gets.set(url, d); return d.promise;
    },
    clearTimeout() {}, closeStream() {}, ttsCancel() {}, cancelContextPreview() {},
    refreshCompactInfo() {}, refreshStrategyUI() {}, schedulePoll() {}, scheduleContextPreview() {}, estimateContext() {},
    renderSession() {}, loadSessions() { requests.push(['list','GET']); return Promise.resolve(); },
    t: key => key,
  };
  vm.createContext(context);
  if (context.state) {
    context.state.promptQuotes ||= [];
    vm.runInContext(excerpt('function composerPromptValue(', 'function sessionQuoteSource('),context);
  }
  vm.runInContext('const recoveryScope=()=>"test-workspace";'+excerpt('const chatDraftKey=', 'function persistChatDraft('), context);
  vm.runInContext(excerpt('const sessionSeq =', 'function closeStream()'), context);

  const first = context.selectSession('s2');
  assert.equal(s2.classList.contains('active'), true, 'selection must paint before GET');
  assert.equal(s2.classList.contains('loading'), true);
  assert.equal(nodes.conversation.attributes['aria-busy'], 'true');
  assert.deepEqual(requests, [['/sessions/s2?limit=12&snapshotMode=metadata','GET']], 'checked write must not precede GET');
  s2.classList.add('status-completed');
  s2.querySelector = selector => selector === '.session-dot.dot-done' ? {remove() { s2.dotRemoved = true; }} : null;
  gets.get('/sessions/s2?limit=12&snapshotMode=metadata').resolve({id:'s2',title:'s2',runs:[]});
  await first;
  assert.equal(state.session.id, 's2');
  assert.equal(nodes.prompt.focused, true);
  assert.equal(s2.classList.contains('loading'), false);
  assert.equal(nodes.conversation.attributes['aria-busy'], 'false');
  assert.equal(requests.some(([url, method]) => url === '/sessions/s2' && method === 'PATCH'), true);
  assert.equal(s2.classList.contains('status-completed'), false, 'successful read receipt clears the local unread highlight');
  assert.equal(s2.dotRemoved, true, 'successful read receipt clears the local unread dot');

  const old = context.selectSession('s1');
  const latest = context.selectSession('s3');
  gets.get('/sessions/s3?limit=12&snapshotMode=metadata').resolve({id:'s3',title:'s3',runs:[]});
  await latest;
  gets.get('/sessions/s1?limit=12&snapshotMode=metadata').resolve({id:'s1',title:'s1',runs:[]});
  await old;
  assert.equal(state.session.id, 's3', 'stale response must not overwrite newest selection');

  const failed = context.selectSession('s1');
  gets.get('/sessions/s1?limit=12&snapshotMode=metadata').reject(new Error('offline'));
  await assert.rejects(failed, /offline/);
  assert.equal(state.session.id, 's3');
  assert.equal(s3.classList.contains('active'), true, 'failed GET must restore prior selection');
  assert.equal(nodes['session-title'].textContent, 's3');

  // Recovery reads are asynchronous; selection still paints immediately and
  // restored drafts stay in the composer until the user explicitly submits.
  const recovery = deferred();
  context.window.AideContinuity = true;
  context.AideContinuity = {readTab: () => recovery.promise};
  context.recoveryScope = () => 'workspace-fixture';
  const recovering = context.selectSession('s1');
  assert.equal(s1.classList.contains('active'), true);
  assert.ok(gets.has('/sessions/s1?limit=12&snapshotMode=metadata'), 'session GET must start while draft recovery is pending');
  const priorPosts = requests.filter(([,method]) => method === 'POST').length;
  recovery.resolve({text:'Recovered draft', attachments:[{name:'note.md'}],start:3,end:3,scroll:20});
  await new Promise(resolve => setImmediate(resolve));
  gets.get('/sessions/s1?limit=12&snapshotMode=metadata').resolve({id:'s1',title:'s1',runs:[]});
  await recovering;
  // This session already has an in-memory draft, which takes precedence.
  assert.equal(requests.filter(([,method]) => method === 'POST').length, priorPosts);
  const fresh = context.selectSession('restored');
  await new Promise(resolve => setImmediate(resolve));
  gets.get('/sessions/restored?limit=12&snapshotMode=metadata').resolve({id:'restored',title:'restored',runs:[]});
  await fresh;
  assert.equal(nodes.prompt.value, 'Recovered draft');
  assert.equal(state.attachments[0].name, 'note.md');
  assert.equal(requests.filter(([,method]) => method === 'POST').length, priorPosts, 'recovery never submits a task');

  const checksBefore = requests.filter(([,method]) => method === 'PATCH').length;
  const alreadyRead = context.selectSession('s2');
  gets.get('/sessions/s2?limit=12&snapshotMode=metadata').resolve({id:'s2',title:'s2',runs:[],checked:true});
  await alreadyRead;
  assert.equal(requests.filter(([,method]) => method === 'PATCH').length, checksBefore,
    'returning to an already-read session must not rewrite it');
  assert.equal(requests.some(([url]) => url === 'list'), false,
    'navigation must not unconditionally refetch and rebuild the entire sidebar');

  const sharedBefore = requests.length;
  const sharedA = context.getSessionWindow('shared');
  const sharedB = context.getSessionWindow('shared');
  assert.strictEqual(sharedA, sharedB, 'concurrent windows must share one in-flight GET and JSON result');
  assert.equal(requests.length - sharedBefore, 1);
  assert.equal(requests.at(-1)[0], '/sessions/shared?limit=12&snapshotMode=metadata');
  gets.get('/sessions/shared?limit=12&snapshotMode=metadata').resolve({id:'shared',runs:[]});
  await Promise.all([sharedA, sharedB]);
  const afterShared = context.getSessionWindow('shared');
  assert.equal(requests.length - sharedBefore, 2, 'completed requests must not become a stale response cache');
  gets.get('/sessions/shared?limit=12&snapshotMode=metadata').resolve({id:'shared',runs:[]});
  await afterShared;
}

async function testNavigationDraftPersistence() {
  const cache = new Map(), durable = new Map(), failures = [], writes = [];
  let scope = 'workspace-A', gate = deferred(), storageError;
  const prompt = node(); prompt.value = 'outgoing A';
  prompt.selectionStart = 3; prompt.selectionEnd = 6; prompt.scrollTop = 12;
  const nodes = {prompt, conversation:node(), 'session-title':node(), 'editor-dialog':{}, 'voice-panel':node()};
  const state = {session:{id:'A'}, sessionJSON:'', attachments:[{root:'context',source:'ref-A',path:'note.md'}],
    root:'workspace', source:'', dir:'.', fileDirs:{}, live:{}, liveStable:{}, liveRound:{},
    liveTool:{}, liveReasoning:{}, runPhase:{}};
  const key = (s,k,id) => JSON.stringify([s,k,id]);
  const recovery = {
    enabled:()=>true,
    cacheTab(s,k,id,value,{active}={}) { if(!active||active())cache.set(key(s,k,id),structuredClone(value)); },
    readTab:async(s,k,id)=>cache.get(key(s,k,id))||durable.get(key(s,k,id))||null,
    writeTab(s,k,id,value,{active}={}) {
      const snapshot=structuredClone(value), wait=gate.promise;
      if(!active||active())cache.set(key(s,k,id),snapshot);
      const pending=(async()=>{await wait;if(active&&!active())throw Error('cancelled recovery write');
        if(storageError)throw storageError;durable.set(key(s,k,id),snapshot);return true;})();
      writes.push(pending);return pending;
    },
  };
  const context = {state, $:id=>nodes[id], recoveryScope:()=>scope, recoveryReady:true,
    chatRecoveryEpoch:0, lockScreen:{locked:false}, workspaceSceneRestoring:false,
    window:{addEventListener() {}, AideContinuity:recovery}, AideContinuity:recovery,
    recoveryFailure:e=>failures.push(e.message), document:{querySelectorAll:()=>[]},
    clearTimeout(){}, closeStream(){}, ttsCancel(){}, cancelContextPreview(){},
    renderAttachments(){context.scheduleChatRecovery();}, restoreChatSelection(){},
    scheduleChatRecovery(){context.cacheEmergencyChatDraft();}, refreshChatDraftChoices(){},
    refreshCompactInfo(){}, refreshStrategyUI(){}, schedulePoll(){}, scheduleContextPreview(){},
    renderSession(){}, loadSessions:async()=>{}, hideContextPreview(){}, estimateContext(){},
    api:async(url,options)=>options?.method==='PATCH'?{}:{id:url.split('/')[2].split('?')[0],runs:[]},
    t:k=>k, Promise};
  vm.createContext(context);
  if (context.state) {
    context.state.promptQuotes ||= [];
    vm.runInContext(excerpt('function composerPromptValue(', 'function sessionQuoteSource('),context);
  }
  vm.runInContext(excerpt('const chatDraftKey=','function recoveryFailure('),context);
  vm.runInContext(excerpt('function persistWorkspaceScene(', 'function restoreChatSelection('),context);
  vm.runInContext(excerpt('function cacheEmergencyChatDraft(', 'function scheduleChatRecovery('),context);
  vm.runInContext(excerpt('const sessionSeq =','function closeStream()'),context);
  vm.runInContext(excerpt('async function newSession()','const labels ='),context);

  await context.selectSession('B');
  assert.equal(state.session.id,'B');
  assert.equal(prompt.value,'');
  assert.equal(cache.get(key(scope,'chat','A')).text,'outgoing A',
    'attachment rendering must not cache destination content under outgoing session');
  assert.equal(cache.get(key(scope,'chat','B')).text,'');
  gate.resolve(); await Promise.allSettled(writes); await Promise.resolve();
  assert.deepEqual(failures,[],'navigation must not cancel captured outgoing writes');
  assert.equal(durable.get(key(scope,'chat','A')).text,'outgoing A');
  assert.equal(durable.get(key(scope,'chat','A')).attachments[0].source,'ref-A');

  // A reload discards the memory map. The destination must recover its own
  // synchronous/durable snapshot, not the last other conversation's content.
  vm.runInContext('sessionDrafts.clear()',context);
  await context.selectSession('A');
  assert.equal(prompt.value,'outgoing A');
  assert.equal(state.attachments[0].source,'ref-A');
  prompt.value='new A before new-session';
  await context.newSession();
  assert.equal(state.session,null); assert.equal(prompt.value,'');
  assert.equal(cache.get(key(scope,'chat','A')).text,'new A before new-session');
  assert.equal(cache.get(key(scope,'scene','workbench')).session,'',
    'new-session records the destination scene before its debounce');
  await Promise.allSettled(writes); await Promise.resolve();
  assert.equal(durable.get(key(scope,'scene','workbench')).session,'');
  assert.deepEqual(failures,[]);

  // Navigation may continue a captured snapshot, but a lock, workspace change
  // or recovery generation change must still stop writes awaiting storage.
  for(const invalidate of [()=>{context.lockScreen.locked=true;},()=>{scope='workspace-B';},()=>{context.chatRecoveryEpoch++;}]) {
    scope='workspace-A';context.lockScreen.locked=false;gate=deferred();
    state.session={id:'guarded'};prompt.value='must not persist';
    durable.delete(key(scope,'chat','guarded'));
    const pending=context.persistChatDraft();invalidate();gate.resolve();await pending;
    assert.equal(durable.has(key('workspace-A','chat','guarded')),false);
  }
  context.lockScreen.locked=false;scope='workspace-A';gate=deferred();storageError=Error('quota fixture');
  const failed=context.persistChatDraft(true);gate.resolve();
  await assert.rejects(failed,/quota fixture/);
  assert.ok(failures.includes('quota fixture'),'real storage errors must remain visible');
}

async function testSendSubmission() {
  const send = node(), hint = node(), prompt = node(); prompt.value = 'test request';
  const conversation = node(); conversation.scrollHeight = 100; conversation.scrollTo = () => {};
  const nodes = {send, 'composer-hint':hint, prompt, conversation, 'task-form':node()};
  const body = node();
  const state = {session:{id:'s1',kind:'normal'}, config:{configured:true}, previewOverLimit:false, submitting:false, attachments:[], profiles:{strategy:'auto'}, mode:'chat', workflowPhase:''};
  let posts = 0, refreshes = 0, cancels = 0, compactionWatches = 0, compactionStops = 0;
  let run = deferred();
  const context = {
    recoveryScope:()=> 'workspace', chatDraftKey:id=>id, sessionDrafts:new Map(), chatContent:d=>JSON.stringify([d?.text||'',d?.attachments||[]]), recoveryFailure(){},
    state, $: id => nodes[id], window: {addEventListener() {}}, composerAutoReview: () => false, reconcileAvatarRun() {}, t: key => key, xiaomiDictation:{active:false,starting:false},
    document: {body},
    PROMPT_MAX_BYTES:20000, composerByteLength:text=>Buffer.byteLength(text),
    voice:{queuedOverride:null}, action: fn => fn, toast() {}, openSettings() {}, renderAttachments() {},
    cancelContextPreview() { cancels++; }, setSendMode() {},
    ensureContextCompactionWatch(sessionID) {
      assert.equal(sessionID, 's1');
      compactionWatches++;
      return async () => { compactionStops++; };
    },
    updateSendEnabled() { refreshes++; send.disabled = state.submitting || state.previewOverLimit; send.classList.toggle('submitting',state.submitting); },
    api(url, options) {
      assert.equal(url,'/sessions/s1/runs');
      assert.equal(options.method,'POST');
      assert.deepEqual(JSON.parse(options.body).pluginPanel, {view:'closed'});
      posts++;
      return run.promise;
    },
    selectSession() { return Promise.resolve(); },
  };
  vm.createContext(context);
  if (context.state) {
    context.state.promptQuotes ||= [];
    vm.runInContext(excerpt('function composerPromptValue(', 'function sessionQuoteSource('),context);
  }
  vm.runInContext(excerpt('function sessionModelPreferences(', 'function activeModel('), context);
  vm.runInContext(sourceFunction(source, 'pluginPanelSnapshot'), context);
  vm.runInContext(excerpt("$('task-form').onsubmit =", "$('queue-toggle')?.addEventListener"), context);
  const event = {preventDefault() {}};
  const first = nodes['task-form'].onsubmit;
  assert.equal(typeof first, 'function');
  const pending = first(event);
  assert.equal(state.submitting, true, 'submit state must paint before POST resolves');
  assert.equal(send.disabled, true);
  assert.equal(posts, 1);
  await first(event);
  assert.equal(posts, 1, 'second click must not create another run');
  run.resolve({});
  await pending;
  assert.equal(state.submitting, false);
  assert.equal(send.disabled, false);
  assert.equal(prompt.value, '');
  assert.equal(cancels, 1);
  assert.equal(compactionWatches, 1, 'submission must start the session-scoped compaction watcher');
  assert.equal(compactionStops, 1, 'submission must stop the watcher after the POST resolves');
  assert.ok(refreshes >= 2);

  prompt.value = 'submitted snapshot';state.attachments=[{path:'first.md'}];
  run=deferred();const typing=first(event);
  prompt.value='new typing';state.attachments=[{path:'second.md'}];run.resolve({});await typing;
  assert.equal(prompt.value,'new typing','successful POST must retain edits made while waiting');
  assert.equal(state.attachments[0].path,'second.md');
  prompt.value = 'retry draft';
  run = deferred();
  const failed = first(event);
  run.reject(new Error('rejected'));
  await assert.rejects(failed, /rejected/);
  assert.equal(prompt.value, 'retry draft', 'failed POST must retain draft');
  assert.equal(state.submitting, false);
  assert.equal(send.disabled, false);
}

async function testChatRecoveryChoices(){
  class Element{
    constructor(tag,text='',cls=''){this.tag=tag;this.className=cls;this.textContent=text;this.children=[];this.value='';this.hidden=false;}
    append(...items){this.children.push(...items);}
    replaceChildren(...items){this.children=items;}
    querySelectorAll(key){return this.children.flatMap(c=>[...([c.tag,'.'+c.className].includes(key)?[c]:[]),...c.querySelectorAll(key)]);}
    querySelector(key){return this.querySelectorAll(key)[0];}
    addEventListener(name,fn){this['on'+name]=fn;}
    setAttribute(k,v){this[k]=v;} focus(){this.focused=true;} setSelectionRange(a,b){this.start=a;this.end=b;}
  }
  const form=new Element('form'),prompt=new Element('textarea'),toolbar=new Element('div'),queue=new Element('button');
  form.append(prompt,toolbar);toolbar.append(queue);queue.before=item=>toolbar.children.unshift(item);
  prompt.value='current';
  const state={session:{id:'s1'},attachments:[{path:'current.md'}],submitting:false};
  const draft={branch:'b',text:'closed B',attachments:[{path:'b.md'}],start:3,end:3,scroll:20};
  let drafts=[draft],adopted=0,saved=0,positions=0,ignored=[],saveDelay;
  const find=(root,id)=>root.id===id?root:root.children.map(c=>find(c,id)).find(Boolean);
  const context={state,lockScreen:{locked:false},recoveryScope:()=> 'workspace',$:id=>id==='task-form'?form:id==='prompt'?prompt:id==='queue-toggle'?queue:find(form,id),
    document:{documentElement:{lang:'zh-CN'},createElementNS:(_,tag)=>new Element(tag),addEventListener(){}},
    window:{AideContinuity:{listChatDrafts:async()=>drafts,adoptChatDraft:async(_,id,d)=>{assert.equal(d,draft);assert.equal(saved,1);adopted++;},
      dismissChatDraft:async(_,id,d)=>{ignored.push(d.branch);drafts=drafts.filter(item=>item!==d);}}},
    el:(tag,cls,text)=>new Element(tag,text,cls),t:(key,...args)=>key.replace(/\{(\d+)\}/g,(_,i)=>args[i]),action:fn=>fn,
    recoveryFailure(e){throw e;},persistChatDraft:async()=>{saved++;await saveDelay;},renderAttachments(){},restoreChatSelection(d){positions++;assert.equal(d.start,3);},scheduleContextPreview(){},Date};
  context.AideContinuity=context.window.AideContinuity;
  vm.createContext(context);state.promptQuotes=[];
  vm.runInContext(excerpt('function composerPromptValue(', 'function sessionQuoteSource('),context);
  vm.runInContext(excerpt('let chatRecoverySeq=', 'function voiceAssistantDisplayName()'),context);
  await context.refreshChatDraftChoices();
  const panel=find(form,'chat-recovery'),restore=()=>panel.querySelector('.chat-recovery-restore');
  assert.equal(toolbar.children[0],panel);assert.equal(panel.hidden,false);assert.equal(panel.open,false);
  assert.equal(panel.querySelector('summary')['aria-label'],'其他恢复草稿 · 1');
  assert.equal(panel.querySelector('select'),undefined);assert.ok(panel.querySelectorAll('button').every(b=>b.type==='button'));
  panel.open=true;
  await restore().onclick();
  assert.equal(prompt.value,'closed B');assert.equal(state.attachments[0].path,'b.md');assert.equal(adopted,1);assert.equal(saved,2);assert.equal(positions,1);
  assert.equal(panel.hidden,true);assert.equal(panel.open,false);assert.equal(prompt.focused,true);
  drafts=[draft,{branch:'c',text:'<b>hello</b>   world',attachments:[],updated:1},{branch:'d',text:'',attachments:[{path:'sub/x.md'}]}];
  await context.refreshChatDraftChoices();
  assert.equal(panel.querySelector('.chat-recovery-count').textContent,2);
  assert.deepEqual(panel.querySelectorAll('.chat-recovery-preview').map(e=>e.textContent),['<b>hello</b> world','x.md']);
  assert.equal(panel.querySelectorAll('.chat-recovery-files').length,1);
  await panel.querySelectorAll('.chat-recovery-dismiss')[1].onclick();
  assert.deepEqual(ignored,['d']);assert.equal(prompt.value,'closed B');assert.equal(saved,2);
  assert.equal(panel.querySelectorAll('li').length,1);assert.equal(toolbar.children.length,2);
  drafts=[draft];prompt.value='current';await context.refreshChatDraftChoices();
  const stale=restore();state.session={id:'s2'};await stale.onclick();assert.equal(adopted,1,'stale recovery must not overwrite another session');
  state.session={id:'s1'};const wait=deferred();saveDelay=wait.promise;
  const pending=restore().onclick();await panel.querySelector('.chat-recovery-dismiss').onclick();
  prompt.value='new edit';wait.resolve();await pending;
  assert.equal(prompt.value,'new edit');assert.equal(adopted,1);assert.deepEqual(ignored,['d']);
  context.lockScreen.locked=true;await context.refreshChatDraftChoices();assert.equal(panel.hidden,true);
  assert.equal(panel.children.length,0);
}

(async () => {
  await testSessionSelection();
  await testNavigationDraftPersistence();
  await testSendSubmission();
  await testChatRecoveryChoices();
  console.log('ui click latency PASS');
})().catch(error => { console.error(error); process.exitCode = 1; });
