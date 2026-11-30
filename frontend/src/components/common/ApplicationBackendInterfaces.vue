<script setup lang="ts">
import SearchField from './SearchField.vue'
import {computed,onUnmounted,ref,watch} from 'vue'
import {useRouter} from 'vue-router'
import {frontendBackendInterfaces,type FrontendApplication,type FrontendBackends,type FrontendBackendRow} from '../../api/frontendBackends'
import {useAuthStore} from '../../stores/auth'
import {copyText} from '../../utils/clipboard'
import {toast} from '../../utils/toast'
import {fmtDateTime} from '../../utils/format'
import OpsIcon from './OpsIcon.vue'
const props=defineProps<{target:FrontendApplication}>()
const auth=useAuthStore(),router=useRouter(),data=ref<FrontendBackends|null>(null),busy=ref(false),error=ref(''),query=ref('')
let generation=0,abort:AbortController|undefined
const rows=computed(()=>{const q=query.value.trim().toLowerCase();return (data.value?.rows||[]).filter(r=>!q||[r.path,r.upstream,r.target?.service,r.target?.namespace,...r.target?.workloads.map(w=>w.displayName+' '+w.name)||[]].some(v=>v?.toLowerCase().includes(q)))})
async function load(fresh=false){
 const request=++generation,target={...props.target};abort?.abort();abort=new AbortController();busy.value=true;error.value=''
 try{const result=await frontendBackendInterfaces(target,fresh,abort.signal);if(request===generation)data.value=result}
 catch(e){if(request===generation)error.value=(e as Error).message}
 finally{if(request===generation)busy.value=false}
}
watch([()=>props.target.namespace,()=>props.target.kind,()=>props.target.name,()=>props.target.uid,()=>auth.accessKey],()=>{data.value=null;query.value='';void load()},{immediate:true})
onUnmounted(()=>{generation++;abort?.abort()})
const status=(r:FrontendBackendRow)=>({linked:'已关联服务',external:'配置访问地址',unresolved:'动态目标待确认',restricted:'目标超出授权范围'}[r.status])
async function copy(value:string){try{await copyText(value);toast('接口地址已复制','ok')}catch{toast('请选中接口地址手动复制','error')}}
function openWorkload(row:FrontendBackendRow){const w=row.target?.workloads[0];if(w&&auth.can('page.workloads'))void router.push({path:'/workloads',query:{ns:row.target!.namespace,wl:w.kind+'/'+w.name}})}
</script>
<template>
 <section class="backend-interfaces" aria-label="前端调用的后端接口">
  <div class="backend-heading"><div><h3>后端接口 <span v-if="data">{{data.rows.length}}</span></h3><p>{{target.namespace}} · 当前环境的代理规则与公开接口配置</p></div><button class="btn" :disabled="busy" @click="load(true)"><OpsIcon name="refresh" :class="{'is-spinning':busy}" :size="13"/>{{busy?'读取中…':'刷新接口'}}</button></div>
  <div v-if="error" class="inline-note error-note" role="alert"><span>接口信息读取失败：{{error}}</span><button class="btn" :disabled="busy" @click="load(true)">重试</button></div>
  <div v-if="busy&&!data" class="backend-empty" role="status"><OpsIcon name="refresh" :size="16" class="is-spinning"/>正在读取当前应用的代理配置…</div>
  <template v-if="data">
   <div v-if="data.warnings.length" class="backend-notes" role="status"><p v-for="warning in data.warnings" :key="warning"><OpsIcon name="circle" :size="12"/>{{warning}}</p></div>
   <div v-if="data.rows.length" class="backend-toolbar"><span>请求路径 → 实际后端地址 → 关联服务</span><SearchField class="search-field" v-model="query" label="筛选后端接口" placeholder="搜索路径、地址或服务"/></div>
   <div v-if="data.rows.length" class="backend-table"><table class="data"><thead><tr><th>请求路径 / 配置</th><th>后端接口</th><th>关联服务</th><th>操作</th></tr></thead><tbody><tr v-for="r in rows" :key="r.container+r.path+r.upstream+r.source">
    <td class="path-cell"><code>{{r.path}}</code><span v-if="r.match&&r.match!=='prefix'" class="match-label">{{r.match}}</span><small>{{r.source}}<template v-if="r.container"> · {{r.container}}</template></small><details v-if="r.requestURLs.length||r.rewrite||r.file" class="route-details"><summary>调用地址与规则</summary><div v-for="url in r.requestURLs" :key="url" class="request-address"><code>{{url}}</code><button class="btn" :aria-label="'复制调用地址 '+r.path" @click="copy(url)">复制</button></div><p v-if="r.rewrite"><span>路径重写</span><code>{{r.rewrite}}</code></p><p v-if="r.file"><span>配置来源</span><code>{{r.file}}<template v-if="r.line">:{{r.line}}</template></code></p><p v-if="r.pod"><span>采样实例</span><code>{{r.pod}}</code></p></details></td>
    <td class="upstream-cell"><code v-if="r.upstream">{{r.upstream}}</code><span v-else class="text-2">{{r.status==='restricted'?'按账号授权隐藏':'运行时变量，暂未解析目标'}}</span><small class="backend-status" :class="{linked:r.status==='linked'}"><i/>{{status(r)}}</small></td>
    <td class="target-cell"><template v-if="r.target"><strong>{{r.target.service}}</strong><small>{{r.target.namespace}} · Service :{{r.target.port}}</small><span v-for="w in r.target.workloads" :key="w.kind+w.name" class="related-workload">{{w.displayName}}<small>{{w.kind}} · {{w.ready}} / {{w.desired}} 就绪</small></span></template><span v-else class="text-2">{{r.status==='restricted'?'无权查看关联资源':r.status==='unresolved'?'未确认':'未匹配集群 Service'}}</span></td>
    <td class="backend-actions"><button v-if="r.upstream" class="btn" :aria-label="'复制后端接口 '+r.path" @click="copy(r.upstream)"><OpsIcon name="copy" :size="12"/>复制地址</button><button v-if="r.target?.workloads.length&&auth.can('page.workloads')" class="btn" @click="openWorkload(r)">服务详情<OpsIcon name="right" :size="12"/></button></td>
   </tr><tr v-if="!rows.length"><td colspan="4" class="backend-empty">没有匹配的后端接口，请调整筛选条件。</td></tr></tbody></table></div>
   <div v-else-if="!busy" class="backend-empty"><OpsIcon name="network" :size="24"/><strong>{{data.externalScripts?.length?'此页面使用外部集成脚本':'暂未发现后端接口声明'}}</strong><span>{{data.externalScripts?.length?'未发现可确认的集群后端接口，以下为页面声明的外部 SDK 资源。':'仅展示实际读取到的代理规则和公开接口配置；动态生成的调用目标需结合构建配置或链路追踪核对。'}}</span><code v-for="script in data.externalScripts||[]" :key="script" class="external-script">{{script}}</code></div>
   <p class="backend-footnote"><span>配置关联用于定位调用目标，实际可用性请结合运行状态与链路追踪判断。</span><time v-if="data.checkedAt">读取于 {{fmtDateTime(data.checkedAt)}}</time></p>
  </template>
 </section>
