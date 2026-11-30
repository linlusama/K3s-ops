<script setup lang="ts">
import { computed, ref, watch,onUnmounted } from 'vue'
import {useRouter} from 'vue-router'
import { observationApi, type ObservationScope, type ObservedService, type ServiceObservation, type BasicTrace } from '../../api/observability'
import { metricText,traceLogTarget } from '../../utils/observability'
import type {LogNavigation} from '../../utils/workspaceUX'
import {serviceLocation} from '../../utils/diagnosticNavigation'
import type {InstanceLogNavigation} from '../../utils/instanceLogs'
import { useAuthStore } from '../../stores/auth'
import DetailDrawer from '../common/DetailDrawer.vue'
import LineChart, {type ChartSeries} from '../common/LineChart.vue'
import OpsIcon from '../common/OpsIcon.vue'
import ServiceTraceBrowser from './ServiceTraceBrowser.vue'
import TraceDrawer from './TraceDrawer.vue'
const props=defineProps<{open:boolean;service:ObservedService;services?:ObservedService[];scope:ObservationScope;initialTraceId?:string}>()
const emit=defineEmits<{close:[];inspect:[id:string];logs:[target:LogNavigation];'instance-logs':[target:InstanceLogNavigation]}>()
const auth=useAuthStore(),router=useRouter(),data=ref<ServiceObservation|null>(null),error=ref(''),busy=ref(false)
const traceBrowser=ref<InstanceType<typeof ServiceTraceBrowser>>(),traceBusy=computed(()=>traceBrowser.value?.busy||false)
const traceId=ref(''),traceOpen=ref(false),logsBusy=ref(false)
let generation=0
const currentService=computed(()=>data.value?.service||props.service)
const summaries=computed(()=>[
 {label:'平均响应',value:currentService.value.latency,unit:' ms',hint:'所选时段平均响应耗时'},
 {label:'TP95',value:currentService.value.p95,unit:' ms',hint:'所选时段各采样桶的第 95 百分位耗时均值'},
 {label:'TP99',value:currentService.value.p99,unit:' ms',hint:'所选时段各采样桶的第 99 百分位耗时均值'},
 {label:'QPS',value:currentService.value.qps,unit:'',hint:'所选时段平均每秒请求量'},
 {label:'请求成功率',value:currentService.value.successRate,unit:'%',hint:'SkyWalking 所选时段请求成功率'},
])
const latencySeries=computed<ChartSeries[]>(()=>[
 {name:'service_resp_time',label:'平均耗时',color:'var(--chart-usage)',area:true},
 {name:'service_p95',label:'TP95',color:'var(--chart-request)'},
 {name:'service_p99',label:'TP99',color:'var(--chart-warn)',dashed:true},
].map(s=>({...s,points:data.value?.trends[s.name]||[]})))
const smallCharts=computed(()=>[
 {title:'请求吞吐量',metric:'service_qps',format:(v:number)=>metricText(v),value:currentService.value.qps,unit:' 请求/秒',axisUnit:.01,color:'var(--chart-usage)'},
 {title:'请求成功率',metric:'service_sla',format:(v:number)=>metricText(v,'%'),value:currentService.value.successRate,unit:'%',axisUnit:1,color:'var(--chart-request)'},
])
function chartSeries(metric:string):ChartSeries[]{const c=smallCharts.value.find(c=>c.metric===metric)!;return [{name:metric,label:c.title,points:data.value?.trends[metric]||[],color:c.color,area:true}]}
const relations=computed(()=>{
 const nodes=new Map(data.value?.topology.nodes.map(n=>[n.id,n])||[]),calls=data.value?.topology.calls||[]
 return {upstream:calls.filter(c=>c.target===props.service.id&&c.source!==c.target).map(c=>nodes.get(c.source)).filter(n=>!!n),downstream:calls.filter(c=>c.source===props.service.id&&c.target!==c.source).map(c=>nodes.get(c.target)).filter(n=>!!n)}
})
async function loadDetail(){const request=++generation;if(!props.open)return;busy.value=true;error.value=''
 try{const d=await observationApi.service(props.scope,props.service.id);if(request===generation)data.value=d}catch(e){if(request===generation)error.value=(e as Error).message}finally{if(request===generation)busy.value=false}}
