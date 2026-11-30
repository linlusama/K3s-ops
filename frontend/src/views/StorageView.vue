<script setup lang="ts">
import OpsSelect from '../components/common/OpsSelect.vue'
import { ref, watch, nextTick } from 'vue'
import { useRoute } from 'vue-router'
import { resourceApi, clusterApi, envApi } from '../api/endpoints'
import { usePolling } from '../composables/usePolling'
import { useScopeStore } from '../stores/scope'
import type { PvcRow, PvRow, ScRow, NsRow } from '../api/types'
import { fmtAge } from '../utils/format'
import StatusDot from '../components/common/StatusDot.vue'
import EmptyState from '../components/common/EmptyState.vue'
import ReadFailure from '../components/common/ReadFailure.vue'

const route = useRoute()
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
const all = ref(false)
type ScopedPVC = PvcRow & { namespace: string }
const pvcs = ref<ScopedPVC[]>([])
const pvs = ref<PvRow[]>([])
const scs = ref<ScRow[]>([])
const loading=ref(true),readError=ref(''),namespaceError=ref(''),readBusy=ref(false),pvcError=ref(false),pvError=ref(false),scError=ref(false)

let loadVersion = 0, manualLoadCount = 0
async function load(opts:{silent?:boolean}={}) {
  const version = ++loadVersion
  const targets = all.value ? nss.value.map((n) => n.name) : [ns.value]
  const previous=pvcs.value,failures:string[]=[]
  if(!opts.silent){manualLoadCount++;readBusy.value=true}
  let nextPvcError=false
  try {
    const next: ScopedPVC[] = []
    const [pvcSettled, [volumes, classes]] = await Promise.all([
      Promise.allSettled(targets.map((n) => resourceApi.pvcs(n))),
      Promise.allSettled([clusterApi.pvs(), clusterApi.scs()]),
    ])
    if (version !== loadVersion) return
    targets.forEach((n, index) => {
      const res = pvcSettled[index]!
      if (res.status === 'fulfilled') {
        next.push(...(res.value ?? []).map(p => ({ ...p, namespace: n })))
      } else {
        nextPvcError = true
        failures.push(n + ' PVC：' + (res.reason as Error).message)
        next.push(...previous.filter(p => p.namespace === n))
      }
    })
    pvcError.value=nextPvcError
    pvcs.value = next.sort((a, b) => a.name.localeCompare(b.name))
    if(volumes.status==='fulfilled'){pvs.value=volumes.value||[];pvError.value=false}else{pvError.value=true;failures.push('PV：'+(volumes.reason as Error).message)}
    if(classes.status==='fulfilled'){scs.value=classes.value||[];scError.value=false}else{scError.value=true;failures.push('StorageClass：'+(classes.reason as Error).message)}
    readError.value=failures.join('；')
  } finally {
    if(version===loadVersion){loading.value=false;readBusy.value=false}
  }
}
void load()
usePolling(()=>load({silent:true}), { immediate: false })
watch([ns, all], () => { loading.value = true; pvcs.value = []; void load() }, { flush: 'sync' })
watch(nss,()=>{if(all.value)void load()})
watch(()=>route.query.ns,n=>{if(typeof n==='string')ns.value=n})
async function loadNamespaces(){try{nss.value=(await envApi.namespaces())||[];namespaceError.value='';if(!route.query.ns&&nss.value.length&&!nss.value.some(n=>n.name===ns.value))ns.value=nss.value[0]!.name}catch(e){namespaceError.value='命名空间读取失败：'+(e as Error).message}}
void loadNamespaces()
async function retryRead(){
  const before=manualLoadCount
  await loadNamespaces()
  await nextTick()
  if(manualLoadCount===before)await load()
}

function sev(p: PvcRow): string {
  return p.status === 'Bound' ? 'ok' : p.status === 'Lost' ? 'danger' : 'warning'
}
</script>

