'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const {score,benchmark} = require('./starlink-retrieval.cjs');

test('evidence oracle rejects a correct filename with the wrong line, omissions and extra hits',()=>{
  const expected=[['src/a.go',8],['src/b.go',4]];
  assert.equal(score(expected,[['src/a.go',7],['src/b.go',4]]).correct,1);
  assert.equal(score(expected,[['src/a.go',8]]).exact,false);
  assert.equal(score(expected,[...expected,['src/c.go',4]]).exact,false);
  assert.equal(score(expected,[expected[1],...expected]).exact,true);
});
const plugin=process.env.AIDE_TEST_STARLINK_PACKAGE;
test('released StarLink search plus rg fallback and direct-file control',
  {skip:!plugin&&'set AIDE_TEST_STARLINK_PACKAGE to an extracted trusted StarLink v0.1.7 package'},()=>{
    const report=benchmark(path.resolve(plugin),2);
    assert.equal(report.runs.length,12);
    assert.ok(report.runs.every(r=>r.exact&&r.firstCorrectMs!==null&&r.firstCorrectMs<=r.elapsedMs));
    assert.deepEqual(report.runs.slice(0,2).map(r=>r.variant),['baseline','starlink']);
    assert.deepEqual(report.runs.slice(6,8).map(r=>r.variant),['starlink','baseline']);
    assert.deepEqual(report.runs.find(r=>r.case==='exact-unindexed'&&r.variant==='starlink').tools,
      ['starlink_search','rg','read_file']);
    assert.ok(report.runs.filter(r=>r.case==='known-file').every(r=>r.toolCalls===1));
    assert.deepEqual(report.providerUsage,{status:'not_run',inputTokens:null,outputTokens:null});
});
