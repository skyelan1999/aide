'use strict';
// Real Chromium integration, using a disposable bridge and local test page.
const assert = require('node:assert/strict');
const http = require('node:http');
const { spawn } = require('node:child_process');
const path = require('node:path');
async function listen(server) { await new Promise(r => server.listen(0, '127.0.0.1', r)); return server.address().port; }
async function main() {
  let active = 0, peak = 0;
  const fixture = http.createServer((req, res) => {
    if (req.url.startsWith('/independent/')) {
      active++;
      peak = Math.max(peak, active);
      setTimeout(() => {
        active--;
        res.setHeader('Content-Type','text/html; charset=utf-8');
        res.end('<h1>' + req.url + '</h1>');
      }, 350);
      return;
    }
    if (req.url === '/dynamic') {
      res.setHeader('Content-Type','text/html; charset=utf-8');
      return res.end(`<main aria-busy="true">加载中</main><script>
        setTimeout(() => {
          const main = document.querySelector('main');
          main.innerHTML = '<table><tr><td>额定负载</td><td>150kg (最大负载 200kg)</td></tr></table>' +
            '<a href="/spec">Specification</a><a href="/spec"></a><a href="mailto:test@example.org">Mail</a>';
          main.removeAttribute('aria-busy');
        }, 600);
      </script>`);
    }
    if (req.url === '/large') {
      res.setHeader('Content-Type', 'text/html; charset=utf-8');
      return res.end('<nav>' + 'nav '.repeat(8200) + '</nav><main>DETAIL ' + 'spec '.repeat(6300) + ' FOOTNOTE</main>');
    }
    if (req.url === '/limited') { res.writeHead(429); return res.end('Not a valid source'); }
    if (req.url === '/manual.pdf') { res.setHeader('Content-Type', 'application/pdf'); return res.end('%PDF-1.4\nfixture'); }
    if (req.url === '/denied.pdf') { res.writeHead(302, { Location: 'https://example.com/secret.pdf' }); return res.end(); }
    if (req.url === '/oversized.pdf') { res.setHeader('Content-Length', 33 * 1024 * 1024); return res.end(); }
    if (req.url === '/fake.pdf') return res.end('<html>not a PDF</html>');
    if (req.url === '/late-links') return res.end(Array.from({ length: 150 }, (_, i) => `<a href="/nav${i}">Navigation</a>`).join('') + '<a href="/manual.pdf">Manual</a>');
    if (req.url === '/transition') return res.end('<script>location.replace("/late-links")</script>');
    if (req.url === '/redirect') { res.writeHead(302, { Location: 'https://example.com/' }); return res.end(); }
    res.setHeader('Content-Type', 'text/html');
    res.end('<title>Aide headless fixture</title><h1>READY</h1><input id="q"><button id="go" onclick="document.querySelector(\'#result\').textContent=\'RESULT:\'+document.querySelector(\'#q\').value">Apply</button><p id="result">WAITING</p><a href="/more">More</a><div style="height:3000px">Long page</div>');
  });
  const fixturePort = await listen(fixture);
  const reservation = http.createServer(); const port = await listen(reservation); await new Promise(r => reservation.close(r));
  const token = 'headless-test-' + 'x'.repeat(40);
  const bridge = spawn(process.execPath, [path.join(__dirname, 'headless-browser-bridge.js')], {
    env: { ...process.env, AIDE_BROWSER_BRIDGE_TOKEN: token, AIDE_HEADLESS_BRIDGE_PORT: String(port) }, stdio: ['ignore', 'ignore', 'inherit'],
  });
  const base = `http://127.0.0.1:${port}`;
  const headers = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' };
  const post = async (route, args) => {
    const response = await fetch(base + route, { method: 'POST', headers, body: JSON.stringify({ allowedHosts: ['127.0.0.1'], ...args }) });
    return { status: response.status, value: await response.json() };
  };
  try {
    let ready = false;
    for (let i = 0; i < 50; i++) {
      try { ready = (await fetch(base + '/healthz', { headers })).ok; } catch (_) {}
      if (ready) break; await new Promise(r => setTimeout(r, 100));
    }
    assert(ready, 'Chromium must actually start');
    assert.equal((await fetch(base + '/healthz')).status, 401);
    const url = `http://127.0.0.1:${fixturePort}/`;
    const health = async () => (await fetch(base+'/healthz', {headers})).json();
    assert.match((await health()).sourceDigest, /^[a-f0-9]{64}$/);
    let result = await post('/v1/read', { url });
    assert.equal(result.status, 200); assert.match(result.value.text, /READY/); assert.equal(result.value.links[0].text, 'More');
    assert.equal((await post('/v1/snapshot', {})).status, 502, 'read must close its isolated page');
    assert.equal((await post('/v1/navigate', { url })).status, 200);
    const requests = Array.from({length:5}, (_,i) => post('/v1/read',{url:url+'independent/'+i}));
    const concurrent = await Promise.all(requests);
    assert.ok(peak > 1 && peak <= 3, 'independent reads should overlap within the cap: ' + peak);
    concurrent.forEach((item,i) => assert.equal(item.value.text, '/independent/'+i));
    assert.equal((await health()).busy, false);
    result = await post('/v1/read', {url:url+'dynamic'});
    assert.match(result.value.text, /额定负载\t150kg \(最大负载 200kg\)/);
    assert.deepEqual(result.value.links, [{text:'Specification',url:url+'spec'}]);
    result = await post('/v1/read', {url:url+'large'});
    assert.equal(result.value.truncated, true);
    assert.ok(result.value.textChars > 60000 && result.value.text.length <= 30000);
    assert.match(result.value.text,/^DETAIL .*中段已省略.*FOOTNOTE$/s);
    result = await post('/v1/read', {url:url+'limited'});
    assert.equal(result.status, 502);
    assert.match(result.value.error,/HTTP 429/);
    console.log('PASS REAL Chromium: hydration, table text, deduplicated links, long article, HTTP failure, parallel peak', peak);
    assert.equal((await post('/v1/fill', { selector: '#q', text: 'aide-real-test' })).status, 200);
    assert.equal((await post('/v1/click', { selector: '#go' })).status, 200);
    result = await post('/v1/snapshot', {}); assert.match(result.value.text, /RESULT:aide-real-test/);
    assert.equal((await post('/v1/scroll', { direction: 'down' })).status, 200);
    assert.equal((await post('/v1/snapshot', { allowedHosts: ['example.com'] })).status, 502);
    assert.equal((await post('/v1/navigate', { url: 'https://example.com/' })).status, 502);
    assert.equal((await post('/v1/read', { url: url + 'redirect' })).status, 502, 'redirect must be blocked before outside request');
    assert.equal((await post('/v1/read', { url: 'file:///etc/passwd' })).status, 502);
    result = await post('/v1/read', { url: url + 'late-links' });
    assert.equal(result.value.links[0].text, 'Manual', 'PDF beyond old 100-link cutoff must be exposed');
    result = await post('/v1/read', { url: url + 'transition' });
    assert.equal(result.status, 200); assert.match(result.value.url, /late-links/);
    result = await post('/v1/read', { url: url + 'manual.pdf' });
    assert.equal(result.status, 200); assert.equal(Buffer.from(result.value.pdfBase64, 'base64').subarray(0, 5).toString(), '%PDF-');
    for (const name of ['denied', 'oversized', 'fake']) assert.equal((await post('/v1/read', { url: url + name + '.pdf' })).status, 502);
    console.log('PASS REAL Chromium: original controls, late PDF links, page transition, PDF bytes, PDF redirect scope/size/magic denial');
  } finally {
    bridge.kill('SIGTERM'); await new Promise(r => bridge.once('exit', r));
    await new Promise(r => fixture.close(r));
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
