<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import BusinessNavigator from '../components/common/BusinessNavigator.vue'
import ListPager from '../components/common/ListPager.vue'
import { useBusinessStore } from '../stores/business'
import { businessMeta, summarizeBusinesses, pageWindow } from '../utils/business'

import OpsSelect from '../components/common/OpsSelect.vue'
import { ref, watch, computed, nextTick } from 'vue'
import { useRoute } from 'vue-router'
import { resourceApi, envApi } from '../api/endpoints'
import { usePolling } from '../composables/usePolling'
import { useScopeStore } from '../stores/scope'
import type { ServiceRow, IngressRow, NsRow } from '../api/types'
import EmptyState from '../components/common/EmptyState.vue'
import ReadFailure from '../components/common/ReadFailure.vue'
import StatusDot from '../components/common/StatusDot.vue'
import {useAuthStore} from '../stores/auth'
import {serviceSearchMatches,ingressSearchMatches} from '../utils/resourceSearch'
const auth=useAuthStore()

const route = useRoute()
const business=useBusinessStore(),scope=useScopeStore(),allList=ref(true),page=ref(1),ingPage=ref(1),query=ref('')
function serviceGroup(s:ServiceRow&{_namespace:string}){return business.related(s._namespace,s.name,s.workloads)}
function ingressGroup(i:IngressRow&{_namespace:string}){const ids=new Set(i.rules.map(r=>{const s=svcs.value.find(s=>s._namespace===i._namespace&&s.name===r.backendSvc);return s?serviceGroup(s):business.related(i._namespace,r.backendSvc)}));return ids.size===1?[...ids][0]!:'common'}
const summaries=computed(()=>summarizeBusinesses([...svcs.value.map(s=>({id:serviceGroup(s),attention:epTone(s)==='warning'})),...ings.value.map(i=>({id:ingressGroup(i),attention:false}))],r=>r.id,r=>r.attention))
const filteredSvcs=computed(()=>svcs.value.filter(s=>(!scope.businessId||serviceGroup(s)===scope.businessId)&&(!targetService.value||s.name===targetService.value)&&serviceSearchMatches(s,s._namespace,query.value,businessMeta(serviceGroup(s)).name)))
const filteredIngs=computed(()=>ings.value.filter(i=>(!scope.businessId||ingressGroup(i)===scope.businessId)&&ingressSearchMatches(i,i._namespace,query.value,businessMeta(ingressGroup(i)).name)))
const servicePage=computed(()=>pageWindow(filteredSvcs.value,page.value)),ingressPage=computed(()=>pageWindow(filteredIngs.value,ingPage.value))
const showList=computed(()=>!!scope.businessId||allList.value||!!query.value.trim())
function businessOverview(){scope.setBusiness('');allList.value=false;query.value=''}
const nss = ref<NsRow[]>([])
const ns = ref((route.query.ns as string) || 'test-b')
// 范围选择器跟随（§3.1）：选中环境时默认切到该环境的命名空间（用户仍可手动切换）
{
  const scope = useScopeStore()
  watch(
    () => scope.envId,
    async (id) => {
      if (!id || route.query.ns) return
      try {
        const envs = await envApi.list()
        const env = envs.find((e) => e.id === id)
        if (env?.namespaces.length) ns.value = env.namespaces[0]!
      } catch { /* 忽略 */ }
    },
    { immediate: true },
  )
}
watch(()=>route.query.ns,n=>{if(typeof n==='string')ns.value=n})
const all = ref(false)
watch(()=>[route.query.service,route.query.q],([service,q])=>{query.value=typeof service==='string'?service:typeof q==='string'?q:'';if(typeof service==='string'){all.value=false;scope.setBusiness('')}},{immediate:true})
const targetService=computed(()=>typeof route.query.service==='string'&&query.value===route.query.service?route.query.service:'')
const svcs = ref<(ServiceRow & {_namespace:string})[]>([])
const ings = ref<(IngressRow & {_namespace:string})[]>([])
const loading=ref(true),readError=ref(''),namespaceError=ref(''),readBusy=ref(false),ingError=ref(false),svcError=ref(false)
let readVersion=0,manualLoadCount=0,loadedScope=''

