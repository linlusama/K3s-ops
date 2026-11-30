import {test} from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import {parse,compileScript} from '@vue/compiler-sfc'
import ts from 'typescript'
import * as Vue from 'vue'

// Execute the real component setup and lifecycle with Vue's in-memory renderer.
// API calls are mocked; no browser, Kubernetes or real user data is involved.
const filename=new URL('../src/components/common/ApplicationEnvironmentPanel.vue',import.meta.url)
const compiled=compileScript(parse(fs.readFileSync(filename,'utf8'),{filename:filename.pathname}).descriptor,{id:'environment-recovery-test',genDefaultAs:'component'})
const code=ts.transpileModule(compiled.content,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText
const flush=async()=>{await new Promise(resolve=>setImmediate(resolve));await Vue.nextTick()}
const waiting={id:'env-old',state:'verifying',canStopWaiting:true,result:'正在等待新实例就绪',stages:[]}
const target={namespace:'test-b',kind:'deployment',name:'shop-app-web'}
function snapshot(active=waiting,profile='test'){
 return {...target,uid:'workload-uid',revision:'revision-'+profile,business:'gold',editable:true,managed:false,replicas:1,strategy:'Recreate',warnings:[],activeChange:active,
  containers:[{name:'web',image:'same-image',sources:[],variables:[{name:'SPRING_PROFILES_ACTIVE',source:'value',value:profile,inherited:false,masked:false,readOnly:false}]}]}
}
function mount(api){
 const require=name=>name==='vue'?Vue:name.endsWith('.vue')?{default:{}}:name.endsWith('/workloadEnvironment')?{workloadEnvironmentApi:api}:name.endsWith('/releases')?{releaseRequestID:()=>crypto.randomUUID()}:name.endsWith('/auth')?{useAuthStore:()=>({can:()=>false})}:(()=>{throw new Error('Unexpected import '+name)})()
 const component=new Function('require','module','exports',code+'\nreturn component')(require,{exports:{}},{})
 component.render=()=>null
 const renderer=Vue.createRenderer({
  createElement:tag=>({tag,children:[]}),createText:text=>({text}),createComment:text=>({text}),
  setText:(node,text)=>node.text=text,setElementText:(node,text)=>node.text=text,
  insert(node,parent){parent.children??=[];parent.children.push(node);node.parent=parent},
  remove(node){if(node.parent)node.parent.children=node.parent.children.filter(x=>x!==node)},
  parentNode:node=>node.parent,nextSibling:()=>null,patchProp:()=>{},
 })
 const app=renderer.createApp(component,{target});app.mount({children:[]})
 return {app,vm:app._instance.setupState}
}

test('reopening a stuck change allows stopping observation, correcting the profile and saving again',async()=>{
 let active=true,profile='test',saved=false
 const calls=[]
 const api={
  async read(){return snapshot(active?waiting:null,profile)},
  async progress(_,id){return id==='env-old'?waiting:{id,state:'succeeded',result:'已就绪',stages:[],canStopWaiting:false}},
  async stopWaiting(t,id){calls.push(['stop',t,id]);active=false;return {...waiting,state:'cancelled',canStopWaiting:false}},
  async plan(t,input){calls.push(['plan',t,input]);return {namespace:t.namespace,name:t.name,action:input.action,fingerprint:'checked',differences:[],warnings:[]}},
  async submit(t,input){calls.push(['submit',t,input]);profile=input.changes[0].value;saved=true;return {jobId:'env-corrected'}},
 }
 const {app,vm}=mount(api)
 try{
  await flush();assert.equal(vm.busy,true);assert.equal(vm.jobId,'env-old')
  await vm.stopWaiting();assert.equal(vm.busy,false);assert.equal(vm.job.state,'cancelled')
  vm.edit(vm.state.containers[0].variables[0]);vm.editor.value='test_216';vm.stage()
  await vm.preview('save-restart');vm.confirmed=true;await vm.submit()
  assert.equal(saved,true);assert.equal(vm.job.state,'succeeded');assert.equal(vm.state.containers[0].variables[0].value,'test_216')
  const submitted=calls.find(x=>x[0]==='submit')[2]
  assert.equal(submitted.revision,'revision-test');assert.equal(submitted.fingerprint,'checked')
  assert.deepEqual(submitted.changes,[{container:'web',name:'SPRING_PROFILES_ACTIVE',source:'value',value:'test_216'}])
 }finally{app.unmount()}
})

test('an in-flight old progress response cannot relock editing after stop-waiting',async()=>{
 let resolveOld,active=true
 const api={async read(){return snapshot(active?waiting:null)},progress(){return new Promise(resolve=>resolveOld=resolve)},async stopWaiting(){active=false;return {...waiting,state:'cancelled',canStopWaiting:false}}}
 const {app,vm}=mount(api)
 try{
  await flush();assert.equal(vm.job.state,'verifying')
  await vm.stopWaiting();assert.equal(vm.busy,false)
  resolveOld(waiting);await flush()
  assert.equal(vm.busy,false);assert.equal(vm.job.state,'cancelled')
 }finally{app.unmount()}
})

test('read-only progress does not allow the component to request stop-waiting',async()=>{
 let stops=0
 const readOnly={...waiting,canStopWaiting:false}
 const api={async read(){return snapshot(readOnly)},async progress(){return readOnly},async stopWaiting(){++stops}}
 const {app,vm}=mount(api)
 try{await flush();await vm.stopWaiting();assert.equal(stops,0);assert.equal(vm.busy,true)}finally{app.unmount()}
})


test('inline edit saves directly without a separate bottom editor and converts shared values into an app override',async()=>{
 let saved;const calls=[]
 const shared={...snapshot(null),containers:[{name:'web',image:'same-image',sources:['configmap/shared'],variables:[{name:'SERVICE_URL',source:'configmap',resource:'shared',key:'SERVICE_URL',value:'http://shared',inherited:true,masked:false,readOnly:false}]}]}
 const api={async read(){return shared},async plan(t,input){calls.push(['plan',t,input]);return {namespace:t.namespace,name:t.name,action:input.action,fingerprint:'checked',differences:[],warnings:[]}},async submit(t,input){saved=input;return {jobId:'env-inline-saved'}},async progress(){return {id:'env-inline-saved',state:'succeeded',result:'saved',stages:[],canStopWaiting:false,configurationApplied:true,instancesReady:true}}}
 const {app,vm}=mount(api)
 try{await flush();vm.edit(vm.state.containers[0].variables[0]);assert.equal(vm.editor.source,'value');vm.editor.value='http://this-app';await vm.preview('save-restart');assert.equal(vm.editor,undefined);assert.deepEqual(calls[0][2].changes,[{container:'web',name:'SERVICE_URL',source:'value',value:'http://this-app'}]);vm.confirmed=true;await vm.submit();assert.equal(saved.changes[0].value,'http://this-app')}finally{app.unmount()}
})

test('a failed preflight keeps the unsaved values available to correct and retry',async()=>{
 const api={async read(){return snapshot(null)},async plan(t,input){return {namespace:t.namespace,name:t.name,action:input.action,fingerprint:'checked',differences:[],warnings:[]}},async submit(){return {jobId:'failed-before-writing'}},async progress(){return {id:'failed-before-writing',state:'failed_preflight',result:'configuration changed',stages:[],canStopWaiting:false,configurationApplied:false,instancesReady:false}}}
 const {app,vm}=mount(api)
 try{await flush();vm.edit(vm.state.containers[0].variables[0]);vm.editor.value='new-profile';await vm.preview('save-restart');vm.confirmed=true;await vm.submit();assert.equal(vm.busy,false);assert.equal(vm.changes[0].value,'new-profile');assert.equal(vm.plan,undefined)}finally{app.unmount()}
})

test('a generated Nacos credential can be edited using its reference without exposing its value',async()=>{
 const data=snapshot(null);data.containers[0].variables=[{name:'NACOS_USERNAME',source:'secret',resource:'shared-nacos',key:'username',inherited:false,masked:true,generated:true}]
 const {app,vm}=mount({async read(){return data}})
 try{
  await flush()
  vm.edit(vm.state.containers[0].variables[0])
  assert.equal(vm.editor.source,'secret')
  assert.equal(vm.editor.resource,'shared-nacos')
  assert.equal(vm.editor.value,'')
  vm.editor.resource='app-nacos'
  vm.stage()
  assert.deepEqual(vm.changes,[{container:'web',name:'NACOS_USERNAME',source:'secret',resource:'app-nacos',key:'username'}])
 }finally{app.unmount()}
})
