'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const vm = require('node:vm');
const {readAppSource, sourceFunction} = require('./fixtures/app-source.cjs');
const source = readAppSource();
const functions = ['conversationLinkReference', 'attachmentSourceReference', 'attachmentPreviewTarget', 'openAttachmentPreview', 'showFileDirectory', 'fileAttachmentTile', 'renderAttachments']
  .map(name => sourceFunction(source, name)).join('\n');

function fixture() {
  class Element {
    constructor(tag) { this.tag = tag; this.children = []; this.attributes = {}; this.classes = new Set();
      this.classList = {add: (...names) => names.forEach(name => this.classes.add(name)),
        remove: (...names) => names.forEach(name => this.classes.delete(name)),
        toggle: (name, on) => on ? this.classes.add(name) : this.classes.delete(name)}; }
    append(...children) { this.children.push(...children); }
    replaceChildren(...children) { this.children = children; }
    setAttribute(key, value) { this.attributes[key] = value; }
    focus() { this.focused = true; }
    addEventListener() {}
  }
  const nodes = new Map(), opened = [], notices = [], visits = [];
  const $ = id => { if (!nodes.has(id)) nodes.set(id, new Element(id)); return nodes.get(id); };
  const document = {createElementNS: (_, tag) => new Element(tag), querySelectorAll: () => [],
    body: {classList: {remove() {}}}};
  const state = {sources: [{id:'ref', name:'引用 A', type:'local', enabled:true, aiVisible:true},
    {id:'hidden', type:'local', enabled:true, aiVisible:false},
    {id:'pp', type:'pp365', enabled:true, aiVisible:true, config:{ppFile:'TET.v3.pp'}}], attachments:[], promptQuotes:[], root:'workspace', source:'', dir:'.'};
  const lockScreen = {locked:false};
  const context = vm.createContext({state, lockScreen, document, $, innerWidth:1200,
    el: tag => new Element(tag), t: (key, ...args) => key.replace(/\{(\d+)\}/g, (_, i) => args[Number(i)]),
    toast: text => notices.push(text), action: fn => fn,
    openFile: async (path, options) => opened.push({path, options: {...options}}),
    rememberFileLocation() {}, renderSourceChips() {}, syncPanelButtons() {},
    changeSidePanelState: fn => fn(), loadFiles: async () => visits.push([state.root,state.source,state.dir]),
    scheduleChatRecovery() {}, updateSendEnabled() {}});
  vm.runInContext('let attachmentThumbnailQueue=null, attachmentThumbnailKeys=[], attachmentScrollBound=false; function thumbnailService(){return null;} function addAttachmentThumbnail(){}\n'+functions, context);
  return {context, state, lockScreen, opened, notices, visits, $};
}

test('file tiles open the correct workspace or reference without changing attachments', async () => {
  const f = fixture();
  f.state.attachments = [{root:'workspace',path:'notes.md'}, {root:'source',source:'ref',path:'TET.v3.pp'}];
  vm.runInContext('renderAttachments()', f.context);
  const chips = f.$('attachment-chips').children;
  assert.equal(chips.length, 2);
  for (const chip of chips) {
    const [tile, remove] = chip.children;
    assert.equal(tile.tag, 'button'); assert.equal(tile.type, 'button');
    assert.match(tile.attributes['aria-label'], /预览附件/);
    assert.equal(remove.tag, 'button'); assert.equal(remove.type, 'button');
    await tile.onclick();
  }
  assert.deepEqual(f.opened, [{path:'notes.md',options:{workspace:true}}, {path:'TET.v3.pp',options:{source:'ref',attachment:true}}]);
  assert.equal(f.state.attachments.length, 2);
  chips[1].children[1].onclick();
  assert.equal(f.state.attachments.length, 1);
  assert.equal(f.opened.length, 2);
});

test('invalid, hidden or disabled references never open another file', async () => {
  const f = fixture();
  for (const spec of [{root:'source',source:'hidden',path:'a.txt'},
    {root:'source',source:'missing',path:'a.txt'}, {root:'source',path:'a.txt'},
    {root:'workspace',path:''}, {root:'other',path:'a.txt'}]) {
    f.context.spec = spec;
    await vm.runInContext('openAttachmentPreview(spec)', f.context);
  }
  f.state.sources[0].enabled = false;
  f.context.spec = {root:'source',source:'ref',path:'a.txt'};
  await vm.runInContext('openAttachmentPreview(spec)', f.context);
  assert.equal(f.opened.length, 0);
  assert.equal(f.notices.length, 6);
});

test('folder attachments navigate to their source and locked workspaces do nothing', async () => {
  const f = fixture();
  f.context.spec = {root:'source',source:'ref',path:'docs',directory:true};
  f.lockScreen.locked = true;
  await vm.runInContext('openAttachmentPreview(spec)', f.context);
  assert.equal(f.visits.length, 0);
  f.lockScreen.locked = false;
  await vm.runInContext('openAttachmentPreview(spec)', f.context);
  assert.deepEqual(f.visits, [['context','ref','docs']]);
  assert.equal(f.opened.length, 0);
});

test('PP365 opens only the configured project through its own source identity', async () => {
  const f = fixture();
  f.context.spec = {root:'source',source:'pp',path:'TET.v3.pp'};
  await vm.runInContext('openAttachmentPreview(spec)', f.context);
  assert.deepEqual(f.opened, [{path:'TET.v3.pp',options:{source:'pp',attachment:true}}]);
  f.context.spec.path = 'other.pp';
  await vm.runInContext('openAttachmentPreview(spec)', f.context);
  assert.equal(f.opened.length, 1);
  assert.equal(f.notices.length, 1);
});

test('the real file opener routes a PP365 attachment to its project workbench', async () => {
  const f = fixture();
  const calls = [];
  f.context.$ = () => ({open:false});
  f.context.recoveryScope = () => 'workspace-a';
  f.context.chatRecoveryEpoch = 1;
  f.context.fileOpenRequest = 0;
  f.state.token = 'test';
  f.state.file = null;
  f.context.window = f.context;
  f.context.AidePluginWorkbench = {prepareFileOpen: () => true};
  f.context.openProjectFileWorkbench = async (path,root,source,current) => {
    assert.equal(current(), true);
    calls.push({path,root,source}); return true;
  };
  f.context.persistWorkspaceScene = async () => {};
  vm.runInContext(sourceFunction(source, 'openFile'), f.context);
  await vm.runInContext("openFile('TET.v3.pp',{source:'pp',attachment:true})", f.context);
  assert.deepEqual(calls, [{path:'TET.v3.pp',root:'context',source:'pp'}]);
});

test('an in-flight preview cannot open after its reference changes', async () => {
  const f = fixture();
  let finish;
  const pending = new Promise(resolve => { finish = resolve; });
  let opened = false;
  f.context.$ = () => ({open:false});
  f.context.recoveryScope = () => 'workspace-a';
  f.context.chatRecoveryEpoch = 1;
  f.context.fileOpenRequest = 0;
  f.state.token = 'test';
  f.state.file = null;
  f.context.window = f.context;
  f.context.pluginWorkbenchServices = () => ({});
  f.context.AidePluginFilePreview = {open: async () => { await pending; return false; }};
  f.context.openProjectFileWorkbench = async () => { opened = true; return true; };
  vm.runInContext(sourceFunction(source, 'openFile'), f.context);
  const result = vm.runInContext("openFile('TET.v3.pp',{source:'pp',attachment:true})", f.context);
  f.state.sources.find(item => item.id === 'pp').config.ppFile = 'new.pp';
  finish(); await result;
  assert.equal(opened, false);
});