const nsList = computed(() => (all.value ? nss.value.map((n) => n.name) : [ns.value]))

async function load(opts:{silent?:boolean}={}) {
  const version=++readVersion,targets=[...nsList.value],key=JSON.stringify(targets)
  if(!opts.silent){manualLoadCount++;readBusy.value=true}
  if(key!==loadedScope){loading.value=true;svcs.value=[];ings.value=[];loadedScope=key}
  const previousSvcs=svcs.value,previousIngs=ings.value,failures:string[]=[]
  let nextIngError=false,nextSvcError=false
  try {
    const nextSvcs: (ServiceRow & {_namespace:string})[] = []
    const nextIngs: (IngressRow & {_namespace:string})[] = []
    const [, perNamespace] = await Promise.all([
      business.load(),
      Promise.all(targets.map(async n => ({
        n,
        settled: await Promise.allSettled([resourceApi.services(n), resourceApi.ingresses(n)]),
      }))),
    ])
    if(version!==readVersion)return
    for (const { n, settled: [services, ingresses] } of perNamespace) {
      if(services.status==='fulfilled')nextSvcs.push(...(services.value||[]).map(row=>({...row,_namespace:n})))
      else{nextSvcError=true;failures.push(n+' Service：'+(services.reason as Error).message);nextSvcs.push(...previousSvcs.filter(s=>s._namespace===n))}
      if(ingresses.status==='fulfilled')nextIngs.push(...(ingresses.value||[]).map(row=>({...row,_namespace:n})))
      else{nextIngError=true;failures.push(n+' Ingress：'+(ingresses.reason as Error).message);nextIngs.push(...previousIngs.filter(i=>i._namespace===n))}
    }
    svcs.value = nextSvcs.sort((a, b) => a.name.localeCompare(b.name))
    ings.value = nextIngs.sort((a, b) => a.name.localeCompare(b.name))
    svcError.value=nextSvcError;ingError.value=nextIngError
    readError.value=failures.join('；')
  } finally {
    if(version===readVersion){loading.value=false;readBusy.value=false}
  }
}
void load()
usePolling(()=>load({silent:true}), { immediate: false })
watch([()=>scope.businessId,query,ns,all],()=>{page.value=1;ingPage.value=1})
watch([ns, all, nss], () => void load())
async function loadNamespaces(){try{nss.value=(await envApi.namespaces())||[];namespaceError.value='';if(!route.query.ns&&nss.value.length&&!nss.value.some(n=>n.name===ns.value))ns.value=nss.value[0]!.name}catch(e){namespaceError.value='命名空间读取失败：'+(e as Error).message}}
void loadNamespaces()
async function retryRead(){
  const before=manualLoadCount
  await loadNamespaces()
  await nextTick()
  if(manualLoadCount===before)await load()
}

function epTone(s: ServiceRow): string {
  if (s.totalEndpoints === 0) return 'warning'
  if (s.readyEndpoints < s.totalEndpoints) return 'warning'
  return 'ok'
}
</script>

