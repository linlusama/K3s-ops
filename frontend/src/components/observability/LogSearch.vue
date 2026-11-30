<script setup lang="ts">
import SearchField from '../common/SearchField.vue'
import {computed,onMounted,onUnmounted,ref,watch,nextTick,useId} from 'vue'
import {useRoute} from 'vue-router'
import {observationApi,type ObservationScope,type LogSource,type LogEntry,type LogFieldFilter,type LogQueryResult,type LogQueryOptions} from '../../api/observability'
import {useAuthStore} from '../../stores/auth'
import {logTimestamp} from '../../utils/logPresentation'
import {highlightLog} from '../../utils/logQuery'
import {logLocation,logTargetFromQuery,type LogNavigation} from '../../utils/workspaceUX'
import OpsSelect from '../common/OpsSelect.vue'
import {copyText} from '../../utils/clipboard'
import LogTimeRange from '../pods/LogTimeRange.vue'
import {logTimeSelection,localDateTimeInput,type LogRange} from '../../utils/logTimeRange'
import OpsIcon from '../common/OpsIcon.vue'
import DetailDrawer from '../common/DetailDrawer.vue'
import LogResults from './LogResults.vue'
import LogExportDialog,{type LogExportTarget} from './LogExportDialog.vue'
import {useLogWorkspaceFocus} from '../../composables/logWorkspace'
import {instanceLogForRecord,type InstanceLogNavigation} from '../../utils/instanceLogs'

const props=defineProps<{scope:ObservationScope;target?:LogNavigation;workspace?:boolean;allowFocus?:boolean}>()
const emit=defineEmits<{logs:[target:InstanceLogNavigation]}>()
const knownFieldsId=useId()
const route=useRoute(),auth=useAuthStore(),canRead=computed(()=>auth.can('logs.read'))
const sources=ref<LogSource[]>([]),source=ref(''),pod=ref(''),container=ref('')
const keyword=ref(''),traceId=ref(''),level=ref(''),previous=ref(false),fields=ref<LogFieldFilter[]>([])
const timeRange=ref<LogRange>(props.scope.range),start=ref(''),end=ref(''),selectedTime=computed(()=>logTimeSelection(timeRange.value,start.value,end.value))
const loadingSources=ref(false),busy=ref(false),sourceError=ref(''),error=ref(''),result=ref<LogQueryResult|null>(null)
const selected=ref<LogEntry|null>(null),fieldSearch=ref(''),copyState=ref(''),lastQuery=ref(''),lastKeyword=ref('')
const queriedOptions=ref<LogQueryOptions|null>(null)
const queriedScope=computed(()=>{const o=queriedOptions.value,s=sources.value.find(item=>item.key===o?.source);return [s?.namespace,s?.name,o?.pod||'全部实例',o?.container,o?.previous?'上次运行':''].filter(Boolean).join(' · ')})
const navigationQuery=computed(()=>props.target?logLocation(props.target).query:route.query)
const origin=ref<ReturnType<typeof logTargetFromQuery>|null>(null),contextOnly=ref(false),exactEmpty=ref(false),missingPod=ref('')
let sourceRequest=0,queryRequest=0,navigationRequest=0,disposed=false,queryAbort:AbortController|undefined
const chosen=computed(()=>sources.value.find(s=>s.key===source.value))
const sourceOptions=computed(()=>[{value:'',label:'选择应用，也可输入名称搜索'},...sources.value.map(s=>({value:s.key,label:s.name,description:s.namespace+' · '+s.kind+' · '+s.pods.length+' 个实例'}))])
const podOptions=computed(()=>[{value:'',label:'全部实例'},...(missingPod.value?[{value:missingPod.value,label:missingPod.value+' · 原实例不可用'}]:[]),...(chosen.value?.pods||[]).map(p=>({value:p.name,label:p.name}))])
const containerOptions=computed(()=>[{value:'',label:'全部业务容器'},...[...new Set((chosen.value?.pods||[]).filter(p=>!pod.value||p.name===pod.value).flatMap(p=>p.containers))].map(name=>({value:name,label:name}))])
const options=computed(()=>({source:source.value,pod:pod.value,container:container.value,keyword:keyword.value.trim(),traceId:contextOnly.value?'':traceId.value.trim(),level:level.value,fields:fields.value.map(f=>({...f,key:f.key.trim()})),previous:previous.value,range:timeRange.value,start:selectedTime.value.value?.start,end:selectedTime.value.value?.end}))
const canContext=computed(()=>{
 const t=origin.value,w=selectedTime.value.value
 return !!(t?.fromTrace&&t.traceId&&traceId.value.trim()===t.traceId&&source.value===t.source&&pod.value&&pod.value===t.pod&&!missingPod.value&&t.start&&t.end&&w?.start&&w.end&&Math.abs(Date.parse(w.start)-Date.parse(t.start))<1000&&Math.abs(Date.parse(w.end)-Date.parse(t.end))<1000)
})
const contextAvailable=computed(()=>!!(origin.value?.fromTrace&&traceId.value.trim()===origin.value.traceId&&source.value===origin.value.source&&origin.value.start&&origin.value.end&&pod.value&&!missingPod.value&&chosen.value?.pods.some(p=>p.name===pod.value)&&selectedTime.value.value?.start&&selectedTime.value.value.end))
const signature=computed(()=>JSON.stringify(options.value)),dirty=computed(()=>!!result.value&&signature.value!==lastQuery.value)
const advancedOpen=ref(false),workspaceFocus=useLogWorkspaceFocus()
const exportOpen=ref(false)
const exportTarget=computed<LogExportTarget|null>(()=>chosen.value?{namespace:chosen.value.namespace,workload:chosen.value.name,kind:chosen.value.kind,source:source.value,pod:pod.value,container:container.value,previous:previous.value}:null)
const exportFilters=computed(()=>({keyword:keyword.value.trim(),traceId:contextOnly.value?'':traceId.value.trim(),level:level.value,fields:fields.value.map(f=>({...f,key:f.key.trim()}))}))
const focused=computed(()=>!!props.allowFocus&&!!workspaceFocus?.value),queryOpen=ref(true)
let beforeFocusQueryOpen=true
watch(focused,active=>{if(active){beforeFocusQueryOpen=queryOpen.value;if(result.value)queryOpen.value=false}else queryOpen.value=beforeFocusQueryOpen})
function toggleFocus(){if(props.allowFocus&&workspaceFocus)workspaceFocus.value=!workspaceFocus.value}
function workspaceKey(e:KeyboardEvent){if(e.key==='Escape'&&focused.value){e.preventDefault();e.stopPropagation();toggleFocus()}}
const visibleFields=computed(()=>Object.entries(selected.value?.fields||{}).filter(([k,v])=>(k+' '+v).toLowerCase().includes(fieldSearch.value.trim().toLowerCase())).sort(([a],[b])=>a.localeCompare(b)))
const fieldNames=computed(()=>[...new Set(['traceId','userId','orderId','level','logger','requestId',...Object.keys(selected.value?.fields||{}),...(result.value?.entries||[]).flatMap(e=>Object.keys(e.fields))])].slice(0,150))

