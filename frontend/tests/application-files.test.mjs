import {test} from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import {parse,compileScript} from '@vue/compiler-sfc'
import ts from 'typescript'
import * as Vue from 'vue'

const filename=new URL('../src/components/common/ApplicationFilesPanel.vue',import.meta.url)
const compiled=compileScript(parse(fs.readFileSync(filename,'utf8'),{filename:filename.pathname}).descriptor,{id:'application-files-test',genDefaultAs:'component'})
const code=ts.transpileModule(compiled.content,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText
const flush=async()=>{await new Promise(resolve=>setImmediate(resolve));await Vue.nextTick()}
const target={namespace:'test-b',kind:'deployment',name:'cyan-api'}
const file=(id='config')=>({id,name:id+'.yaml',source:'config',kind:'ConfigMap',resource:'app-config',language:'yaml',usages:['app · /etc/app/'+id+'.yaml'],available:true})
const inventory=(t,source='config',files=[file(t.namespace)])=>({...t,uid:t.namespace+'-uid',source,readAt:'2026-11-16T00:00:00Z',files,warnings:[]})
const body=id=>({id,name:id+'.yaml',language:'yaml',content:'port: 8080\nnamespace: '+id,readAt:'2026-11-16T00:00:00Z',redacted:false,truncated:false,notice:'只读'})

function mount(api){
 const require=name=>name==='vue'?Vue:name.endsWith('.vue')?{default:{}}:name.endsWith('/applicationFiles')?{applicationFilesApi:api}:name.endsWith('/endpoints')?{resourceApi:{}}:name.endsWith('/auth')?{useAuthStore:()=>({can:()=>true})}:name.endsWith('/clipboard')?{copyText:async()=>{}}:name.endsWith('/toast')?{toast:()=>{}}:name.endsWith('/format')?{fmtDateTime:x=>x}:(()=>{throw Error('Unexpected import '+name)})()
 const component=new Function('require','module','exports',code+'\nreturn component')(require,{exports:{}},{})
 component.render=()=>null
 const renderer=Vue.createRenderer({createElement:tag=>({tag,children:[]}),createText:text=>({text}),createComment:text=>({text}),setText:(n,v)=>n.text=v,setElementText:(n,v)=>n.text=v,insert(n,p){p.children??=[];p.children.push(n);n.parent=p},remove(n){if(n.parent)n.parent.children=n.parent.children.filter(x=>x!==n)},parentNode:n=>n.parent,nextSibling:()=>null,patchProp:()=>{}})
 const props=Vue.reactive({target:{...target},view:'config'})
 const app=renderer.createApp({render:()=>Vue.h(component,props)});app.mount({children:[]})
 return {app,props,vm:app._instance.subTree.component.setupState}
}

test('changing namespace clears old content immediately and ignores the old read response',async()=>{
 let resolveOld
 const reads=[]
 const api={async list(t,source){return inventory(t,source)},read(t,source,id){reads.push([t.namespace,source,id]);return t.namespace==='test-b'?new Promise(resolve=>resolveOld=resolve):Promise.resolve(body(id))}}
 const {app,props,vm}=mount(api)
 try{
  await flush();assert.equal(vm.reading,true)
  props.target={...target,namespace:'dev'};await flush();await flush()
  assert.equal(vm.content.id,'dev');assert.equal(vm.canExport,true)
  resolveOld(body('test-b'));await flush();assert.equal(vm.content.id,'dev')
  assert.deepEqual(reads,[['test-b','config','test-b'],['dev','config','dev']])
 }finally{app.unmount()}
})

test('parent refreshes do not continuously reload the same application file',async()=>{
 let loads=0,reads=0
 const api={async list(t,s){loads++;return inventory(t,s)},async read(t,s,id){reads++;return body(id)}}
 const {app,props,vm}=mount(api)
 try{
  await flush();await flush();assert.equal(vm.content.id,'test-b')
  for(let i=0;i<4;i++){props.target={...target};await flush()}
  assert.equal(loads,1);assert.equal(reads,1)
  await vm.load();await flush();assert.equal(loads,2);assert.equal(reads,2)
 }finally{app.unmount()}
})

test('switching between runtime and template prevents exporting an old file during loading',async()=>{
 let resolveTemplate
 const api={async list(t,s){return inventory(t,s,[{...file(s),source:s}])},read(t,s,id){return s==='template'?new Promise(resolve=>resolveTemplate=resolve):Promise.resolve(body(id))}}
 const {app,vm}=mount(api)
 try{
  await flush();await flush();assert.equal(vm.canExport,true)
  vm.changeSource('template');assert.equal(vm.content,undefined);assert.equal(vm.canExport,false)
  await flush();resolveTemplate(body('template'));await flush();assert.equal(vm.content.id,'template')
  assert.equal(vm.source,'template');assert.equal(vm.canExport,true)
 }finally{app.unmount()}
})

test('restricted files do not issue a content request and metadata search includes mounted paths',async()=>{
 let reads=0
 const restricted={...file('secret'),kind:'Secret',available:false,reason:'没有此配置源的权限'}
 const api={async list(t,s){return inventory(t,s,[file('app'),restricted])},async read(t,s,id){reads++;return body(id)}}
 const {app,vm}=mount(api)
 try{
  await flush();await flush();assert.equal(reads,1)
  vm.query='/etc/app/secret.yaml';assert.equal(vm.filtered.length,1)
  await vm.choose(restricted);assert.equal(reads,1);assert.equal(vm.canExport,false);assert.match(vm.fileError,/权限/)
 }finally{app.unmount()}
})

test('a failed refresh removes previously displayed content and keeps a usable retry state',async()=>{
 let fail=false
 const api={async list(t,s){if(fail)throw Error('暂时无法连接');return inventory(t,s)},async read(t,s,id){return body(id)}}
 const {app,vm}=mount(api)
 try{
  await flush();await flush();assert.equal(vm.canExport,true)
  fail=true;await vm.load();assert.equal(vm.index,undefined);assert.equal(vm.content,undefined);assert.equal(vm.canExport,false);assert.match(vm.error,/无法连接/)
  fail=false;await vm.load();await flush();assert.equal(vm.canExport,true)
 }finally{app.unmount()}
})

test('file search selects the first hit before moving to the next one',async()=>{
 const api={async list(t,s){return inventory(t,s)},async read(t,s,id){return {...body(id),content:'port: 1\nport: 2\n'}}}
 const {app,vm}=mount(api),selections=[]
 try{
  await flush();await flush();vm.code={focus(){},setSelectionRange(start,end){selections.push([start,end])},scrollTop:0}
  vm.find='port';await flush();await vm.jump(1);await vm.jump(1);await vm.jump(1)
  assert.deepEqual(selections,[[0,4],[8,12],[0,4]])
  vm.find='[.*';await flush();assert.equal(vm.matches.length,0)
 }finally{app.unmount()}
})
