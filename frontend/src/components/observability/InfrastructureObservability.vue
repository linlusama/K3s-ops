<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { clusterApi, jobApi, mwApi, promApi } from '../../api/endpoints'
import type { HistoryData, Job, MiddlewareStatus } from '../../api/types'
import type { ObservationRange } from '../../api/observability'
import type { ChartSeries } from '../common/LineChart.vue'
import { useAuthStore } from '../../stores/auth'
import { usePolling } from '../../composables/usePolling'
import { fmtBytes, fmtCores } from '../../utils/format'
import MetricHistoryCard from '../common/MetricHistoryCard.vue'
import OpsIcon from '../common/OpsIcon.vue'
import StatusDot from '../common/StatusDot.vue'
const props=defineProps<{range:ObservationRange}>(),auth=useAuthStore()
const history=ref<HistoryData|null>(null),busy=ref(false),error=ref(''),compare=ref(false),jobs=ref<Job[]>([])
const disks=ref<{node:string;root:number|null;data:number|null}[]>([]),middleware=ref<MiddlewareStatus[]>([]),supportError=ref('')
const promUp=ref<boolean|null>(null),promQL=ref('up'),promBusy=ref(false),promError=ref(''),promResult=ref<{metric:Record<string,string>;value:[number,string]}[]|null>(null)
let generation=0
async function loadHistory(){if(auth.restricted)return;const request=++generation;busy.value=true;error.value=''
 try{const h=await clusterApi.history('cluster',props.range);if(request!==generation)return;history.value=h
  if(auth.can('page.operations')){try{const d=await jobApi.list(100);if(request===generation)jobs.value=d.jobs}catch{if(request===generation)jobs.value=[]}}
 }catch(e){if(request===generation)error.value=(e as Error).message}finally{if(request===generation)busy.value=false}}
async function loadSupport(){if(auth.restricted)return;const issues:string[]=[]
 await Promise.allSettled([
  mwApi.health().then(d=>middleware.value=d).catch(()=>issues.push('中间件探测读取失败')),
  promApi.status().then(d=>promUp.value=d.up).catch(()=>{promUp.value=false;issues.push('Prometheus 状态读取失败')}),
  clusterApi.nodes().then(async nodes=>{const rows=await Promise.all(nodes.map(async n=>{const h=await clusterApi.history('node:'+n.name,'1h');const last=(key:string)=>h.series.find(s=>s.name===key)?.points.at(-1);const recent=(key:string)=>{const p=last(key);return p&&Date.now()/1000-p[0]<180?p[1]:null};return {node:n.name,root:recent('diskRootAvail'),data:recent('diskDataAvail')}}));disks.value=rows}).catch(()=>issues.push('磁盘水位读取失败')),
 ]);supportError.value=issues.join('；')}
watch(()=>props.range,()=>void loadHistory(),{immediate:true})
usePolling(()=>{if(!busy.value)void loadHistory();void loadSupport()},{immediate:false})
void loadSupport()
function series(prefix:string):ChartSeries[]{const s=(n:string)=>history.value?.series.find(v=>v.name===prefix+n)?.points||[];return[{name:prefix+'Used',label:'实际使用',points:s('Used'),color:'var(--chart-usage)',area:true},{name:prefix+'Req',label:'调度申请',points:s('Req'),color:'var(--chart-request)',dashed:true},{name:prefix+'Cap',label:'集群容量',points:s('Cap'),color:'var(--chart-capacity)',dashed:true}]}
const cpu=computed(()=>series('cpu')),mem=computed(()=>series('mem'))
const markers=computed(()=>{const span={'1h':3600,'6h':21600,'24h':86400,'7d':604800}[props.range];return jobs.value.filter(j=>Date.parse(j.createdAt)/1000>=Date.now()/1000-span).slice(-8).map(j=>({ts:Date.parse(j.createdAt)/1000,label:j.type==='scale'?'扩缩容':j.type==='nacos-publish'?'Nacos':'平台变更'}))})
function diskStatus(d:{root:number|null;data:number|null}){if(d.root===null&&d.data===null)return {severity:'unknown' as const,label:'暂无采样'};if(d.root!==null&&d.root<5*2**30||d.data!==null&&d.data<10*2**30)return{severity:'danger' as const,label:'空间不足'};if(d.data!==null&&d.data<20*2**30)return{severity:'warning' as const,label:'容量偏低'};return {severity:'ok' as const,label:d.data===null||d.root===null?'部分磁盘有采样':'水位正常'}}
async function runQuery(){if(!promQL.value.trim()||promBusy.value)return;promBusy.value=true;promError.value='';promResult.value=null
 try{const d=await promApi.query(promQL.value.trim());if(d.resultType!=='vector')throw new Error('此处支持即时向量，请使用返回指标序列的 PromQL。');promResult.value=d.result}
 catch(e){promError.value=(e as Error).message}finally{promBusy.value=false}}
