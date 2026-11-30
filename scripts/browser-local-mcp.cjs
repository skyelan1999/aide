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
  let enabled=false, mode="read-only"; window.mutations=[]; const t=(s)=>s; const toast=()=>{};
  const el=(tag,cls,val)=>{const d=document.createElement(tag);d.className=cls||'';d.textContent=val||'';return d;};
  const action=f=>f; const api=async (url, req)=>{if(req){let p=JSON.parse(req.body);window.mutations.push(p);if(p.action==='enable')enabled=true;if(p.action==='set_mode')mode=p.mode;}return {enabled, mode, expiresAt:null, availableTools:['get_current_datetime',...(mode==='read-write'?['aide_propose_workspace_note']:[])],authorizedTools:[]};};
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
 const permissions=page.getByRole('combobox',{name:'MCP 访问权限'});
 assert.equal(await permissions.inputValue(),'read-only');
 assert.equal(await page.getByRole('checkbox',{name:'提交本地工作区笔记提案'}).count(),0);
 page.once('dialog',d=>d.dismiss()); await permissions.selectOption('read-write');
 assert.equal(await permissions.inputValue(),'read-only');
 assert.equal((await page.evaluate(()=>window.mutations)).length,1);
 page.once('dialog',d=>d.accept()); await permissions.selectOption('read-write');
 await page.getByRole('checkbox',{name:'提交本地工作区笔记提案'}).waitFor();
 await permissions.selectOption('read-only');
 await page.getByRole('checkbox',{name:'提交本地工作区笔记提案'}).waitFor({state:'detached'});
 console.log('Real Chromium + compiled settings component: inline warning visible, cancel stays off and sends no request, acceptance enables');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exit(1);});
