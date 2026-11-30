<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import BusinessNavigator from '../components/common/BusinessNavigator.vue'
import ListPager from '../components/common/ListPager.vue'
import { useBusinessStore } from '../stores/business'
import { businessMeta, summarizeBusinesses, pageWindow } from '../utils/business'

import OpsSelect from '../components/common/OpsSelect.vue'
import { ref, computed, watch,onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { workloadApi, podApi, envApi, opsApi } from '../api/endpoints'
import type { STSMaintPlan,FailedPodDeleteResult,WorkloadPowerResult } from '../api/types'
import { usePolling } from '../composables/usePolling'
import { useScopeStore } from '../stores/scope'
import type { WorkloadRow, WorkloadDetail, PodDetailData, NsRow } from '../api/types'
import { fmtAge, fmtCores, fmtBytes } from '../utils/format'
import { toast } from '../utils/toast'
import StatusDot from '../components/common/StatusDot.vue'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import EmptyState from '../components/common/EmptyState.vue'
import ReadFailure from '../components/common/ReadFailure.vue'
import LogViewer from '../components/pods/LogViewer.vue'
import WorkloadPowerAction from '../components/pods/WorkloadPowerAction.vue'
import PodInstanceAction from '../components/pods/PodInstanceAction.vue'
import {applyWorkloadPower,applyPodMutation,reconcileRuntimeSnapshot,runtimeRow,workloadRuntimeHealth} from '../utils/podRuntime'
import ScaleDrawer from './ScaleDrawer.vue'
import { fmtDateTime } from '../utils/format'
import { useAuthStore } from '../stores/auth'

const auth = useAuthStore()
const business=useBusinessStore(),businessScope=useScopeStore(),allList=ref(true),page=ref(1)
function groupOf(row:WorkloadRow){return business.group(ns.value,row.kind,row.name)}
const summaries=computed(()=>summarizeBusinesses(rows.value,groupOf,r=>r.podAttention>0||r.ready<r.desired))
const showList=computed(()=>!!businessScope.businessId||allList.value||!!filter.value.trim())
const workloadPage=computed(()=>pageWindow(filtered.value,page.value))
function businessOverview(){businessScope.setBusiness('');allList.value=false;filter.value=''}

const route = useRoute()
const router = useRouter()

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
const type = ref<'all' | 'deployment' | 'statefulset'>('all')
const workloadTabs = [
  { id: 'all', label: '全部' },
  { id: 'deployment', label: 'Deployment' },
  { id: 'statefulset', label: 'StatefulSet' },
] as const
function tabKey(e: KeyboardEvent) {
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return
  e.preventDefault()
  const i = workloadTabs.findIndex((t) => t.id === type.value)
  const index = e.key === 'Home' ? 0 : e.key === 'End' ? workloadTabs.length - 1 : (i + (e.key === 'ArrowRight' ? 1 : -1) + workloadTabs.length) % workloadTabs.length
  const next = workloadTabs[index]!
  type.value = next.id
  document.getElementById('workload-tab-' + next.id)?.focus()
}
const rows = ref<WorkloadRow[]>([])
const loading = ref(true)
const filter = ref('')

// 详情抽屉
const detail = ref<WorkloadDetail | null>(null)
const podDetail = ref<PodDetailData | null>(null)
const logPod = ref('')
const scaleRow = ref<WorkloadRow | null>(null)

// 有状态服务维护（§5.2）
const maintPlan = ref<STSMaintPlan | null>(null)
const maintLoading = ref(false)
const restartReason = ref('')
const restarting = ref(false)
const stsConfirmTarget = ref<{ pod?: string; label: string; namespace: string; name: string; uid?: string; reason: string } | null>(null)
const stsConfirmAck = ref(false)
const stsError = ref('')
let stsConfirmStale = false

function clearStsConfirm() {
  if (restarting.value) return
  stsConfirmStale = false
  stsConfirmTarget.value = null
  stsConfirmAck.value = false
  stsError.value = ''
}

async function loadMaint(name: string) {
  maintPlan.value = null
  if (!auth.can('sts.maintain')) return
  maintLoading.value = true
  try {
    maintPlan.value = await opsApi.stsMaintPlan(ns.value, name)
  } catch { /* 无权限或不存在 */ } finally {
    maintLoading.value = false
  }
}

function doSTSRestart(pod?: string) {
  if (!detail.value || restarting.value) return
  const reason = restartReason.value.trim()
  if (!reason) {
    toast('请填写维护原因（记入审计）', 'error')
    return
  }
  const target = pod ?? `全部 ${maintPlan.value?.pods.length ?? detail.value.pods.length} 个实例`
  stsConfirmStale = false
  stsConfirmTarget.value = {
    pod,
    label: target,
    namespace: ns.value,
    name: detail.value.name,
    uid: detail.value.uid,
    reason,
  }
  stsConfirmAck.value = false
  stsError.value = ''
}

async function confirmSTSRestart() {
  const snap = stsConfirmTarget.value
  if (!snap || !stsConfirmAck.value || restarting.value) return
  const current = detail.value
  if (!current || ns.value !== snap.namespace || current.namespace !== snap.namespace || current.name !== snap.name || current.uid !== snap.uid) {
    toast('操作对象已变化，请重新确认', 'error')
    clearStsConfirm()
    return
  }
  restarting.value = true
  stsConfirmStale = false
  stsError.value = ''
  try {
    const d = await opsApi.stsRestart(snap.namespace, snap.name, snap.reason, snap.pod)
    toast(`维护任务已提交：${d.jobId}（操作中心跟踪）`, 'ok')
    stsConfirmTarget.value = null
    stsConfirmAck.value = false
    restartReason.value = ''
  } catch (e) {
    stsError.value = (e as Error).message
  } finally {
    restarting.value = false
    const remaining = stsConfirmTarget.value
    if (stsConfirmStale || (remaining && (ns.value !== remaining.namespace || !detail.value || detail.value.namespace !== remaining.namespace || detail.value.name !== remaining.name || detail.value.uid !== remaining.uid))) {
      clearStsConfirm()
    }
    stsConfirmStale = false
  }
}

const filtered=computed(()=>rows.value.filter(r=>(!businessScope.businessId||groupOf(r)===businessScope.businessId)&&[r.name,...r.images].join(' ').toLowerCase().includes(filter.value.trim().toLowerCase())))
watch([()=>businessScope.businessId,filter,ns,type],()=>{page.value=1})
let loadRequest=0
const readError=ref(''),namespaceError=ref('')
let detailRequest=0,podRequest=0
async function load(){
 const request=++loadRequest
 try{const [data]=await Promise.all([workloadApi.list(ns.value,type.value),business.load()]);if(request===loadRequest){rows.value=(data||[]).map(r=>detail.value&&detail.value.namespace===r.namespace&&detail.value.kind===r.kind&&detail.value.name===r.name&&detail.value.uid===r.uid?runtimeRow(detail.value):r);readError.value=''}}
 catch(e){if(request===loadRequest)readError.value=(e as Error).message}
 finally{if(request===loadRequest)loading.value=false}
}
usePolling(async()=>{await load();if(detail.value)await refreshRuntime()})

watch([ns, type], () => {
  router.replace({ query: { ...route.query, ns: ns.value } })
  loading.value = true
  detailRequest++;podRequest++
  rows.value=[];detail.value=null;clearStsConfirm()
  void load()
})
watch(
  () => route.query.ns,
  (v) => {
    if (v && v !== ns.value) ns.value = v as string
  },
)
watch(
  [() => route.query.wl, () => route.query.ns],
  ([wl, qns], [prevWl, prevNs]) => {
    if ((prevWl && !wl) || (prevNs && !qns)) {
      if (restarting.value) stsConfirmStale = true
      else clearStsConfirm()
    }
  },
)
watch(
  () => detail.value?.uid,
  (uid) => {
    const remaining = stsConfirmTarget.value
    if (!restarting.value && remaining && uid !== remaining.uid) clearStsConfirm()
  },
)

async function loadNamespaces(){try{nss.value=(await envApi.namespaces())||[];namespaceError.value='';if(!route.query.ns&&nss.value.length&&!nss.value.some(n=>n.name===ns.value))ns.value=nss.value[0]!.name}catch(e){namespaceError.value='命名空间读取失败：'+(e as Error).message}}
void loadNamespaces()
async function retryRead(){await loadNamespaces();await load()}
onUnmounted(()=>{loadRequest++;detailRequest++;podRequest++})

async function openDetail(kind: string, name: string) {
  const request=++detailRequest,namespace=ns.value
  detail.value = null
  clearStsConfirm()
  podDetail.value = null
  logPod.value = ''
  restartReason.value = ''
  try {
    const data=await workloadApi.detail(namespace, kind, name,{fresh:true})
    if(request===detailRequest&&namespace===ns.value)detail.value=data
  } catch(e) {if(request===detailRequest&&namespace===ns.value)toast('工作负载详情读取失败：'+(e as Error).message,'error')}
  if (kind === 'statefulset'&&request===detailRequest&&namespace===ns.value) void loadMaint(name)
}

async function openPod(name: string) {
  const request=++podRequest,namespace=ns.value
  podDetail.value = null
  try {
    const data=await podApi.detail(namespace, name)
    if(request===podRequest&&namespace===ns.value)podDetail.value=data
  } catch(e) {if(request===podRequest&&namespace===ns.value)toast('Pod 详情读取失败：'+(e as Error).message,'error')}
}
function inspectLogs(pod:string){
 logPod.value=pod
}

function readyTone(r: WorkloadRow): string {return workloadRuntimeHealth(r).sev}
const runtimeRefreshing=ref(false)
function acceptRuntime(data:WorkloadDetail){data=reconcileRuntimeSnapshot(data,detail.value);detail.value=data;rows.value=rows.value.map(r=>r.kind===data.kind&&r.name===data.name?runtimeRow(data):r)}
async function refreshRuntime(){
 const previous=detail.value;if(!previous||runtimeRefreshing.value)return
 const request=++detailRequest,namespace=ns.value;runtimeRefreshing.value=true
 try{const data=await workloadApi.detail(namespace,previous.kind,previous.name,{fresh:true});if(request===detailRequest&&namespace===ns.value&&detail.value?.uid===previous.uid)acceptRuntime(data)}
 catch(e){if(request===detailRequest)toast('运行状态同步失败：'+(e as Error).message,'error')}
 finally{runtimeRefreshing.value=false}
}
function podDeleted(result:FailedPodDeleteResult,previous:WorkloadDetail){if(detail.value?.uid!==previous.uid||detail.value?.namespace!==previous.namespace)return;detailRequest++;acceptRuntime(applyPodMutation(previous,result));if(podDetail.value?.pod.uid===result.podUID)podDetail.value=null}

function readyText(r: WorkloadRow): string {
  return r.desired===0?workloadRuntimeHealth(r).text:r.ready + '/' + r.desired
}

// 深链：?wl=deployment/name 或 ?pod=name
if (route.query.wl) {
  const [k, n] = (route.query.wl as string).split('/')
  if (k && n) void openDetail(k, n)
} else if (route.query.pod) {
  ns.value = (route.query.ns as string) || 'test-b'
  void openPod(route.query.pod as string)
}

function powerChanged(result:WorkloadPowerResult,previous:WorkloadDetail){if(detail.value?.uid!==previous.uid||detail.value?.namespace!==previous.namespace||detail.value?.name!==previous.name)return;detailRequest++;acceptRuntime(applyWorkloadPower(previous,result))}
</script>

<template>
  <div class="page-container">
    <header class="page-heading">
      <div>
        <h1>工作负载</h1>
        <p>查看命名空间下的 Deployment 与 StatefulSet 运行状态，执行副本调整与维护操作。</p>
      </div>
    </header>
    <div class="control-bar">
      <OpsSelect v-model="ns" label="命名空间" :options="nss.map(n=>({value:n.name,label:n.name,description:n.environmentId}))" />
      <div class="tabs" role="tablist" aria-label="工作负载类型" style="border: none; padding: 0" @keydown="tabKey">
        <button
          v-for="t in workloadTabs"
          :id="'workload-tab-' + t.id"
          :key="t.id"
          type="button"
          role="tab"
          :aria-selected="type === t.id"
          :tabindex="type === t.id ? 0 : -1"
          :aria-controls="showList ? 'workload-list-panel' : undefined"
          :class="{ active: type === t.id }"
          @click="type = t.id"
        >{{ t.label }}</button>
      </div>
      <SearchField v-model="filter" class="control-search" placeholder="按名称 / 镜像过滤…" label="搜索工作负载"/>
    </div>
    <ReadFailure :message="[namespaceError,readError].filter(Boolean).join('；')" :busy="loading" :stale="rows.length>0" @retry="retryRead"/>

    <BusinessNavigator v-model="businessScope.businessId" :summaries="summaries" :expanded="!showList" unit="个工作负载" :loading="loading" :error="business.error" @retry="business.load(true)" @overview="businessOverview" @all="businessScope.setBusiness('');allList=true" />
    <div v-if="showList" id="workload-list-panel" role="tabpanel" :aria-labelledby="'workload-tab-' + type" class="panel">
      <div v-if="loading && !rows.length" class="loading-block" role="status" aria-label="正在加载工作负载"><div v-for="n in 5" :key="n" class="skeleton"></div></div>
      <EmptyState v-else-if="!loading && !readError && filtered.length === 0" :title="ns === 'test-a' ? '空环境' : '没有匹配的工作负载'" :desc="ns === 'test-a' ? 'test-a 已创建但暂无业务工作负载（非故障）。' : '调整名称或业务筛选后重试。'">
        <button v-if="filter || businessScope.businessId" class="btn" style="margin-top: 12px" @click="filter = ''; businessScope.setBusiness('')">清除筛选</button>
      </EmptyState>
      <div v-else-if="readError && !rows.length" class="empty-pad"><span>工作负载暂不可用，请重试读取。</span></div>
      <table v-else class="data">
        <thead>
          <tr>
            <th>名称</th><th>类型</th><th class="num">就绪</th><th>镜像</th><th class="num">Pod</th><th class="num">异常</th><th class="num">年龄</th><th></th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="loading">
            <td colspan="8"><div class="skeleton" style="width: 40%"></div></td>
          </tr>
          <tr v-for="r in workloadPage.items" :key="r.kind + '/' + r.name" class="clickable" @click="openDetail(r.kind, r.name)">
            <td><button type="button" class="name-link mono" @click.stop="openDetail(r.kind, r.name)">{{r.name}}</button><span v-if="!businessScope.businessId" class="cell-note">{{businessMeta(groupOf(r)).name}}</span></td>
            <td><span class="badge" :style="{ background: r.kind === 'deployment' ? 'var(--primary-weak)' : 'var(--ok-weak)' }">{{ r.kind === 'deployment' ? 'Deploy' : 'STS' }}</span></td>
            <td class="num"><StatusDot :severity="readyTone(r)" :label="readyText(r)" /></td>
            <td class="mono img">{{ r.images.join(', ') }}</td>
            <td class="num">{{ r.podTotal }}</td>
            <td class="num" :class="{ 'sev-danger': r.podAttention > 0 }">{{ r.podAttention || '—' }}</td>
            <td class="num text-2">{{ fmtAge(r.createdAt) }}</td>
            <td>
              <button
                v-if="auth.can('scale.plan')"
                class="btn link"
                @click.stop="scaleRow = r"
                :title="r.kind === 'deployment' ? '调整副本' : 'StatefulSet 不开放通用副本调整'"
              >调副本</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <ListPager v-if="showList" v-model:page="page" :total="filtered.length" />

    <!-- 工作负载详情抽屉 -->
    <DetailDrawer :open="!!detail" :title="detail ? detail.kind + ' / ' + detail.name : ''" :subtitle="detail ? `${ns} · 就绪 ${detail.ready}/${detail.desired} · 策略 ${detail.strategy || '—'}` : ''" wide @close="detail = null; clearStsConfirm()">
      <template v-if="detail">
        <div class="meta">
          <span>镜像：<span class="mono">{{ detail.images.join('、') }}</span></span>
          <span>创建：{{ fmtDateTime(detail.createdAt) }}</span>
        </div>
        <div class="runtime-tools"><h4>Pod（{{ detail.pods.length }}）</h4><StatusDot :severity="workloadRuntimeHealth(detail).sev" :label="workloadRuntimeHealth(detail).text"/><WorkloadPowerAction :workload="detail" @changed="result=>powerChanged(result,detail!)"/><button class="btn" :disabled="runtimeRefreshing" @click="refreshRuntime">{{runtimeRefreshing?'同步中…':'刷新运行状态'}}</button></div>
        <div class="table-wrap">
          <table class="data">
            <thead><tr><th>名称</th><th>状态</th><th class="num">就绪</th><th class="num">重启</th><th class="num">CPU</th><th class="num">内存</th><th>节点</th><th class="num">年龄</th><th></th></tr></thead>
            <tbody>
              <tr v-for="p in detail.pods" :key="p.uid||p.name" class="clickable" @click="openPod(p.name)">
                <td class="mono"><button type="button" class="name-link mono" @click.stop="openPod(p.name)">{{ p.name }}</button></td>
                <td><StatusDot :severity="p.severity" :label="p.statusText" /></td>
                <td class="num">{{ p.ready }}</td>
                <td class="num" :class="{ 'sev-warning': p.restartCount > 5 }">{{ p.restartCount }}</td>
                <td class="num">{{ fmtCores(p.cpuMilli) }}</td>
                <td class="num">{{ fmtBytes(p.memBytes) }}</td>
                <td class="mono text-2">{{ p.node }}</td>
                <td class="num text-2">{{ fmtAge(p.createdAt) }}</td>
                <td @click.stop><button v-if="auth.can('logs.read')" class="btn link" @click="inspectLogs(p.name)">日志</button><PodInstanceAction action="restart" :pod="p" :kind="detail.kind" :name="detail.name" :workload-uid="detail.uid||''" :replicas="detail.desired" :strategy="detail.strategy" :allowed="detail.canRestartPods" @changed="result=>podDeleted(result,detail!)"/><PodInstanceAction action="delete" :pod="p" :kind="detail.kind" :name="detail.name" :workload-uid="detail.uid||''" :allowed="detail.canDeleteFailedPods" @changed="result=>podDeleted(result,detail!)"/></td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- 有状态服务专属维护（设计文档 §5.2） -->
        <template v-if="detail.kind === 'statefulset' && auth.can('sts.maintain')">
          <h4 style="margin-top: 16px">有状态服务维护</h4>
          <div v-if="maintLoading" style="padding: 8px 0"><div class="skeleton" style="width: 40%"></div></div>
          <template v-else-if="maintPlan">
            <div v-for="(b, i) in maintPlan.blockers ?? []" :key="'b' + i" class="blocker">✕ {{ b }}</div>
            <div v-for="(w, i) in maintPlan.warnings ?? []" :key="'w' + i" style="color: var(--warn); font-size: 12px; margin-bottom: 8px">⚠ {{ w }}</div>
            <div v-if="maintPlan.pvcs.length" class="table-wrap">
              <table class="data">
                <thead><tr><th>数据卷</th><th class="num">容量</th><th>绑定节点(local-path)</th><th>挂载实例</th></tr></thead>
                <tbody>
                  <tr v-for="pvcb in maintPlan.pvcs" :key="pvcb.pvc + pvcb.mountedBy">
                    <td class="mono">{{ pvcb.pvc }}</td>
                    <td class="num">{{ pvcb.capacity || '—' }}</td>
                    <td class="mono">{{ pvcb.node || '—' }}</td>
                    <td class="mono text-2">{{ pvcb.mountedBy }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div class="maint-actions">
              <input v-model="restartReason" class="field" aria-label="有状态服务维护原因" placeholder="维护原因（必填，记入审计）" style="flex: 1" />
              <button class="btn" :disabled="restarting || !maintPlan.pods.length || (maintPlan.blockers?.length ?? 0) > 0" @click="doSTSRestart()">
                滚动重启全部（{{ maintPlan.pods.length }}）
              </button>
            </div>
            <div style="margin-top: 8px; display: flex; gap: 6px; flex-wrap: wrap">
              <button v-for="pd in maintPlan.pods" :key="pd" class="btn link" :disabled="restarting || (maintPlan.blockers?.length ?? 0) > 0" @click="doSTSRestart(pd)">重启 {{ pd.slice(-12) }}</button>
            </div>
            <div class="text-2" style="font-size: 12px; margin-top: 8px">跨节点迁移/扩容不走此入口：local-path 卷与节点绑定，需按数据迁移方案处理。</div>
          </template>
        </template>

        <h4 style="margin-top: 16px">事件（{{ detail.events.length }}）</h4>
        <div v-if="detail.events.length" class="table-wrap">
          <table class="data">
            <thead><tr><th>级别</th><th>原因</th><th>对象</th><th>内容</th><th class="num">次数</th><th class="num">最近</th></tr></thead>
            <tbody>
              <tr v-for="(e, i) in detail.events.slice(0, 30)" :key="i">
                <td><span class="badge" :style="{ background: e.type === 'Warning' ? 'var(--warn-weak)' : 'var(--unknown-weak)' }" :class="e.type === 'Warning' ? 'sev-warning' : 'text-2'">{{ e.type }}</span></td>
                <td class="mono">{{ e.reason }}</td>
                <td class="mono text-2">{{ e.kind }}/{{ e.name }}</td>
                <td class="note text-2">{{ e.note }}</td>
                <td class="num">{{ e.count }}</td>
                <td class="num text-2">{{ fmtAge(e.lastSeen) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-else class="text-2 pad">无相关事件</div>
      </template>
    </DetailDrawer>

    <!-- Pod 详情抽屉 -->
    <DetailDrawer :open="!!podDetail" :title="podDetail ? podDetail.pod.name : ''" :subtitle="podDetail ? `${ns} · 归属 ${podDetail.ownerKind}/${podDetail.ownerName} · 节点 ${podDetail.node}` : ''" wide @close="podDetail = null">
      <template v-if="podDetail">
        <div class="pods-grid">
          <div><span class="text-2">状态</span><StatusDot :severity="podDetail.pod.severity" :label="podDetail.pod.statusText" /></div>
          <div><span class="text-2">Pod IP</span><span class="mono">{{ podDetail.pod.podIP || '—' }}</span></div>
          <div><span class="text-2">重启</span><span>{{ podDetail.pod.restartCount }}</span></div>
          <div><span class="text-2">启动</span><span>{{ fmtDateTime(podDetail.pod.startedAt) }}</span></div>
        </div>
        <h4>容器</h4>
        <div class="table-wrap">
          <table class="data">
            <thead><tr><th>名称</th><th>镜像</th><th>状态</th><th class="num">重启</th></tr></thead>
            <tbody>
              <tr v-for="c in podDetail.pod.containers" :key="c.name">
                <td>{{ c.name }}</td>
                <td class="mono img">{{ c.image }}</td>
                <td><StatusDot :severity="c.ready ? 'ok' : c.state === 'Waiting' ? 'danger' : 'warning'" :label="(c.state + (c.reason ? '·' + c.reason : ''))" /></td>
                <td class="num">{{ c.restarts }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <button v-if="auth.can('logs.read')" class="btn primary" style="margin-top: 14px" @click="inspectLogs(podDetail.pod.name)">查看日志</button>
      </template>
    </DetailDrawer>

    <!-- 日志抽屉 -->
    <DetailDrawer :open="!!logPod" :title="'日志 · ' + logPod" :subtitle="ns" fullscreen @close="logPod = ''">
      <LogViewer v-if="logPod&&auth.can('logs.read')" :ns="ns" :pod="logPod" workspace/>
    </DetailDrawer>

    <!-- 调副本抽屉 -->
    <ScaleDrawer :open="!!scaleRow" :ns="ns" :row="scaleRow" @close="scaleRow = null" @done="load" />

    <!-- 有状态服务滚动重启确认抽屉 -->
    <DetailDrawer :open="!!stsConfirmTarget" title="确认滚动重启" :subtitle="stsConfirmTarget ? `${stsConfirmTarget.namespace} / ${stsConfirmTarget.name}` : ''" @close="clearStsConfirm">
      <template v-if="stsConfirmTarget">
        <dl class="key-values">
          <dt>操作对象</dt><dd class="mono">{{ stsConfirmTarget.namespace }} / {{ stsConfirmTarget.name }}</dd>
          <dt>目标实例</dt><dd class="mono">{{ stsConfirmTarget.label }}</dd>
          <dt>维护原因</dt><dd>{{ stsConfirmTarget.reason }}</dd>
        </dl>
        <div class="inline-note" style="margin-top: 16px">
          逐实例驱逐 → 等待就绪 → 下一个；local-path 数据保留，但每个实例重启期间服务中断（单实例中间件 = 短暂全停）。
        </div>
        <label class="check-row"><input v-model="stsConfirmAck" type="checkbox" :disabled="restarting" />我已了解服务中断影响，确认执行滚动重启。</label>
        <p v-if="stsError" class="form-error" role="alert">{{ stsError }}</p>
      </template>
      <template #footer>
        <button class="btn" :disabled="restarting" @click="clearStsConfirm">取消</button>
        <button class="btn danger" :disabled="restarting || !stsConfirmAck" @click="confirmSTSRestart">{{ restarting ? '提交中…' : '确认滚动重启' }}</button>
      </template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.runtime-tools{display:flex;align-items:center;gap:14px;flex-wrap:wrap;margin:22px 0 14px}.runtime-tools h4{margin:0}.runtime-tools .btn{margin-left:auto;font-size:11px}

.control-bar { display: flex; align-items: center; gap: 12px; margin-bottom: 18px; flex-wrap: wrap; }
.control-search { margin-left: auto; width: 220px; }
.name-link.mono { font-size: 12px; font-weight: 500; }
@media (max-width: 700px) { .control-search { margin-left: 0; width: 100%; } }
.meta { display: flex; gap: 24px; flex-wrap: wrap; font-size: 13px; margin-bottom: 14px; color: var(--text-1); }
h4 { margin: 14px 0 8px; font-size: 14px; }
.img { max-width: 380px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.note { max-width: 320px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pad { padding: 10px 0; }
.maint-actions { display: flex; gap: 8px; margin-top: 10px; }
.pods-grid { display: flex; gap: 28px; flex-wrap: wrap; font-size: 13px; }
.pods-grid > div { display: flex; flex-direction: column; gap: 4px; }
</style>