watch([()=>props.open,()=>props.service.id,()=>props.service.key,()=>JSON.stringify(props.scope),()=>auth.accessKey],()=>{
 generation++;data.value=null;traceOpen.value=false;error.value=''
 if(props.open)void loadDetail();else busy.value=false
},{immediate:true})
watch(()=>props.initialTraceId,id=>{traceId.value=id||'';traceOpen.value=!!id},{immediate:true})
onUnmounted(()=>{generation++})
function refresh(){void loadDetail();void traceBrowser.value?.refresh()}
function openTrace(id:string){if(!id.trim())return;traceId.value=id.trim();traceOpen.value=true}
async function traceLogs(t:BasicTrace){
 const id=t.traceIds[0],request=generation;if(!id||logsBusy.value)return
 logsBusy.value=true
 try{const detail=await observationApi.trace(props.scope,props.service.id,id),span=detail.spans.find(s=>s.serviceCode===props.service.agentName&&s.type==='Entry')||detail.spans.find(s=>s.serviceCode===props.service.agentName);if(props.open&&request===generation)emit('logs',traceLogTarget(id,currentService.value,span))}
 catch(e){if(props.open&&request===generation)error.value='关联日志读取失败：'+(e as Error).message}
 finally{logsBusy.value=false}
}
</script>
<template>
 <DetailDrawer :open="open" :title="service.displayName" :subtitle="service.namespace+' · '+service.agentName" :new-tab-href="router.resolve(serviceLocation(service,scope)).href" wide @close="emit('close')">
  <div class="service-meta"><span><i/>SkyWalking 应用观测 · 按需刷新</span><span>{{scope.range==='1h'?'最近 1 小时':scope.range==='6h'?'最近 6 小时':scope.range==='24h'?'最近 24 小时':'最近 7 天'}}<button class="btn" :disabled="busy||traceBusy" @click="refresh"><OpsIcon name="refresh" :class="{'is-spinning':busy||traceBusy}" :size="13"/>刷新观测</button></span></div>
  <div v-if="error" class="inline-note error-note" role="alert">{{error}}<button class="btn" @click="loadDetail">重试</button></div>
  <div v-if="busy&&!data" class="loading-block" role="status" aria-label="正在读取应用指标"><div v-for="n in 3" :key="n" class="skeleton"/></div>
  <section v-if="data" class="service-section"><div class="section-heading"><h3>调用关系</h3><span>真实采集的上下游依赖</span></div>
   <div v-if="relations.upstream.length||relations.downstream.length" class="dependency-map"><div><h4>调用方</h4><div v-for="n in relations.upstream" :key="n.id" class="dependency-node"><OpsIcon name="layers" :size="15"/><span>{{n.name}}<small>{{n.type||'应用服务'}}</small></span></div><p v-if="!relations.upstream.length">当前时段未发现调用方</p></div><div class="current-node"><OpsIcon name="activity" :size="18"/><strong>{{service.displayName}}</strong><small>{{service.namespace}}</small></div><div><h4>依赖服务</h4><div v-for="n in relations.downstream" :key="n.id" class="dependency-node"><OpsIcon :name="n.isReal?'layers':'database'" :size="15"/><span>{{n.name}}<small>{{n.type||'外部依赖'}}</small></span></div><p v-if="!relations.downstream.length">当前时段未发现下游依赖</p></div></div>
   <div v-else class="quiet-empty">所选时段暂无上下游调用。仅健康检查请求不会产生业务依赖关系。</div>
  </section>
  <div v-if="data" class="metric-strip"><div v-for="m in summaries" :key="m.label" :title="m.hint"><span>{{m.label}}</span><strong>{{metricText(m.value)}}<small v-if="m.value!==null&&m.value!==undefined">{{m.unit}}</small></strong><small>{{m.label==='TP95'||m.label==='TP99'?'分位耗时 · 时段均值':m.label==='QPS'?'请求 / 秒':'所选时段'}}</small></div></div>
  <div v-if="data" class="service-charts"><article class="panel service-chart latency-chart"><div class="chart-heading"><div><h3>响应耗时</h3><p>平均耗时与 TP95、TP99 同图对比</p></div><span>单位 ms</span></div><LineChart :series="latencySeries" :format="v=>metricText(v,' ms')" :height="205" label="平均耗时与 TP95、TP99 趋势"/></article><article v-for="chart in smallCharts" :key="chart.metric" class="panel service-chart"><div class="chart-heading"><h3>{{chart.title}}</h3><strong>{{metricText(chart.value,chart.unit)}}</strong></div><LineChart :series="chartSeries(chart.metric)" :format="chart.format" :axis-unit="chart.axisUnit" :height="155" :label="chart.title+'趋势'"/></article></div>
  <p v-if="data" class="service-hint">TP95 / TP99 卡片为所选时段各采样桶的分位耗时均值，曲线展示各时刻的分位值。“—”表示该项无数据；指标来自 SkyWalking，不按当前页调用样本计算。</p>
  <div v-for="w in data?.warnings||[]" :key="w" class="inline-note" role="status">{{w}}</div>
  <ServiceTraceBrowser ref="traceBrowser" :open="open" :service="service" :scope="scope" :logs-busy="logsBusy" @trace="openTrace" @logs="traceLogs"/>
  <section class="service-section"><div class="section-heading"><h3>实例与日志</h3><span>{{currentService.ready}} / {{currentService.desired}} 副本就绪</span></div><div v-for="pod in currentService.pods" :key="pod.name" class="instance-row"><span><b class="mono">{{pod.name}}</b><small>{{pod.node}} · {{pod.status}} · {{pod.ready}}</small></span><button v-if="auth.can('logs.read')" class="btn" @click="emit('instance-logs',{namespace:currentService.namespace,pod:pod.name,business:currentService.business,range:scope.range})"><OpsIcon name="terminal" :size="14"/>查看日志</button></div><div v-if="!currentService.pods.length" class="quiet-empty">暂无运行实例</div></section>
 </DetailDrawer>
 <TraceDrawer v-if="traceOpen" :open="traceOpen" :trace-id="traceId" :service="service" :services="services" :scope="scope" @close="traceOpen=false" @logs="target=>emit('logs',target)"/>
