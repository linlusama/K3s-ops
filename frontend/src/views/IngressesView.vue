<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { gatewayApi, type GatewayOptions, type GatewayPlan, type GatewayRequest, type GatewayRoute, type GatewaySpec } from '../api/gateway'
import { envApi, jobApi } from '../api/endpoints'
import type { EnvRow, Job, NsRow } from '../api/types'
import { useAuthStore } from '../stores/auth'
import { useScopeStore } from '../stores/scope'
import { usePolling } from '../composables/usePolling'
import { useLatestResult } from '../composables/useLatestResult'
import { businessMeta, pageWindow } from '../utils/business'
import { releaseRequestID } from '../api/releases'
import {gatewayEditDraft} from '../utils/gatewayRoutes'
import { toast } from '../utils/toast'
import OpsSelect from '../components/common/OpsSelect.vue'
import OpsIcon from '../components/common/OpsIcon.vue'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import EmptyState from '../components/common/EmptyState.vue'
import ListPager from '../components/common/ListPager.vue'
import JobProgress from '../components/common/JobProgress.vue'

const auth=useAuthStore(),scope=useScopeStore(),route=useRoute()
const ns=ref(''),nss=ref<NsRow[]>([]),envs=ref<EnvRow[]>([]),initialLoading=ref(true),loading=ref(false),contextLoading=ref(false),contextError=ref(''),error=ref(''),query=ref(''),page=ref(1)
const empty=():GatewayOptions=>({routes:[],services:[],classes:[],tlsSecrets:[],frozen:false,writable:false,writeReason:''})
const data=ref<GatewayOptions>(empty())
const namespaceOptions=computed(()=>nss.value.filter(n=>!scope.envId||envs.value.find(e=>e.id===scope.envId)?.namespaces.includes(n.name)).map(n=>({value:n.name,label:n.name})))
const businessOptions=computed(()=>[...new Set([...data.value.routes.map(r=>r.business),...data.value.services.map(s=>s.business)])].sort().map(b=>({value:b,label:businessMeta(b).name})))
const visible=computed(()=>data.value.routes.filter(r=>(!scope.businessId||r.business===scope.businessId)&&[r.name,...r.hosts,...r.rules.map(p=>p.backendSvc)].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))
const windowed=computed(()=>pageWindow(visible.value,page.value))
const canWrite=computed(()=>auth.can('ingress.write')&&data.value.writable&&!data.value.frozen&&!error.value&&!contextError.value&&!contextLoading.value&&!!ns.value)
const serviceCount=computed(()=>data.value.services.filter(s=>!scope.businessId||s.business===scope.businessId).length)
let epoch=0,contextEpoch=0,inFlightTarget=''
async function load(opts:{silent?:boolean}={}){
  if(!ns.value){if(!contextLoading.value)initialLoading.value=false;loading.value=false;return}
  const id=++epoch,current=ns.value
  inFlightTarget=current
  if(!opts.silent)loading.value=true
  try{const next=await gatewayApi.options(current);if(id===epoch){data.value=next;error.value=''}}
  catch(e){if(id===epoch)error.value=(e as Error).message}
  finally{if(id===epoch){inFlightTarget='';initialLoading.value=false;loading.value=false}}
}
function alignNamespace(){const allowed=namespaceOptions.value.map(n=>n.value);if(!allowed.includes(ns.value))ns.value=allowed.includes(String(route.query.ns||''))?String(route.query.ns):allowed.includes('test-b')?'test-b':allowed[0]||''}
async function loadContext(){
  if(contextLoading.value)return
  const cid=++contextEpoch;contextLoading.value=true
  if(!nss.value.length)initialLoading.value=true
  try{
    const [nextNss,nextEnvs]=await Promise.all([envApi.namespaces(),envApi.list()])
    if(cid!==contextEpoch)return
    const prevNs=ns.value
    nss.value=nextNss;envs.value=nextEnvs;contextError.value=''
    alignNamespace()
    if(!ns.value){data.value=empty();initialLoading.value=false;loading.value=false;return}
    if(prevNs===ns.value&&inFlightTarget!==ns.value)void load()
  }catch(e){if(cid===contextEpoch){contextError.value=(e as Error).message;if(!ns.value)initialLoading.value=false}}
  finally{if(cid===contextEpoch)contextLoading.value=false}
}
function refresh(){return contextError.value||!nss.value.length||!ns.value?loadContext():load()}
onMounted(()=>{void loadContext()})
watch(namespaceOptions,alignNamespace)
watch(ns,()=>{epoch++;inFlightTarget='';initialLoading.value=!!ns.value||contextLoading.value;data.value=empty();error.value='';page.value=1;close(true);void load()})
watch(()=>route.query.ns,v=>{if(typeof v==='string'&&namespaceOptions.value.some(n=>n.value===v))ns.value=v})
watch(()=>auth.accessKey,()=>{close(true);void load()})
watch([()=>scope.businessId,query],()=>page.value=1)
usePolling(()=>load({silent:true}),{immediate:false})
onUnmounted(()=>{epoch++;contextEpoch++;editorGeneration++})