const autoRefreshing=ref(false),refreshInterval=ref('10'),refreshPause=ref(''),lastResultAuto=ref(false)
const refreshMessages:Record<string,string>={scroll:'查看历史中，自动刷新已暂停',manual:'自动刷新已暂停',filters:'条件已修改，自动刷新已暂停',inspect:'查看明细中，自动刷新已暂停',hidden:'页签已隐藏，自动刷新已暂停',error:'刷新失败，已暂停'}
const refreshDisabled=computed(()=>!canRead.value||!source.value||loadingSources.value||!!sourceError.value||!!selectedTime.value.error||!!missingPod.value||fields.value.some(f=>!f.key.trim())||previous.value||timeRange.value==='custom')
const refreshHint=computed(()=>previous.value?'上次运行的日志不自动刷新':timeRange.value==='custom'?'固定起止时间的日志不自动刷新':autoRefreshing.value?(busy.value?'正在刷新日志…':'自动刷新中 · 向上滚动可暂停'):(refreshMessages[refreshPause.value]||'启动后跟随最新日志'))
let refreshTimer:ReturnType<typeof setTimeout>|undefined,refreshEpoch=0,automaticRequest:number|undefined
function clearRefreshTimer(){if(refreshTimer!==undefined)clearTimeout(refreshTimer);refreshTimer=undefined}
function pauseRefresh(reason='manual'){
 const active=autoRefreshing.value
 autoRefreshing.value=false;++refreshEpoch;clearRefreshTimer()
 if(automaticRequest!==undefined&&automaticRequest===queryRequest){++queryRequest;queryAbort?.abort();busy.value=false}
 automaticRequest=undefined
 if(active)refreshPause.value=reason
}
function scheduleRefresh(epoch:number){
 clearRefreshTimer()
 if(autoRefreshing.value&&epoch===refreshEpoch)refreshTimer=setTimeout(()=>{refreshTimer=undefined;void refreshOnce(epoch)},Number(refreshInterval.value)*1000)
}
async function refreshOnce(epoch:number){
 if(!autoRefreshing.value||epoch!==refreshEpoch||disposed)return
 const ok=await search(false,true)
 if(!autoRefreshing.value||epoch!==refreshEpoch||disposed)return
 if(ok)scheduleRefresh(epoch);else pauseRefresh('error')
}
function startRefresh(){
 if(autoRefreshing.value||refreshDisabled.value||busy.value||selected.value)return
 refreshPause.value='';autoRefreshing.value=true;const epoch=++refreshEpoch
 void refreshOnce(epoch)
}
function toggleQuery(){if(!queryOpen.value)pauseRefresh('filters');queryOpen.value=!queryOpen.value}
function visibilityChanged(){if(document.hidden)pauseRefresh('hidden')}
watch(refreshInterval,()=>{if(autoRefreshing.value&&!busy.value)scheduleRefresh(refreshEpoch)})
onMounted(()=>{if(typeof document!=='undefined')document.addEventListener('visibilitychange',visibilityChanged)})

