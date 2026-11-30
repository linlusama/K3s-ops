<script setup lang="ts">
import { computed, ref,onUnmounted } from 'vue'
import { useRouter,useRoute } from 'vue-router'
import { useClusterStore } from '../../stores/cluster'
import { useAuthStore } from '../../stores/auth'
import { usePollStore } from '../../stores/poll'
import { useBusinessStore } from '../../stores/business'
import { useScopeStore } from '../../stores/scope'
import { useReleaseStore } from '../../stores/releases'
import { usePolling } from '../../composables/usePolling'
import { jobApi, envApi } from '../../api/endpoints'
import type { EnvRow } from '../../api/types'
import SearchBox from '../common/SearchBox.vue'
import OpsIcon from '../common/OpsIcon.vue'
import OpsSelect from '../common/OpsSelect.vue'
import ThemeSelect from '../common/ThemeSelect.vue'
import {contextMode} from '../../utils/workspaceUX'
import {businessMeta,resolveBusiness,businessGroups} from '../../utils/business'
import {toast} from '../../utils/toast'
import {environmentInformationChanged} from '../../api/environmentInformation'
defineProps<{ menuOpen?: boolean }>()
defineEmits<{ menu: [event?: Event] }>()
const route=useRoute(),business=useBusinessStore(),router=useRouter(),cluster=useClusterStore(),auth=useAuthStore(),poll=usePollStore(),scope=useScopeStore(),releases=useReleaseStore()
const activeJobs=ref(0),envs=ref<EnvRow[]>([])
let environmentRequest=0
async function refreshEnvironments(){const ticket=++environmentRequest;const rows=await envApi.list();if(ticket!==environmentRequest)return;envs.value=rows.filter(e=>e.kind!=='system');if(scope.envId.startsWith('namespace:')&&!envs.value.some(e=>e.id===scope.envId)){const ns=scope.envId.slice('namespace:'.length);scope.set(envs.value.find(e=>e.namespaces.includes(ns))?.id||'')}}
const informationUpdated=()=>{void refreshEnvironments().catch(()=>{})}
window.addEventListener(environmentInformationChanged,informationUpdated)
onUnmounted(()=>{environmentRequest++;window.removeEventListener(environmentInformationChanged,informationUpdated)})
const scopes=computed(()=>[{value:'',label:auth.restricted?'授权业务环境':'全部业务环境',description:auth.restricted?'仅查看角色授权范围':'查看所有业务的运行情况'},...envs.value.map(e=>({value:e.id,label:e.name,description:e.namespaces.join(' · ')}))])
const pageMode=computed(()=>contextMode(route.path))
const businessOptions=computed(()=>{const namespaces=scope.envId?envs.value.find(e=>e.id===scope.envId)?.namespaces:undefined;const known=auth.restricted&&!auth.dataScope?.allBusinesses?(auth.dataScope?.businesses||[]):businessGroups.map(g=>g.id);const ids=[...new Set([...known,...business.entries.filter(e=>!namespaces||namespaces.includes(e.namespace)).map(e=>resolveBusiness(e))])];if(scope.businessId&&!ids.includes(scope.businessId))ids.push(scope.businessId);return [{value:'',label:auth.restricted?'授权业务':'全部业务'},...ids.map(id=>({value:id,label:businessMeta(id).name}))]})
const refreshOptions = [
  { value: '15000', label: '每 15 秒刷新', icon: 'refresh' },
  { value: '30000', label: '每 30 秒刷新', icon: 'refresh' },
  { value: 'paused', label: '已暂停刷新', icon: 'pause' },
]
const refreshValue=computed(()=>poll.paused?'paused':String(poll.intervalMs))
function setRefresh(v:string){if(v==='paused'){if(!poll.paused)poll.togglePause()}else poll.set(Number(v))}
usePolling(async()=>{await Promise.allSettled([business.load(),refreshEnvironments(),cluster.loadCluster(),auth.can('page.operations')?jobApi.list(1).then(d=>activeJobs.value=d.activeCount):Promise.resolve(),auth.can('jenkins.read')&&(auth.can('page.operations')||auth.can('page.applications'))?releases.poll():Promise.resolve()])})
async function logout(){try{await auth.logout();releases.reset();useBusinessStore().reset();scope.setBusiness('');await router.push('/login')}catch(e){toast((e as Error).message||'退出未完成，请重试','error')}}
</script>
<template>
  <header class="topbar">
    <button type="button" class="btn icon-btn mobile-menu" aria-label="打开导航" :aria-expanded="!!menuOpen" aria-controls="side-navigation" @click="$emit('menu', $event)"><OpsIcon name="menu" /></button>
    <div class="context">
      <span class="cluster" :title="cluster.cluster?.version"><OpsIcon name="box" />{{ cluster.cluster?.name ?? 'K3s 主集群' }}</span>
      <span class="divider"></span>
      <OpsSelect v-if="pageMode !== 'cluster' && pageMode !== 'business' && pageMode !== 'personal'" :model-value="scope.envId"
        :options="scopes" label="业务环境" searchable @update:model-value="scope.set" />
      <OpsSelect v-if="pageMode === 'business' || pageMode === 'business-environment'" class="business-selector"
        :model-value="scope.businessId" :options="businessOptions" label="当前业务" searchable @update:model-value="scope.setBusiness" />
      <span v-if="pageMode === 'cluster'" class="cluster-view-label">集群管理</span>
      <span v-else-if="pageMode === 'personal'" class="cluster-view-label">个人接入</span>
    </div>
    <div v-if="auth.can('page.search')" class="global-search"><SearchBox /></div>
    <div class="tools">
      <router-link v-if="auth.can('page.search')" to="/search" class="btn icon-btn mobile-search" aria-label="全局搜索" title="全局搜索"><OpsIcon name="search" :size="16" /></router-link>
      <span v-if="cluster.localStale" class="stale" title="最近一次连接失败，请检查数据更新时间"><OpsIcon name="alert" :size="15" />连接异常</span>
      <button v-if="auth.can('page.operations')" class="btn tasks" aria-label="任务记录" title="任务记录" @click="router.push('/operations')">
        <OpsIcon name="branch" :size="16" /><span class="tasks-label">任务</span><span v-if="activeJobs + releases.active.length" class="task-count">{{ activeJobs + releases.active.length }}</span>
      </button>
      <OpsSelect class="refresh" :model-value="refreshValue" label="自动刷新"
        :options="refreshOptions"
        @update:model-value="setRefresh" />
      <OpsSelect class="refresh-compact" :model-value="refreshValue" label="自动刷新" icon-only
        :options="refreshOptions"
        @update:model-value="setRefresh" />
      <router-link to="/mcp" class="btn" title="个人 MCP 接入">MCP</router-link>
      <ThemeSelect />
      <button class="btn icon-btn logout" aria-label="退出登录" title="退出登录" @click="logout"><OpsIcon name="logout" :size="16" /></button>
    </div>
  </header>
