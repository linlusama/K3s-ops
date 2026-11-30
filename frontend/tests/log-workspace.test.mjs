import {test} from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import {parse,compileScript} from '@vue/compiler-sfc'
import ts from 'typescript'
import * as Vue from 'vue'
import * as presentation from '../src/utils/logPresentation.ts'
import * as navigation from '../src/utils/workspaceUX.ts'
import * as instances from '../src/utils/instanceLogs.ts'
import * as time from '../src/utils/logTimeRange.ts'
import * as logQuery from '../src/utils/logQuery.ts'

const entry=(id,level,timestamp,fields={})=>({id,level,timestamp,namespace:'test-b',workload:'api',pod:'api-pod',container:'business',message:'request finished',raw:'request finished',fields,line:1,endLine:1,before:[],after:[],truncated:false})
test('returned-record histogram never invents missing timestamps or full-range totals',()=>{
 const entries=[entry('a','INFO','2026-11-17T00:00:00Z'),entry('b','WARN','2026-11-17T00:01:00Z'),entry('c','FATAL','2026-11-17T00:01:00Z'),entry('d','UNKNOWN','invalid')]
 const graph=presentation.logHistogram(entries,8)
 assert.equal(graph.timed,3);assert.equal(graph.buckets.reduce((n,b)=>n+b.total,0),3)
 assert.equal(graph.buckets[0].info,1);assert.equal(graph.buckets.at(-1).warn,1);assert.equal(graph.buckets.at(-1).error,1)
 assert.equal(presentation.logHistogram([]).buckets.length,0)
 const same=presentation.logHistogram([entry('a','DEBUG','2026-11-17T00:00:00Z')]);assert.ok(same.end>same.start);assert.equal(same.buckets.reduce((n,b)=>n+b.other,0),1)
})
test('field percentages describe returned rows and preserve authoritative Pod metadata',()=>{
 const rows=[entry('a','INFO','',{pod:'spoofed','trace_id':'trace-a',orderId:'1'}),entry('b','WARN','',{})]
 assert.equal(presentation.logFieldValue(rows[0],'pod'),'api-pod');assert.equal(presentation.logFieldValue(rows[0],'traceId'),'trace-a')
 const fields=presentation.logFieldSummary(rows);assert.equal(fields.find(f=>f.key==='orderId').percent,50);assert.equal(fields.find(f=>f.key==='pod').percent,100)
 assert.deepEqual(presentation.logFieldSummary([]),[]);assert.equal(presentation.logTimestamp('invalid'),'无时间');assert.match(presentation.logTimestamp('2026-11-17T00:00:00.123Z'),/\.123$/)
})