<template>
  <div class="page-container">
    <header class="page-heading">
      <div>
        <h1>存储与数据</h1>
        <p>local-path：allowVolumeExpansion 未开启 → 禁用原地扩容；PVC 申请量 ≠ 节点已用空间</p>
      </div>
    </header>
    <div class="control-bar">
      <OpsSelect v-model="ns" label="命名空间" :disabled="all" :options="nss.map(n=>({value:n.name,label:n.name}))" />
      <label class="all"><input type="checkbox" v-model="all" /> 全部命名空间</label>
    </div>
    <ReadFailure :message="[namespaceError,readError].filter(Boolean).join('；')" :busy="readBusy" :stale="pvcs.length+pvs.length+scs.length>0" @retry="retryRead"/>

    <div class="panel">
      <h3 class="panel-title">PVC（{{ pvcs.length }}）</h3>
      <div v-if="loading && !pvcs.length" class="loading-block" aria-label="正在加载 PVC"><div v-for="n in 4" :key="n" class="skeleton"></div></div>
      <div v-else-if="pvcError && !pvcs.length" class="empty-pad"><p>PVC 读取失败。</p><button class="btn" :disabled="readBusy" @click="retryRead">重试</button></div>
      <EmptyState v-else-if="pvcs.length === 0" title="该范围内没有 PVC" desc="可切换命名空间或勾选全部命名空间查看。" />
      <table v-else class="data">
        <thead><tr><th>名称</th><th>状态</th><th>容量</th><th>访问模式</th><th>存储类</th><th>绑定 PV</th><th>挂载 Pod</th><th class="num">年龄</th></tr></thead>
        <tbody>
          <tr v-for="p in pvcs" :key="p.namespace + '/' + p.name">
            <td class="mono">{{ p.name }}<div v-if="all" class="text-2">{{ p.namespace }}</div></td>
            <td><StatusDot :severity="sev(p)" :label="p.status" /></td>
            <td class="num">{{ p.capacity }}</td>
            <td class="mono text-2">{{ (p.accessModes ?? []).join('、') }}</td>
            <td class="mono">{{ p.storageClass || '—' }}</td>
            <td class="mono text-2">{{ p.boundPV || '—' }}</td>
            <td class="mono mounted">{{ (p.mountedBy ?? []).join('、') || '—' }}</td>
            <td class="num text-2">{{ fmtAge(p.createdAt) }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="two-col">
      <div class="panel">
        <h3 class="panel-title">PV（集群级，{{ pvs.length }}）</h3>
        <div v-if="loading && !pvs.length" class="loading-block" aria-label="正在加载 PV"><div v-for="n in 3" :key="n" class="skeleton"></div></div>
        <div v-else-if="pvError && !pvs.length" class="empty-pad"><p>PV 读取失败。</p><button class="btn" :disabled="readBusy" @click="retryRead">重试</button></div>
        <EmptyState v-else-if="pvs.length === 0" title="暂无集群 PV" />
        <table v-else class="data">
          <thead><tr><th>名称</th><th>容量</th><th>状态</th><th>回收策略</th><th>绑定 PVC</th><th>数据位置</th></tr></thead>
          <tbody>
            <tr v-for="p in pvs" :key="p.name">
              <td class="mono">{{ p.name }}</td>
              <td class="num">{{ p.capacity }}</td>
              <td><span :class="p.status === 'Bound' ? 'sev-ok' : 'sev-warning'">{{ p.status }}</span></td>
              <td><span :class="p.reclaimPolicy === 'Delete' ? 'sev-warning' : ''">{{ p.reclaimPolicy }}</span></td>
              <td class="mono text-2">{{ p.claim || '—' }}</td>
              <td class="mono text-2">{{ p.localPath || '—' }}{{ p.nodeAffinity ? ` @${p.nodeAffinity}` : '' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="panel">
        <h3 class="panel-title">StorageClass（{{ scs.length }}）</h3>
        <div v-if="loading && !scs.length" class="loading-block" aria-label="正在加载 StorageClass"><div v-for="n in 3" :key="n" class="skeleton"></div></div>
        <div v-else-if="scError && !scs.length" class="empty-pad"><p>StorageClass 读取失败。</p><button class="btn" :disabled="readBusy" @click="retryRead">重试</button></div>
        <EmptyState v-else-if="scs.length === 0" title="暂无 StorageClass" />
        <table v-else class="data">
          <thead><tr><th>名称</th><th>供给器</th><th>可扩容</th><th>默认</th></tr></thead>
          <tbody>
            <tr v-for="s in scs" :key="s.name">
              <td class="mono">{{ s.name }}</td>
              <td class="mono text-2">{{ s.provisioner }}</td>
              <td>{{ s.expandable ? '✓' : '✕（不可原地扩容）' }}</td>
              <td>{{ s.isDefault ? '✓' : '—' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<style scoped>
.control-bar { display: flex; align-items: center; gap: 12px; margin-bottom: 18px; flex-wrap: wrap; }
.all { font-size: 13px; color: var(--text-2); display: inline-flex; gap: 4px; align-items: center; }
.note { font-size: 12px; margin-left: auto; }
.mounted { max-width: 300px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.two-col { display: grid; grid-template-columns: 3fr 2fr; gap: 16px; margin-top: 16px; }
@media (max-width: 1100px) { .two-col { grid-template-columns: 1fr; } }
</style>
