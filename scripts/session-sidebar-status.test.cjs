'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const vm = require('node:vm');
const {readAppSource, sourceFunction} = require('./fixtures/app-source.cjs');

test('an independently received terminal run snapshot schedules a sidebar reconciliation', () => {
  const running = {id:'s',runs:[{id:'r',status:'running'},{id:'r2',status:'running'}]};
  const state = {session:running, sessionJSON:JSON.stringify(running)};
  let refreshes = 0;
  const ctx = {state,window:{},sessionRevision:JSON.stringify,scheduleSessionsRefresh:()=>refreshes++};
  vm.createContext(ctx);
  vm.runInContext(sourceFunction(readAppSource(),'adoptSessionIfChanged'),ctx);
  const terminal = {...running,runs:[{id:'r',status:'completed'},running.runs[1]]};
  assert.equal(ctx.adoptSessionIfChanged(terminal),true);
  assert.equal(refreshes,1,'even with another live run, re-fetch the full authoritative summary');
  assert.equal(ctx.adoptSessionIfChanged(terminal),false);
  assert.equal(refreshes,1,'unchanged updates do not refetch');
  assert.equal(ctx.adoptSessionIfChanged({...terminal, title:'late title'}),true);
  assert.equal(refreshes,1,'a title-only detail change does not trigger this fallback');
  assert.equal(ctx.adoptSessionIfChanged({...terminal,id:'different'}),true);
  assert.equal(refreshes,1,'do not infer a transition from another session');
  const end = {...terminal,id:'different',runs:terminal.runs.map(r=>({...r,status:'completed'}))};
  assert.equal(ctx.adoptSessionIfChanged(end),true);
  assert.equal(refreshes,2,'last run can stop polling and still refresh the sidebar');
});