</template>
<style scoped>
.service-meta{display:flex;justify-content:space-between;gap:12px;font-size:11px;color:var(--text-2);margin-bottom:20px}.service-meta>span{display:flex;align-items:center;gap:7px;flex-wrap:wrap}.service-meta>span:last-child{gap:12px}.service-meta .btn{font-size:11px;min-height:30px}.service-meta i{width:5px;height:5px;border-radius:50%;background:var(--chart-request)}.service-section{margin-top:30px;padding-top:23px;border-top:1px solid var(--border)}.service-meta~.service-section:first-of-type{margin-top:0;padding-top:0;border-top:0}.section-heading h3{font-size:14px;margin:0}.section-heading>span{font-size:11px;color:var(--text-2)}.dependency-map{display:grid;grid-template-columns:minmax(0,1fr) 180px minmax(0,1fr);gap:20px;align-items:center}.dependency-map h4{font-size:11px;color:var(--text-2);font-weight:400;margin:0 0 10px}.dependency-node{display:flex;align-items:center;gap:9px;border:1px solid var(--border);border-radius:8px;padding:11px;margin-top:7px;font-size:11px;overflow-wrap:anywhere;background:var(--panel)}.dependency-node small{display:block;color:var(--text-2);font-size:10px;margin-top:5px}.dependency-map p{font-size:11px;color:var(--text-2)}.current-node{border:1px solid var(--ok-border);border-radius:11px;background:var(--ok-weak);text-align:center;padding:20px 10px;position:relative;overflow-wrap:anywhere}.current-node::before,.current-node::after{content:'→';position:absolute;top:calc(50% - 8px);color:var(--text-3);font-size:15px}.current-node::before{left:-17px}.current-node::after{right:-17px}.current-node strong{display:block;font-size:12px;margin-top:10px}.current-node small{font-size:10px;color:var(--text-2);display:block;margin-top:5px}.metric-strip{display:grid;grid-template-columns:repeat(5,minmax(0,1fr));padding:24px 0;margin:24px 0 20px;border-top:1px solid var(--border);border-bottom:1px solid var(--border)}.metric-strip>div{padding:0 15px;border-left:1px solid var(--border);min-width:0}.metric-strip>div:first-child{border-left:0;padding-left:0}.metric-strip>div>span{font-size:11px;color:var(--text-2)}.metric-strip strong{display:block;font-size:24px;font-weight:550;letter-spacing:-.5px;margin:10px 0 7px;font-variant-numeric:tabular-nums;overflow-wrap:anywhere}.metric-strip strong small{font-size:11px;letter-spacing:0;font-weight:400;margin-left:3px;color:var(--text-2)}.metric-strip>div>small{font-size:9px;color:var(--text-2);line-height:1.6}.service-charts{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px}.service-chart{padding:18px 14px 12px;min-width:0;box-shadow:none}.latency-chart{grid-column:1/-1}.chart-heading{display:flex;justify-content:space-between;gap:12px;align-items:flex-start;margin:0 4px 15px}.chart-heading h3{font-size:12px;font-weight:550;margin:0}.chart-heading p{font-size:10px;color:var(--text-2);margin:6px 0 0;line-height:1.8}.chart-heading>span{font-size:10px;color:var(--text-2)}.chart-heading strong{font-size:13px;font-weight:550;font-variant-numeric:tabular-nums}.service-hint{font-size:10px;color:var(--text-2);line-height:1.9;margin:12px 0 0}.service-chart:deep(.chart-legend){flex-wrap:wrap;gap:10px 18px}.quiet-empty{padding:24px 18px;font-size:12px;text-align:center;color:var(--text-2);background:var(--bg);border-radius:10px;line-height:1.8}.instance-row{display:flex;align-items:center;gap:12px;padding:12px 0;border-top:1px solid var(--border)}.instance-row>span{min-width:0;flex:1}.instance-row b{font-size:11px;font-weight:500;overflow-wrap:anywhere}.instance-row small{display:block;font-size:11px;color:var(--text-2);margin-top:5px}.instance-row .btn{flex-shrink:0;font-size:11px}@media(max-width:800px){.service-meta{flex-direction:column;gap:8px}.metric-strip{grid-template-columns:repeat(3,minmax(0,1fr));row-gap:20px}.metric-strip>div:nth-child(4){border-left:0;padding-left:0}.metric-strip strong{font-size:21px}.dependency-map{grid-template-columns:1fr}.current-node::before,.current-node::after{display:none}.instance-row{align-items:flex-start;flex-direction:column}}@media(max-width:500px){.service-charts{grid-template-columns:1fr}.metric-strip{grid-template-columns:repeat(2,minmax(0,1fr))}.metric-strip>div:nth-child(4){border-left:1px solid var(--border);padding-left:15px}.metric-strip>div:nth-child(odd){border-left:0;padding-left:0}}
</style>
