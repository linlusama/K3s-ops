<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import {computed,onUnmounted,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {envApi,exposedApi,resourceApi,jenkinsApi,harborApi} from '../api/endpoints'
import type {EnvRow,NsRow} from '../api/types'
import {useAuthStore} from '../stores/auth'
import {useBusinessStore} from '../stores/business'
import {useScopeStore} from '../stores/scope'
import {usePolling} from '../composables/usePolling'
import {businessMeta,summarizeBusinesses,pageWindow} from '../utils/business'
import {groupResourceEntries,resourceCategoryMatches,resourceEntry,safeWebUrl,type ResourceEntry,type ResourceEntryGroup} from '../utils/resourceEntries'
import {directoryIdentity,directoryCategory,directoryCatalogEntry,directoryTarget,directoryScore,directoryPreferenceKey,directoryPreferences,type DirectoryLayout} from '../utils/directoryEntries'
import {copyText} from '../utils/clipboard'
import {toast} from '../utils/toast'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import EmptyState from '../components/common/EmptyState.vue'
import ListPager from '../components/common/ListPager.vue'
import OpsSelect from '../components/common/OpsSelect.vue'
import OpsIcon from '../components/common/OpsIcon.vue'
import ResourceConnectionRow from '../components/common/ResourceConnectionRow.vue'
import DirectoryEntryCard from '../components/common/DirectoryEntryCard.vue'
import DirectoryEntryEditor from '../components/common/DirectoryEntryEditor.vue'
import type {DirectoryInformation} from '../api/directory'

const auth=useAuthStore(),scope=useScopeStore(),business=useBusinessStore(),route=useRoute(),router=useRouter()
const nss=ref<NsRow[]>([]),envs=ref<EnvRow[]>([]),entries=ref<ResourceEntry[]>([])
const loading=ref(true),refreshing=ref(false),error=ref(''),updated=ref(''),page=ref(1)
const sharedTools=ref<{name:string;href:string;description:string}[]>([])
const namespace=ref(typeof route.query.ns==='string'?route.query.ns:''),category=ref('all'),query=ref(typeof route.query.q==='string'?route.query.q.slice(0,200):''),layout=ref<DirectoryLayout>('list'),favorites=ref<string[]>([]),favoritesOnly=ref(false)
const editing=ref<ResourceEntryGroup|null>(null)
const selected=ref<ResourceEntryGroup|null>(null),resultHeading=ref<HTMLElement>()
const categories=[{value:'all',label:'全部服务'},{value:'frontend',label:'业务前端'},{value:'tools',label:'运维工具'},{value:'backend',label:'后端 API'},{value:'connection',label:'客户端连接'}]
let preferenceKey='',request=0,disposed=false
watch(()=>auth.username,name=>{
 preferenceKey=directoryPreferenceKey(name);let value:unknown
 try{value=preferenceKey?JSON.parse(localStorage.getItem(preferenceKey)||'null'):null}catch{value=null}
 const prefs=directoryPreferences(value);layout.value=prefs.layout;favorites.value=prefs.favorites;favoritesOnly.value=false
},{immediate:true})
watch([layout,favorites],()=>{if(preferenceKey)try{localStorage.setItem(preferenceKey,JSON.stringify({layout:layout.value,favorites:favorites.value}))}catch{/* Preferences are optional when storage is unavailable. */}},{deep:true})
function identity(e:ResourceEntryGroup){return identities.value.get(e.id)||directoryIdentity(e,business.entries)}
function groupOf(e:ResourceEntryGroup){return directoryCatalogEntry(e,business.entries)?.businessGroup||business.related(e.namespace,e.name,e.workloads)}
const groups=computed(()=>groupResourceEntries(entries.value).map(e=>({...e,category:directoryCategory(e,business.entries)})))
const identities=computed(()=>new Map(groups.value.map(g=>[g.id,directoryIdentity(g,business.entries)])))
const favoriteIDs=computed(()=>new Set(favorites.value))
const allowedNs=computed(()=>scope.envId?envs.value.find(e=>e.id===scope.envId)?.namespaces||[]:null)
const inScope=computed(()=>groups.value.filter(e=>!allowedNs.value||allowedNs.value.includes(e.namespace)))
const namespaces=computed(()=>[...new Set([...nss.value.map(n=>n.name),...groups.value.map(e=>e.namespace)])].filter(n=>!allowedNs.value||allowedNs.value.includes(n)).sort())
const namespaceOptions=computed(()=>[{value:'',label:'全部名称空间'},...namespaces.value.map(ns=>({value:ns,label:ns==='external'?'集群外服务':ns,description:inScope.value.filter(g=>g.namespace===ns).length+' 个服务'}))])
const inNamespace=computed(()=>inScope.value.filter(e=>!namespace.value||e.namespace===namespace.value))
const summaries=computed(()=>summarizeBusinesses(inNamespace.value,groupOf))
const businessOptions=computed(()=>{const rows=summaries.value.map(g=>({value:g.id,label:businessMeta(g.id).name,description:g.count+' 个服务'}));if(scope.businessId&&!rows.some(r=>r.value===scope.businessId))rows.push({value:scope.businessId,label:businessMeta(scope.businessId).name,description:'0 个服务'});return [{value:'',label:'全部业务'},...rows]})
const inBusiness=computed(()=>inNamespace.value.filter(e=>!scope.businessId||groupOf(e)===scope.businessId))
const favoriteCount=computed(()=>inBusiness.value.filter(e=>favoriteIDs.value.has(e.id)).length)
function searchContext(e:ResourceEntryGroup){const meta=businessMeta(groupOf(e));return [meta.id,meta.name,meta.code,catLabel(e),...envs.value.filter(v=>v.namespaces.includes(e.namespace)).map(v=>v.name)].join(' ')}
const searched=computed(()=>inBusiness.value.filter(e=>(!favoritesOnly.value||favoriteIDs.value.has(e.id))&&directoryScore(e,query.value,identity(e),searchContext(e))>=0))
const categoryCounts=computed(()=>Object.fromEntries(categories.map(c=>[c.value,searched.value.filter(e=>resourceCategoryMatches(e,c.value)).length])))
const visible=computed(()=>searched.value.filter(e=>resourceCategoryMatches(e,category.value)).map(e=>({entry:e,score:directoryScore(e,query.value,identity(e),searchContext(e)),code:identity(e).code})).sort((a,b)=>b.score-a.score||a.code.localeCompare(b.code,'zh-CN')||a.entry.namespace.localeCompare(b.entry.namespace)).map(e=>e.entry))
const outsideMatches=computed(()=>query.value.trim()?Math.max(0,groups.value.filter(e=>directoryScore(e,query.value,identity(e),searchContext(e))>=0).length-visible.value.length):0)
function expandSearch(){scope.set('');scope.setBusiness('');namespace.value='';category.value='all';favoritesOnly.value=false}
const entryPage=computed(()=>pageWindow(visible.value,page.value,18))
const addressCount=computed(()=>visible.value.reduce((sum,e)=>sum+e.entries.length,0))
const hasFilters=computed(()=>!!(scope.businessId||namespace.value||category.value!=='all'||query.value||favoritesOnly.value))
watch([()=>scope.businessId,namespace,category,query,favoritesOnly],()=>{page.value=1})
watch(()=>visible.value.length,count=>{page.value=Math.min(page.value,Math.max(1,Math.ceil(count/18)))})
watch(()=>scope.envId,()=>{namespace.value=''})
watch(()=>route.query.ns,v=>{namespace.value=typeof v==='string'?v:''})
watch(()=>route.query.q,v=>{query.value=typeof v==='string'?v.slice(0,200):''})
watch(namespace,value=>{if(value===(route.query.ns||''))return;const next={...route.query};if(value)next.ns=value;else delete next.ns;void router.replace({path:route.path,query:next})})
watch(groups,value=>{if(selected.value)selected.value=value.find(e=>e.id===selected.value?.id)||null})
watch(()=>auth.accessKey,()=>{request++;refreshing.value=false;loading.value=true;entries.value=[];nss.value=[];sharedTools.value=[];selected.value=null;editing.value=null;void load()})
onUnmounted(()=>{disposed=true;request++})
async function load(){
 if(refreshing.value)return
 const ticket=++request;refreshing.value=true;error.value=''
 try{
  const [nsData,envData]=await Promise.all([envApi.namespaces(),envApi.list(),business.load()]);if(disposed||ticket!==request)return
  nss.value=nsData;envs.value=envData;const failures:string[]=[]
  const result=await Promise.all(nsData.map(async n=>{
   const [exposed,services]=await Promise.allSettled([exposedApi.list(n.name),resourceApi.services(n.name)] as const)
   if(exposed.status==='rejected'){failures.push(n.name);return entries.value.filter(e=>e.namespace===n.name)}
   if(services.status==='rejected')failures.push(n.name+' 端口信息')
   return(exposed.value.items||[]).flatMap(row=>(row.addresses||[]).map((address,i)=>resourceEntry(row,n.name,address,i,services.status==='fulfilled'?services.value.find(s=>s.name===row.name):undefined)))
  }))
  const tools=auth.can('jenkins.read')&&!auth.restricted?await Promise.allSettled([jenkinsApi.status(),harborApi.status()]):[]
  if(disposed||ticket!==request)return
  sharedTools.value=tools.flatMap((result,i)=>{const name=i===0?'Jenkins':'Harbor';if(result.status==='rejected'){failures.push(name);return sharedTools.value.filter(t=>t.name===name)}const href=safeWebUrl(result.value.url);return result.value.enabled&&href?[{name,href,description:i===0?'构建与发布控制台':'镜像仓库控制台'}]:[]})
  entries.value=result.flat();if(failures.length)error.value=`${failures.join('、')} 部分目录暂未更新，请刷新重试。`
  updated.value=new Date().toLocaleTimeString('zh-CN',{hour12:false})
 }catch(e){if(ticket===request)error.value=(e as Error).message}finally{if(!disposed&&ticket===request){loading.value=false;refreshing.value=false}}
}
usePolling(load,{immediate:true})
function catLabel(e:ResourceEntryGroup){return categories.find(c=>c.value===e.category)?.label||'服务'}
function reset(){namespace.value='';category.value='all';query.value='';scope.setBusiness('');favoritesOnly.value=false}
function toggleFavorite(service:ResourceEntryGroup){favorites.value=favoriteIDs.value.has(service.id)?favorites.value.filter(id=>id!==service.id):[service.id,...favorites.value].slice(0,500)}
function changePage(value:number){page.value=value;resultHeading.value?.scrollIntoView({block:'start',behavior:matchMedia('(prefers-reduced-motion: reduce)').matches?'instant':'smooth'})}
function editable(e:ResourceEntryGroup){return auth.can('entries.write')&&!!directoryTarget(e)}
async function informationSaved(data:DirectoryInformation){await business.load(true);if(scope.businessId)scope.setBusiness(data.business);if(category.value!=='all')category.value=data.category||'all';query.value=data.code||data.name;await load()}
async function copyAll(){if(!selected.value)return;try{await copyText(selected.value.entries.map(e=>e.address).join('\n'));toast('服务地址已复制','ok')}catch{toast('无法自动复制，请选中地址手动复制。','error')}}
</script>

<template><div class="page-container directory-page">
 <header class="page-heading"><div><h1>访问与连接</h1><p>按业务查找前端页面、接口与客户端连接，收藏常用服务。</p></div><div class="heading-actions"><div v-if="sharedTools.length" class="tool-links" aria-label="共享控制台"><a v-for="tool in sharedTools" :key="tool.name" class="btn" :href="tool.href" :title="tool.description" target="_blank" rel="noopener noreferrer"><OpsIcon :name="tool.name==='Jenkins'?'branch':'box'" :size="14"/>{{tool.name}}<OpsIcon name="external" :size="11"/></a></div><button class="btn refresh-button" :disabled="refreshing" @click="load"><OpsIcon name="refresh" :size="14" :class="{'is-spinning':refreshing}"/>刷新目录</button></div></header>
 <div v-if="error" class="inline-note error-note" role="alert"><OpsIcon name="alert" :size="16"/>{{error}}</div>
 <div class="directory-workspace">
  <aside class="business-rail" aria-label="业务目录"><header><OpsIcon name="layers" :size="14"/><h2>业务目录</h2></header><p>按业务快速定位</p><nav aria-label="业务筛选"><button :aria-pressed="!scope.businessId" @click="scope.setBusiness('')"><span>全部业务</span><b>{{inNamespace.length}}</b></button><button v-for="g in summaries" :key="g.id" :aria-pressed="scope.businessId===g.id" @click="scope.setBusiness(g.id)"><span>{{businessMeta(g.id).name}}</span><b>{{g.count}}</b></button><div v-if="loading&&!summaries.length" class="rail-loading"><div v-for="i in 5" :key="i" class="skeleton"/></div></nav><div v-if="business.error" class="rail-error">业务信息未更新<button @click="business.load(true)">重试</button></div><div class="rail-note"><OpsIcon name="star" :size="14"/><span>点击服务上的星标<br/>下次从常用收藏直达</span></div></aside>
  <section class="directory-main" aria-label="服务目录">
   <div class="directory-controls"><SearchField class="directory-search" v-model="query" label="搜索资源入口" placeholder="搜服务、业务、名称空间、协议或端口" maxlength="200" /><div class="control-bottom"><p class="search-hint">支持多个关键词，例如 <button @click="query='商城 test-b'">商城 test-b</button></p><div class="compact-filters"><OpsSelect v-model="scope.businessId" class="mobile-business" label="入口业务筛选" :options="businessOptions" searchable/><OpsSelect v-model="namespace" label="入口名称空间筛选" :options="namespaceOptions" searchable/><div class="segmented layout-toggle" aria-label="目录展示方式"><button :aria-pressed="layout==='cards'" aria-label="卡片视图" title="卡片视图" @click="layout='cards'"><OpsIcon name="grid" :size="14"/></button><button :aria-pressed="layout==='list'" aria-label="列表视图" title="列表视图" @click="layout='list'"><OpsIcon name="list" :size="15"/></button></div></div></div></div>
   <div class="catalog-tabs" aria-label="服务收藏筛选"><button :aria-pressed="!favoritesOnly" @click="favoritesOnly=false">全部服务 <span>{{inBusiness.length}}</span></button><button :aria-pressed="favoritesOnly" @click="favoritesOnly=true"><OpsIcon name="star" :size="13"/>常用收藏 <span>{{favoriteCount}}</span></button><span v-if="updated" class="updated">更新于 {{updated}}</span></div>
   <div class="category-tabs" aria-label="资源类型"><button v-for="c in categories" :key="c.value" :aria-pressed="category===c.value" @click="category=c.value">{{c.value==='all'?'全部类型':c.label}}<span>{{categoryCounts[c.value]}}</span></button></div>
   <div v-if="hasFilters" class="active-filters" aria-label="已选筛选条件"><button v-if="scope.businessId" aria-label="清除业务筛选" @click="scope.setBusiness('')">{{businessMeta(scope.businessId).name}}<OpsIcon name="close" :size="11"/></button><button v-if="namespace" aria-label="清除名称空间筛选" @click="namespace=''">{{namespace}}<OpsIcon name="close" :size="11"/></button><button v-if="category!=='all'" aria-label="清除类型筛选" @click="category='all'">{{categories.find(c=>c.value===category)?.label}}<OpsIcon name="close" :size="11"/></button><button v-if="favoritesOnly" aria-label="清除收藏筛选" @click="favoritesOnly=false">常用收藏<OpsIcon name="close" :size="11"/></button><button class="clear-all" @click="reset">清除筛选</button></div>
   <div ref="resultHeading" class="result-heading"><h2>{{query?'搜索结果':favoritesOnly?'常用服务':'服务目录'}}<span aria-live="polite">{{visible.length}} 个服务 <i>·</i> {{addressCount}} 个地址</span></h2><span v-if="query" class="match-hint">按匹配度排列</span></div>
   <div v-if="loading" class="entry-grid" :class="{'is-list':layout==='list'}"><div v-for="n in 6" :key="n" class="panel directory-skeleton" :class="{'list-skeleton':layout==='list'}"><div class="skeleton"/><div class="skeleton"/><div class="skeleton"/></div></div>
   <div v-else-if="!visible.length" class="directory-empty panel"><EmptyState :title="favoritesOnly&&!favoriteCount?'当前范围暂无收藏':error?'目录暂不可用':'没有匹配的服务'" :desc="favoritesOnly&&!favoriteCount?'在全部服务中点击星标，将常用入口保存在这里。':error?'刷新目录重试，或检查当前连接。':'尝试更短的服务名称，或清除业务、名称空间与类型筛选。'"/><template v-if="outsideMatches"><p class="outside-matches">当前筛选范围外还有 {{outsideMatches}} 个匹配服务</p><button class="btn" @click="expandSearch">保留关键词，搜索全部范围</button></template><button v-else-if="hasFilters" class="btn" @click="reset">{{favoritesOnly?'浏览全部服务':'清除筛选'}}</button></div>
   <div v-else class="entry-grid" :class="{'is-list':layout==='list'}"><DirectoryEntryCard v-for="service in entryPage.items" :key="service.id" :service="service" :identity="identity(service)" :business="businessMeta(groupOf(service)).name" :category="catLabel(service)" :favorite="favoriteIDs.has(service.id)" :layout="layout" :query="query" :editable="editable(service)" @edit="editing=service" @details="selected=service" @favorite="toggleFavorite(service)" @namespace="namespace=service.namespace"/></div>
   <ListPager :page="page" :total="visible.length" :size="18" @update:page="changePage"/>
   <p class="directory-note">同一服务按名称空间分别展示。详情保留全部地址与端口；访问内网地址需要对应网络，目录存在不代表服务可用。</p>
  </section>
 </div>
 <DirectoryEntryEditor v-if="editing" :service="editing" @close="editing=null" @saved="informationSaved"/>
 <DetailDrawer :open="!!selected" :title="selected?identity(selected).title:''" :subtitle="selected?selected.namespace+' · '+selected.entries.length+' 个连接地址':''" @close="selected=null"><template v-if="selected"><dl class="key-values"><dt>业务标识</dt><dd class="mono">{{identity(selected).code}}</dd><dt>服务名称</dt><dd class="mono">{{selected.name}}</dd><dt>服务类型</dt><dd>{{catLabel(selected)}}</dd><dt>业务用途</dt><dd>{{identity(selected).purpose}}</dd><dt>业务归属</dt><dd>{{businessMeta(groupOf(selected)).name}}</dd><dt>名称空间</dt><dd>{{selected.namespace==='external'?'集群外服务':selected.namespace}}</dd></dl><div class="detail-config"><span>访问配置</span><router-link v-if="selected.namespace!=='external'&&auth.can('page.ingresses')" class="btn" :to="{path:'/ingresses',query:{ns:selected.namespace}}">网关路由<OpsIcon name="right" :size="13"/></router-link><router-link v-if="selected.namespace!=='external'&&auth.can('page.network')" class="btn" :to="{path:'/network',query:{ns:selected.namespace}}">网络资源<OpsIcon name="right" :size="13"/></router-link></div><h3 class="detail-heading">全部访问与连接地址</h3><ResourceConnectionRow v-for="entry in selected.entries" :key="entry.id" :entry="entry" details/><div class="inline-note connection-note"><OpsIcon name="terminal" :size="16"/><div><strong>按协议选择客户端</strong>HTTP / HTTPS 地址可打开网页；Dubbo、数据库和 gRPC 等端口需要对应客户端。端口映射显示 NodePort → Service 端口。</div></div></template><template #footer><div class="directory-detail-actions"><button class="btn" @click="selected=null">关闭</button><button v-if="selected&&editable(selected)" class="btn" @click="editing=selected"><OpsIcon name="edit" :size="14"/>编辑服务信息</button><button v-if="selected&&selected.namespace!=='external'&&auth.can('page.network')" class="btn" @click="router.push({path:'/network',query:{ns:selected.namespace}})">查看网络资源</button><button v-if="selected" class="btn primary" @click="copyAll"><OpsIcon name="copy" :size="14"/>复制全部地址</button></div></template></DetailDrawer>
</div></template>

<style scoped>
.outside-matches{font-size:12px;color:var(--text-2);margin:0 0 12px}
.directory-detail-actions{display:flex;gap:8px;align-items:center;justify-content:space-between;flex-wrap:wrap;width:100%}.directory-detail-actions .btn{font-size:12px}
.detail-config{display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-top:20px}.detail-config>span{color:var(--text-2);font-size:12px;margin-right:auto}.detail-config .btn{min-height:33px;font-size:11px}

.directory-page>.page-heading{margin-bottom:23px}.directory-page>.page-heading p{font-size:12px}.heading-actions .btn{font-size:11px;min-height:34px;padding:7px 10px;gap:6px}.tool-links{display:flex;gap:7px;padding-right:11px;margin-right:2px;border-right:1px solid var(--border)}.tool-links .btn{background:var(--panel)}.inline-note.error-note{margin-bottom:18px}.directory-workspace{display:grid;grid-template-columns:170px minmax(0,1fr);gap:25px;align-items:start}.business-rail{background:var(--side);border:1px solid var(--border);border-radius:12px;padding:17px 9px 12px;position:sticky;top:20px;min-width:0}.business-rail>header{display:flex;align-items:center;gap:7px;padding:0 8px;color:var(--text-2)}.business-rail h2{font-size:12px;color:var(--text-1);margin:0;font-weight:600}.business-rail>p{font-size:10px;color:var(--text-2);padding:0 8px;margin:6px 0 18px}.business-rail nav{display:flex;flex-direction:column;gap:3px}.business-rail nav>button{display:flex;align-items:center;justify-content:space-between;gap:8px;border:1px solid transparent;background:transparent;border-radius:7px;min-height:36px;padding:7px 8px;color:var(--text-2);text-align:left;font-size:12px}.business-rail nav>button span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.business-rail nav>button b{font-size:10px;font-weight:500;font-variant-numeric:tabular-nums;color:var(--text-2)}.business-rail nav>button:hover{background:var(--surface-hover)}.business-rail nav>button[aria-pressed=true]{background:var(--panel);border-color:var(--border);color:var(--text-1);box-shadow:var(--shadow);font-weight:600}.business-rail nav>button[aria-pressed=true] b{color:var(--text-1)}.rail-note{border-top:1px solid var(--border);display:flex;align-items:flex-start;gap:8px;margin:17px 8px 0;padding-top:15px;font-size:10px;color:var(--text-2);line-height:1.9}.rail-loading{display:grid;gap:16px;padding:14px 9px}.rail-error{font-size:10px;color:var(--danger);padding:8px}.rail-error button{margin-left:6px;border:0;background:none;text-decoration:underline;color:inherit;font-size:inherit}.directory-main{min-width:0}.directory-controls{background:var(--panel);border:1px solid var(--border);border-radius:12px;padding:14px 15px 12px}.directory-search{width:100%}.control-bottom{display:flex;align-items:center;justify-content:space-between;gap:10px;padding-top:10px}.search-hint{font-size:10px;color:var(--text-2);margin:0;line-height:1.7}.search-hint button{font-size:10px;background:var(--surface-subtle);color:var(--text-2);border:1px solid var(--border);border-radius:4px;margin-left:5px;padding:2px 5px}.compact-filters{display:flex;align-items:center;gap:9px;flex-shrink:0}.compact-filters :deep(.ops-select){min-width:155px}.compact-filters :deep(.select-trigger){min-height:31px;padding:5px 9px;font-size:11px;border-radius:7px}.compact-filters :deep(.mobile-business){display:none}.layout-toggle{padding:2px;border-radius:7px;gap:2px}.layout-toggle button{padding:6px 8px;border-radius:5px}.catalog-tabs{display:flex;align-items:center;border-bottom:1px solid var(--border);gap:21px;margin:18px 0 14px}.catalog-tabs>button{border:0;background:transparent;display:flex;gap:6px;align-items:center;padding:10px 0;font-size:12px;color:var(--text-2);border-bottom:2px solid transparent;margin-bottom:-1px}.catalog-tabs>button[aria-pressed=true]{font-weight:600;color:var(--text-1);border-bottom-color:var(--primary)}.catalog-tabs>button>span{font-size:10px;font-weight:500;color:var(--text-2);border-radius:4px;background:var(--surface-inset);padding:0 5px}.catalog-tabs .updated{margin-left:auto;font-size:10px}.category-tabs{display:flex;gap:5px;flex-wrap:wrap;margin-bottom:13px}.category-tabs button{border:1px solid transparent;background:transparent;padding:5px 8px;color:var(--text-2);border-radius:6px;font-size:11px;white-space:nowrap;display:flex;align-items:center;gap:6px}.category-tabs button:hover{background:var(--surface-inset)}.category-tabs button[aria-pressed=true]{background:var(--surface-inset);border-color:var(--border);color:var(--text-1);font-weight:600}.category-tabs span{font-size:10px;font-weight:400;opacity:.9}.active-filters{display:flex;align-items:center;gap:6px;flex-wrap:wrap;margin:0 0 13px}.active-filters button{display:flex;align-items:center;gap:5px;font-size:10px;line-height:18px;color:var(--text-2);border:1px solid var(--border);background:var(--panel);border-radius:5px;padding:2px 6px}.active-filters .clear-all{border:0;background:none;text-decoration:underline;text-underline-offset:3px;color:var(--text-2);margin-left:auto}.result-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;scroll-margin-top:20px;margin:16px 0 13px}.result-heading h2{font-size:13px;margin:0;font-weight:600;display:flex;align-items:center;gap:12px;flex-wrap:wrap}.result-heading h2>span{font-size:10px;font-weight:400;color:var(--text-2)}.result-heading i{font-style:normal;margin:0 4px;color:var(--text-3)}.match-hint{font-size:10px;color:var(--text-2)}.entry-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px;align-items:stretch}.entry-grid.is-list{display:block;background:var(--panel);border:1px solid var(--border);border-radius:12px;overflow:hidden}.directory-skeleton{height:265px;padding:23px;display:flex;flex-direction:column;gap:22px}.directory-skeleton.list-skeleton{height:102px;border:0;border-radius:0;border-bottom:1px solid var(--border);gap:10px;padding:18px}.directory-skeleton .skeleton:nth-child(2){width:60%}.directory-empty{padding:22px 18px 29px;text-align:center}.directory-note{font-size:10px;line-height:1.9;color:var(--text-2);margin:13px 0 0;padding-top:14px;border-top:1px solid var(--border)}.detail-heading{font-size:14px;margin:27px 0 8px}.connection-note{font-size:12px;margin:23px 0}.directory-main :deep(.list-pager){font-size:11px}.directory-main :deep(.list-pager .btn){font-size:11px;min-height:31px}@media(min-width:1800px){.entry-grid{grid-template-columns:repeat(3,minmax(0,1fr))}}@media(max-width:1250px){.directory-workspace{grid-template-columns:156px minmax(0,1fr);gap:18px}.search-hint{display:none}}@media(max-width:1100px){.directory-workspace{grid-template-columns:minmax(0,1fr)}.business-rail{display:none}.compact-filters :deep(.mobile-business){display:inline-flex}.compact-filters :deep(.ops-select){min-width:145px}.control-bottom{justify-content:flex-end}.entry-grid{grid-template-columns:repeat(2,minmax(0,1fr))}}@media(max-width:700px){.directory-controls{padding:13px 12px}.directory-search{width:100%}.compact-filters{width:100%;gap:7px}.compact-filters :deep(.ops-select){min-width:0;flex:1}.compact-filters :deep(.select-trigger){gap:5px}.entry-grid{grid-template-columns:minmax(0,1fr);gap:12px}.entry-grid.is-list{display:grid;background:none;border:0;overflow:visible}.catalog-tabs{gap:16px;margin-top:14px}.catalog-tabs .updated{display:none}.result-heading h2{gap:8px}.result-heading{align-items:flex-start}.directory-page>.page-heading{gap:14px}.heading-actions{justify-content:space-between;gap:5px}.tool-links{border:0;margin:0;padding:0}.heading-actions .btn{padding:6px 8px;font-size:10px;min-height:31px}.match-hint{font-size:9px;white-space:nowrap}}
</style>
