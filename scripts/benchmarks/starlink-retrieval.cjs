'use strict';

// Retrieval-layer benchmark only: no Aide server, credentials, or provider calls.
const assert = require('node:assert/strict');
const {spawnSync} = require('node:child_process');
const {createHash} = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const {performance} = require('node:perf_hooks');

const cases = [
  {id:'cross-file', question:'Find where localization checks whether the map is ready and where that predicate is defined.',
    query:'mapReadyForPose', mode:'symbol',
    expected:[['navigation/localize.go',4],['mapping/readiness.go',3]]},
  {id:'exact-unindexed', question:'Find the exact LIVE_ODOM_RESET literal and cite its line.',
    query:'LIVE_ODOM_RESET', mode:'content', expected:[['diagnostics/odom.log',2]]},
  {id:'known-file', question:'Read config/launch.yaml and report the scan rate and its exact line.',
    query:'scan_rate_hz', filename:'config/launch.yaml', expected:[['config/launch.yaml',2]]},
];

function makeFixture(root) {
  const write = (name, body) => {
    const p = path.join(root, name);
    fs.mkdirSync(path.dirname(p), {recursive:true});
    fs.writeFileSync(p, body + '\n');
  };
  write('navigation/localize.go', 'package navigation\n\nfunc localize() bool {\n  return mapReadyForPose()\n}');
  write('mapping/readiness.go', 'package navigation\n\nfunc mapReadyForPose() bool { return true }');
  write('diagnostics/odom.log', 'sample startup\n[LIVE_ODOM_RESET] sample reset');
  write('config/launch.yaml', 'frame: map\nscan_rate_hz: 15');
  // Derive synthetic graph entries from fixture contents, not from the answer key.
  const nodes = [];
  for (const directory of ['navigation','mapping']) {
    for (const filename of fs.readdirSync(path.join(root,directory)).sort()) {
      const name=directory+'/'+filename;
      fs.readFileSync(path.join(root,name),'utf8').split('\n').forEach((text,i) => {
        const symbol=text.match(/^\s*(?:func|return)\s+(\w+)\(/)?.[1];
        if (symbol) nodes.push({id:'C'+nodes.length,kind:'symbol',name:symbol,line:i+1,path:name,region:'workspace'});
      });
    }
  }
  for (let i=0;i<256;i++) {
    const name = 'docs/archive/status-' + i + '.md';
    const body = '# Synthetic field note\nLocalization and mapping telemetry, sample machine ' + i;
    write(name, body);
    nodes.push({id:'F'+i, kind:'file', name:path.basename(name), path:name, text:body, region:'workspace'});
  }
  return {scope:'ai', workspace:'synthetic-amr', revision:'synthetic-amr-v1', codeMode:true,
    nodes, edges:[], sources:[{id:'workspace', state:'ready', coverage:{totalKnown:true,pending:0}}]};
}

function lineText(root, name, line) {
  return fs.readFileSync(path.join(root,name),'utf8').split('\n')[line-1];
}

function grep(root, query) {
  const r = spawnSync('rg', ['--no-config','--json','--fixed-strings','--',query,'.'], {cwd:root,encoding:'utf8'});
  if (r.error) throw r.error;
  if (r.status !== 0 && r.status !== 1) throw Error('ripgrep failed: ' + r.stderr);
  const matches = r.stdout.trim().split('\n').filter(Boolean).map(JSON.parse).filter(x=>x.type==='match');
  return matches.map(({data})=>[data.path.text.replace(/^\.\//,''),data.line_number]);
}

function score(expected, evidence) {
  const key = x=>JSON.stringify(x);
  const got = new Set(evidence.map(key));
  const want = new Set(expected.map(key));
  const correct = Array.from(got).filter(x=>want.has(x)).length;
  return {correct, expected:want.size, returned:got.size, exact:correct===want.size&&correct===got.size};
}

function retrieve(root, graph, analyze, task, variant) {
  const start = performance.now(), tools=[];
  let firstCorrectMs = null, evidence=[];
  const call = (name, action) => {tools.push(name);return action();};
  const accept = (name, line) => {
    if (firstCorrectMs===null&&task.expected.some(([p,n])=>p===name&&n===line)) firstCorrectMs=performance.now()-start;
    evidence.push([name,line]);
  };
  if (task.filename) {
    const lines = call('read_file',()=>fs.readFileSync(path.join(root,task.filename),'utf8')).split('\n');
    lines.forEach((line,i)=>{if(line.includes(task.query))accept(task.filename,i+1);});
  } else {
    let verified = [];
    if (variant==='starlink') {
      const response = call('starlink_search',()=>analyze('search',graph,
        {query:task.query, matchMode:task.mode, detail:'brief'}));
      for (const hit of response.results) {
        const name=hit.node.path,line=hit.match?.line??hit.node.line;
        if (typeof name==='string'&&Number.isInteger(line)&&
            call('read_file',()=>lineText(root,name,line))?.includes(task.query)) {
          verified.push([name,line]);
          accept(name,line);
        }
      }
    }
    if (!verified.length) for (const [name,line] of call('rg',()=>grep(root,task.query))) {
      if (call('read_file',()=>lineText(root,name,line))?.includes(task.query)) accept(name,line);
    }
  }
  return {elapsedMs:performance.now()-start,firstCorrectMs,tools,toolCalls:tools.length,
    evidence, ...score(task.expected,evidence)};
}

function benchmark(pluginDir, repeats) {
  assert(Number.isSafeInteger(repeats)&&repeats>=1,'repeats must be a positive integer');
  const manifest = JSON.parse(fs.readFileSync(path.join(pluginDir,'manifest.json'),'utf8'));
  const entry = path.join(pluginDir,'index.js');
  assert.equal(manifest.version,'0.1.7','expected the StarLink v0.1.7 package');
  const {analyze} = require(entry).testing;
  const root = fs.mkdtempSync(path.join(os.tmpdir(),'aide-starlink-retrieval-'));
  try {
    const fixture = makeFixture(root);
    const runs=[];
    for(let round=0;round<repeats;round++) {
      for(const task of cases) {
        for(const variant of round%2?['starlink','baseline']:['baseline','starlink']) {
          // Give the plugin a fresh graph identity per measured task. No query-cache hits.
          runs.push({round,case:task.id,variant,...retrieve(root,{...fixture,nodes:fixture.nodes.slice()},analyze,task,variant)});
        }
      }
    }
    const summary = cases.flatMap(task=>['baseline','starlink'].map(variant=>{
      const group=runs.filter(r=>r.case===task.id&&r.variant===variant);
      const median=values=>{
        const sorted=values.filter(x=>x!==null).sort((a,b)=>a-b);
        const n=sorted.length;
        return !n?null:(sorted[Math.floor((n-1)/2)]+sorted[Math.floor(n/2)])/2;
      };
      return {case:task.id,variant,samples:group.length,exact:group.filter(r=>r.exact).length,
        medianElapsedMs:median(group.map(r=>r.elapsedMs)),medianFirstCorrectMs:median(group.map(r=>r.firstCorrectMs)),
        medianToolCalls:median(group.map(r=>r.toolCalls))};
    }));
    return {kind:'retrieval-layer-only',fixture:fixture.revision,node:process.version,
      plugin:{version:manifest.version,entrySHA256:createHash('sha256').update(fs.readFileSync(entry)).digest('hex')},
      providerUsage:{status:'not_run',inputTokens:null,outputTokens:null},summary,runs};
  } finally { fs.rmSync(root,{recursive:true,force:true}); }
}

module.exports={benchmark,score,cases};
if (require.main===module) {
  const dir=process.argv[2], repeat=process.argv[3]??'10';
  if (dir==='--prepare-workspace' && process.argv.length===4) {
    const root=path.resolve(process.argv[3]);
    fs.mkdirSync(root); // Intentionally refuse to touch an existing directory.
    makeFixture(root);
  } else if(!dir || dir==='--prepare-workspace') {
    console.error('Usage: node scripts/benchmarks/starlink-retrieval.cjs STARLINK_PACKAGE_DIR [REPEATS]\n' +
      '   or: node scripts/benchmarks/starlink-retrieval.cjs --prepare-workspace NEW_DIRECTORY');
    process.exitCode=2;
  }
  else {
    const report=benchmark(path.resolve(dir),Number(repeat));
    console.log(JSON.stringify(report,null,2));
    if(report.runs.some(x=>!x.exact)) process.exitCode=1;
  }
}