</template>
<style scoped>
.business-selector{max-width:190px}.cluster-view-label{font-size:12px;color:var(--text-2)}.mobile-search,.refresh-compact{display:none}

.topbar{min-height:var(--topbar-h);display:flex;align-items:center;gap:22px;padding:14px 26px;background:var(--header-background);border-bottom:1px solid var(--border);flex-shrink:0;position:relative;z-index:20}.context{display:flex;align-items:center;gap:17px;min-width:0}.cluster{display:inline-flex;align-items:center;gap:8px;color:var(--text-2);font-size:13px;white-space:nowrap}.divider{height:19px;border-left:1px solid var(--border)}.global-search{flex:1;min-width:90px;max-width:320px;margin-left:auto}.tools{display:flex;align-items:center;gap:9px;margin-left:auto}.refresh{min-width:133px}.task-count{display:grid;place-items:center;min-width:19px;height:19px;padding:0 4px;background:var(--surface-selected);border-radius:5px;font-size:11px;color:var(--text-1)}.stale{font-size:12px;color:var(--warn);display:flex;align-items:center;gap:5px;white-space:nowrap}.mobile-menu{display:none}.logout{border-color:transparent;background:transparent}.tasks{white-space:nowrap}
@media(max-width:1250px){.topbar{gap:12px;padding-inline:20px}.global-search{max-width:210px}.context{gap:10px}.refresh{display:none}.refresh-compact{display:inline-flex}}
@media(max-width:900px){.global-search{display:none}.mobile-search{display:inline-flex}.topbar{gap:10px}.cluster{max-width:180px;overflow:hidden;text-overflow:ellipsis}}
@media(max-width:850px){.cluster,.divider{display:none}.context .ops-select{min-width:0}}
@media(max-width:700px){.topbar{padding:10px 14px;min-height:62px;gap:8px 10px;flex-wrap:wrap}.mobile-menu{display:inline-flex}.cluster,.divider,.stale,.tasks-label{display:none}.context{order:3;flex:1 0 100%;display:grid;grid-template-columns:repeat(auto-fit,minmax(130px,1fr));gap:8px;min-width:0}.context .ops-select{min-width:0;width:100%;max-width:none}.tools{margin-left:auto;gap:6px}.tools .btn.tasks{padding:8px 9px}.logout{display:inline-flex}}
</style>