async function loadSources(){
 pauseRefresh('filters')
 const request=++sourceRequest
 ++navigationRequest
 ++queryRequest;queryAbort?.abort();busy.value=false;result.value=null;selected.value=null;source.value='';sourceError.value='';error.value='';sources.value=[];origin.value=null;missingPod.value='';contextOnly.value=false;exactEmpty.value=false
 if(!canRead.value)return
 loadingSources.value=true
 try{const data=await observationApi.logSources({...props.scope});if(!disposed&&request===sourceRequest){sources.value=data.sources||[];await applyRouteTarget(request)}}
 catch(e){if(!disposed&&request===sourceRequest)sourceError.value=(e as Error).message}
 finally{if(!disposed&&request===sourceRequest)loadingSources.value=false}
}
async function applyRouteTarget(request=sourceRequest){
 pauseRefresh('filters')
 const navigation=++navigationRequest
 ++queryRequest;queryAbort?.abort();busy.value=false;result.value=null;selected.value=null;error.value=''
 source.value='';pod.value='';container.value='';keyword.value='';traceId.value='';level.value='';fields.value=[];previous.value=false
 const target=logTargetFromQuery(navigationQuery.value);origin.value=target;missingPod.value='';contextOnly.value=false;exactEmpty.value=false
 if(target.error){error.value=target.error;return}
 const match=target.source?sources.value.find(s=>s.key===target.source):target.pod?sources.value.find(s=>s.pods.some(p=>p.name===target.pod)):undefined
 if(!match){if(target.source||target.pod)error.value='目标应用或实例不在当前可见范围内，可能已删除或无权访问，请重新选择。';return}
 source.value=match.key
 await nextTick()
 if(disposed||request!==sourceRequest||navigation!==navigationRequest)return
 pod.value=target.pod
 await nextTick()
 if(disposed||request!==sourceRequest||navigation!==navigationRequest)return
 keyword.value=target.keyword;traceId.value=target.traceId||'';level.value=target.level;fields.value=target.fields||[];previous.value=!!target.previous;container.value=target.container||''
 timeRange.value=target.range||props.scope.range;start.value='';end.value=''
 if(target.start&&target.end){timeRange.value='custom';start.value=localDateTimeInput(new Date(target.start));end.value=localDateTimeInput(new Date(target.end))}
 await nextTick()
 if(disposed||request!==sourceRequest||navigation!==navigationRequest)return
 contextOnly.value=!!target.contextOnly
 await nextTick()
 if(disposed||request!==sourceRequest||navigation!==navigationRequest)return
 if(target.pod&&!match.pods.some(p=>p.name===target.pod)){missingPod.value=target.pod;error.value='原实例已被替换或不在当前可读取范围内，节点控制台无法读取它的历史日志。没有切换到其他实例。';return}
 if(target.container&&!(match.pods.filter(p=>!target.pod||p.name===target.pod).some(p=>p.containers.includes(target.container!)))){error.value='原容器不在当前实例内，请重新选择容器。';return}
 if(!disposed&&request===sourceRequest&&navigation===navigationRequest&&target.run)void search(true)
}
async function search(allowContext=false,automatic=false):Promise<boolean>{
 if(!automatic)pauseRefresh()
 if(missingPod.value){error.value='原实例已不可用，请明确选择其他实例后查询。';return false}
 if(!selectedTime.value.value){error.value=selectedTime.value.error;return false}
 if(!source.value){error.value='请先选择需要检索的应用。';return false}
 if(fields.value.some(f=>!f.key.trim())){error.value='请填写字段名，或删除空的键值条件。';return false}
 const request=++queryRequest,navigation=navigationRequest,snapshot={...options.value,fields:options.value.fields.map(f=>({...f}))},scope={...props.scope},sig=signature.value
 queryAbort?.abort();queryAbort=new AbortController();const signal=queryAbort.signal
 if(automatic)automaticRequest=request
 busy.value=true;error.value='';selected.value=null;if(!contextOnly.value)exactEmpty.value=false
 try{const data=await observationApi.logs(scope,snapshot,signal);if(!disposed&&request===queryRequest){lastResultAuto.value=automatic;result.value=data;queriedOptions.value=snapshot;lastQuery.value=sig;lastKeyword.value=snapshot.traceId||snapshot.keyword;if(props.workspace&&!automatic)queryOpen.value=!data.entries.length
  if(allowContext&&!contextOnly.value&&snapshot.traceId&&canContext.value&&data.matched===0&&data.complete!==false&&!data.scanLimited&&!snapshot.keyword&&!snapshot.level&&!snapshot.fields.length){exactEmpty.value=true;contextOnly.value=true;await nextTick();if(!disposed&&navigation===navigationRequest)void search(false)}
  return true
 }return false}
 catch(e){if(!disposed&&request===queryRequest){if(!automatic)result.value=null;error.value=(e as Error).message}return false}
 finally{if(automaticRequest===request)automaticRequest=undefined;if(!disposed&&request===queryRequest)busy.value=false}
}
function setCorrelation(context:boolean){contextOnly.value=context;void search(false)}
function location(){if(selectedTime.value.error)return undefined;const s=chosen.value;if(!s)return props.target?logLocation(props.target):undefined;const o=options.value,linked=!!origin.value?.fromTrace&&traceId.value.trim()===origin.value.traceId&&source.value===origin.value.source&&(contextOnly.value||canContext.value);return logLocation({namespace:s.namespace,kind:s.kind,name:s.name,pod:o.pod,container:o.container,keyword:o.keyword,traceId:traceId.value.trim(),level:o.level,fields:o.fields,previous:o.previous,range:o.range,start:o.start,end:o.end,environment:props.scope.environment,business:props.scope.business,fromTrace:linked,contextOnly:linked&&contextOnly.value})}
defineExpose({location})
function stopSearch(){if(autoRefreshing.value){pauseRefresh();return}++queryRequest;queryAbort?.abort();busy.value=false;result.value=null;error.value='查询已停止，尚未完成所选时间范围的扫描。'}
function addField(key='',value='',operator:LogFieldFilter['operator']='equals'){
 if(fields.value.length>=6)return
 fields.value.push({key,operator,value});advancedOpen.value=true
}
function inspect(entry:LogEntry){pauseRefresh('inspect');selected.value=entry;fieldSearch.value='';copyState.value=''}
function inspectInstance(){if(selected.value&&queriedOptions.value&&result.value)emit('logs',instanceLogForRecord(selected.value,queriedOptions.value,result.value))}
function filterField(key:string,value:string){queryOpen.value=true;addField(key,value);selected.value=null}
async function copyRaw(){
 const text=selected.value?.raw;if(!text)return
 try{
  await copyText(text)
  copyState.value='已复制'
 }catch{copyState.value='复制失败，可选择原文手动复制'}
}
watch(()=>JSON.stringify([props.scope.ns,props.scope.environment,props.scope.business,auth.accessKey,canRead.value]),()=>void loadSources(),{immediate:true})
watch(timeRange,value=>{if(value==='custom'){const now=new Date();if(!start.value)start.value=localDateTimeInput(new Date(now.getTime()-3600000));if(!end.value)end.value=localDateTimeInput(now)}})
watch(()=>props.scope.range,value=>{pauseRefresh('filters');timeRange.value=value;++queryRequest;queryAbort?.abort();busy.value=false;result.value=null;selected.value=null;error.value=''})
watch(()=>JSON.stringify(navigationQuery.value),()=>{if(sources.value.length)void applyRouteTarget()})
watch(source,()=>{pod.value='';container.value='';selected.value=null;result.value=null;contextOnly.value=false;missingPod.value=''})
watch(pod,()=>{container.value='';selected.value=null;contextOnly.value=false;if(pod.value!==missingPod.value)missingPod.value=''})
watch(traceId,()=>{contextOnly.value=false})
watch(()=>fields.value.length,count=>{if(count)advancedOpen.value=true})
watch(signature,()=>{pauseRefresh('filters');++queryRequest;queryAbort?.abort();busy.value=false;error.value=''},{flush:'sync'})
onUnmounted(()=>{pauseRefresh();if(typeof document!=='undefined')document.removeEventListener('visibilitychange',visibilityChanged);disposed=true;++sourceRequest;++queryRequest;++navigationRequest;queryAbort?.abort()})
</script>