<template>
  <div class="page-container">
    <header class="page-heading">
      <div>
        <h1>服务与网络</h1>
        <p>查看 Service 端点与 Ingress 路由</p>
      </div>
    </header>
    <div class="control-bar">
      <OpsSelect v-model="ns" label="命名空间" :disabled="all" :options="nss.map(n=>({value:n.name,label:n.name}))" />
      <label class="all"><input type="checkbox" v-model="all" /> 全部命名空间</label>
    </div>
    <ReadFailure :message="[namespaceError,readError].filter(Boolean).join('；')" :busy="readBusy" :stale="svcs.length+ings.length>0" @retry="retryRead"/>

    <div v-if="!query.trim()&&auth.can('page.ingresses')" class="network-directory"><div><strong>独立管理网关路由</strong><p>按业务与命名空间配置域名、路径和 HTTPS，无需重新构建网关镜像。</p></div><router-link class="btn" :to="{path:'/ingresses',query:{ns}}">配置网关路由 →</router-link></div>
    <div v-if="!query.trim()&&auth.can('page.entries')" class="network-directory"><div><strong>业务与运维资源入口</strong><p>按命名空间查看访问地址、服务端口和客户端连接信息。</p></div><router-link class="btn" :to="{path:'/entries',query:all?{}:{ns}}">打开资源目录 →</router-link></div>

    <div class="toolbar"><SearchField v-model="query" style="max-width:420px" label="搜索网络资源" placeholder="搜服务、NodePort、IP 或域名"/><span class="search-help">支持端口、IP:端口和多个关键词</span><router-link v-if="query.trim()&&auth.can('page.entries')" class="btn address-results" :to="{path:'/entries',query:all?{q:query}:{ns,q:query}}">查看访问地址 →</router-link></div>
    <p v-if="query.trim()&&!readBusy&&!filteredSvcs.length&&!filteredIngs.length&&auth.can('page.search')" class="search-help">当前范围没有匹配资源。<router-link class="btn" :to="{path:'/search',query:{q:query.trim()}}">到全部名称空间查找</router-link></p>
    <BusinessNavigator v-model="scope.businessId" :summaries="summaries" :expanded="!showList" unit="项网络资源" :error="business.error" @retry="business.load(true)" @overview="businessOverview" @all="scope.setBusiness('');allList=true" />
    <template v-if="showList">
    <div v-if="!query.trim()||filteredIngs.length" class="panel">
      <h3 class="panel-title">Ingress（{{ filteredIngs.length }}）</h3>
      <div v-if="loading && !ings.length" class="loading-block" aria-label="正在加载 Ingress"><div v-for="n in 3" :key="n" class="skeleton"></div></div>
      <div v-else-if="ingError && !filteredIngs.length" class="empty-pad"><p>Ingress 读取失败。</p><button class="btn" :disabled="readBusy" @click="retryRead">重试</button></div>
      <EmptyState v-else-if="filteredIngs.length === 0" title="该范围内没有 Ingress" :desc="query||scope.businessId?'可清除筛选、搜索条件或切换业务与命名空间。':'当前命名空间没有配置 Ingress，可从资源目录查看 NodePort 入口。'">
        <button v-if="query||scope.businessId" class="btn" @click="query='';scope.setBusiness('');allList=true">清除筛选</button>
      </EmptyState>
      <table v-else class="data">
        <thead><tr><th>名称</th><th v-if="all">命名空间</th><th>域名</th><th>TLS</th><th>规则</th></tr></thead>
        <tbody>
          <tr v-for="i in ingressPage.items" :key="i._namespace+i.name">
            <td class="mono">{{ i.name }}</td><td v-if="all">{{i._namespace}}</td>
            <td class="mono">{{ i.hosts.join('、') || '—' }}</td>
            <td>{{ i.tls ? '✓' : '—' }}</td>
            <td class="rules">
              <div v-for="(r, k) in i.rules" :key="k" class="mono text-2">{{ r.host }}{{ r.path }} → {{ r.backendSvc }}:{{ r.backendPort }}</div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <ListPager v-if="!query.trim()||filteredIngs.length" v-model:page="ingPage" :total="filteredIngs.length" />
    <div v-if="!query.trim()||filteredSvcs.length||!filteredIngs.length" class="panel" style="margin-top: 16px">
      <h3 class="panel-title">Service（{{ filteredSvcs.length }}）</h3>
      <div v-if="loading && !svcs.length" class="loading-block" aria-label="正在加载 Service"><div v-for="n in 4" :key="n" class="skeleton"></div></div>
      <div v-else-if="svcError && !filteredSvcs.length" class="empty-pad"><p>Service 读取失败。</p><button class="btn" :disabled="readBusy" @click="retryRead">重试</button></div>
      <EmptyState v-else-if="filteredSvcs.length === 0" :title="query?'没有匹配的 Service':'该范围内没有 Service'" desc="可搜索 NodePort、Service / 容器端口、IP 或名称空间；也可切换名称空间与业务范围。">
        <button v-if="query||scope.businessId" class="btn" @click="query='';scope.setBusiness('');allList=true">清除筛选</button>
      </EmptyState>
      <table v-else class="data">
        <thead><tr><th>名称</th><th v-if="all">命名空间</th><th>类型</th><th>Cluster IP</th><th>端口<span class="cell-note">NodePort → Service → 容器</span></th><th>就绪端点</th></tr></thead>
        <tbody>
          <tr v-for="s in servicePage.items" :key="s._namespace+s.name" :class="{'search-target':s.name===targetService}">
            <td><span class="mono">{{s.name}}</span><span v-if="s.aliasFor" class="cell-note">兼容入口 → {{s.aliasFor}}</span><span class="cell-note">{{businessMeta(serviceGroup(s)).name}}</span></td><td v-if="all">{{s._namespace}}</td>
            <td>{{ s.type }}</td>
            <td class="mono">{{ s.clusterIP }}</td>
            <td class="mono ports"><template v-if="s.portDetails?.length"><div v-for="(p,index) in s.portDetails" :key="index" class="service-port"><span v-if="p.name" class="port-name">{{p.name}}</span><span v-if="p.nodePort" class="node-port" :title="'NodePort '+p.nodePort">{{p.nodePort}}<small> NodePort</small></span><span v-if="p.nodePort">→</span><span>{{p.port}}</span><span v-if="p.targetPort&&String(p.targetPort)!==String(p.port)">→ {{p.targetPort}}</span><span class="port-protocol">{{p.protocol||'TCP'}}</span></div></template><template v-else>{{ s.ports.join('、') }}</template></td>
            <td><StatusDot :severity="epTone(s)" :label="`${s.readyEndpoints}/${s.totalEndpoints}`" /></td>
          </tr>
        </tbody>
      </table>
    </div>
    <ListPager v-model:page="page" :total="filteredSvcs.length" />
    </template>
  </div>
