'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');

function fakeNode(tag){
 return {tag,children:[],hidden:false,open:false,className:'',textContent:'',title:'',type:'',disabled:false,innerHTML:'',value:'',attrs:{},onclick:null,
  append(...items){this.children.push(...items);},replaceChildren(...items){this.children=items;},setAttribute(k,v){this.attrs[k]=v;},
  addEventListener(){},classList:{toggle(){},add(){},remove(){}},showModal(){this.open=true;},close(){this.open=false;}};
}
const tick=async()=>{for(let i=0;i<40;i++)await Promise.resolve();};
(async()=>{
 let calls=0,status='unavailable';
 const document={createElement:fakeNode,getElementById:()=>fakeNode('div'),visibilityState:'visible',addEventListener(){}};
 const window={};
 const context={window,document,MutationObserver:undefined,setTimeout,clearTimeout,Promise,Error,String,Math,Number,Date,Array,Object,JSON};
 vm.createContext(context);
 vm.runInContext(fs.readFileSync('internal/server/web/assistant-memory.js','utf8'),context);

 const builtin=context.window.AideAssistantMemory.create({translate:x=>x,valid:()=>true,session:()=>'assistant',engine:()=>'builtin',api:async()=>{calls++;return {};}});
 await builtin.sync();await tick();
 assert.equal(calls,0,'builtin engine skips the memory endpoint entirely');
 assert.equal(builtin.entry.hidden,false,'the new entry still exists with the builtin engine');
 assert.equal(builtin.entry.attrs['aria-label'],'情感与记忆');
 builtin.entry.onclick();await tick();
 assert.equal(calls,0,'opening the builtin empty state does not invoke memory');
 const memory=context.window.AideAssistantMemory.create({
  translate:x=>x,valid:()=>true,session:()=>'assistant',engine:()=>'mixsoul',
  api:async()=>{calls++;if(status==='unavailable')throw new Error('memory engine unavailable');return {storage:{records:0,limit:0,queueDepth:0},total:0,pageSize:20,records:[]};}
 });
 await memory.sync();await tick();
 assert.equal(calls,1,'first status probe runs');
 for(let i=0;i<20;i++)await memory.sync();
 await tick();
 assert.equal(calls,1,'builtin engine must not be retried on every assistant repaint');
 assert.equal(memory.element.hidden,false,'the entry can show why memory is unavailable');

 status='available';memory.clear();await memory.sync();await tick();
 assert.equal(calls,2,'a new session clears the unavailable cache');
 assert.equal(memory.element.hidden,false,'memory entry appears when the engine is available');
 const ops=[];
 let active=true;
 const panels=context.window.AideAssistantMemory.create({translate:x=>x,valid:()=>active,session:()=>'assistant',engine:()=>'mixsoul',
   api:async(id,q)=>{ops.push(q);return {storage:{records:0,limit:20,queueDepth:0},total:0,records:[]};}});
 await panels.sync();
 const dialog=panels.element.children[1], tabs=dialog.children[1], [emotions,memories]=tabs.children;
 panels.entry.onclick();await tick();
 assert.equal(emotions.attrs['aria-pressed'],'true');
 assert.equal(ops[1].kind,'emotion');
 memories.onclick();await tick();
 assert.equal(memories.attrs['aria-pressed'],'true');
 assert.equal(ops[2].kind,undefined);
 assert(ops.every(q=>q.operation==='status'||q.operation==='list'));
 active=false;await panels.sync();
 assert.equal(panels.entry.hidden,true);assert.equal(dialog.open,false);
 console.log('PASS feelings and memory: two views, no builtin requests, bounded status probe, read-only opening, and invalidated session closes');
})().catch(e=>{console.error(e);process.exitCode=1});
