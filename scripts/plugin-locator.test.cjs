'use strict';
const assert = require('node:assert/strict');
const {test} = require('node:test');
const vm = require('node:vm');
const {readAppSource, sourceFunction} = require('./fixtures/app-source.cjs');
const app = readAppSource();
const source = ['pluginPanelSnapshot', 'pluginLocationTargets', 'locateInstalledPlugin']
  .map(name => sourceFunction(app, name)).join('\n');

function fixture() {
  const calls = [], panel = {dataset:{libraryMode:'plugin',marketView:'installed'}};
  const installed = {hidden:false}, search = {value:'private text',focus:()=>calls.push('search')};
  const card = (id,top) => ({
    dataset:{installedPlugin:id}, getBoundingClientRect:()=>({top,bottom:top+20}),
    focus:()=>calls.push('focus '+id),
  });
  const cards = [card('one',95),card('two',540),card('four',80)];
  const list = {scrollTop:0, getBoundingClientRect:()=>({top:100,bottom:320,height:220,width:245}), querySelectorAll:()=>cards};
  const ids = {'plugin-panel':panel,'plugin-list':list,'plugin-search':search,'plugin-installed-view':installed};
  const context = vm.createContext({
    $:id=>ids[id], document:{body:{classList:{contains:()=>true}}},
    state:{plugins:[{id:'one'},{id:'two'},{id:'three'},{id:'four'}],session:{id:'demo'},token:'fixture'},
    window:{AidePluginMarket:{showInstalled:()=>calls.push('installed')}},
    lockScreen:{locked:false}, recoveryScope:()=>'workspace', chatRecoveryEpoch:0,
    showPluginsPanel:()=>calls.push('open'),renderPluginList:()=>calls.push('paint'),
    loadPluginsPanel:async()=>calls.push('refresh'), toast:()=>calls.push('toast'),t:x=>x,
  });
  vm.runInContext(source,context);
  return {ctx:context,panel,search,list,calls,cards};
}

test('snapshot distinguishes a clipped card, offscreen, filtered and stale entries without collecting the search text',()=>{
  const {ctx,panel,search}=fixture();
  assert.deepEqual(JSON.parse(JSON.stringify(ctx.pluginPanelSnapshot())),
    {view:'installed',items:{one:'in_view',two:'below',three:'filtered',four:'above'}});
  search.value='';
  assert.equal(ctx.pluginPanelSnapshot().items.three,undefined);
  panel.dataset.marketView='market';
  assert.equal(ctx.pluginPanelSnapshot().view,'market');
  panel.dataset.libraryMode='skill';
  assert.equal(ctx.pluginPanelSnapshot().view,'skill');
  ctx.document.body.classList.contains=()=>false;
  assert.equal(ctx.pluginPanelSnapshot().view,'closed');
});

test('location buttons require a host receipt, deduplicate and work with previous verified installations',()=>{
  const {ctx}=fixture();
  const receipt=(tool,result,args={})=>({tool,result:JSON.stringify(result),args:JSON.stringify(args)});
  const match={id:'sample-game',name:'示例小游戏',installed:true};
  const route=receipt('route_plugins',{matches:[match]},{query:match.id});
  const list=receipt('manage_plugins',{plugins:[match]});
  const proposal=receipt('manage_plugins',{kind:'plugins',action:'prepare',target:match.id});
  const locate=receipt('route_plugins',{view:'installed',matches:[{id:'sample-game',name:match.name},{id:'<html>'}]});
  for (const uses of [[proposal],[route],[list],[{...locate,who:'sub'}],[{...locate,tool:'read_file'}],[{...locate,result:'{'}]]) {
    assert.equal(ctx.pluginLocationTargets(uses).size,0);
  }
  for (const uses of [[locate,locate],[proposal,route],[list,route,route]]) {
    const targets=ctx.pluginLocationTargets(uses);
    assert.equal(targets.size,1);
    assert.equal(targets.get(match.id),match.name);
  }
});

test('click refreshes the installed tab, selects by exact ID, and never starts a workbench',async()=>{
  const {ctx,search,list,calls}=fixture();
  await ctx.locateInstalledPlugin('two');
  assert.equal(search.value,'two');
  assert.deepEqual(calls,['open','installed','paint','refresh','focus two']);
  assert.ok(list.scrollTop>0);
  await ctx.locateInstalledPlugin('missing');
  assert.deepEqual(calls.slice(-2),['toast','search']);
});

test('late responses cannot move focus after navigation or lock',async()=>{
  for (const invalidate of [f=>f.ctx.lockScreen.locked=true,f=>f.ctx.state.session.id='other',f=>f.search.value='manual']) {
    const f=fixture();
    f.ctx.loadPluginsPanel=async()=>invalidate(f);
    await f.ctx.locateInstalledPlugin('two');
    assert.deepEqual(f.calls,['open','installed','paint']);
  }
});
