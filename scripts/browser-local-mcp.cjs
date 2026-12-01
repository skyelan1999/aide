const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const assert=require('node:assert/strict'), fs=require('node:fs');
(async()=>{
 const js=fs.readFileSync('internal/server/web/app.js','utf8');
 const renderer=js.slice(js.indexOf('function renderLocalMCPControl()'),js.indexOf("controlRenderers['local-mcp'] = renderLocalMCPControl"));
 assert(renderer.length>2000);
 const browser=await chromium.launch({executablePath:process.env.CHROMIUM_EXECUTABLE,args:['--no-sandbox','--no-zygote','--single-process','--disable-dev-shm-usage']});
 try {
 const page=await browser.newPage();
 await page.route('https://local-mcp.test/',route=>route.fulfill({contentType:'text/html',body:'<html><body></body></html>'}));
 await page.goto('https://local-mcp.test/');
 await page.addScriptTag({content:`
  const state={config:{workspaceId:'fixture'}}; let enabled=false, mode="read-only"; window.mutations=[]; const t=(s)=>s; const toast=()=>{};
  const el=(tag,cls,val)=>{const d=document.createElement(tag);d.className=cls||'';d.textContent=val||'';return d;};
  const action=f=>f; const api=async (url, req)=>{if(url==='/local-mcp/audit')return {events:[{at:'2026-12-01T01:00:00Z',action:'tools/call',tool:'aide_read_workspace_file',path:'工作区图纸/第一份.step',operation:'list',outcome:'ok'}],saveFailed:false};if(req){let p=JSON.parse(req.body);window.mutations.push(p);if(p.action==='enable')enabled=true;if(p.action==='set_mode')mode=p.mode;}return {enabled, mode, expiresAt:null, availableTools:['get_current_datetime','aide_read_workspace_file',...(mode==='read-write'?['aide_propose_workspace_note','aide_propose_workspace_task']:[])],authorizedTools:[]};};
  ${renderer}
  document.body.append(renderLocalMCPControl());`});
 const cb=page.getByRole('checkbox',{name:'允许本机 Codex 通过 MCP 调用插件'});
 assert(await page.getByText(/警告：持有短期令牌/).isVisible());
 await cb.waitFor(); let warning='';
 page.once('dialog',d=>{warning=d.message();return d.dismiss();}); await cb.click();
 assert.match(warning,/关闭后立即撤销/); assert.equal(await cb.isChecked(),false); assert.deepEqual(await page.evaluate(()=>window.mutations),[]);
 page.once('dialog',d=>d.accept()); await cb.click();
 await page.getByRole('status').getByText('本机 MCP 已开启，当前没有有效令牌').waitFor();
 assert.equal(await cb.isChecked(),true); assert.deepEqual(await page.evaluate(()=>window.mutations),[{action:'enable',consent:true}]);
 const permissions=page.getByRole('combobox',{name:'MCP 访问权限'});
 assert.equal(await permissions.inputValue(),'read-only');
 assert.equal(await page.getByRole('checkbox',{name:'提交本地工作区笔记提案'}).count(),0);
 page.once('dialog',d=>d.dismiss()); await permissions.selectOption('read-write');
 assert.equal(await permissions.inputValue(),'read-only');
 assert.equal((await page.evaluate(()=>window.mutations)).length,1);
 page.once('dialog',d=>d.accept()); await permissions.selectOption('read-write');
 await page.getByRole('checkbox',{name:'提交本地工作区笔记提案'}).waitFor();
 await page.getByRole('checkbox',{name:'提交本地工作区任务草稿'}).waitFor();
 const read=page.getByRole('checkbox',{name:'读取工作区文件'});
 const scope=page.getByText(/文件读取范围：当前工作区/);
 const issue=page.getByRole('button',{name:'生成临时令牌'});
 assert.equal(await scope.isVisible(),false);
 await read.check();
 assert.equal(await scope.isVisible(),true);
 assert.equal(await page.getByRole('textbox',{name:'MCP 允许读取的文件或目录'}).count(),0);
 assert.equal(await issue.isEnabled(),true);
 const beforeIssue=await page.evaluate(()=>window.mutations.length);
 let grantWarning='';
 page.once('dialog',d=>{grantWarning=d.message();return d.dismiss();}); await issue.click();
 assert.match(grantWarning,/当前工作区/);
 assert.equal(await page.evaluate(()=>window.mutations.length),beforeIssue);
 page.once('dialog',d=>d.accept()); await issue.click();
 assert.deepEqual((await page.evaluate(()=>window.mutations)).at(-1),
   {action:'token',tools:['aide_read_workspace_file'],readDirs:['.'],consent:true,workspaceId:'fixture'});
 await page.getByText('MCP 访问审计',{exact:true}).click();
 await page.getByText('工作区图纸/第一份.step',{exact:true}).waitFor();
 await page.evaluate(()=>{document.body.replaceChildren(renderLocalMCPControl());});
 await scope.waitFor();
 assert.equal(await read.isChecked(),true);
 const beforeSwitch=await page.evaluate(()=>window.mutations.length);
 await page.evaluate(()=>{state.config.workspaceId='new-workspace';});
 await issue.click();
 assert.equal(await page.evaluate(()=>window.mutations.length),beforeSwitch);
 await permissions.selectOption('read-only');
 await page.getByRole('checkbox',{name:'提交本地工作区笔记提案'}).waitFor({state:'detached'});
 assert.equal(await page.getByRole('checkbox',{name:'提交本地工作区任务草稿'}).count(),0);
 console.log('Real Chromium + compiled settings component: inline warning visible, cancel stays off and sends no request, acceptance enables');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exit(1);});
