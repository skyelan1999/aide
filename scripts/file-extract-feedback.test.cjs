'use strict';
const vm=require('node:vm'),assert=require('node:assert/strict');
const {readAppSource,sourceFunction}=require('./fixtures/app-source.cjs');
const src=readAppSource();
async function main(){
 const status={hidden:true,textContent:'',dataset:{}},calls=[];
 let resolve,reject,refreshes=0;
 const state={config:{workspaceId:'w'},root:'context'};
 const f=vm.createContext({
  $:id=>{assert.equal(id,'file-extract-status');return status;},
  t:(key,arg)=>key.replace('{0}',arg||''),
  state,currentFileTarget:()=>({source:'r'}),
  api:(endpoint,opts)=>{calls.push([endpoint,JSON.parse(opts.body)]);return new Promise((yes,no)=>{resolve=yes;reject=no;});},
  loadFiles:async()=>{refreshes++;},
 });
 vm.runInContext('const activeFileExtractions=new Set();'+sourceFunction(src,'extractFileEntry'),f);
 const file={path:'dir/repo.tar.gz',name:'repo.tar.gz'},target={root:'context',source:'r'};
 const first=f.extractFileEntry(file,target);
 assert.equal(status.hidden,false);assert.equal(status.dataset.phase,'running');assert.match(status.textContent,/repo\.tar\.gz/);
 await f.extractFileEntry(file,target);
 assert.deepEqual(calls,[['/file/extract',{...target,path:file.path}]],'duplicate pending click sent another request');
 resolve({path:'dir/repo'});await first;
 assert.equal(status.dataset.phase,'success');assert.match(status.textContent,/dir\/repo/);assert.equal(refreshes,1);
 const second=f.extractFileEntry(file,target);
 reject(Error('原始失败原因'));await second;
 assert.equal(status.dataset.phase,'error');assert.match(status.textContent,/原始失败原因/);assert.equal(refreshes,1);
 assert.match(sourceFunction(src,'openFileContextMenu'),/extractFileEntry\(file, target\)/);
 console.log('PASS actual context-menu handler, immediate feedback, duplicate prevention, success refresh, retained error');
}
main().catch(e=>{console.error(e);process.exitCode=1});