</script>
<template>
 <div v-if="auth.restricted" class="inline-note"><OpsIcon name="shield"/><span><strong>基础设施数据需要全集群读取权限</strong>当前业务的应用、Pod 和告警仍可在其他页签查看。</span></div>
 <div v-else class="infrastructure">
  <div class="infra-heading"><div><h2>集群资源趋势</h2><p>全集群 · 节点容量和中间件不随业务筛选改变</p></div><button class="btn" :aria-pressed="compare" @click="compare=!compare"><OpsIcon :name="compare?'check':'layers'" :size="14"/>容量对比</button></div>
  <div v-if="error" class="inline-note error-note" role="alert">{{error}}<button class="btn" @click="loadHistory">重试</button></div>
  <div v-if="busy&&history?.range!==range" class="resource-grid"><div v-for="n in 2" :key="n" class="panel loading-block" role="status"><div v-for="i in 4" :key="i" class="skeleton"/></div></div>
  <div v-else-if="history?.range===range" class="resource-grid"><MetricHistoryCard title="CPU" :series="cpu" :format="fmtCores" :compare="compare" :markers="markers" :loading="busy"/><MetricHistoryCard title="内存" :series="mem" :format="fmtBytes" :compare="compare" :markers="markers" :loading="busy"/></div>
  <p class="infra-caption">每 30 秒采样 · 资源历史保留 7 天 · 竖线对应平台变更记录</p>
  <div v-if="supportError" class="inline-note error-note" role="status">{{supportError}}<button class="btn" @click="loadSupport">重试</button></div>
  <div class="support-grid"><section class="panel support-card"><div class="infra-heading"><div><h2>节点磁盘</h2><p>系统盘与 /data 剩余空间</p></div><span class="source-label">node-exporter</span></div><div class="table-scroll"><table class="data"><thead><tr><th>节点</th><th>系统盘</th><th>数据盘</th><th>状态</th></tr></thead><tbody><tr v-for="d in disks" :key="d.node"><td class="mono">{{d.node}}</td><td>{{fmtBytes(d.root)}}</td><td>{{fmtBytes(d.data)}}</td><td><StatusDot :severity="diskStatus(d).severity" :label="diskStatus(d).label"/></td></tr><tr v-if="!disks.length"><td colspan="4" class="text-2">暂无磁盘采样</td></tr></tbody></table></div></section>
  <section class="panel support-card"><div class="infra-heading"><div><h2>中间件健康</h2><p>协议探测 · 与 Pod 存活状态分别判断</p></div></div><div v-for="m in middleware" :key="m.kind" class="middleware-row"><div class="middleware-symbol"><OpsIcon name="database" :size="17"/></div><div><b>{{{mysql:'MySQL',redis:'Redis',elasticsearch:'Elasticsearch'}[m.kind]||m.kind}}</b><small>{{m.detail||'暂无探测详情'}}</small></div><span><StatusDot :severity="m.status==='up'?'ok':m.status==='down'?'danger':'unknown'" :label="m.status==='up'?'可用':m.status==='down'?'不可达':'未知'"/><small>{{m.latencyMs}} ms</small></span></div><p v-if="!middleware.length" class="infra-caption">暂无中间件探测结果</p></section></div>
  <details class="panel prom-panel"><summary><span><OpsIcon name="terminal" :size="16"/><b>高级指标查询</b><small>PromQL</small></span><StatusDot :severity="promUp===true?'ok':promUp===false?'warning':'unknown'" :label="promUp===true?'Prometheus 在线':promUp===false?'暂不可达':'检测中'"/></summary><div class="prom-content"><form @submit.prevent="runQuery"><input v-model="promQL" class="field mono" aria-label="PromQL 查询" placeholder="输入 PromQL，例如 up" maxlength="8192"/><button class="btn primary" :disabled="promBusy||!promQL.trim()">{{promBusy?'查询中…':'执行查询'}}</button></form><div v-if="promError" class="inline-note error-note" role="alert">{{promError}}</div><p v-if="promResult?.length===0" class="infra-caption">查询成功，没有匹配的指标序列。</p><div v-if="promResult?.length" class="table-scroll"><table class="data"><thead><tr><th>指标与标签</th><th>值</th></tr></thead><tbody><tr v-for="(row,i) in promResult.slice(0,50)" :key="i"><td class="mono prom-labels">{{JSON.stringify(row.metric)}}</td><td class="mono">{{row.value[1]}}</td></tr></tbody></table></div><p v-if="promResult&&promResult.length>50" class="infra-caption">已展示前 50 条，请缩小查询范围。</p></div></details>
 </div>
