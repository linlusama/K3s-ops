<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {auditApi} from '../../api/audit'
import {envApi} from '../../api/endpoints'
import type {AuditEntry,NsRow} from '../../api/types'
import {useScopeStore} from '../../stores/scope'
import {useAuthStore} from '../../stores/auth'
import {auditCategories,auditLabel,auditOutcome,auditTimeWindow,auditTime} from '../../utils/audit'
import {businessMeta} from '../../utils/business'
import OpsSelect from './OpsSelect.vue'
import SearchField from './SearchField.vue'
import StatusDot from './StatusDot.vue'
import OpsIcon from './OpsIcon.vue'
import DetailDrawer from './DetailDrawer.vue'
import EmptyState from './EmptyState.vue'
import ListPager from './ListPager.vue'

const emit=defineEmits<{task:[id:string]}>(),scope=useScopeStore(),auth=useAuthStore()
const rows=ref<AuditEntry[]>([]),total=ref(0),page=ref(1),size=20,busy=ref(false),error=ref(''),snapshot=ref(''),since=ref('')
const query=ref(''),actor=ref(''),category=ref(''),result=ref(''),namespace=ref(''),event=ref('operation'),range=ref('7d'),start=ref(''),end=ref('')
const namespaces=ref<NsRow[]>([]),selected=ref<AuditEntry|null>(null)
const namespaceOptions=computed(()=>[{value:'',label:'全部名称空间'},...namespaces.value.filter(n=>!scope.envId||n.environmentId===scope.envId).map(n=>({value:n.name,label:n.name}))])
const rangeOptions=[{value:'24h',label:'最近 24 小时'},{value:'7d',label:'最近 7 天'},{value:'30d',label:'最近 30 天'},{value:'all',label:'全部时间'},{value:'custom',label:'自定义时间'}]
let generation=0,alive=true,timer:ReturnType<typeof setTimeout>|undefined
void envApi.namespaces().then(data=>{if(alive)namespaces.value=data||[]}).catch(()=>{})
async function load(reset=false){
 const ticket=++generation;if(timer)clearTimeout(timer)
 if(reset){const window=auditTimeWindow(range.value,start.value,end.value);if(window.error){error.value=window.error;busy.value=false;rows.value=[];total.value=0;return}page.value=1;since.value=window.start;snapshot.value=window.end}
 busy.value=true;error.value=''
 try{
  const data=await auditApi.query({page:page.value,pageSize:size,event:event.value,q:query.value.trim(),actor:actor.value.trim(),category:category.value,result:result.value,namespace:namespace.value,business:scope.businessId,environment:scope.envId,start:since.value,end:snapshot.value})
  if(alive&&ticket===generation){rows.value=data.entries||[];total.value=data.total;snapshot.value=data.asOf}
 }catch(e){if(alive&&ticket===generation)error.value=(e as Error).message}
 finally{if(alive&&ticket===generation)busy.value=false}
}
function changed(){generation++;rows.value=[];total.value=0;selected.value=null;busy.value=true;if(timer)clearTimeout(timer);timer=setTimeout(()=>void load(true),250)}
watch([query,actor,category,result,namespace,event,range,start,end,()=>scope.envId,()=>scope.businessId,()=>auth.accessKey],changed,{flush:'sync'})
watch(()=>scope.envId,()=>{namespace.value=''}, {flush:'sync'})
function goPage(value:number){page.value=value;void load()}
function reset(){query.value='';actor.value='';category.value='';result.value='';namespace.value='';event.value='operation';range.value='7d';start.value='';end.value=''}
function openTask(id:string){selected.value=null;emit('task',id)}
void load(true)
onUnmounted(()=>{alive=false;generation++;if(timer)clearTimeout(timer)})
</script>
<template>
 <section class="audit-workspace" aria-label="操作审计">
  <div class="audit-intro"><div><h2>操作记录</h2><p>查看谁在什么时间操作了哪个对象，以及提交结果。</p></div><button class="btn" :disabled="busy" @click="load(true)"><OpsIcon name="refresh" :size="14" :class="{'is-spinning':busy}"/>{{busy?'查询中…':'刷新记录'}}</button></div>
  <div class="audit-filters">
   <div class="filter-line"><OpsSelect v-model="range" label="审计时间范围" :options="rangeOptions"/><SearchField v-model="actor" label="筛选操作账号" placeholder="操作账号" maxlength="100"/><OpsSelect v-model="category" label="操作类型" :options="auditCategories"/><OpsSelect v-model="result" label="操作结果" :options="[{value:'',label:'全部结果'},{value:'success',label:'成功'},{value:'submitted',label:'已提交'},{value:'denied',label:'已拒绝'},{value:'failed',label:'失败'}]"/></div>
   <div v-if="range==='custom'" class="custom-time"><label>开始时间<input v-model="start" class="field" type="datetime-local" step="1" aria-label="审计开始时间"/></label><span>至</span><label>结束时间<input v-model="end" class="field" type="datetime-local" step="1" aria-label="审计结束时间"/></label><small>北京时间 UTC+8</small></div>
   <div class="filter-line"><SearchField v-model="query" label="搜索审计记录" placeholder="搜索应用、操作对象、任务号或来源 IP" maxlength="200"/><OpsSelect v-model="namespace" label="审计名称空间" :options="namespaceOptions" searchable/><OpsSelect v-model="event" label="审计记录类型" :options="[{value:'operation',label:'操作记录'},{value:'execution',label:'执行事件'},{value:'',label:'全部记录'}]"/><button type="button" class="btn reset-filters" @click="reset">重置筛选</button></div>
  </div>
  <div class="audit-caption"><span>{{busy?'正在查询':total+' 条匹配记录'}}<template v-if="scope.businessId"> · {{businessMeta(scope.businessId).name}}</template></span><span v-if="snapshot">查询截至 {{auditTime(snapshot)}}</span></div>
  <p v-if="error" class="form-error audit-error" role="alert">{{error}}<button class="btn" :disabled="busy" @click="load(true)">重试查询</button></p>
  <div class="audit-table panel" :aria-busy="busy">
   <table class="data"><thead><tr><th>操作时间</th><th>操作账号</th><th>做了什么</th><th>操作对象</th><th>结果</th><th></th></tr></thead><tbody>
    <tr v-if="busy&&!rows.length"><td colspan="6"><div class="skeleton" style="width:65%"/></td></tr>
    <tr v-for="(row,index) in rows" :key="row.id||row.at+index"><td class="audit-at">{{auditTime(row.at)}}<small>{{row.sourceIp||'来源 IP 未记录'}}</small></td><td><strong class="audit-actor">{{row.actor||'系统'}}</strong><small>{{row.source==='mcp'?'MCP':row.source==='web'?'网页操作':'历史 / 系统记录'}}</small></td><td><span class="audit-action">{{auditLabel(row)}}</span><small v-if="row.attemptedActor">尝试账号：{{row.attemptedActor}}</small></td><td class="audit-target"><span :title="row.target">{{row.target||'—'}}</span><small>{{[row.namespace,row.business?businessMeta(row.business).name:''].filter(Boolean).join(' · ')||'平台级操作'}}</small></td><td><StatusDot :severity="auditOutcome(row).severity" :label="auditOutcome(row).label"/></td><td class="num"><button class="btn" :aria-label="'查看审计详情 '+index" @click="selected=row">详情<OpsIcon name="right" :size="13"/></button></td></tr>
   </tbody></table>
   <EmptyState v-if="!busy&&!error&&!rows.length" title="没有匹配的操作记录" desc="调整时间、账号或操作类型后重试。未开启审计时的操作无法补录。"/>
  </div>
  <ListPager :page="page" :total="total" :size="size" @update:page="goPage"/>
  <p class="audit-note">“已提交”表示平台已接收操作，异步发布、重启等最终结果请查看关联任务。操作记录与执行事件分别保留，记录中不保存密码、Token 或配置值。</p>
  <DetailDrawer :open="!!selected" title="操作审计详情" :subtitle="selected?auditTime(selected.at)+' · '+selected.actor:''" @close="selected=null">
   <template v-if="selected"><div class="audit-detail-title"><OpsIcon name="shield" :size="21"/><h3>{{auditLabel(selected)}}</h3><StatusDot :severity="auditOutcome(selected).severity" :label="auditOutcome(selected).label"/></div><dl class="key-values audit-detail"><dt>操作账号</dt><dd>{{selected.actor}}</dd><template v-if="selected.attemptedActor"><dt>尝试账号</dt><dd>{{selected.attemptedActor}}（未验证）</dd></template><dt>操作时间</dt><dd>{{auditTime(selected.at)}} · 北京时间</dd><dt>业务归属</dt><dd>{{selected.business?businessMeta(selected.business).name:'—'}}</dd><dt>名称空间</dt><dd>{{selected.namespace||'平台级操作'}}</dd><dt>操作对象</dt><dd>{{selected.target||'—'}}</dd><dt>动作标识</dt><dd>{{selected.action}}</dd><dt>操作摘要</dt><dd>{{selected.summary||'历史记录未提供摘要'}}</dd><dt>操作来源</dt><dd>{{selected.source==='mcp'?'MCP':selected.source==='web'?'平台网页':'历史 / 系统记录'}}</dd><dt>来源 IP</dt><dd>{{selected.sourceIp||'未记录'}}</dd><template v-if="selected.method"><dt>请求接口</dt><dd>{{selected.method}} {{selected.route}}</dd></template><template v-if="selected.statusCode"><dt>HTTP 结果</dt><dd>{{selected.statusCode}} · {{selected.durationMs||0}} ms</dd></template><template v-if="selected.requestId"><dt>请求编号</dt><dd>{{selected.requestId}}</dd></template><template v-if="selected.jobId"><dt>关联任务</dt><dd><button class="btn" @click="openTask(selected.jobId!)">查看任务<OpsIcon name="right" :size="13"/></button><code>{{selected.jobId}}</code></dd></template></dl><p v-if="auditOutcome(selected).value==='submitted'" class="inline-note">这是操作的提交记录。执行是否成功，请查看关联任务及应用当前运行状态。</p></template>
  </DetailDrawer>
 </section>