</template>
<style scoped>
.backend-heading{display:flex;align-items:flex-start;justify-content:space-between;gap:15px;margin:7px 0 19px}.backend-heading h3{font-size:16px;margin:0;font-weight:600}.backend-heading h3>span{font-size:11px;margin-left:7px;color:var(--text-2);font-weight:400}.backend-heading p{font-size:11px;color:var(--text-2);line-height:1.8;margin:7px 0 0}.backend-heading .btn,.backend-actions .btn{font-size:11px;min-height:32px;white-space:nowrap}.backend-notes{padding:11px 13px;background:var(--bg);border:1px solid var(--border);border-radius:9px;margin-bottom:18px}.backend-notes p{font-size:11px;color:var(--text-2);line-height:1.8;margin:4px 0;display:flex;gap:7px;align-items:flex-start}.backend-notes svg{flex-shrink:0;margin-top:4px}.backend-toolbar{display:flex;align-items:center;justify-content:space-between;gap:15px;margin:0 0 13px}.backend-toolbar>span{font-size:11px;color:var(--text-2)}.backend-toolbar .search-field{width:240px}.backend-toolbar input{font-size:11px;width:100%}.backend-table{overflow:auto;border:1px solid var(--border);border-radius:10px}.backend-table table{min-width:720px;table-layout:fixed}.backend-table th,.backend-table td{padding:15px 12px;font-size:11px;vertical-align:top}.backend-table th:nth-child(1){width:25%}.backend-table th:nth-child(2){width:31%}.backend-table th:nth-child(3){width:27%}.backend-table code{font:11px/1.85 var(--mono);overflow-wrap:anywhere;user-select:all}.backend-table small{display:block;font-size:10px;color:var(--text-2);line-height:1.8;margin-top:6px;overflow-wrap:anywhere}.path-cell>code{font-weight:600}.match-label{font-size:9px;background:var(--bg);border:1px solid var(--border);padding:1px 4px;border-radius:4px;margin-left:5px;color:var(--text-2)}.upstream-cell>code{display:block}.backend-status{display:flex!important;align-items:center;gap:5px}.backend-status i{width:4px;height:4px;border-radius:50%;background:currentColor}.backend-status.linked{color:var(--ok)}.target-cell strong{font-size:11px;font-weight:550;overflow-wrap:anywhere}.related-workload{display:block;margin-top:12px;overflow-wrap:anywhere}.related-workload small{margin-top:3px}.backend-actions .btn+.btn{margin-top:7px}.route-details{margin-top:10px;font-size:10px}.route-details summary{cursor:pointer;color:var(--text-2);font-size:10px}.route-details p{margin:9px 0 0}.route-details p>span{display:block;color:var(--text-2);margin-bottom:2px}.route-details code{font-size:10px}.request-address{display:flex;align-items:flex-start;gap:6px;margin-top:9px;min-width:0}.request-address code{flex:1;min-width:0}.request-address .btn{font-size:10px;min-height:23px;padding:2px 5px;flex-shrink:0}.backend-empty{padding:35px 20px!important;display:flex;flex-direction:column;align-items:center;text-align:center;gap:12px;color:var(--text-2);font-size:12px;line-height:1.9}.external-script{display:block;max-width:100%;font-size:11px;overflow-wrap:anywhere;white-space:normal;text-align:left}.backend-empty span{font-size:11px;max-width:430px}.backend-footnote{display:flex;justify-content:space-between;gap:15px;font-size:10px;color:var(--text-2);line-height:1.8;margin:15px 0}.backend-footnote time{white-space:nowrap;flex-shrink:0}.error-note{font-size:12px}@media(max-width:700px){.backend-toolbar{align-items:flex-start;flex-direction:column}.backend-toolbar .search-field{width:100%}.backend-footnote{flex-direction:column;gap:6px}.backend-heading .btn{flex-shrink:0}}
</style>
