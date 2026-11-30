<script setup lang="ts">
import SearchField from '../common/SearchField.vue'
import {computed,onUnmounted,ref,watch} from 'vue'
import {observationApi,type BasicTrace,type EndpointMetrics,type ObservationScope,type ObservedService,type TraceEndpoint} from '../../api/observability'
import {useAuthStore} from '../../stores/auth'
import {endpointIdentity} from '../../utils/traceCatalog'
import {fmtDateTime} from '../../utils/format'
import {metricText} from '../../utils/observability'
import OpsIcon from '../common/OpsIcon.vue'
import OpsSelect from '../common/OpsSelect.vue'

const props=defineProps<{open:boolean;service:ObservedService;scope:ObservationScope;logsBusy?:boolean}>()
const emit=defineEmits<{trace:[id:string];logs:[trace:BasicTrace]}>(),auth=useAuthStore()
const view=ref<'calls'|'interfaces'>('calls'),active=ref<TraceEndpoint|null>(null)
const endpoints=ref<TraceEndpoint[]>([]),category=ref('all'),module=ref('all'),search=ref(''),keyword=ref(''),catalogPage=ref(1),catalogBusy=ref(false),catalogError=ref(''),catalogLoaded=ref(false),limited=ref(false)
const metrics=ref<Record<string,EndpointMetrics>>({}),metricsBusy=ref(false),metricsError=ref(''),metricsWarnings=ref<string[]>([])
const traces=ref<BasicTrace[]>([]),traceBusy=ref(false),traceError=ref(''),traceFilter=ref('all'),order=ref('BY_START_TIME'),page=ref(1),hasMore=ref(false),traceSearch=ref(''),cursors=ref<number[]>([0]),scanLimited=ref(false)
let catalogRequest=0,traceRequest=0,metricsRequest=0,disposed=false,controller:AbortController|undefined
const categories=[{id:'all',label:'全部接口'},{id:'http',label:'HTTP 接口'},{id:'rpc',label:'RPC 调用'},{id:'health',label:'健康检查'},{id:'task',label:'后台任务'},{id:'internal',label:'其他入口'}]
const entries=computed(()=>endpoints.value.map(endpoint=>({endpoint,identity:endpointIdentity(endpoint.name)})))
const counts=computed(()=>Object.fromEntries(categories.map(c=>[c.id,c.id==='all'?entries.value.length:entries.value.filter(e=>e.identity.kind===c.id).length])))
const categoryEntries=computed(()=>entries.value.filter(e=>category.value==='all'||e.identity.kind===category.value))
const modules=computed(()=>[{value:'all',label:'全部模块'},...[...new Set(categoryEntries.value.map(e=>e.identity.module))].sort().map(name=>({value:name,label:name}))])
const filtered=computed(()=>categoryEntries.value.filter(e=>module.value==='all'||e.identity.module===module.value).sort((a,b)=>a.endpoint.name.localeCompare(b.endpoint.name)))
const totalPages=computed(()=>Math.max(1,Math.ceil(filtered.value.length/20)))
const visibleEntries=computed(()=>filtered.value.slice((catalogPage.value-1)*20,catalogPage.value*20))
const busy=computed(()=>catalogBusy.value||traceBusy.value||metricsBusy.value)
const activeIdentity=computed(()=>active.value?endpointIdentity(active.value.name):null)
const context=computed(()=>JSON.stringify([props.open,props.service.id,props.service.key,props.scope,auth.accessKey]))
async function loadEndpoints(){
 if(!props.open)return
 const request=++catalogRequest;catalogBusy.value=true;catalogError.value=''
 try{const result=await observationApi.endpoints({...props.scope},props.service.id,keyword.value);if(!disposed&&request===catalogRequest){endpoints.value=result.endpoints;limited.value=result.mayHaveMore;catalogLoaded.value=true}}
 catch(e){if(!disposed&&request===catalogRequest)catalogError.value=(e as Error).message}
 finally{if(!disposed&&request===catalogRequest)catalogBusy.value=false}
}
async function loadMetrics(){
 const request=++metricsRequest;controller?.abort();controller=new AbortController();metrics.value={};metricsError.value='';metricsWarnings.value=[];metricsBusy.value=false
 if(!props.open||view.value!=='interfaces'||!visibleEntries.value.length)return
 metricsBusy.value=true
 try{const result=await observationApi.endpointMetrics({...props.scope},props.service.id,visibleEntries.value.map(e=>e.endpoint.id),controller.signal);if(!disposed&&request===metricsRequest){metrics.value=result.metrics;metricsWarnings.value=result.warnings}}
 catch(e){if(!disposed&&request===metricsRequest&&(e as Error).name!=='AbortError')metricsError.value=(e as Error).message}
 finally{if(!disposed&&request===metricsRequest)metricsBusy.value=false}
}
async function loadTraces(){
 if(!props.open||view.value!=='calls')return
 const request=++traceRequest;traceBusy.value=true;traceError.value=''
 try{const result=await observationApi.traces({...props.scope},props.service.id,{...(active.value?{endpoint:active.value.id}:{}),state:traceFilter.value==='error'?'ERROR':traceFilter.value==='success'?'SUCCESS':'ALL',order:order.value,page:page.value,cursor:cursors.value[page.value-1]??0,...(traceFilter.value==='slow'?{minDuration:500}:{})});if(!disposed&&request===traceRequest){traces.value=result.traces;hasMore.value=result.hasMore;scanLimited.value=result.scanLimited;cursors.value=cursors.value.slice(0,page.value);if(result.nextCursor!==null)cursors.value[page.value]=result.nextCursor}}
 catch(e){if(!disposed&&request===traceRequest)traceError.value=(e as Error).message}
 finally{if(!disposed&&request===traceRequest)traceBusy.value=false}
}
function select(endpoint:TraceEndpoint){active.value=endpoint;view.value='calls'}
function searchEndpoints(){const next=search.value.trim();if(next!==keyword.value){endpoints.value=[];metrics.value={};catalogLoaded.value=false;catalogPage.value=1;module.value='all'};keyword.value=next;void loadEndpoints()}
async function refresh(){
 if(view.value==='calls')return loadTraces()
 const beforeIds=visibleEntries.value.map(e=>e.endpoint.id).join('\n'),beforeMetrics=metricsRequest
 await loadEndpoints()
 const afterIds=visibleEntries.value.map(e=>e.endpoint.id).join('\n')
 if(!disposed&&!catalogBusy.value&&view.value==='interfaces'&&!catalogError.value&&metricsRequest===beforeMetrics&&afterIds===beforeIds)void loadMetrics()
}
function findTrace(){const id=traceSearch.value.trim();if(id)emit('trace',id)}
function date(start:string){const n=Number(start),value=Number.isFinite(n)?n:Date.parse(start);return Number.isFinite(value)?fmtDateTime(new Date(value).toISOString()):'—'}
function callName(trace:BasicTrace){return trace.endpointNames[0]||'未命名入口'}
watch(context,()=>{
 catalogRequest++;traceRequest++;metricsRequest++;controller?.abort();endpoints.value=[];active.value=null;traces.value=[];hasMore.value=false;view.value='calls';category.value='all';module.value='all';search.value='';keyword.value='';traceSearch.value='';traceFilter.value='all';order.value='BY_START_TIME';page.value=1;cursors.value=[0];scanLimited.value=false;catalogPage.value=1;catalogError.value='';traceError.value='';catalogBusy.value=false;traceBusy.value=false;metricsBusy.value=false;catalogLoaded.value=false;metrics.value={};metricsError.value='';metricsWarnings.value=[]
},{immediate:true})
watch([traceFilter,order,()=>active.value?.id],()=>{page.value=1;cursors.value=[0];scanLimited.value=false;traces.value=[];hasMore.value=false},{flush:'sync'})
watch(page,()=>{traces.value=[];hasMore.value=false},{flush:'sync'})
watch([category,module],()=>{catalogPage.value=1},{flush:'sync'})
watch(category,()=>{module.value='all'},{flush:'sync'})
watch([context,view,()=>active.value?.id,traceFilter,order,page],()=>{traceRequest++;traceBusy.value=false;if(props.open&&view.value==='calls')void loadTraces()},{immediate:true})
watch([view,context],()=>{if(props.open&&view.value==='interfaces'&&!catalogLoaded.value&&!catalogBusy.value)void loadEndpoints()})
watch([context,view,()=>visibleEntries.value.map(e=>e.endpoint.id).join('\n')],()=>{void loadMetrics()})
onUnmounted(()=>{disposed=true;catalogRequest++;traceRequest++;metricsRequest++;controller?.abort()})
defineExpose({refresh,busy})
</script>
<template>
 <section class="service-section trace-browser" aria-label="接口与调用">
  <div class="trace-section-heading"><div><h3>接口与调用</h3><p>从全部调用排查问题，或按接口类型与业务模块查看指标。</p></div><details class="trace-id-tools"><summary><OpsIcon name="search" :size="13"/>按 Trace ID 查找</summary><form class="trace-id-search" @submit.prevent="findTrace"><SearchField class="search-field" v-model="traceSearch" label="查找 Trace ID" placeholder="粘贴完整 Trace ID" maxlength="256" submit :minlength="1" @search="findTrace"/></form></details></div>
  <div class="browser-tabs" role="tablist" aria-label="调用浏览方式"><button role="tab" :aria-selected="view==='calls'" @click="view='calls'"><OpsIcon name="activity" :size="14"/>全部调用</button><button role="tab" :aria-selected="view==='interfaces'" @click="view='interfaces'"><OpsIcon name="layers" :size="14"/>接口概览</button></div>
  <template v-if="view==='interfaces'">
   <form class="endpoint-search" @submit.prevent="searchEndpoints"><SearchField class="search-field" v-model="search" label="搜索请求入口" placeholder="搜索接口路径、RPC 方法或任务名称" maxlength="128" submit :busy="catalogBusy" @search="searchEndpoints"/></form>
   <div class="endpoint-categories" role="group" aria-label="接口类型"><button v-for="c in categories" :key="c.id" :aria-pressed="category===c.id" @click="category=c.id">{{c.label}}<span>{{counts[c.id]}}</span></button></div>
   <div class="catalog-toolbar"><OpsSelect v-model="module" label="业务模块" :options="modules"/><span>{{filtered.length}} 个接口<span v-if="keyword"> · 搜索“{{keyword}}”</span></span></div>
   <div v-if="catalogError" class="inline-note error-note" role="alert">{{catalogError}}<button class="btn" :disabled="catalogBusy" @click="loadEndpoints">重试</button></div>
   <div v-if="metricsError" class="inline-note error-note" role="alert">{{metricsError}}<button class="btn" :disabled="metricsBusy" @click="loadMetrics">重试指标</button></div>
   <div v-for="warning in metricsWarnings" :key="warning" class="inline-note" role="status">{{warning}}</div>
   <div v-if="catalogBusy&&!endpoints.length" class="trace-empty" role="status">正在读取所选时段的接口…</div>
   <div v-else-if="visibleEntries.length" class="trace-table-scroll"><table class="data endpoint-table" :aria-busy="metricsBusy"><thead><tr><th>接口 / 模块</th><th title="所选时段各采样桶的 TP95 均值">TP95 <small>ms · 时段均值</small></th><th title="所选时段各采样桶的 TP99 均值">TP99 <small>ms · 时段均值</small></th><th>QPS <small>请求 / 秒</small></th><th>请求成功率</th><th>操作</th></tr></thead><tbody><tr v-for="item in visibleEntries" :key="item.endpoint.id"><td><div class="endpoint-label"><span class="endpoint-method" :class="item.identity.kind">{{item.identity.method}}</span><strong :title="item.endpoint.name">{{item.identity.title}}</strong></div><small>{{item.identity.module}} · 平均 {{metricText(metrics[item.endpoint.id]?.latency,' ms')}}</small></td><td class="metric">{{metricsBusy?'…':metricText(metrics[item.endpoint.id]?.p95)}}</td><td class="metric">{{metricsBusy?'…':metricText(metrics[item.endpoint.id]?.p99)}}</td><td class="metric">{{metricsBusy?'…':metricText(metrics[item.endpoint.id]?.qps)}}</td><td class="metric" :class="{'trace-error':(metrics[item.endpoint.id]?.successRate??100)<99}">{{metricsBusy?'…':metricText(metrics[item.endpoint.id]?.successRate,'%')}}</td><td><button class="btn" @click="select(item.endpoint)">查看调用<OpsIcon name="right" :size="13"/></button></td></tr></tbody></table></div>
   <div v-else-if="!catalogError" class="trace-empty">{{keyword?'没有匹配接口，请调整关键词或分类。':'所选时段暂无此类接口，可切换分类或时间范围。'}}</div>
   <div v-if="filtered.length" class="trace-pager"><span>第 {{catalogPage}} / {{totalPages}} 页 · 每页 20 个接口</span><button class="btn" :disabled="catalogPage<=1||catalogBusy" @click="catalogPage--">上一页</button><button class="btn" :disabled="catalogPage>=totalPages||catalogBusy" @click="catalogPage++">下一页</button></div>
   <p class="trace-caption">TP95 / TP99 为所选时段分位耗时的均值；指标独立于调用样本。“—”表示该项无数据。{{limited?'目录已加载 200 个接口，可搜索完整目录中的其他接口。':''}}</p>
  </template>
  <template v-else>
   <div v-if="active" class="active-endpoint"><span class="endpoint-method" :class="activeIdentity?.kind">{{activeIdentity?.method}}</span><strong :title="active.name">{{activeIdentity?.title}}</strong><button class="btn" @click="active=null"><OpsIcon name="close" :size="12"/>清除接口筛选</button></div>
   <div class="trace-toolbar"><div class="segmented" aria-label="调用链路筛选"><button v-for="f in [{id:'all',name:'全部结果'},{id:'error',name:'异常调用'},{id:'slow',name:'慢调用 ≥500ms'},{id:'success',name:'成功调用'}]" :key="f.id" :aria-pressed="traceFilter===f.id" @click="traceFilter=f.id">{{f.name}}</button></div><OpsSelect v-model="order" label="链路排序" :options="[{value:'BY_START_TIME',label:'最近发生'},{value:'BY_DURATION',label:'耗时最长'}]"/></div>
   <div v-if="traceError" class="inline-note error-note" role="alert">{{traceError}}<button class="btn" :disabled="traceBusy" @click="loadTraces">重试</button></div>
   <div v-if="traceBusy&&!traces.length" class="trace-empty" role="status">正在查询接口调用…</div>
   <div v-else-if="!traces.length&&!traceError" class="trace-empty">{{page>1?'没有更多调用，可返回上一页。':'所选时段和筛选条件下没有接口调用记录。'}}</div>
   <div v-else-if="traces.length" class="trace-table-scroll"><table class="data trace-table"><thead><tr><th>请求接口</th><th>结果</th><th>耗时</th><th>开始时间</th><th>操作</th></tr></thead><tbody><tr v-for="t in traces" :key="t.segmentId"><td><div class="endpoint-label"><span class="endpoint-method" :class="endpointIdentity(callName(t)).kind">{{endpointIdentity(callName(t)).method}}</span><strong :title="callName(t)">{{endpointIdentity(callName(t)).title}}</strong></div><small>{{endpointIdentity(callName(t)).module}}</small></td><td><span :class="t.isError?'trace-error':'trace-ok'"><OpsIcon :name="t.isError?'circle':'check'" :size="13"/>{{t.isError?'异常':'成功'}}</span></td><td class="metric">{{metricText(t.duration,' ms')}}</td><td>{{date(t.start)}}</td><td><button class="btn" :disabled="!t.traceIds.length" @click="emit('trace',t.traceIds[0]!)">查看链路<OpsIcon name="right" :size="13"/></button><button v-if="auth.can('logs.read')" class="btn" :disabled="logsBusy||!t.traceIds.length" :aria-label="(t.isError?'检索异常调用日志 ':'检索调用日志 ')+callName(t)" @click="emit('logs',t)"><OpsIcon :name="logsBusy?'loader':'terminal'" :class="{'is-spinning':logsBusy}" :size="13"/>检索日志</button></td></tr></tbody></table></div>
   <div class="trace-pager"><span>{{active?'当前接口':'全部接口'}} · 第 {{page}} 页 · 每页最多 20 条</span><button class="btn" :disabled="page<=1||traceBusy" @click="page--">上一页</button><button class="btn" :disabled="!hasMore||traceBusy||page>=50" @click="page++">下一页</button></div>
   <p class="trace-caption">{{scanLimited?'已检查本次查询的 1,000 条采样记录，请缩小时间范围或选择接口继续定位。':'仅展示 HTTP / RPC 接口入口的采样调用；内部 Span 在链路详情中展开查看。'}}</p>
  </template>
 </section>
