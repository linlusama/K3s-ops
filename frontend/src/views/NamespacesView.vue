<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import {computed,onUnmounted,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {envApi} from '../api/endpoints'
import type {EnvRow,NsRow} from '../api/types'
import {useAuthStore} from '../stores/auth'
import {useScopeStore} from '../stores/scope'
import {usePolling} from '../composables/usePolling'
import {registeredEnvironments,namespaceMatches,namespaceEnvironmentName} from '../utils/environmentDirectory'
import {queryText} from '../utils/workspaceUX'
import {fmtAge,fmtDateTime} from '../utils/format'
import OpsIcon from '../components/common/OpsIcon.vue'
import OpsSelect from '../components/common/OpsSelect.vue'
import ReadFailure from '../components/common/ReadFailure.vue'
import EmptyState from '../components/common/EmptyState.vue'
import StatusDot from '../components/common/StatusDot.vue'
import DualTrackBar from '../components/common/DualTrackBar.vue'
import EnvironmentInformationDrawer from '../components/common/EnvironmentInformationDrawer.vue'
const route=useRoute(),router=useRouter(),auth=useAuthStore(),scope=useScopeStore()
const envs=ref<EnvRow[]>([]),namespaces=ref<NsRow[]>([]),loading=ref(true),busy=ref(false),error=ref(''),editing=ref('')
const envFilter=ref(queryText(route.query.environmentId,100)),query=ref(queryText(route.query.q||route.query.ns,128))
const options=computed(()=>[{value:'',label:'全部命名空间'},{value:'unassigned',label:'未归属环境'},...registeredEnvironments(envs.value).map(e=>({value:e.id,label:e.name}))])
const visible=computed(()=>namespaces.value.filter(n=>namespaceMatches(n,query.value)).sort((a,b)=>a.name.localeCompare(b.name)))
let version=0
async function fetchNamespaces(silent=false){const current=++version,filter=envFilter.value;if(!silent)busy.value=true;try{const [environments,rows]=await Promise.all([envApi.list(),envApi.namespaces(filter||undefined)]);if(current===version){envs.value=environments||[];namespaces.value=rows||[];error.value=''}}catch(e){if(current===version)error.value=(e as Error).message}finally{if(current===version){loading.value=false;busy.value=false}}}
const load=()=>fetchNamespaces(false)
void load()
usePolling(()=>fetchNamespaces(true),{immediate:false})
watch(envFilter,()=>{loading.value=true;namespaces.value=[];void load()},{flush:'sync'})
watch([envFilter,query],()=>{void router.replace({path:'/namespaces',query:{environmentId:envFilter.value||undefined,q:query.value||undefined}})})
watch(()=>[route.query.environmentId,route.query.q,route.query.ns],()=>{envFilter.value=queryText(route.query.environmentId,100);query.value=queryText(route.query.q||route.query.ns,128)})
async function saved(environmentId:string){if(envFilter.value)envFilter.value=environmentId||'unassigned';if(query.value.trim())query.value=editing.value;await load()}
onUnmounted(()=>version++)
function independent(n:NsRow){return n.environmentId==='unassigned'||n.environmentId.startsWith('namespace:')}
function workloads(n:NsRow){scope.set(n.environmentId);scope.setBusiness('');void router.push({path:'/workloads',query:{ns:n.name}})}
</script>
<template>
 <div class="page-container namespace-page">
  <header class="page-heading"><div><div class="eyebrow">NAMESPACES</div><h1>命名空间</h1><p>查看集群中的真实命名空间，管理信息、环境归属和运行资源。</p></div><router-link class="btn" to="/environments"><OpsIcon name="grid" :size="15"/>环境管理</router-link></header>
  <section class="namespace-toolbar" aria-label="命名空间筛选"><div><span>环境归属</span><OpsSelect v-model="envFilter" label="命名空间环境筛选" :options="options" searchable/></div><SearchField class="search-field" v-model="query" label="搜索命名空间" maxlength="128" placeholder="搜索名称、负责人或说明"/><button v-if="envFilter||query" class="btn clear-filter" @click="envFilter='';query=''">清除筛选</button><button class="btn refresh" :disabled="busy" @click="load"><OpsIcon name="refresh" :size="14" :class="{'is-spinning':busy}"/>刷新</button></section>
  <ReadFailure :message="error" :busy="busy" :stale="namespaces.length>0" @retry="load"/>
  <div class="namespace-summary"><span>{{loading&&!namespaces.length?'正在读取…':visible.length+' 个命名空间'}}</span><span>CPU 与内存展示实际用量及申请量</span></div>
  <div class="panel namespace-list"><div v-if="loading&&!namespaces.length" class="loading-block" role="status">正在读取命名空间…</div><EmptyState v-else-if="!visible.length&&!error" title="没有匹配的命名空间" desc="调整环境归属或搜索条件后重试。"/>
   <table v-else-if="visible.length" class="data"><thead><tr><th>命名空间 / 说明</th><th>环境归属</th><th>运行资源</th><th>资源用量</th><th>状态</th><th>负责人</th><th>操作</th></tr></thead><tbody>
    <tr v-for="n in visible" :key="n.name"><td class="namespace-identity"><strong :class="{mono:!n.displayName}">{{n.displayName||n.name}}</strong><code v-if="n.displayName">{{n.name}}</code><small v-if="n.description" :title="n.description">{{n.description}}</small></td>
     <td><span class="environment-badge" :class="{independent:independent(n)}">{{namespaceEnvironmentName(n,envs)}}</span></td>
     <td class="runtime-cell"><strong :title="`Deployment ${n.deployments} · StatefulSet ${n.statefulsets}`">{{n.deployments+n.statefulsets}} <span>个工作负载</span></strong><small>{{n.podCount}} Pod <i>·</i> {{n.pvcCount}} PVC</small><small v-if="n.attentionPods" class="sev-warning">{{n.attentionPods}} 个异常 Pod</small></td>
     <td class="resource-cell"><div><span>CPU</span><DualTrackBar :triple="n.resources" unit="cpu" compact/></div><div><span>内存</span><DualTrackBar :triple="n.resources" unit="mem" compact/></div></td>
     <td><StatusDot :severity="n.status==='Active'?'ok':n.status==='Terminating'?'warning':'unknown'" :label="n.status==='Active'?'使用中':n.status==='Terminating'?'删除中':n.status||'待确认'"/><small v-if="n.createdAt" class="namespace-age" :title="'创建于 '+fmtDateTime(n.createdAt)">{{fmtAge(n.createdAt)}}</small></td><td class="owner">{{n.owner||'—'}}</td>
     <td class="namespace-actions"><button v-if="auth.can('env.write')" class="btn" :aria-label="`编辑命名空间 ${n.name} 信息`" :disabled="n.status==='Terminating'" @click="editing=n.name">编辑信息</button><button v-if="auth.can('page.workloads')" class="btn" :aria-label="`查看 ${n.name} 的工作负载`" @click="workloads(n)">工作负载<OpsIcon name="right" :size="12"/></button></td>
    </tr>
   </tbody></table>
  </div>
  <EnvironmentInformationDrawer v-if="editing" kind="namespace" :id="editing" @close="editing=''" @saved="saved"/>
 </div>
</template>
<style scoped>
.eyebrow{font-size:9px;font-weight:600;letter-spacing:2px;color:var(--text-2);margin-bottom:12px}.namespace-toolbar{display:flex;align-items:flex-end;gap:12px;margin:26px 0 22px;flex-wrap:wrap}.namespace-toolbar>div:first-child{display:grid;gap:8px}.namespace-toolbar>div:first-child>span{font-size:11px;color:var(--text-2)}.namespace-toolbar :deep(.ops-select){min-width:220px}.namespace-toolbar .search-field{margin:0;min-width:230px;max-width:320px;flex:1}.namespace-toolbar .refresh{margin-left:auto}.namespace-summary{display:flex;justify-content:space-between;gap:14px;font-size:11px;color:var(--text-2);margin-bottom:13px}.namespace-list{padding:0;overflow:auto}.namespace-list table{min-width:980px}.namespace-identity{min-width:160px;max-width:230px}.namespace-identity strong{display:block;font-size:13px;font-weight:550;overflow-wrap:anywhere}.namespace-identity code{display:block;font-size:11px;color:var(--text-2);margin-top:6px;background:none;padding:0}.namespace-identity small{display:block;font-size:11px;color:var(--text-2);max-width:210px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;margin-top:7px}.environment-badge{display:inline-block;border:1px solid var(--border);border-radius:6px;padding:5px 8px;background:var(--surface-subtle);color:var(--text-2);font-size:11px;max-width:160px;overflow-wrap:anywhere}.environment-badge.independent{background:var(--warn-weak);border-color:var(--warn-border);color:var(--warn)}.runtime-cell{min-width:115px}.runtime-cell strong{font-size:14px;font-weight:550}.runtime-cell strong>span{font-size:11px;font-weight:400;color:var(--text-2)}.runtime-cell small{display:block;font-size:11px;color:var(--text-2);margin-top:7px}.runtime-cell small i{font-style:normal;margin:0 4px;color:var(--text-3)}.runtime-cell .sev-warning{color:var(--warn)}.resource-cell{min-width:190px}.resource-cell>div{display:flex;align-items:center;gap:8px}.resource-cell>div+div{margin-top:7px}.resource-cell>div>span{font-size:10px;color:var(--text-2);width:27px;flex-shrink:0}.resource-cell :deep(.dual.compact){flex:1}.namespace-age{display:block;font-size:10px;color:var(--text-2);margin-top:7px}.owner{font-size:12px;color:var(--text-2);min-width:70px;max-width:120px;overflow-wrap:anywhere}.namespace-actions{min-width:165px}.namespace-actions .btn{font-size:11px;margin:3px 3px 3px 0;padding:7px 9px;min-height:33px}
@media(max-width:700px){.namespace-toolbar{align-items:stretch}.namespace-toolbar>div:first-child{width:100%}.namespace-toolbar :deep(.ops-select){width:100%}.namespace-toolbar .search-field{width:100%;flex-basis:100%;max-width:none}.namespace-summary{flex-wrap:wrap;gap:6px}.namespace-summary>span:last-child{font-size:10px}}
</style>
