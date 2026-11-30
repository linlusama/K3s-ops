import {test} from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import {parse,compileScript} from '@vue/compiler-sfc'
import ts from 'typescript'
import * as Vue from 'vue'
import {directoryTarget} from '../src/utils/directoryEntries.ts'
const filename=new URL('../src/components/common/DirectoryEntryEditor.vue',import.meta.url),compiled=compileScript(parse(fs.readFileSync(filename,'utf8'),{filename:filename.pathname}).descriptor,{id:'directory-edit-test',genDefaultAs:'component'})
const code=ts.transpileModule(compiled.content,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText
const flush=async()=>{await new Promise(resolve=>setImmediate(resolve));await Vue.nextTick()}
const service={name:'api',namespace:'dev',workloads:['deployment/api'],entries:[],category:'backend'}
const info={namespace:'dev',kind:'deployment',name:'api',displayName:'',code:'',category:'',purpose:'',business:'gold',explicitBusiness:'gold',automaticBusiness:'gold',groups:['gold','cyan'],revision:'original'}
function mount(api){
 const require=name=>name==='vue'?Vue:name.endsWith('.vue')?{default:{}}:name.endsWith('/directory')?{directoryApi:api}:name.endsWith('/directoryEntries')?{directoryTarget}:name.endsWith('/resourceIdentity')?{resourceIdentity:name=>({title:name,code:name,purpose:'自动说明'})}:name.endsWith('/business')?{businessGroups:[{id:'gold'},{id:'cyan'}],businessMeta:id=>({name:id})}:name.endsWith('/auth')?{useAuthStore:()=>({can:()=>true})}:name.endsWith('/toast')?{toast:()=>{}}:(()=>{throw Error(name)})()
 const component=new Function('require','module','exports',code+'\nreturn component')(require,{exports:{}},{})
 component.render=()=>null
 const renderer=Vue.createRenderer({createElement:tag=>({tag,children:[]}),createText:text=>({text}),createComment:text=>({text}),setText:(node,text)=>node.text=text,setElementText:(node,text)=>node.text=text,insert(node,parent){parent.children??=[];parent.children.push(node);node.parent=parent},remove(node){if(node.parent)node.parent.children=node.parent.children.filter(x=>x!==node)},parentNode:node=>node.parent,nextSibling:()=>null,patchProp:()=>{}})
 const app=renderer.createApp(component,{service});app.mount({children:[]});return {app,vm:app._instance.setupState}
}
test('editing ownership preserves automatic presentation fields and prevents duplicate saves',async()=>{
 let finish,saves=0,payload;const {app,vm}=mount({async read(){return info},save(_,input){saves++;payload=input;return new Promise(resolve=>finish=()=>resolve({...info,...input}))}})
 try{await flush();assert.equal(vm.form.displayName,'api');assert.equal(vm.changed,false);vm.form.business='cyan';const first=vm.save();await vm.save();assert.equal(saves,1);assert.equal(payload.displayName,'');assert.equal(payload.code,'');assert.equal(payload.purpose,'');assert.equal(payload.revision,'original');finish();await first}finally{app.unmount()}
})
test('a stale save reports the conflict and retains user edits for review',async()=>{
 const {app,vm}=mount({async read(){return info},async save(){throw Error('目录信息已变化，请重新读取')}})
 try{await flush();vm.form.displayName='我的新名称';await vm.save();assert.equal(vm.form.displayName,'我的新名称');assert.match(vm.error,/已变化/);assert.equal(vm.busy,false)}finally{app.unmount()}
})
