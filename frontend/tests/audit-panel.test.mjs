import {test} from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import {parse,compileScript} from '@vue/compiler-sfc'
import ts from 'typescript'
import * as Vue from 'vue'
import * as auditUtilities from '../src/utils/audit.ts'
const filename=new URL('../src/components/common/OperationAuditPanel.vue',import.meta.url)
const compiled=compileScript(parse(fs.readFileSync(filename,'utf8'),{filename:filename.pathname}).descriptor,{id:'audit-panel-test',genDefaultAs:'component'})
const code=ts.transpileModule(compiled.content,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText
const flush=async()=>{await new Promise(resolve=>setImmediate(resolve));await Vue.nextTick()}
const settle=async()=>{await new Promise(resolve=>setTimeout(resolve,280));await flush()}
function mount(api){
 const scope=Vue.reactive({businessId:'cyan',envId:'dev'}),auth=Vue.reactive({accessKey:'current'})
 const require=name=>name==='vue'?Vue:name.endsWith('.vue')?{default:{}}:name.endsWith('/audit')?name.includes('/api/')?{auditApi:api}:auditUtilities:name.endsWith('/endpoints')?{envApi:{namespaces:async()=>[]}}:name.endsWith('/scope')?{useScopeStore:()=>scope}:name.endsWith('/auth')?{useAuthStore:()=>auth}:name.endsWith('/business')?{businessMeta:id=>({name:id})}:(()=>{throw Error('unexpected import '+name)})()
 const component=new Function('require','module','exports',code+'\nreturn component')(require,{exports:{}},{})
 component.render=()=>null
 const renderer=Vue.createRenderer({createElement:tag=>({tag,children:[]}),createText:text=>({text}),createComment:text=>({text}),setText:(node,text)=>node.text=text,setElementText:(node,text)=>node.text=text,insert(node,parent){parent.children??=[];parent.children.push(node);node.parent=parent},remove(node){if(node.parent)node.parent.children=node.parent.children.filter(x=>x!==node)},parentNode:node=>node.parent,nextSibling:()=>null,patchProp:()=>{}})
 const app=renderer.createApp(component);app.mount({children:[]});return {app,vm:app._instance.setupState,scope}
}
test('audit paging reuses the same snapshot and filters start a new scoped query',async()=>{
 const calls=[],api={async query(input){calls.push(input);return {entries:[{actor:'admin'}],total:40,asOf:'2026-11-12T03:00:00Z'}}};const {app,vm}=mount(api)
 try{await flush();assert.equal(calls[0].business,'cyan');assert.equal(calls[0].environment,'dev');assert.equal(calls[0].event,'operation');vm.goPage(2);await flush();assert.equal(calls[1].end,'2026-11-12T03:00:00Z');assert.equal(calls[1].page,2);vm.actor='another';await settle();assert.equal(calls[2].actor,'another');assert.equal(calls[2].page,1);assert.equal(calls[2].end,'')}finally{app.unmount()}
})
test('old audit responses cannot expose rows after switching business or namespace scope',async()=>{
 let finishOld;const api={query(input){if(input.business==='cyan')return new Promise(resolve=>finishOld=resolve);return Promise.resolve({entries:[{actor:'gold-auditor'}],total:1,asOf:'2026-11-12T03:00:00Z'})}};const {app,vm,scope}=mount(api)
 try{scope.businessId='gold';finishOld({entries:[{actor:'cyan-private'}],total:1,asOf:'2026-11-12T03:00:00Z'});await flush();assert.deepEqual(vm.rows,[]);await settle();assert.equal(vm.rows[0].actor,'gold-auditor')}finally{app.unmount()}
})
test('an incomplete custom audit window reports an error without issuing a broad query',async()=>{
 let count=0;const {app,vm}=mount({async query(){count++;return {entries:[],total:0,asOf:'2026-11-12T03:00:00Z'}}})
 try{await flush();vm.range='custom';await settle();assert.equal(count,1);assert.ok(vm.error);assert.equal(vm.busy,false)}finally{app.unmount()}
})