</template>
<style scoped>
.audit-workspace{min-width:0}.audit-intro{display:flex;justify-content:space-between;gap:15px;align-items:center;margin-bottom:20px}.audit-intro h2{font-size:17px;margin:0 0 8px;font-weight:600}.audit-intro p{margin:0;color:var(--text-2);font-size:12px;line-height:1.7}.audit-intro .btn{white-space:nowrap}.audit-filters{display:grid;gap:12px;border:1px solid var(--border);border-radius:12px;padding:18px;background:var(--panel)}.filter-line{display:flex;gap:10px;flex-wrap:wrap;align-items:center}.filter-line :deep(.ops-select){min-width:150px;flex:1}.filter-line :deep(.select-trigger){width:100%;min-height:40px}.filter-line :deep(.ops-search){flex:1.4;width:auto;min-width:180px}.filter-line:nth-last-child(1) :deep(.ops-search){flex:2.4}.reset-filters{min-height:40px}.custom-time{display:flex;align-items:flex-end;gap:12px;flex-wrap:wrap;padding:5px 0 8px}.custom-time label{display:grid;gap:8px;font-size:12px;color:var(--text-2)}.custom-time>span,.custom-time>small{font-size:11px;color:var(--text-2);padding-bottom:13px}.custom-time input{font-size:12px;min-height:40px}.audit-caption{display:flex;justify-content:space-between;gap:12px;font-size:11px;color:var(--text-2);margin:20px 1px 12px}.audit-table{overflow-x:auto}.audit-table table{min-width:860px}.audit-table th{font-size:11px}.audit-table td{padding-top:17px;padding-bottom:17px;font-size:12px;vertical-align:middle}.audit-table td small{display:block;font-size:10px;margin-top:8px;color:var(--text-2);font-weight:400;line-height:1.6}.audit-at{white-space:nowrap;font-variant-numeric:tabular-nums}.audit-actor{font-size:12px;font-weight:550}.audit-action{font-weight:500}.audit-target{max-width:290px}.audit-target>span{display:block;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.audit-table .btn{min-height:33px;font-size:11px;padding:6px 9px}.audit-error{display:flex;justify-content:space-between;align-items:center;gap:15px}.audit-note{font-size:11px;color:var(--text-2);line-height:1.9;margin:12px 0 0}.audit-detail-title{display:flex;align-items:center;gap:12px;margin-bottom:25px}.audit-detail-title h3{flex:1;margin:0;font-size:17px}.audit-detail dd{overflow-wrap:anywhere;line-height:1.8}.audit-detail dd code{display:block;color:var(--text-2);font-size:11px;margin-top:10px}@media(max-width:700px){.audit-intro{align-items:flex-start}.audit-filters{padding:13px}.filter-line{gap:8px}.filter-line :deep(.ops-select){min-width:140px}.filter-line :deep(.ops-search){flex-basis:100%}.audit-caption{flex-wrap:wrap}.custom-time label{width:100%}.custom-time input{width:100%;box-sizing:border-box}.custom-time>span{display:none}}
</style>