<template>
 <div class="log-search" :class="{'workspace-layout':workspace}" @keydown="workspaceKey">
  <div class="log-heading"><div><h2>日志检索</h2><span class="source-badge" :title="result&&!queryOpen?queriedScope:'Pod 控制台日志'"><OpsIcon name="terminal" :size="13"/>{{result&&!queryOpen?queriedScope:'Pod 控制台日志'}}</span></div><div class="workspace-actions"><button v-if="result&&!queryOpen" class="btn compact" @click="busy?stopSearch():search()"><OpsIcon :name="busy?'pause':'refresh'" :size="13"/>{{busy?'停止查询':'重新查询'}}</button><button v-if="result" class="btn compact" :aria-expanded="queryOpen" @click="toggleQuery"><OpsIcon name="filter" :size="13"/>{{queryOpen?'收起筛选':'展开筛选'}}</button><span class="log-retention">查询节点保留的日志</span><button v-if="allowFocus" class="btn compact" :aria-pressed="focused" @click="toggleFocus"><OpsIcon :name="focused?'minimize':'maximize'" :size="14"/>{{focused?'退出专注':'专注模式'}}</button></div></div>
  <div v-if="!canRead" class="inline-note"><OpsIcon name="shield"/><span>当前账号没有日志读取权限，请联系管理员开通。</span></div>
  <template v-else>
   <p v-if="result&&!queryOpen" class="query-caption" :title="queriedScope">{{queriedScope}}</p>
   <div v-if="sourceError" class="inline-note error-note" role="alert"><span>日志来源加载失败：{{sourceError}}</span><button class="btn" @click="loadSources">重试</button></div>
   <section v-if="origin?.fromTrace" class="trace-log-context" aria-label="链路日志关联"><div><strong>{{contextOnly?'调用时段上下文':'Trace ID 精确匹配'}}</strong><code>{{origin.traceId}}</code></div><p>{{contextOnly?'当前展示同一实例、调用时段内的日志，不代表都属于这一条请求。':'保留原应用、实例和调用时间；日志实际输出相同 Trace ID 才能精确关联。'}}</p><div class="segmented" aria-label="关联日志查询方式"><button :aria-pressed="!contextOnly" :disabled="busy" @click="setCorrelation(false)">精确 Trace ID</button><button :aria-pressed="contextOnly" :disabled="busy||!contextAvailable" @click="setCorrelation(true)">调用时段上下文</button></div></section>
   <form v-show="queryOpen||!result" class="query-panel" @submit.prevent="search()">
    <div class="query-primary"><div class="query-field application-query"><label>应用 <small>{{loadingSources?'加载中…':sources.length+' 个可选'}}</small></label><OpsSelect v-model="source" label="日志应用" :options="sourceOptions" :disabled="loadingSources" searchable/></div><LogTimeRange v-model="timeRange" v-model:start="start" v-model:end="end" :error="selectedTime.error" compact/><div class="query-run"><button v-if="busy" class="btn compact" type="button" @click="stopSearch">停止查询</button><button class="btn" type="button" :disabled="!source||busy||loadingSources||!!missingPod" :title="source?'按当前筛选条件导出日志文件':'请先选择应用'" @click="exportOpen=true"><OpsIcon name="download" :size="14"/>导出</button><button class="btn primary" type="submit" :disabled="!source||busy||loadingSources||!!selectedTime.error||!!missingPod"><OpsIcon :name="busy?'refresh':'search'" :class="{'is-spinning':busy}" :size="14"/>{{busy?'正在检索…':'查询日志'}}</button></div></div>
    <div class="query-secondary"><input v-model="keyword" class="field keyword-field" maxlength="256" placeholder="搜索错误信息、接口、业务编号…" aria-label="日志关键词"/><input v-model="traceId" class="field mono trace-field" :title="traceId" :readonly="contextOnly" maxlength="256" :placeholder="contextOnly?'参考 Trace ID（上下文模式）':'Trace ID，可选'" aria-label="日志 Trace ID"/><OpsSelect v-model="level" label="日志级别" :options="[{value:'',label:'全部级别'},...['ERROR','WARN','INFO','DEBUG','TRACE','FATAL','UNKNOWN'].map(value=>({value,label:value==='UNKNOWN'?'未识别':value}))]"/><button class="btn compact advanced-toggle" type="button" :aria-expanded="advancedOpen" @click="advancedOpen=!advancedOpen"><OpsIcon name="filter" :size="13"/>实例 / 字段<small v-if="fields.length">{{fields.length}}</small><OpsIcon name="chevron" :size="12"/></button></div>
    <div v-show="advancedOpen" class="advanced-query"><div class="advanced-controls"><div class="query-field"><label>实例</label><OpsSelect v-model="pod" label="日志实例" :options="podOptions" :disabled="!source" searchable/></div><div class="query-field"><label>容器</label><OpsSelect v-model="container" label="检索容器" :options="containerOptions" :disabled="!source"/></div><label class="previous-check"><input v-model="previous" type="checkbox"/>上次容器运行</label></div><div class="fields-heading"><span>键值条件 <small>多个条件同时满足 · 支持 user.id 这样的 JSON 路径</small></span><button class="btn compact" type="button" :disabled="fields.length>=6" @click="addField()"><OpsIcon name="plus" :size="12"/>添加条件</button></div><div v-for="(f,i) in fields" :key="i" class="field-filter"><input v-model="f.key" class="field mono" maxlength="128" :list="knownFieldsId" :aria-label="'字段名 '+(i+1)" placeholder="字段名，如 traceId"/><OpsSelect v-model="f.operator" :label="'字段运算符 '+(i+1)" :options="[{value:'equals',label:'等于'},{value:'contains',label:'包含'},{value:'notEquals',label:'不等于'},{value:'exists',label:'字段存在'}]"/><input v-model="f.value" class="field mono" maxlength="256" :disabled="f.operator==='exists'" :aria-label="'字段值 '+(i+1)" :placeholder="f.operator==='exists'?'无需填写值':'字段值'"/><button class="btn icon-btn" type="button" :aria-label="'删除条件 '+(i+1)" @click="fields.splice(i,1)"><OpsIcon name="close" :size="13"/></button></div><datalist :id="knownFieldsId"><option v-for="name in fieldNames" :key="name" :value="name"/></datalist></div>
    <div class="query-scope"><span :title="pod||'全部实例'">{{chosen?.namespace?chosen.namespace+' · ':''}}{{pod||'全部实例'}} · {{container||'全部业务容器'}}<b v-if="previous"> · 上次运行</b><b v-if="fields.length"> · {{fields.length}} 个字段条件</b></span><span>按时段扫描，不限最近 5000 行</span></div>
   </form>
   <div v-if="error" class="inline-note error-note" role="alert">{{error}}</div>
   <LogResults v-if="result" :result="result" :keyword="lastKeyword" :dirty="dirty" :busy="busy" :following="autoRefreshing" :live-result="lastResultAuto" @inspect="inspect" @pause-following="pauseRefresh('scroll')">
    <template #refresh><div class="refresh-controls" :class="{running:autoRefreshing}"><button class="btn compact" :aria-pressed="autoRefreshing" :disabled="!autoRefreshing&&(refreshDisabled||busy)" :title="refreshHint" @click="autoRefreshing?pauseRefresh():startRefresh()"><OpsIcon :name="autoRefreshing?'pause':'play'" :size="13"/>{{autoRefreshing?'暂停刷新':refreshPause?'继续刷新':'启动刷新'}}</button><OpsSelect v-model="refreshInterval" label="日志自动刷新间隔" :options="[5,10,30,60].map(n=>({value:String(n),label:n+' 秒'}))"/><span class="refresh-state" role="status" :title="refreshHint"><i v-if="autoRefreshing"/>{{autoRefreshing?(busy?'正在刷新…':'自动刷新中'):refreshHint}}</span></div></template>
   </LogResults>
   <div v-else class="search-empty" :aria-busy="busy"><OpsIcon :name="busy?'refresh':'terminal'" :size="28" :class="{'is-spinning':busy}"/><h3>{{busy?'正在检索所选时间范围…':'选择应用，开始查询日志'}}</h3><p>{{busy?'正在读取所选容器并筛选记录，可随时停止查询。':'用关键词、Trace ID 或业务字段定位记录；点击一条日志查看原文与上下文。'}}</p></div>
  </template>
  <DetailDrawer :open="!!selected" title="日志明细" :subtitle="selected?selected.namespace+' · '+selected.pod+' · '+selected.container:''" wide @close="selected=null">
   <template v-if="selected">
    <div class="detail-heading"><span class="log-level" :class="selected.level.toLowerCase()">{{selected.level}}</span><time>{{logTimestamp(selected.timestamp)}}</time><button class="btn" @click="copyRaw">{{copyState||'复制原文'}}</button><button class="btn" @click="inspectInstance">查看实例日志</button></div>
    <div v-if="selected.truncated" class="inline-note">这条记录较长，展示的正文、字段或上下文已截断。</div>
    <h3>原始记录 / 异常堆栈</h3><pre class="raw-log mono">{{selected.raw}}</pre>
    <div class="detail-fields-heading"><h3>结构化字段 <small>{{Object.keys(selected.fields).length}}</small></h3><SearchField v-model="fieldSearch" label="搜索日志字段" placeholder="查找字段或值"/></div>
    <div class="panel field-values"><div v-for="([key,value]) in visibleFields" :key="key"><code>{{key}}</code><span class="mono">{{value}}</span><button class="btn" :disabled="fields.length>=6||key.length>128||value.length>256" @click="filterField(key,value)">加入条件</button></div><p v-if="!visibleFields.length">没有匹配字段</p></div>
    <h3>相邻上下文 <small>同一容器 · 前后各最多 3 行</small></h3><div class="context-log mono"><pre v-for="(line,i) in selected.before" :key="'b'+i">{{line}}</pre><pre class="current-record">{{selected.raw}}</pre><pre v-for="(line,i) in selected.after" :key="'a'+i">{{line}}</pre></div>
   </template>
  </DetailDrawer>
  <LogExportDialog :open="exportOpen" :scope="props.scope" :target="exportTarget" :filters="exportFilters" :current-time="selectedTime.error?undefined:selectedTime.value" :time-error="selectedTime.error" @close="exportOpen=false"/>
 </div>
