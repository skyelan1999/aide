'use strict';
// Real product DOM, HTTP and persistence. The provider is deterministic and
// isolated by the Go fixture; dispatching browser drop/paste is synthetic input.
const engines=require('./browser-runtime/node_modules/playwright');
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const {navigationCancellation}=require('./ci/browser-navigation-errors.cjs');
const base=process.env.AIDE_TEST_URL,token=process.env.AIDE_TEST_TOKEN,out=process.env.AIDE_EVIDENCE_DIR;
if(!base||!token||!out)throw Error('Use the isolated Go Release browser fixture');
const report={status:'fail',commit:process.env.AIDE_TEST_COMMIT||require('node:child_process').execFileSync('git',['rev-parse','HEAD'],{encoding:'utf8'}).trim(),cases:[],limits:['Synthetic provider, no paid inference','Linux WebKit does not prove native Safari or OS permission grants']};
fs.mkdirSync(out,{recursive:true});
(async()=>{
 let index=0;
 for(const name of (process.env.AIDE_BROWSER_DEBUG_ENGINE?[process.env.AIDE_BROWSER_DEBUG_ENGINE]:['chromium','firefox','webkit'])){
  for(const language of ['zh-CN','en'])for(const palette of ['blue','comfort'])for(const theme of ['light','dark'])for(const width of [1440,390]){
   const id=index++,label=[name,language,palette,theme,width].join('-');
   const row={id:label,status:'fail',checks:[]};report.cases.push(row);
   let page;let phase="initial",documentGeneration=0,oldDocumentGeneration=-1;let documentRequests=new Map(),oldDocumentRequests=new Map();
   const browser=await engines[name].launch({headless:true});let context;
   row.engineVersion=browser.version();row.browserCrash=false;
   try{
    context=await browser.newContext({viewport:{width,height:960},locale:language==='en'?'en-US':'zh-CN',reducedMotion:'reduce'});
    await context.addInitScript(({token,language,palette,theme})=>{localStorage.setItem('aide-token',token);localStorage.setItem('aide.ui',JSON.stringify({version:1,language,palette,theme,motion:'reduced',startupAnimation:'off'}));},{token,language,palette,theme});
    page=await context.newPage();page.on('crash',()=>{row.browserCrash=true;});const errors=[];page.setDefaultTimeout(15000);
    page.on('framenavigated',frame=>{if(frame===page.mainFrame()){documentGeneration++;documentRequests=new Map();}});
    page.on('pageerror',error=>errors.push({message:error.message,phase,documentGeneration}));row.failedRequests=[];
    page.on('request',request=>{const url=new URL(request.url());if(!request.isNavigationRequest()&&url.origin===new URL(base).origin){const key=url.pathname+url.search;if(!documentRequests.has(key))documentRequests.set(key,new Set());documentRequests.get(key).add(request.method());}});
    page.on('requestfailed',request=>row.failedRequests.push({path:new URL(request.url()).pathname,method:request.method(),error:request.failure()?.errorText,phase,documentGeneration}));
    await page.goto(base,{waitUntil:'networkidle'});
    const revealSession=async locator=>{for(let attempt=0;attempt<16&&!await locator.count();attempt++){await page.locator('#sessions').evaluate(node=>{node.scrollTop=node.scrollHeight;node.dispatchEvent(new Event('scroll'));});await page.waitForTimeout(120);}};
    // Inspect a persisted assisted review above ordinary workbench overlays,
    // then reject the separate manual approval through the product endpoint.
    if(width===390)await page.locator('#sidebar-toggle').click();
    const assistedSession=page.locator('[data-session-id="assisted-release-'+id+'"]');
    await revealSession(assistedSession);
    await assistedSession.waitFor();await assistedSession.click();
    if(width===390&&await page.locator('#sidebar-scrim').isVisible())await page.locator('#sidebar-scrim').click({position:{x:width-8,y:80}});
    const assistedOverlay=page.locator('#run-action-content'),assistedCard=assistedOverlay.locator('.assisted-approval-live');
    await assistedCard.waitFor();await page.waitForTimeout(220);
    assert.equal(await assistedOverlay.evaluate(e=>getComputedStyle(e).zIndex),'1002','assisted approval is above ordinary workbench overlays');
    assert.equal(await assistedCard.locator('button').count(),0,'assisted review exposes no manual approval action');
    const assistedRect=await assistedCard.boundingBox(),assistedComposerRect=await page.locator('.composer-wrap').boundingBox();
    assert(assistedRect&&assistedRect.x>=0&&assistedRect.x+assistedRect.width<=width+1,'assisted approval stays horizontally inside viewport');
    assert(assistedComposerRect&&assistedRect.y>=0&&assistedRect.y+assistedRect.height<=assistedComposerRect.y+1,'assisted approval floats above the composer');
    const assistedSummary=assistedCard.locator('summary').first(),assistedSummaryBox=await assistedSummary.boundingBox();
    assert.ok(assistedSummaryBox,'assisted operation disclosure is visible');
    const assistedPoint={x:assistedSummaryBox.x+assistedSummaryBox.width/2,y:assistedSummaryBox.y+assistedSummaryBox.height/2};
    assert.ok(await page.evaluate(point=>document.elementFromPoint(point.x,point.y)?.closest('.assisted-approval-live')!==null,assistedPoint),'assisted overlay receives the topmost pointer hit');
    await page.mouse.click(assistedPoint.x,assistedPoint.y);assert.match(await assistedCard.innerText(),/printf release-confirmation/);
    row.checks.push('assisted approval uses the highest ordinary overlay, stays viewport-bounded and exposes read-only operation details');
    if(width===390)await page.locator('#sidebar-toggle').click();
    const targetSession=page.locator('[data-session-id="release-'+id+'"]');
    await revealSession(targetSession);await targetSession.waitFor();await targetSession.click();
    if(width===390&&await page.locator('#sidebar-scrim').isVisible())await page.locator('#sidebar-scrim').click({position:{x:width-8,y:80}});
    // The current run owns its actionable approval in the composer. An
    // earlier timeline render can briefly still show a fallback card.
    const card=page.locator('#run-action-content .shell-approval-card');await card.waitFor();
    assert.equal(await page.locator('#timeline .plugin-plans').count(),0,'plugin task graph stays out of the conversation body');
    const overlay=await page.evaluate(()=>{const slot=document.querySelector('#run-action-content'),composer=document.querySelector('.composer-wrap'),rect=slot.getBoundingClientRect(),parent=composer.getBoundingClientRect(),style=getComputedStyle(slot);return{directChild:slot.parentElement===composer,position:style.position,zIndex:style.zIndex,parentPosition:getComputedStyle(composer).position,offsetParent:String(slot.offsetParent?.className||slot.offsetParent?.tagName),top:rect.top,bottom:rect.bottom,composerTop:parent.top,viewportWidth:innerWidth,viewportHeight:innerHeight,left:rect.left,right:rect.right};});
    assert.ok(overlay.directChild,'approval slot is outside the compact run strip');assert.equal(overlay.position,'absolute');assert.equal(overlay.zIndex,'36','manual approval keeps its original overlay level');assert.ok(overlay.top>=0&&overlay.bottom<=overlay.viewportHeight,'approval overlay remains vertically within the viewport: '+JSON.stringify(overlay));assert.ok(overlay.bottom<=overlay.composerTop+1,'approval floats above the composer instead of consuming its layout');assert.ok(overlay.left>=0&&overlay.right<=overlay.viewportWidth+1,'approval stays within the viewport');
    row.checks.push('approval is a viewport-bounded overlay above the composer and does not consume a document-flow row');
    const commandSummary=card.locator('details.task-command-detail summary'),summaryBox=await commandSummary.boundingBox();assert.ok(summaryBox&&summaryBox.y>=0&&summaryBox.y+summaryBox.height<=overlay.viewportHeight,'command disclosure is visible');
    const summaryPoint={x:summaryBox.x+summaryBox.width/2,y:summaryBox.y+summaryBox.height/2};assert.ok(await page.evaluate(point=>document.elementFromPoint(point.x,point.y)?.closest('details.task-command-detail summary')!==null,summaryPoint),'command disclosure is the actual pointer hit target');await page.mouse.click(summaryPoint.x,summaryPoint.y);
    assert.match(await card.locator('.approval-command').innerText(),/printf release-confirmation/);
    assert.equal(await card.locator('.approval-intent').count(),1);
    assert.equal(await card.locator('.approval-purpose-missing').count(),0,'missing purpose does not add fallback copy');
    assert.equal(await card.locator('.approval-intent-details').evaluate(e=>e.open),false,'long risk explanation is collapsed by default');
    const answer=page.waitForResponse(r=>r.url().includes('/approval-'+id+'/answer')&&r.request().method()==='POST');
    await card.locator('.approval-deny').click();assert.equal((await answer).status(),200);
    row.checks.push('manual intent and original command; exact-round rejection reaches real backend');
    if(width===390)await page.locator('#sidebar-toggle').click();
    await targetSession.click();
    if(width===390&&await page.locator('#sidebar-scrim').isVisible())await page.locator('#sidebar-scrim').click({position:{x:width-8,y:80}});
    await page.locator('#trajectory-toggle').click();
    await page.locator('.traj-main-seg [data-view="review"]').click();
    const activity=page.locator('.sr-activity');await activity.waitFor();
    if(!await activity.evaluate(node=>node.open))await activity.locator('summary').click();
    const approvalMark=page.locator('.sr-flow-mark-approval').first();await approvalMark.waitFor();await approvalMark.click();
    const approvalRow=page.locator('.sr-row-approval').first();
    assert.ok(await approvalRow.evaluate(node=>node.open),'approval marker opens its persisted record');
    assert.ok(await approvalRow.isVisible(),'approval jump expands the owning turn and reveals the record');
    assert.match(await approvalRow.innerText(),/printf release-confirmation/);
    row.checks.push('approval timeline category expands and jumps to the persisted approval detail');
    await page.locator('.traj-main-seg [data-view="outcome"]').click();
    await page.locator('#traj-outcome-run').selectOption('approval-'+id);
    const trajectoryGraph=page.locator('.traj-plugin-plans .plugin-plans');await trajectoryGraph.waitFor();
    await trajectoryGraph.locator('summary').first().click();
    assert.match(await trajectoryGraph.innerText(),/Release graph fixture/);
    row.checks.push('plugin task graph remains available in the selected turn outcome, not in the conversation body');
    await page.locator('#trajectory-sheet-close').click();
    // A new conversation and a real multipart/chunk upload from a drop event.
    if(width===390)await page.locator('#sidebar-toggle').click();
    await page.locator('#new-session').click();
    if(width===390&&await page.locator('#sidebar-scrim').isVisible())await page.locator('#sidebar-scrim').click({position:{x:width-8,y:80}});
    const drop=await page.evaluateHandle(()=>{const d=new DataTransfer();d.items.add(new File(['release attachment fixture'],'release-drop.txt',{type:'text/plain'}));return d;});
    await page.locator('#task-form').dispatchEvent('drop',{dataTransfer:drop});await drop.dispose();
    await page.waitForFunction(()=>document.querySelector('#attachment-chips').textContent.includes('release-drop.txt'));
    await page.evaluate(()=>{const d=new DataTransfer();const bytes=Uint8Array.from(atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jF9sAAAAASUVORK5CYII='),c=>c.charCodeAt(0));d.items.add(new File([bytes],'release-paste.png',{type:'image/png'}));d.items.add(new File([Uint8Array.from([0x49,0x49,0x2a,0x00,0x08,0x00,0x00,0x00])],'clipboard.tiff',{type:'image/tiff'}));d.setData('text/plain','release rich clipboard text');const event=new Event('paste',{bubbles:true,cancelable:true});Object.defineProperty(event,'clipboardData',{value:d});document.querySelector('#prompt').dispatchEvent(event);});
    await page.waitForFunction(()=>document.querySelector('#prompt').value==='release rich clipboard text'&&document.querySelector('#attachment-chips').children.length===3);
    const chipText=await page.locator('#attachment-chips').innerText();assert.match(chipText,/release-paste\.png/);assert.match(chipText,/clipboard\.(png|tiff)/);
    row.checks.push('file drop plus mixed rich-text/PNG/TIFF paste preserves text and creates three real attachments without model-name gate');
    await page.locator('#prompt').fill('Release browser deterministic request');
    const submitted=page.waitForResponse(r=>r.url().endsWith('/runs')&&r.request().method()==='POST');
    await page.locator('#send').click();const response=await submitted;assert.equal(response.status(),202);
    const request=JSON.parse(response.request().postData());assert.equal(request.attachments.length,3);
    await page.locator('#timeline').getByText('RELEASE_BROWSER_REPLY:',{exact:false}).first().waitFor({timeout:45000});
    const run=await response.json();const sessionID=run.sessionId||new URL(response.url()).pathname.split('/')[3];
    oldDocumentGeneration=documentGeneration;oldDocumentRequests=documentRequests;phase='reload';await page.reload({waitUntil:'networkidle'});phase='active';
    if(width===390)await page.locator('#sidebar-toggle').click();
    const restoredSession=page.locator('[data-session-id="'+sessionID+'"]');
    await revealSession(restoredSession);await restoredSession.waitFor();await restoredSession.click();
    if(width===390&&await page.locator('#sidebar-scrim').isVisible())await page.locator('#sidebar-scrim').click({position:{x:width-8,y:80}});
    await page.locator('#timeline').getByText('RELEASE_BROWSER_REPLY:',{exact:false}).first().waitFor();
    row.checks.push('chat sends all three attachments, renders streamed Markdown and survives page reload');
    const unauth=await context.request.get(base+'/api/sessions');assert.equal(unauth.status(),401);
    const boundary=await context.request.get(base+'/api/file?root=workspace&path=../outside',{headers:{Authorization:'Bearer '+token}});assert.ok([400,403].includes(boundary.status()));
    row.checks.push('unauthenticated session access and workspace traversal rejected');
    const prompt=await page.locator('#prompt').boundingBox();assert.ok(prompt&&prompt.width>100&&prompt.x>=0&&prompt.x+prompt.width<=width+1);
    // WebKit reports canceled same-origin read fetches as page errors while
    // destroying the old document on reload. Keep these explicit in evidence;
    // never suppress active-document, new-document or script exceptions. Only
    // observed API method/path pairs from the destroyed document can qualify.
    // Canceled writes are recorded as canceled, not counted as successful writes.
    const cancellationScope={engine:name,base,documentGeneration:oldDocumentGeneration,requests:oldDocumentRequests};
    const navigationErrors=errors.filter(error=>navigationCancellation(error,cancellationScope));
    row.navigationCancellations=navigationErrors.map(error=>navigationCancellation(error,cancellationScope));
    assert.deepEqual(errors.filter(error=>!navigationErrors.includes(error)),[]);row.checks.push('composer stays in viewport and no active-document script errors; known WebKit reload cancellations separately recorded');
    await page.screenshot({path:path.join(out,label+'.png')});row.status='pass';console.log('PASS '+label);
   }catch(error){row.error=String(error);row.probes=[];for(const resource of ['/healthz','/style.css','/app.js']){try{const response=await fetch(base+resource,{signal:AbortSignal.timeout(5000)});const data=await response.arrayBuffer();row.probes.push({path:resource,status:response.status,bytes:data.byteLength});}catch(_){row.probes.push({path:resource,status:'unreachable'});}}if(page){await page.screenshot({path:path.join(out,label+'-failed.png')}).catch(()=>{});row.visibleText=(await page.locator('body').innerText().catch(()=>'' )).slice(-3500);}throw error;}finally{try{await context?.close();}finally{await browser.close();}}
  }
 }
 const expectedCases=process.env.AIDE_BROWSER_DEBUG_ENGINE?16:48;
 assert.equal(report.cases.length,expectedCases);assert.ok(report.cases.every(c=>c.status==='pass'));report.status='pass';
 console.log(`PASS: ${expectedCases} real browser/locale/palette/theme/viewport scenarios`);
})().catch(error=>{console.error(error);process.exitCode=1;}).finally(()=>fs.writeFileSync(path.join(out,'report.json'),JSON.stringify(report,null,2)+'\n'));