const open=ref(false),action=ref<GatewayRequest['action']>('create'),busy=ref(false),formError=ref(''),confirmed=ref(false),task=ref<Job|null>(null),taskId=ref(''),taskError=ref(''),details=ref<GatewayRoute|null>(null)
const blank=():GatewaySpec=>({name:'',business:'',class:'traefik',host:'',tlsSecret:'',paths:[{path:'/',pathType:'Prefix',service:'',port:''}],uid:'',version:'',reason:''})
const form=ref<GatewaySpec>(blank())
const editingRoute=ref<GatewayRoute|null>(null),formNamespace=ref('')
let editorGeneration=0
const {data:plan,loading:planning,run:runPlan,invalidate}=useLatestResult<GatewayPlan>(()=>JSON.stringify([ns.value,action.value,form.value]))
let requestId=releaseRequestID()
watch(()=>JSON.stringify([ns.value,action.value,form.value]),()=>{confirmed.value=false;requestId=releaseRequestID();formError.value=''},{flush:'sync'})
const formServices=computed(()=>data.value.services.filter(s=>s.business===form.value.business))
const selectedBusinessOptions=computed(()=>businessOptions.value.filter(b=>!auth.dataScope||auth.dataScope.allBusinesses||auth.dataScope.businesses.includes(b.value)))
const title=computed(()=>action.value==='create'?'新建网关路由':action.value==='delete'?'删除网关路由':'编辑网关路由')
const formValid=computed(()=>!!form.value.name&&!!form.value.business&&!!form.value.reason.trim()&&(action.value==='delete'||!!form.value.host&&!!form.value.class&&form.value.paths.length>0&&form.value.paths.every(p=>p.path.startsWith('/')&&!!p.service&&!!p.port)))
function begin(r?:GatewayRoute,remove=false){
  if(busy.value)return
  let draft:ReturnType<typeof gatewayEditDraft>|undefined
  try{if(r)draft=gatewayEditDraft(data.value.routes,r)}catch(e){error.value=(e as Error).message;details.value=null;return}
  if(remove&&!draft?.route.deletable)return
  editorGeneration++;formNamespace.value=ns.value;editingRoute.value=draft?.route||null
  action.value=r?(remove?'delete':'update'):'create'
  form.value=draft?draft.spec:blank()
  if(!r){form.value.business=scope.businessId&&selectedBusinessOptions.value.some(b=>b.value===scope.businessId)?scope.businessId:selectedBusinessOptions.value[0]?.value||'';form.value.class=data.value.classes.includes('traefik')?'traefik':data.value.classes[0]||''}
  form.value.reason='';formError.value='';task.value=null;taskId.value='';taskError.value='';confirmed.value=false;invalidate();details.value=null;open.value=true
}
function close(force=false){if(busy.value&&!force)return;editorGeneration++;open.value=false;details.value=null;invalidate()}
function chooseService(index:number,name:string){const p=form.value.paths[index];if(!p)return;p.service=name;p.port=formServices.value.find(s=>s.name===name)?.ports[0]||''}
watch(()=>form.value.business,()=>{if(!open.value||action.value!=='create')return;for(const p of form.value.paths){if(!formServices.value.some(s=>s.name===p.service)){p.service='';p.port=''}}})
async function preview(){if(!formValid.value||planning.value)return;formError.value='';try{await runPlan(()=>gatewayApi.plan(formNamespace.value,JSON.parse(JSON.stringify({action:action.value,spec:form.value}))))}catch(e){formError.value=(e as Error).message}}
async function loadTask(){if(!taskId.value||!open.value)return;const id=taskId.value,generation=editorGeneration;try{const result=await jobApi.detail(id);if(id===taskId.value&&generation===editorGeneration){task.value=result;taskError.value=''}}catch(e){if(id===taskId.value&&generation===editorGeneration)taskError.value=(e as Error).message}}
usePolling(loadTask,{immediate:false})
async function submit(){
  if(!plan.value||!confirmed.value||busy.value)return
  const generation=editorGeneration,targetNamespace=formNamespace.value
  busy.value=true;formError.value=''
  try{const result=await gatewayApi.change(targetNamespace,plan.value.request,plan.value.fingerprint,requestId);if(generation!==editorGeneration){toast(targetNamespace+' 路由变更已提交，请在变更任务中查看。','ok');return}taskId.value=result.jobId;await Promise.all([loadTask(),load()]);if(task.value?.state==='succeeded')toast(action.value==='delete'?'网关路由已删除':'网关路由已保存','ok')}
  catch(e){if(generation===editorGeneration)formError.value=(e as Error).message}
  finally{busy.value=false}
}
function addresses(r:GatewayRoute){return r.addresses.length?r.addresses.join('、'):'等待控制器上报'}
</script>