</template>

<style scoped>
.control-bar { display: flex; align-items: center; gap: 12px; margin-bottom: 18px; flex-wrap: wrap; }
.toolbar{display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin-bottom:16px}.search-help{font-size:12px;color:var(--text-2)}.search-help .btn{margin-left:8px;font-size:12px}.address-results{margin-left:auto;font-size:12px}.search-target{background:var(--primary-weak)}.service-port{display:flex;align-items:center;gap:6px;flex-wrap:wrap;margin:5px 0}.port-name,.port-protocol{font-size:11px;color:var(--text-2)}.node-port{color:var(--text-1);background:var(--surface-inset);border:1px solid var(--border);border-radius:5px;padding:2px 5px;font-weight:600}.node-port small{font-size:10px;color:var(--text-2);font-weight:400}
.all { font-size: 13px; color: var(--text-2); display: inline-flex; gap: 4px; align-items: center; }
.note { font-size: 12px; margin-left: auto; }
.rules { max-width: 560px; }
.addr { color: var(--primary); text-decoration: none; font-family: var(--mono); font-size: 12px; }
.addr:hover { text-decoration: underline; }
.addr-text { display: block; font-size: 12px; }
.mw-note { max-width: 320px; font-size: 12px; }
.ports { max-width: 240px; }
.network-directory{display:flex;align-items:center;justify-content:space-between;gap:20px;padding:20px;border:1px solid var(--border);border-radius:12px;background:var(--panel);margin-bottom:24px}.network-directory strong{font-size:14px;font-weight:600}.network-directory p{font-size:12px;color:var(--text-2);margin:5px 0 0}@media(max-width:700px){.network-directory{align-items:flex-start;flex-direction:column}}
</style>
