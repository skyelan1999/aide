const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const assert=require('node:assert/strict'), fs=require('node:fs');
(async()=>{
 const js=fs.readFileSync('internal/server/web/app.js','utf8');
 const renderer=js.slice(js.indexOf('function renderLocalMCPControl()'),js.indexOf("controlRenderers['local-mcp'] = renderLocalMCPControl"));
 assert(renderer.length>2000);
 const browser=await chromium.launch({executablePath:process.env.CHROMIUM_EXECUTABLE,args:['--no-sandbox','--no-zygote','--single-process','--disable-dev-shm-usage']});
 try {
 const page=await browser.newPage();
 await page.setContent('<html><body></body></html>');
 await page.addScriptTag({content:`
  let enabled=false; window.mutations=[]; const t=(s)=>s; const toast=()=>{};
  const el=(tag,cls,val)=>{const d=document.createElement(tag);d.className=cls||'';d.textContent=val||'';return d;};
  const action=f=>f; const api=async (url, req)=>{if(req){let p=JSON.parse(req.body);window.mutations.push(p);enabled=p.action==='enable';}return {enabled, expiresAt:null, availableTools:['get_current_datetime'],authorizedTools:[]};};
  ${renderer}
  document.body.append(renderLocalMCPControl());`});
 const cb=page.getByRole('checkbox',{name:'允许本机 Codex 通过 MCP 调用插件'});
 assert(await page.getByText(/警告：持有短期令牌/).isVisible());
 await cb.waitFor(); let warning='';
 page.once('dialog',d=>{warning=d.message();return d.dismiss();}); await cb.click();
 assert.match(warning,/关闭后立即撤销/); assert.equal(await cb.isChecked(),false); assert.deepEqual(await page.evaluate(()=>window.mutations),[]);
 page.once('dialog',d=>d.accept()); await cb.click();
 await page.getByRole('status').getByText('本机 MCP 已开启，尚未生成令牌').waitFor();
 assert.equal(await cb.isChecked(),true); assert.deepEqual(await page.evaluate(()=>window.mutations),[{action:'enable',consent:true}]);
 console.log('Real Chromium + compiled settings component: inline warning visible, cancel stays off and sends no request, acceptance enables');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exit(1);});
