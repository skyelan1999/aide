'use strict';
const assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm');
const buttons=[];const document={querySelectorAll:()=>buttons};
const window={AidePluginInstallProgress:{
 request:(api,path,options)=>api(path,options),
 dialog:()=>({update:()=>{},reset:()=>{},done:()=>{},fail:()=>{},finish:()=>{},close:()=>{},title:()=>{}})
}};
vm.runInNewContext(fs.readFileSync('internal/server/web/plugin-upgrade.js','utf8'),{window,document});
const api=window.AidePluginUpgrade;
const t=(text,...args)=>text.replace(/\{(\d+)\}/g,(_,i)=>args[+i]);
const el=(_tag,_class,text)=>({dataset:{},textContent:text});
(async()=>{
 let calls=0,refreshes=0,resolve,fail=false;const messages=[];
 const services={t,el,toast:text=>messages.push(text),refresh:async()=>{refreshes++;},api:async(path,options)=>{calls++;assert.equal(path,'/plugins/a%2Fb/upgrade');assert.equal(options.method,'POST');assert.deepEqual(JSON.parse(options.body),{});if(fail){const e=Error('已恢复原插件');e.status=400;throw e;}return new Promise(r=>resolve=r);}};
 const plugin={id:'a/b',name:'Fixture',version:'1.0.0',updateURL:'https://example.com/latest.zip'};
 const button=api.button(plugin,services);buttons.push(button);assert.equal(button.textContent,'升级');
 const otherPlugin={id:'other',name:'Other',version:'1.0.0',updateURL:'https://example.com/other.zip'},otherButton=api.button(otherPlugin,services);buttons.push(otherButton);
 const first=api.upgrade(plugin,services);assert.equal(button.disabled,true);assert.equal(button.textContent,'升级中…');assert.equal(otherButton.disabled,false);assert.equal(otherButton.textContent,'升级');
 const rerendered=api.button(plugin,services),otherRerendered=api.button(otherPlugin,services);buttons.push(rerendered,otherRerendered);assert.equal(rerendered.disabled,true);assert.equal(otherRerendered.disabled,false);await api.upgrade(plugin,services);assert.equal(calls,1);resolve({version:'2.0.0'});assert.equal(await first,true);assert.equal(button.disabled,false);assert.equal(refreshes,1);assert(messages.at(-1).includes('1.0.0 → 2.0.0'));
 fail=true;await assert.rejects(api.upgrade(plugin,services),/已恢复原插件/);assert.equal(button.disabled,false);assert.equal(refreshes,1);
 fail=false;const unchanged=api.upgrade(plugin,services);resolve({unchanged:true});await unchanged;assert.equal(messages.at(-1),'插件已是最新版本');
 services.refresh=async()=>{throw Error('refresh offline');};const installed=api.upgrade(plugin,services);resolve({version:'3.0.0'});assert.equal(await installed,true);assert.equal(messages.at(-1),'插件已升级，列表刷新失败，请手动刷新');
 services.api=async()=>{throw Error('network lost');};await assert.rejects(api.upgrade(plugin,services),/刷新列表核对状态/);assert.equal(button.disabled,false);
 // Different plugins retain independent pending state, including refresh and failure.
 let finishA,failB;services.refresh=async()=>{refreshes++;};services.api=async route=>new Promise((resolve,reject)=>{if(route.includes('a%2Fb'))finishA=resolve;else if(route.includes('/other/'))failB=reject;else throw Error('unexpected plugin');});
 const activeA=api.upgrade(plugin,services),activeB=api.upgrade(otherPlugin,services);assert.equal(button.disabled,true);assert.equal(otherButton.disabled,true);assert.equal(await api.upgrade(otherPlugin,services),false);
 finishA({version:'4.0.0'});await activeA;assert.equal(button.disabled,false);assert.equal(rerendered.disabled,false);assert.equal(otherButton.disabled,true);assert.equal(otherRerendered.textContent,'升级中…');
 const failedB=assert.rejects(activeB,/other upgrade failed/);const errorB=Error('other upgrade failed');errorB.status=400;failB(errorB);await failedB;assert.equal(otherButton.disabled,false);assert.equal(otherButton.textContent,'升级');assert.equal(button.textContent,'升级');
 // Batch source checks are independent and cap work to installed external plugins.
 const batchPlugins=[{id:'a/b',name:'A',installed:true},{id:'other',name:'Other',installed:true},{id:'bundled',name:'Bundled',installed:true,installedSource:'bundled'}];
 const checked=[];let batchRefresh=0,marketRefreshes=0;
 const batchServices={t,el,toast:()=>{},refresh:async()=>{batchRefresh++;},api:async(path,options)=>{
   if(path==='/plugin-market?refresh=1'){marketRefreshes++;return{stale:false};}
   if(path.endsWith('/source/sync')){checked.push(path);if(path.includes('/other/'))throw Error('offline');return{updateAvailable:true,update:{version:'2.0.0'}};}
   if(path.endsWith('/upgrade')){assert.equal(options.method,'POST');if(path.includes('/other/'))throw Error('upgrade offline');return{version:'2.0.0'};}
   throw Error('unexpected route');
 }};
 const checkedResult=await api.checkAll(batchPlugins,batchServices);assert.equal(checkedResult.updates.length,1);assert.equal(checkedResult.failures.length,1);assert.equal(checked.length,2);assert.equal(marketRefreshes,1);assert.equal(batchRefresh,0);
 const batchResult=await api.upgradeAll([{id:'a/b',name:'A'},{id:'other',name:'Other'}],batchServices);assert.equal(batchResult.succeeded.length,1);assert.equal(batchResult.failures.length,1);assert.equal(batchRefresh,1);
 batchServices.refresh=async()=>{throw Error('refresh offline');};const refreshFailure=await api.upgradeAll([{id:'a/b',name:'A'}],batchServices);assert.equal(refreshFailure.succeeded.length,1);assert.equal(refreshFailure.refreshError,'refresh offline');
 const {readAppSource,sourceIncludes}=require('./fixtures/app-source.cjs'),app=readAppSource(),index=fs.readFileSync('internal/server/web/index.html','utf8');assert(sourceIncludes(app,'window.AidePluginUpgrade.button(p,pluginUpgradeServices())'));assert(index.indexOf('/plugin-upgrade.js')<index.indexOf('/app.js'));
 console.log('PASS plugin upgrade: per-plugin pending state, same-ID duplicate guard, rerender, independent concurrent settlement, failure, unchanged, refresh failure and transport uncertainty');
})().catch(error=>{console.error(error);process.exitCode=1;});