const scope={ns:'test-b',range:'1h',environment:'test-b',business:'gold'}
const source={key:'test-b/deployment/api',namespace:'test-b',kind:'deployment',name:'api',business:'gold',pods:[{name:'api-pod',containers:['business','sidecar']}]}
const flush=async()=>{await new Promise(resolve=>setImmediate(resolve));await Vue.nextTick()}
const renderer=Vue.createRenderer({createElement:tag=>({tag,children:[]}),createText:text=>({text}),createComment:text=>({text}),setText:(n,t)=>n.text=t,setElementText:(n,t)=>n.text=t,insert(n,p){p.children??=[];p.children.push(n);n.parent=p},remove(n){if(n.parent)n.parent.children=n.parent.children.filter(x=>x!==n)},parentNode:n=>n.parent,nextSibling:()=>null,patchProp:()=>{}})
function mount(name,props,bindings){
 const filename=new URL('../src/components/'+name,import.meta.url),compiled=compileScript(parse(fs.readFileSync(filename,'utf8'),{filename:filename.pathname}).descriptor,{id:'log-workspace-test',genDefaultAs:'component'})
 const code=ts.transpileModule(compiled.content,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText
 const focus=Vue.ref(false),route=Vue.reactive({query:{}}),require=name=>name==='vue'?Vue:name==='vue-router'?{useRoute:()=>route,useRouter:()=>({resolve:()=>({href:'/observability?tab=logs'})})}:name.endsWith('.vue')?{default:{}}:name.endsWith('/observability')?{observationApi:bindings}:name.endsWith('/endpoints')?{podApi:bindings}:name.endsWith('/auth')?{useAuthStore:()=>({can:()=>true,accessKey:'stable'})}:name.endsWith('/scope')?{useScopeStore:()=>({envId:'test-b',businessId:'gold'})}:name.endsWith('/logWorkspace')?{useLogWorkspaceFocus:()=>focus}:name.endsWith('/logPresentation')?presentation:name.endsWith('/workspaceUX')?navigation:name.endsWith('/instanceLogs')?instances:name.endsWith('/logTimeRange')?time:name.endsWith('/logQuery')?logQuery:name.endsWith('/clipboard')?{copyText:async()=>{}}:(()=>{throw Error('Unexpected dependency '+name)})()
 const component=new Function('require','module','exports',code+'\nreturn component')(require,{exports:{}},{})
 component.render=()=>null;const events=[],reactiveProps=Vue.reactive(props),app=renderer.createApp({render:()=>Vue.h(component,{...reactiveProps,onLogs:value=>events.push(value),onPauseFollowing:()=>{events.push({type:'pauseFollowing'});reactiveProps.following=false}})});app.mount({children:[]})
 return {app,props:reactiveProps,vm:app._instance.subTree.component.setupState,focus,route,events}
}
const result={entries:[],matched:0,scannedLines:100,sources:1,successfulSources:1,warnings:[],complete:true,scanLimited:false,resultLimited:false,range:'1h',previous:false,queriedAt:new Date().toISOString()}
test('focus mode and repeated parent renders preserve search state without refetching logs',async()=>{
 let sources=0,queries=0
 const api={async logSources(){sources++;return {sources:[source]}},async logs(){queries++;return {...result,entries:[entry('a','INFO',new Date().toISOString())]}}}
 const {app,props,vm,focus}=mount('observability/LogSearch.vue',{scope:{...scope},workspace:true,allowFocus:true},api)
 try{
  await flush();vm.source=source.key;await flush();vm.keyword='failed';await vm.search();assert.equal(queries,1);assert.equal(vm.queryOpen,false)
  vm.toggleFocus();assert.equal(focus.value,true);await flush();assert.equal(vm.queryOpen,false);vm.toggleFocus();assert.equal(focus.value,false);await flush();assert.equal(vm.queryOpen,false)
  for(let i=0;i<3;i++){props.scope={...scope};await flush()}
  assert.equal(vm.keyword,'failed');assert.equal(vm.result.scannedLines,100);assert.equal(sources,1);assert.equal(queries,1)
  vm.filterField('orderId','42');assert.equal(vm.queryOpen,true);assert.equal(vm.advancedOpen,true);assert.equal(vm.dirty,true);assert.equal(queries,1)
 }finally{app.unmount()}
})
test('stopping a search ignores a late result and preserves the explicit stopped state',async()=>{
 let resolve,signal
 const {app,vm}=mount('observability/LogSearch.vue',{scope:{...scope}}, {async logSources(){return {sources:[source]}},logs(s,o,abort){signal=abort;return new Promise(r=>resolve=r)}})
 try{
  await flush();vm.source=source.key;await flush();const pending=vm.search();assert.equal(vm.busy,true);vm.stopSearch();assert.equal(signal.aborted,true)
  resolve(result);await pending;assert.equal(vm.result,null);assert.equal(vm.busy,false);assert.match(vm.error,/已停止/)
 }finally{app.unmount()}
})
test('record details open the exact queried instance snapshot rather than changed form values',async()=>{
 const {app,vm,events}=mount('observability/LogSearch.vue',{scope:{...scope}},{async logSources(){return {sources:[source]}},async logs(){return {...result,timeWindow:{range:'1h',start:new Date(Date.now()-3600000).toISOString()}}}})
 try{
  await flush();vm.source=source.key;await flush();vm.pod='api-pod';await flush();vm.container='business';vm.previous=true;await flush();await vm.search();assert.ok(vm.result,'query failed: '+vm.error)
  const saved=vm.queriedOptions;vm.pod='changed-pod';await flush();vm.container='sidecar';vm.inspect(entry('a','ERROR',new Date().toISOString()));assert.ok(vm.selected);assert.ok(vm.queriedOptions);vm.inspectInstance()
  const event=events[0]
  assert.equal(event.pod,'api-pod');assert.equal(event.container,'business');assert.equal(event.previous,true);assert.equal(saved.pod,'api-pod')
 }finally{app.unmount()}
})
test('raw instance workspace preserves the chosen Pod, container and previous run through focus changes',async()=>{
 const calls=[],selection={container:'business',range:'custom',start:new Date(Date.now()-600000).toISOString(),end:new Date(Date.now()-1000).toISOString(),previous:true}
 const {app,vm,focus}=mount('pods/LogViewer.vue',{ns:'test-b',pod:'api-pod',selection,workspace:true,allowFocus:true},{async detail(ns,pod){calls.push(['detail',ns,pod]);return {pod:{containers:[{name:'business'},{name:'sidecar'}]}}},async logs(ns,pod,options){calls.push(['logs',ns,pod,options]);return {lines:['2026-11-17T00:00:00Z INFO retained log'],truncated:false}}})
 try{
  await flush();await flush();assert.equal(vm.container,'business');assert.equal(vm.previous,true);assert.equal(vm.range,'custom');assert.equal(calls.filter(c=>c[0]==='logs').length,1)
  vm.toggleFocus();assert.equal(focus.value,true);await flush();assert.equal(calls.filter(c=>c[0]==='logs').length,1)
  assert.equal(calls[1][2],'api-pod');assert.equal(calls[1][3].container,'business');assert.equal(calls[1][3].previous,true);assert.equal(vm.rendered[0].level,'INFO')
 }finally{app.unmount()}
})

const populated={...result,entries:[entry('a','INFO',new Date().toISOString())]}
test('automatic refresh uses the selected filters and waits for each interval after completion',async t=>{
 t.mock.timers.enable({apis:['setTimeout']});const calls=[]
 const {app,vm,props}=mount('observability/LogSearch.vue',{scope:{...scope},workspace:true},{async logSources(){return {sources:[source]}},async logs(s,o){calls.push({scope:{...s},options:structuredClone(o)});return populated}})
 try{
  await flush();vm.source=source.key;await flush();vm.pod='api-pod';await flush();vm.container='business';vm.keyword='timeout';vm.level='ERROR';vm.addField('orderId','42');await vm.search()
  vm.refreshInterval='5';await flush();vm.startRefresh();await flush();assert.equal(calls.length,2);assert.equal(vm.autoRefreshing,true)
  assert.equal(calls[1].scope.ns,'test-b');assert.equal(calls[1].options.source,source.key);assert.equal(calls[1].options.pod,'api-pod');assert.equal(calls[1].options.container,'business');assert.equal(calls[1].options.keyword,'timeout');assert.equal(calls[1].options.level,'ERROR');assert.equal(calls[1].options.fields[0].value,'42')
  props.scope={...scope};await flush();assert.equal(vm.autoRefreshing,true);assert.equal(calls.length,2)
  t.mock.timers.tick(4999);await flush();assert.equal(calls.length,2);t.mock.timers.tick(1);await flush();assert.equal(calls.length,3)
  vm.pauseRefresh();t.mock.timers.tick(60000);await flush();assert.equal(calls.length,3);assert.equal(vm.autoRefreshing,false);assert.equal(vm.result.entries.length,1)
 }finally{app.unmount();t.mock.timers.reset()}
})
test('scroll pause aborts an in-flight refresh and rejects late data without clearing the visible result',async t=>{
 t.mock.timers.enable({apis:['setTimeout']});let calls=0,resolve,signal
 const {app,vm}=mount('observability/LogSearch.vue',{scope:{...scope},workspace:true},{async logSources(){return {sources:[source]}},async logs(s,o,abort){calls++;if(calls===1)return populated;signal=abort;return new Promise(r=>resolve=r)}})
 try{
  await flush();vm.source=source.key;await flush();await vm.search();const shown=vm.result
  vm.startRefresh();await flush();assert.equal(calls,2);assert.equal(vm.busy,true)
  t.mock.timers.tick(60000);await flush();assert.equal(calls,2,'pending requests cannot overlap')
  vm.pauseRefresh('scroll');assert.equal(signal.aborted,true);assert.equal(vm.busy,false);assert.equal(vm.autoRefreshing,false);assert.equal(vm.result,shown);assert.equal(vm.refreshPause,'scroll')
  resolve({...populated,entries:[entry('late','ERROR',new Date().toISOString())]});await flush();t.mock.timers.tick(60000);await flush();assert.equal(vm.result,shown);assert.equal(calls,2)
  vm.startRefresh();await flush();assert.equal(calls,3);resolve({...populated,entries:[entry('resumed','INFO',new Date().toISOString())]});await flush();assert.equal(vm.result.entries[0].id,'resumed')
  app.unmount();t.mock.timers.tick(60000);await flush();assert.equal(calls,3)
 }finally{if(app._instance)app.unmount();t.mock.timers.reset()}
})
test('editing a filter or opening a record pauses refresh, and failures retain the last successful logs',async t=>{
 t.mock.timers.enable({apis:['setTimeout']});let calls=0,fail=false
 const {app,vm}=mount('observability/LogSearch.vue',{scope:{...scope}},{async logSources(){return {sources:[source]}},async logs(){calls++;if(fail)throw Error('temporary backend failure');return populated}})
 try{
  await flush();vm.source=source.key;await flush();await vm.search();vm.startRefresh();await flush();vm.keyword='changed';assert.equal(vm.autoRefreshing,false);assert.equal(vm.refreshPause,'filters')
  t.mock.timers.tick(60000);await flush();assert.equal(calls,2)
  vm.startRefresh();await flush();vm.inspect(vm.result.entries[0]);assert.equal(vm.autoRefreshing,false);assert.equal(vm.refreshPause,'inspect');vm.selected=null
  const shown=vm.result;fail=true;vm.startRefresh();await flush();assert.equal(vm.autoRefreshing,false);assert.equal(vm.refreshPause,'error');assert.equal(vm.result,shown);assert.match(vm.error,/temporary backend failure/)
  const stopped=calls;t.mock.timers.tick(60000);await flush();assert.equal(calls,stopped)
 }finally{app.unmount();t.mock.timers.reset()}
})
test('fixed historical ranges and previous runs cannot silently become live queries',async()=>{
 let calls=0
 const {app,vm}=mount('observability/LogSearch.vue',{scope:{...scope}},{async logSources(){return {sources:[source]}},async logs(){calls++;return populated}})
 try{
  await flush();vm.source=source.key;await flush();await vm.search();vm.previous=true;await flush();vm.startRefresh();assert.equal(vm.autoRefreshing,false);assert.equal(calls,1)
  vm.previous=false;vm.timeRange='custom';await flush();vm.startRefresh();assert.equal(vm.autoRefreshing,false);assert.equal(calls,1)
 }finally{app.unmount()}
})
test('following logs moves to the latest page, and scroll, wheel, touch and keyboard pause without moving the viewport',async()=>{
 const rows=Array.from({length:160},(_,i)=>entry(String(i),'INFO',new Date(Date.now()-i*1000).toISOString()))
 const {app,props,vm,events}=mount('observability/LogResults.vue',{result:{...populated,entries:rows},keyword:'',following:false,liveResult:true},{})
 const box=Vue.markRaw({scrollTop:0,scrollHeight:1000})
 try{
  vm.scroll=box;props.following=true;await flush();assert.equal(vm.page,2);assert.equal(vm.ascending,true);assert.equal(box.scrollTop,1000)
  box.scrollTop=600;vm.onScroll();await flush();assert.equal(props.following,false);assert.equal(box.scrollTop,600);assert.equal(events.length,1)
  props.result={...populated,entries:rows};await flush();assert.equal(box.scrollTop,600,'late live renders cannot reset paused position')
  props.following=true;await flush();vm.onWheel({deltaY:-1});await flush();assert.equal(props.following,false)
  props.following=true;await flush();vm.onTouchStart({touches:[{clientY:100}]});vm.onTouchMove({touches:[{clientY:150}]});await flush();assert.equal(props.following,false)
  props.following=true;await flush();vm.onKey({key:'PageUp'});await flush();assert.equal(props.following,false);assert.equal(events.length,4)
 }finally{app.unmount()}
})
test('histogram time labels align with the true time extent and stay unambiguous across midnight',()=>{
 const start=new Date('2026-11-17T23:58:00').getTime(),end=new Date('2026-11-18T00:10:00').getTime(),ticks=presentation.logHistogramTicks(start,end)
 assert.equal(ticks.length,7);assert.equal(ticks[0].percent,0);assert.equal(ticks.at(-1).percent,100);assert.equal(ticks[3].percent,50)
 assert.equal(Date.parse(ticks[0].datetime),start);assert.equal(Date.parse(ticks.at(-1).datetime),end);assert.equal(ticks[0].label,'11-17 23:58:00');assert.equal(ticks.at(-1).label,'11-18 00:10:00')
 assert.deepEqual(presentation.logHistogramTicks(0,0),[]);assert.deepEqual(presentation.logHistogramTicks(NaN,end),[])
})
