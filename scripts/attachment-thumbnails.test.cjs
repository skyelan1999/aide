const test = require('node:test');
const assert = require('node:assert/strict');
global.AideFileTypes = require('../internal/server/web/file-types.js');
const thumbs = require('../internal/server/web/attachment-thumbnails.js');

test('types follow the file extension and preserve backup names', () => {
  for (const [path, kind] of [['a.PP','project'],['doc.md.v2.bak','markdown'],['table.tsv.bak','table'],
    ['a.docx','docx'],['a.JPG','image'],['a.pdf','pdf'],['a.pptx','pptx'],['a.xlsx','xlsx']]) {
    assert.equal(thumbs.kindFor(path),kind);
  }
  for (const path of ['a.zip','a.ppx','go','a.svg','a.dwg','a.doc']) assert.equal(thumbs.kindFor(path),null);
});

test('project summaries read only complete records in a prefix', () => {
  const v3 = '{"format":"professional-project","schemaVersion":3,"header":{"name":"Example","projectId":"p"},"records":[\n' +
    '{"collection":"tasks","key":"1","value":{"name":"Plan","durationMinutes":60}},\n' +
    '{"collection":"tasks","key":"2","value":{"name":"Build"}},\n' +
    '{"collection":"tasks","key":"3","value":{"name":"incomplete';
  assert.deepEqual(thumbs.projectSummary(v3),{kind:'project',title:'Example',lines:[{text:'Plan · 60 min'},{text:'Build'}]});
  const v1='{"format":"professional-project","schemaVersion":1,"name":"Old","tasks":[{"name":"One"},{"name":"Two"},';
  assert.deepEqual(thumbs.projectSummary(v1).lines.map(x=>x.text),['One','Two']);
  assert.equal(thumbs.projectSummary('{"format":"professional-project","schemaVersion":2,"name":"Old"}'),null);
  assert.equal(thumbs.projectSummary('<html>not a project</html>'),null);
});

test('text and tables stay bounded and preserve quoted cells', () => {
  assert.deepEqual(thumbs.textSummary('markdown','# Heading\n\nHello <script>','a.md').lines,
    [{text:'Heading',style:'heading'},{text:'Hello <script>',style:undefined}]);
  assert.deepEqual(thumbs.textSummary('table','"a,b",c\r\n"line\nnext","a""b"','a.csv').rows,
    [['a,b','c'],['line next','a"b']]);
  assert.deepEqual(thumbs.textSummary('table','a\tb\n1\t2','a.tsv.v1.bak').rows,[['a','b'],['1','2']]);
  assert.equal(thumbs.textSummary('text','a\0b','a.txt'),null);
  assert.equal(thumbs.textSummary('text','x'.repeat(1000),'a.txt').lines[0].text.length,85);
});

test('image headers are checked before decoding', () => {
  const png=Buffer.alloc(24);
  png.set([137,80,78,71,13,10,26,10]); png.write('IHDR',12); png.writeUInt32BE(640,16); png.writeUInt32BE(480,20);
  assert.deepEqual(thumbs.imageSize(png),[640,480]);
  const gif=Buffer.alloc(10); gif.write('GIF89a');gif.writeUInt16LE(30,6);gif.writeUInt16LE(20,8);
  assert.deepEqual(thumbs.imageSize(gif),[30,20]);
  const jpg=Buffer.from([0xff,0xd8,0xff,0xc0,0,8,8,0,20,0,30,1]);
  assert.deepEqual(thumbs.imageSize(jpg),[30,20]);
  assert.equal(thumbs.imageSize(Buffer.from('not an image')),null);
});

test('queue deduplicates, limits concurrency and cancels removed work', async () => {
  const queue=thumbs.createQueue(1), started=[];
  let finish, firstSignal;
  const first=queue.get('a', signal=>{started.push('a');firstSignal=signal;return new Promise(resolve=>{finish=resolve;});});
  assert.equal(queue.get('a',()=>{throw Error('duplicate');}),first);
  const second=queue.get('b',async()=>{started.push('b');return {kind:'text'};});
  const third=queue.get('c',async()=>{started.push('c');return {kind:'text'};});
  await Promise.resolve();
  assert.deepEqual(started,['a']);
  queue.retain(new Set(['b']));
  assert.equal(firstSignal.aborted,true);
  assert.equal(await first,null); assert.equal(await third,null);
  finish({kind:'text'});
  assert.deepEqual(await second,{kind:'text'});
  assert.deepEqual(started,['a','b']);
  queue.clear();
});