<template>
  <div class="page-container gateway-page">
    <header class="page-heading"><div><div class="eyebrow">TRAFFIC · INGRESS</div><h1>网关路由</h1><p>集中管理业务入口，把域名流量送到对应的网关与服务。</p></div><button v-if="auth.can('ingress.write')" class="btn primary" :disabled="!canWrite||!data.services.length||!data.classes.length" @click="begin()"><OpsIcon name="plus" :size="15"/>新建路由</button></header>
    <div class="route-toolbar"><div class="scope-fields"><OpsSelect v-model="ns" :disabled="busy||contextLoading" label="路由命名空间" :options="namespaceOptions" placeholder="选择命名空间"/><OpsSelect v-model="scope.businessId" label="路由业务" :options="[{value:'',label:'全部业务'},...businessOptions]"/></div><SearchField class="search-field" v-model="query" label="搜索网关路由" placeholder="搜索域名、路由或 Service"/><button class="btn" :disabled="loading||contextLoading" @click="refresh"><OpsIcon name="refresh" :size="15" :class="{'is-spinning':loading||contextLoading}"/>刷新</button></div>
    <p v-if="contextError" class="error-note" role="alert">{{contextError}} <button class="btn" :disabled="contextLoading" @click="loadContext">{{contextLoading?'重试中…':'重试'}}</button></p>
    <p v-if="error" class="error-note" role="alert">{{error}} <button class="btn" :disabled="loading||contextLoading" @click="load()">重试</button></p>
    <p v-if="data.writeReason" class="context-note">{{data.writeReason}}，路由可查看，暂不可变更。</p>
    <div class="route-summary"><div><span>入口规则</span><strong>{{visible.length}}<small>条</small></strong></div><div><span>HTTPS 入口</span><strong>{{visible.filter(r=>r.tls).length}}<small>条</small></strong></div><div><span>可关联服务</span><strong>{{serviceCount}}<small>个</small></strong></div><p><OpsIcon name="network" :size="18"/>域名 → 路径 → Service → 就绪 Pod</p></div>
    <div v-if="(initialLoading||contextLoading)&&!data.routes.length" class="loading-state" role="status">正在读取入口配置…</div>
    <EmptyState v-else-if="!ns&&!error&&!contextError&&!contextLoading" title="当前范围没有可用的命名空间" desc="请切换业务环境，或联系管理员确认命名空间权限。"/>
    <EmptyState v-else-if="!error&&!contextError&&!contextLoading&&!visible.length" :title="query?'没有匹配的路由':'当前范围还没有 Ingress 路由'" :desc="query?'试试域名、Service 或资源名称。':data.services.length?'已有 Service 可以直接关联入口，无需重建镜像。':'先发布业务服务并创建 Service，再来配置域名入口。'"/>
    <div class="route-list">
      <article v-for="r in windowed.items" :key="r.name" class="route-card">
        <div class="route-card-heading"><span class="route-symbol"><OpsIcon name="network" :size="21"/></span><div class="route-identity"><h2>{{r.hosts.join(' · ')||'默认域名规则'}}</h2><p>{{r.name}}<span>·</span>{{businessMeta(r.business).name}}<span>·</span>{{ns}}</p></div><span class="protocol-badge" :class="{secure:r.tls}"><OpsIcon :name="r.tls?'shield':'network'" :size="13"/>{{r.tls?'HTTPS':'HTTP'}}</span></div>
        <div class="path-list"><div v-for="(p,i) in r.rules" :key="i" class="path-row"><code>{{p.path||'/'}}</code><OpsIcon name="arrow" :size="15"/><div class="backend"><strong>{{p.backendSvc}}<small>:{{p.backendPort}}</small></strong><span>Service<span v-if="data.services.find(s=>s.name===p.backendSvc)"> · {{data.services.find(s=>s.name===p.backendSvc)?.ready}} 个就绪 Pod</span></span></div><span class="path-type">{{r.editable?r.spec.paths[i]?.pathType:'路由规则'}}</span></div></div>
        <footer class="route-card-footer"><div><span class="controller-chip">{{r.class||'默认控制器'}}</span><span class="source-label">{{r.source}}<template v-if="r.jenkinsJob"> · 保存同步 Jenkins</template></span></div><div class="row-actions"><button class="btn" @click="details=r">查看详情</button><button v-if="auth.can('ingress.write')" class="btn" :disabled="!canWrite||!r.editable" :title="r.readOnlyReason||'编辑现有入口规则'" @click="begin(r)"><OpsIcon name="edit" :size="13"/>编辑路由</button></div></footer>
      </article>
    </div>
    <ListPager v-model:page="page" :total="visible.length"/>
    <p class="page-footnote">Ingress 负责 HTTP / HTTPS 入口分流，Service 会把请求分配到就绪 Pod。域名解析与网关内部路由需要分别配置。</p>

    <DetailDrawer :open="!!details" title="路由详情" :subtitle="details?`${details.name} · ${ns}`:''" @close="details=null">
      <template v-if="details"><dl class="detail-list"><dt>业务</dt><dd>{{businessMeta(details.business).name}}</dd><dt>配置来源</dt><dd>{{details.source}}</dd><dt>入口控制器</dt><dd>{{details.class||'默认控制器'}}</dd><dt>控制器地址</dt><dd>{{addresses(details)}}</dd><dt>传输协议</dt><dd>{{details.tls?'HTTPS · 已关联 TLS Secret':'HTTP'}}</dd><dt v-if="details.spec.tlsSecret">证书 Secret</dt><dd v-if="details.spec.tlsSecret">{{details.spec.tlsSecret}}</dd></dl><div class="detail-rules"><div v-for="(p,i) in details.rules" :key="i"><code>{{p.host}}{{p.path}}</code><span>→ {{p.backendSvc}}:{{p.backendPort}}</span></div></div><p class="context-note">{{details.readOnlyReason||(details.jenkinsJob?'修改后同步应用流水线中的入口配置，后续发布继续使用。':details.editable?'可直接编辑现有入口；保存时保留原有控制器注解。':'当前规则暂不支持编辑。')}}</p><p class="context-note">控制器地址仅用于配置 DNS / hosts，不代表平台已经验证域名可访问。</p></template>
      <template #footer><button class="btn" @click="details=null">关闭</button><div class="row-actions" v-if="details?.editable&&auth.can('ingress.write')"><button v-if="details.deletable" class="btn danger" :disabled="!canWrite" @click="begin(details,true)">删除路由</button><button class="btn primary" :disabled="!canWrite" @click="begin(details)">编辑路由</button></div></template>
    </DetailDrawer>

    <DetailDrawer :open="open" :title="taskId?'路由变更结果':title" :subtitle="`${formNamespace} · ${form.business?businessMeta(form.business).name:'选择业务'}`" @close="close">
      <template v-if="taskId"><div class="result-card"><OpsIcon :name="task?.state==='succeeded'?'check':'clock'" :size="24"/><h3>{{task?.state==='succeeded'?'变更完成':task?.state==='partial'||task?.state.startsWith('failed')?'变更需要检查':'正在核对变更结果'}}</h3><p>{{task?.result||'正在读取任务状态…'}}</p><code>{{taskId}}</code></div><JobProgress v-if="task" :stages="task.stages.map(s=>({...s,name:s.name==='apply'?'保存规则':s.name==='verify'?'读回核对':s.name}))"/><p v-if="taskError" class="error-note">{{taskError}}<button class="btn" @click="loadTask">重新读取</button></p></template>
      <template v-else>
        <fieldset v-if="!plan" class="route-form" :disabled="busy">
          <p v-if="editingRoute?.jenkinsJob" class="context-note">此路由由应用流水线生成。保存时同步 Jenkins 中的入口配置，不触发构建或重启 Pod。</p>
          <p v-if="action==='delete'" class="context-note warning">将移除 {{form.host}} 的这条 Ingress。后端 Service 和 Pod 保留，外部访问会受影响。</p>
          <div class="form-grid"><label class="form-field"><span>业务归属</span><OpsSelect v-model="form.business" label="路由所属业务" :disabled="action!=='create'" :options="selectedBusinessOptions"/></label><label class="form-field"><span>路由名称</span><input class="field" aria-label="路由名称" v-model="form.name" :disabled="action!=='create'" placeholder="例如 gold-gateway-dev" maxlength="253"/></label></div>
          <template v-if="action!=='delete'">
            <label class="form-field"><span>访问域名</span><input class="field" aria-label="路由访问域名" v-model="form.host" placeholder="api.dev.example.com" maxlength="253"/><small>仅填写域名，协议与路径在下方配置。</small></label>
            <div class="form-grid"><label class="form-field"><span>入口控制器</span><OpsSelect v-model="form.class" label="入口控制器" :options="data.classes.map(c=>({value:c,label:c}))"/></label><label class="form-field"><span>传输协议与证书</span><OpsSelect v-model="form.tlsSecret" label="TLS 证书" :options="[{value:'',label:'HTTP · 暂不启用 TLS'},...data.tlsSecrets.map(t=>({value:t,label:'HTTPS · '+t}))]"/></label></div>
            <p v-if="!data.tlsSecrets.length" class="field-help">启用 HTTPS 前，先在当前命名空间准备覆盖该域名的 TLS Secret。</p>
            <section class="path-editor"><div class="section-heading"><h3>转发路径</h3><button class="btn" :disabled="form.paths.length>=20" @click="form.paths.push({path:'',pathType:'Prefix',service:'',port:''})">＋ 添加路径</button></div><p>网关统一转发通常使用 /；匹配后保留完整请求路径。</p>
              <div v-for="(p,i) in form.paths" :key="i" class="path-editor-row"><div class="section-heading"><strong>路径 {{i+1}}</strong><button class="btn" v-if="form.paths.length>1" :aria-label="`移除路径 ${i+1}`" @click="form.paths.splice(i,1)">移除</button></div><div class="form-grid"><label class="form-field"><span>请求路径</span><input class="field mono" v-model="p.path" :aria-label="`请求路径 ${i+1}`" placeholder="/"/></label><label class="form-field"><span>匹配方式</span><OpsSelect v-model="p.pathType" :label="`匹配方式 ${i+1}`" :options="[{value:'Prefix',label:'前缀匹配'},{value:'Exact',label:'精确匹配'}]"/></label><label class="form-field"><span>后端 Service</span><OpsSelect :model-value="p.service" :label="`后端 Service ${i+1}`" :options="formServices.map(s=>({value:s.name,label:s.name,description:`${s.ready} / ${s.total} 个 Pod 就绪`}))" placeholder="选择网关或业务服务" @update:model-value="chooseService(i,$event)"/></label><label class="form-field"><span>Service 端口</span><OpsSelect v-model="p.port" :label="`Service 端口 ${i+1}`" :options="(formServices.find(s=>s.name===p.service)?.ports||[]).map(port=>({value:port,label:port}))" placeholder="选择服务端口"/></label></div></div>
            </section>
          </template>
          <label class="form-field"><span>变更原因</span><textarea class="field" aria-label="路由变更原因" v-model="form.reason" maxlength="160" rows="3" placeholder="说明本次新增、调整或删除入口的原因"/></label>
        </fieldset>
        <div v-else class="route-review"><div class="review-heading"><span class="eyebrow">检查通过 · 待确认</span><h3>{{action==='delete'?'移除入口':form.host}}</h3><p>{{form.name}} · {{formNamespace}}</p></div><p v-for="w in plan.warnings" :key="w" class="context-note">{{w}}</p><details v-if="plan.before"><summary>查看变更前配置</summary><pre>{{plan.before}}</pre></details><h4>{{action==='delete'?'删除目标':'即将保存的配置'}}</h4><pre>{{plan.manifest}}</pre><label class="confirm-row"><input type="checkbox" v-model="confirmed"/>我已核对业务、命名空间和访问规则，确认执行本次变更。</label></div>
        <p v-if="formError" class="error-note" role="alert">{{formError}}</p>
      </template>
      <template #footer><button class="btn" :disabled="busy" @click="taskId?close():plan?invalidate():close()">{{taskId?'关闭':plan?'返回修改':'取消'}}</button><button v-if="taskId" class="btn" @click="loadTask">刷新结果</button><button v-else-if="!plan" class="btn primary" :disabled="!formValid||planning" @click="preview">{{planning?'正在检查…':'检查并预览'}}</button><button v-else class="btn" :class="action==='delete'?'danger':'primary'" :disabled="!confirmed||busy" @click="submit">{{busy?'正在保存…':action==='delete'?'确认删除路由':'确认保存路由'}}</button></template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.gateway-page{max-width:1440px}.route-form{border:0;padding:0;margin:0;min-width:0}.page-heading{display:flex;align-items:center;justify-content:space-between;gap:24px;margin:7px 0 28px}.eyebrow{font-size:10px;font-weight:650;letter-spacing:1.5px;color:var(--text-2)}h1{font-size:27px;letter-spacing:-.7px;margin:8px 0 7px}.page-heading p{font-size:13px;color:var(--text-2);margin:0;line-height:1.8}.route-toolbar{display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin-bottom:22px}.scope-fields{display:flex;gap:10px}.search-field{min-width:180px;margin-left:auto}.route-summary{display:flex;align-items:center;gap:30px;padding:2px 0 25px;border-bottom:1px solid var(--border);margin-bottom:24px}.route-summary>div{min-width:110px}.route-summary span{display:block;font-size:12px;color:var(--text-2);margin-bottom:8px}.route-summary strong{font-size:26px;font-weight:600;font-variant-numeric:tabular-nums}.route-summary small{font-size:12px;font-weight:400;color:var(--text-2);margin-left:7px}.route-summary p{display:flex;gap:10px;align-items:center;font-size:12px;color:var(--text-2);margin-left:auto}.route-list{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:18px}.route-card{border:1px solid var(--border);border-radius:15px;background:var(--panel);min-width:0;overflow:hidden;transition:border-color .2s,box-shadow .2s}.route-card:hover{border-color:var(--control-hover);box-shadow:var(--card-shadow)}.route-card-heading{display:flex;gap:12px;align-items:center;padding:22px 21px 19px}.route-symbol{width:39px;height:39px;display:grid;place-items:center;background:var(--surface-inset);border:1px solid var(--border);border-radius:11px;flex-shrink:0;color:var(--text-2)}.route-identity{min-width:0;flex:1}.route-identity h2{font-size:15px;font-weight:600;margin:0;overflow-wrap:anywhere}.route-identity p{font-size:11px;color:var(--text-2);margin:6px 0 0;overflow-wrap:anywhere}.route-identity p span{padding:0 6px}.protocol-badge{display:inline-flex;gap:4px;align-items:center;background:var(--surface-inset);border-radius:6px;padding:5px 7px;font-size:10px;color:var(--text-2);flex-shrink:0}.protocol-badge.secure{background:var(--ok-weak);color:var(--ok)}.path-list{padding:0 21px 19px}.path-row{display:flex;align-items:center;gap:14px;padding:13px 14px;background:var(--surface-subtle);border:1px solid var(--border);border-radius:9px;min-width:0}.path-row+.path-row{margin-top:7px}.path-row>code{font-size:12px;overflow-wrap:anywhere;max-width:30%;color:var(--text-1)}.path-row>svg{color:var(--text-3);flex-shrink:0}.backend{display:flex;flex-direction:column;gap:5px;min-width:0}.backend strong{font-size:12px;font-weight:550;overflow-wrap:anywhere}.backend strong small{font-weight:400;color:var(--text-2);padding-left:2px}.backend>span{font-size:10px;color:var(--text-2)}.path-type{margin-left:auto;color:var(--text-2);font-size:10px}.route-card-footer{border-top:1px solid var(--border);display:flex;justify-content:space-between;align-items:center;gap:12px;padding:13px 21px}.route-card-footer>div:first-child{display:flex;gap:9px;align-items:center;flex-wrap:wrap}.controller-chip{font-size:10px;font-family:var(--mono);padding:4px 6px;background:var(--surface-inset);border-radius:5px;color:var(--text-2)}.source-label{font-size:10px;color:var(--text-2)}.row-actions{display:flex;align-items:center;gap:8px;flex-shrink:0}.route-card-footer .btn{font-size:11px;min-height:32px;padding:6px 9px}.page-footnote{font-size:11px;line-height:1.9;color:var(--text-2);margin:22px 0}.context-note{font-size:12px;line-height:1.8;background:var(--surface-subtle);border:1px solid var(--border);border-radius:9px;padding:12px 14px;color:var(--text-2);overflow-wrap:anywhere}.context-note.warning{background:var(--warn-weak);color:var(--warn);border-color:var(--warn-border)}.error-note{font-size:12px;color:var(--danger);line-height:1.8;overflow-wrap:anywhere}.detail-list{display:grid;grid-template-columns:110px minmax(0,1fr);font-size:13px;gap:18px 16px;margin:0 0 28px}.detail-list dt{color:var(--text-2)}.detail-list dd{margin:0;overflow-wrap:anywhere}.detail-rules{border:1px solid var(--border);border-radius:10px;padding:8px 16px}.detail-rules>div{padding:12px 0;font-size:12px;display:flex;flex-direction:column;gap:8px;overflow-wrap:anywhere}.detail-rules span{color:var(--text-2)}.form-grid{display:grid;grid-template-columns:1fr 1fr;gap:16px}.form-field{display:flex;flex-direction:column;gap:9px;margin-bottom:22px;min-width:0}.form-field>span{font-size:12px;font-weight:600}.form-field .ops-select{width:100%}.form-field .field{width:100%;min-width:0;box-sizing:border-box;font-size:13px;resize:vertical}.form-field small,.field-help{font-size:11px;color:var(--text-2);line-height:1.8}.field-help{margin:-10px 0 24px}.section-heading{display:flex;justify-content:space-between;align-items:center;gap:12px}.section-heading h3{font-size:14px;margin:0}.section-heading strong{font-size:11px;color:var(--text-2);font-weight:500}.path-editor{padding-top:8px;margin:0 0 26px}.path-editor>p{font-size:11px;color:var(--text-2);line-height:1.8;margin:8px 0 16px}.path-editor-row{border:1px solid var(--border);border-radius:12px;padding:17px 17px 0;background:var(--panel);margin:12px 0}.path-editor-row>.section-heading{margin-bottom:18px;min-height:25px}.path-editor-row .btn{font-size:10px;min-height:27px;padding:4px 7px}.path-editor-row .form-field{margin-bottom:18px}.review-heading{border-bottom:1px solid var(--border);padding-bottom:19px;margin-bottom:20px}.review-heading h3{margin:12px 0 6px;font-size:19px;overflow-wrap:anywhere}.review-heading p{font-size:12px;color:var(--text-2)}.route-review h4{font-size:12px;margin:24px 0 12px}.route-review pre{white-space:pre-wrap;overflow-wrap:anywhere;font-size:11px;line-height:1.9;padding:17px;border-radius:10px;background:var(--surface-subtle);border:1px solid var(--border);max-height:400px;overflow:auto}.route-review summary{font-size:12px;cursor:pointer;padding:10px 0}.confirm-row{display:flex;gap:10px;align-items:flex-start;font-size:12px;line-height:1.8;margin-top:24px}.confirm-row input{margin-top:4px}.result-card{padding:15px 0 25px}.result-card h3{font-size:19px;margin:14px 0 10px}.result-card p{font-size:13px;line-height:1.9;color:var(--text-2)}.result-card code{font-size:10px;overflow-wrap:anywhere}.btn.danger{border-color:var(--danger-border);color:var(--danger);background:var(--danger-weak)}.loading-state{padding:45px 0;text-align:center;font-size:13px;color:var(--text-2)}
@media(max-width:1100px){.route-list{grid-template-columns:1fr}.route-summary p{display:none}}@media(max-width:700px){.page-heading{align-items:flex-start;gap:12px}.page-heading .btn{font-size:11px;margin-top:25px;padding:8px;white-space:nowrap}.route-toolbar{gap:10px}.scope-fields{width:100%;min-width:0}.scope-fields .ops-select{flex:1;min-width:0}.search-field{margin:0;flex:1;min-width:0}.route-summary{gap:12px;justify-content:space-between}.route-summary>div{min-width:0}.route-summary strong{font-size:23px}.route-card-heading{padding:18px 16px}.route-card-footer{padding:12px 16px;align-items:flex-start;flex-direction:column}.path-list{padding:0 16px 16px}.path-row{gap:10px}.path-type{display:none}.form-grid{grid-template-columns:1fr}.path-editor-row .form-grid{grid-template-columns:minmax(0,1fr) minmax(0,1fr)}.path-editor-row{padding:14px 12px 0}.detail-list{grid-template-columns:90px minmax(0,1fr);gap:16px 12px}}
</style>