</template>
<style scoped>
.infra-heading{display:flex;align-items:center;justify-content:space-between;gap:14px;margin-bottom:17px}.infra-heading h2{font-size:15px;font-weight:600;margin:0 0 5px}.infra-heading p{font-size:11px;line-height:1.7;color:var(--text-2);margin:0}.infra-heading .btn{font-size:11px;min-height:33px}.infra-heading .btn[aria-pressed=true]{background:var(--ok-weak);border-color:var(--ok-border)}.resource-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}.resource-grid>.loading-block{min-height:320px;align-content:start;gap:30px}.infra-caption{font-size:11px;color:var(--text-2);line-height:1.8;margin:12px 0 23px}.support-grid{display:grid;grid-template-columns:minmax(0,1.15fr) minmax(0,1fr);gap:18px;margin-top:26px}.support-card{padding:20px;min-width:0}.source-label{font-size:10px;color:var(--text-2)}.table-scroll{overflow:auto}.support-card .data th,.support-card .data td{padding:12px 7px;font-size:11px}.support-card .data{font-size:11px}.middleware-row{display:flex;align-items:center;gap:10px;padding:14px 0;border-top:1px solid var(--border)}.middleware-symbol{width:32px;height:32px;border-radius:9px;background:var(--surface-inset);display:grid;place-items:center;color:var(--text-2);flex-shrink:0}.middleware-row>div:nth-child(2){flex:1;min-width:0}.middleware-row b{display:block;font-size:12px;font-weight:500}.middleware-row small{display:block;font-size:10px;line-height:1.7;color:var(--text-2);margin-top:5px;overflow-wrap:anywhere}.middleware-row>span{text-align:right;flex-shrink:0}.prom-panel{margin-top:24px;overflow:hidden}.prom-panel summary{display:flex;justify-content:space-between;align-items:center;gap:15px;padding:18px 20px;cursor:pointer;list-style:none}.prom-panel summary::-webkit-details-marker{display:none}.prom-panel summary>span:first-child{display:flex;gap:9px;align-items:center}.prom-panel summary b{font-size:13px;font-weight:500}.prom-panel summary small{font-size:10px;color:var(--text-2);margin-left:8px}.prom-content{padding:0 20px 20px}.prom-content form{display:flex;gap:12px;align-items:center;margin-bottom:15px}.prom-content input{flex:1;min-width:0;font-size:12px}.prom-content button{flex-shrink:0}.prom-content .data td{font-size:11px}.prom-labels{max-width:650px;overflow-wrap:anywhere;white-space:normal}@media(max-width:1050px){.resource-grid,.support-grid{grid-template-columns:1fr}}@media(max-width:700px){.support-card{padding:16px}.prom-panel summary{align-items:flex-start;flex-wrap:wrap}.prom-content form{flex-wrap:wrap}.prom-content input{min-width:200px}}
</style>