</template>
<style scoped>
.service-section{margin-top:30px;padding-top:23px;border-top:1px solid var(--border)}.trace-section-heading{display:flex;align-items:flex-start;justify-content:space-between;gap:18px;margin-bottom:19px}.trace-section-heading h3{font-size:14px;margin:0}.trace-section-heading p,.trace-caption{font-size:11px;color:var(--text-2);line-height:1.8;margin:7px 0 0}.trace-id-tools{max-width:100%;font-size:11px}.trace-id-tools summary{cursor:pointer;display:flex;align-items:center;gap:5px;color:var(--text-2);padding:5px 0}.trace-id-search,.endpoint-search{display:flex;gap:8px;align-items:center}.trace-id-search{margin-top:10px}.trace-id-search input,.endpoint-search input{width:100%;font-size:11px}.trace-id-search .search-field{width:205px}.trace-browser .btn{font-size:11px;min-height:32px;white-space:nowrap}.browser-tabs{display:flex;gap:22px;border-bottom:1px solid var(--border);margin-bottom:20px}.browser-tabs button{display:flex;align-items:center;gap:7px;border:0;border-bottom:2px solid transparent;background:none;color:var(--text-2);cursor:pointer;padding:0 1px 12px;font-size:12px}.browser-tabs button[aria-selected=true]{border-color:var(--text-1);color:var(--text-1);font-weight:600}.endpoint-search .search-field{max-width:none;flex:1}.endpoint-categories{display:flex;gap:7px;flex-wrap:wrap;margin:15px 0}.endpoint-categories>button{display:flex;align-items:center;gap:7px;padding:7px 10px;border:1px solid var(--border);border-radius:7px;background:var(--panel);color:var(--text-2);cursor:pointer;font-size:11px;transition:background .15s,border-color .15s}.endpoint-categories>button[aria-pressed=true]{color:var(--text-1);background:var(--surface-inset);border-color:var(--control-hover);font-weight:550}.endpoint-categories span{font-size:10px;opacity:.8}.catalog-toolbar{display:flex;align-items:center;gap:12px;margin-bottom:14px}.catalog-toolbar>span{font-size:11px;color:var(--text-2)}.catalog-toolbar:deep(.ops-select){max-width:300px}.endpoint-method{display:inline-flex;justify-content:center;align-items:center;min-width:40px;padding:4px 6px;border-radius:5px;background:var(--surface-inset);color:var(--text-2);font:10px var(--mono);font-weight:600;flex-shrink:0}.endpoint-method.http{background:var(--ok-weak);color:var(--ok)}.endpoint-method.rpc{background:var(--rpc-weak);color:var(--rpc)}.endpoint-method.health{background:var(--surface-inset);color:var(--text-3)}.endpoint-label{display:flex;gap:8px;align-items:center;min-width:0}.endpoint-label strong{font-size:11px;font-weight:500;overflow-wrap:anywhere;min-width:0}.active-endpoint{display:flex;align-items:center;gap:11px;margin-bottom:20px;padding:12px;background:var(--bg);border:1px solid var(--border);border-radius:8px}.active-endpoint strong{font-size:12px;font-weight:550;overflow-wrap:anywhere;min-width:0;flex:1}.trace-toolbar{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:15px;flex-wrap:wrap}.trace-toolbar .segmented button{font-size:11px;padding:7px 10px}.trace-table-scroll{overflow:auto;border:1px solid var(--border);border-radius:9px}.trace-table{min-width:740px}.endpoint-table{min-width:740px}.trace-table th,.trace-table td,.endpoint-table th,.endpoint-table td{font-size:11px;padding:13px 11px}.trace-table td:first-child{min-width:210px;max-width:330px}.endpoint-table td:first-child{min-width:235px;max-width:350px}.trace-table small,.endpoint-table small{display:block;font-size:10px;font-weight:400;color:var(--text-2);margin-top:6px;line-height:1.6;overflow-wrap:anywhere}.endpoint-table th small{font-size:9px;margin-top:3px}.trace-table td:last-child{white-space:nowrap}.metric{font-variant-numeric:tabular-nums;white-space:nowrap}.trace-table .btn+.btn{margin-left:7px}.trace-error,.trace-ok{color:var(--danger);white-space:nowrap}.trace-table span.trace-error,.trace-table span.trace-ok{display:flex;align-items:center;gap:5px}.trace-ok{color:var(--ok)}.trace-pager{display:flex;align-items:center;gap:8px;margin-top:13px}.trace-pager>span{margin-right:auto;font-size:11px;color:var(--text-2)}.trace-empty{padding:30px 18px;text-align:center;font-size:12px;line-height:1.9;color:var(--text-2);background:var(--bg);border-radius:9px}@media(max-width:700px){.trace-section-heading{flex-direction:column}.trace-id-tools{width:100%}.trace-id-search .search-field{width:auto;flex:1}.active-endpoint{flex-wrap:wrap}.active-endpoint strong{flex:1}.trace-toolbar{align-items:flex-start}.trace-toolbar .segmented{max-width:100%;overflow:auto}.catalog-toolbar{flex-wrap:wrap}.trace-pager{flex-wrap:wrap}.trace-pager>span{width:100%}}
</style>