</template>

<style scoped>
.log-search{display:flex;flex-direction:column;gap:11px;min-width:0;min-height:600px}.log-search.workspace-layout{height:100%;min-height:0;flex:1}.log-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-shrink:0}.log-heading>div,.workspace-actions{display:flex;align-items:center;gap:10px}.log-heading h2{font-size:17px;margin:0}.source-badge{max-width:50vw;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;font-size:10px;display:flex;gap:5px;align-items:center;color:var(--text-2)}.log-retention{font-size:10px;color:var(--text-2)}.btn.compact{font-size:11px;padding:6px 9px;min-height:30px}.refresh-controls{display:flex;align-items:center;gap:7px;flex-wrap:wrap}.refresh-controls>.btn{white-space:nowrap}.refresh-controls :deep(.ops-select){width:76px;min-width:0}.refresh-controls :deep(.select-trigger){font-size:11px;min-height:30px;padding:5px 8px}.refresh-controls.running>.btn{border-color:var(--info-border);background:var(--info-weak);color:var(--info)}.refresh-state{display:inline-flex;align-items:center;gap:5px;font-size:10px;color:var(--text-2);white-space:nowrap}.refresh-state i{width:5px;height:5px;background:var(--ok);border-radius:50%;box-shadow:0 0 0 3px #39846316}.query-caption{display:none}.query-panel{flex-shrink:0;border:1px solid var(--border);border-radius:10px;background:var(--panel);padding:12px;display:flex;flex-direction:column;gap:9px;max-height:48%;overflow:auto}.query-primary{display:flex;align-items:flex-end;gap:12px;flex-wrap:wrap}.query-field{display:flex;flex-direction:column;gap:6px;min-width:0}.query-field>label{font-size:10px;font-weight:550}.query-field small{font-size:9px;font-weight:400;color:var(--text-2);margin-left:6px}.query-field :deep(.ops-select){width:100%;min-width:0}.query-field :deep(.select-trigger){min-height:37px;padding:7px 10px;font-size:12px}.application-query{flex:1;min-width:200px;max-width:560px}.query-primary>.log-time-range{margin-left:auto}.query-run{display:flex;gap:6px;flex-shrink:0}.query-run .primary{height:37px;padding:7px 13px;font-size:12px;white-space:nowrap}.query-secondary{display:flex;gap:9px;align-items:center}.query-secondary>.field{height:36px;min-height:36px;padding:7px 10px;font-size:12px;min-width:0}.keyword-field{flex:1.4}.trace-field{flex:1}.query-secondary>:deep(.ops-select){max-width:145px;min-width:115px}.query-secondary :deep(.select-trigger){min-height:36px;padding:7px 10px;font-size:11px}.advanced-toggle{flex-shrink:0;white-space:nowrap;min-height:36px}.advanced-toggle small{background:var(--surface-hover);border-radius:4px;padding:0 4px}.query-scope{display:flex;justify-content:space-between;gap:10px;font-size:9px;color:var(--text-2);line-height:1.6}.query-scope>span:first-child{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.query-scope b{font-weight:400}.query-scope>span:last-child{white-space:nowrap}.advanced-query{border-top:1px solid var(--border);padding-top:10px}.advanced-controls{display:grid;grid-template-columns:1.5fr 1fr auto;gap:12px;align-items:end}.previous-check{display:flex;gap:5px;align-items:center;font-size:11px;white-space:nowrap;padding-bottom:10px;color:var(--text-2)}.fields-heading{display:flex;justify-content:space-between;align-items:center;gap:12px;margin:12px 0 9px;font-size:11px}.fields-heading small{font-size:10px;color:var(--text-2);font-weight:400;margin-left:7px}.field-filter{display:grid;grid-template-columns:minmax(0,1fr) 130px minmax(0,1.4fr) 32px;gap:8px;margin-top:7px}.field-filter .field{font-size:12px;min-width:0}.field-filter .btn{padding:5px}.search-empty{flex:1;min-height:160px;border:1px solid var(--border);border-radius:10px;display:flex;align-items:center;justify-content:center;flex-direction:column;background:#1c2128;color:#aab9cb;padding:24px;text-align:center}.search-empty h3{font-size:16px;color:#e2e8ef;margin:15px 0 8px;font-weight:500}.search-empty p{font-size:12px;line-height:1.8;max-width:460px}.search-empty .ops-icon{color:#8da6c7}.error-note{font-size:11px;line-height:1.8;margin:0;flex-shrink:0;max-height:80px;overflow:auto}.trace-log-context{font-size:10px;line-height:1.6;padding:9px 12px;border:1px solid var(--border);border-radius:8px;background:var(--panel);flex-shrink:0;display:flex;gap:12px;align-items:center;flex-wrap:wrap}.trace-log-context>div:first-child{display:flex;gap:8px;align-items:center}.trace-log-context code{font-size:10px;overflow-wrap:anywhere}.trace-log-context p{margin:0;color:var(--text-2);flex:1;min-width:200px}.trace-log-context .segmented button{font-size:10px;padding:5px 8px}.detail-heading,.detail-fields-heading{display:flex;align-items:center;gap:14px;flex-wrap:wrap;margin-bottom:18px}.detail-heading time{font-size:12px;color:var(--text-2)}.detail-heading .btn{font-size:12px}.detail-fields-heading{justify-content:space-between;margin-top:24px}.detail-fields-heading h3{margin:0}.detail-fields-heading small{color:var(--text-2);font-size:12px;font-weight:400}.raw-log,.context-log{background:#1c2128;color:#e3e8ef;border:1px solid #303946;border-radius:9px;padding:16px;font-size:12px;line-height:1.9;white-space:pre-wrap;overflow-wrap:anywhere;overflow:auto;max-height:48vh}.context-log pre{margin:0 0 6px;white-space:pre-wrap;overflow-wrap:anywhere;font:inherit;color:#a6b2c1}.context-log .current-record{background:#ffffff0c;color:#e9edf4;border-left:2px solid #88ace0;padding:7px 10px}.field-values>div{display:grid;grid-template-columns:minmax(130px,1fr) minmax(0,2fr) auto;gap:12px;align-items:start;padding:10px 14px;border-bottom:1px solid var(--border);font-size:11px}.field-values code,.field-values span{overflow-wrap:anywhere}.field-values .btn{font-size:10px;padding:5px 8px}.field-values>p{padding:14px;color:var(--text-2)}.log-level{font-size:11px;font-weight:600;color:var(--text-2)}.log-level.error,.log-level.fatal{color:var(--danger)}.log-level.warn{color:var(--warn)}.log-level.info{color:var(--info)}@media(max-width:1000px){.query-primary{gap:9px}.application-query{max-width:none}.query-primary>.log-time-range{margin-left:0}.query-secondary{flex-wrap:wrap}.query-secondary>.field{flex-basis:180px}.query-secondary>.keyword-field{flex-grow:2}}@media(max-width:650px){.query-caption{display:block;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;font-size:10px;color:var(--text-2);margin:0}.log-heading h2{font-size:15px}.source-badge,.log-retention{display:none}.log-search{gap:9px}.query-panel{padding:10px;max-height:51%}.application-query{min-width:0;flex-basis:100%}.query-primary>.log-time-range{flex:1;min-width:0}.query-run .primary{font-size:11px;padding:7px 10px}.query-secondary>.field{flex-basis:42%;width:42%}.query-secondary>:deep(.ops-select){flex:1;max-width:none}.query-scope{flex-wrap:wrap;gap:4px}.query-scope>span:last-child{font-size:9px}.advanced-controls{grid-template-columns:1fr}.previous-check{padding-bottom:0}.fields-heading small{display:none}.field-filter{grid-template-columns:minmax(0,1fr) 105px 30px}.field-filter>input:nth-of-type(2){grid-column:1/3;grid-row:2}.field-filter>.icon-btn{grid-column:3;grid-row:1/3}.detail-fields-heading :deep(.ops-search){width:100%}.field-values>div{grid-template-columns:minmax(0,1fr) auto}.field-values span{grid-column:1/-1;grid-row:2}.field-values .btn{grid-column:2;grid-row:1}.trace-log-context p{display:none}}
</style>
