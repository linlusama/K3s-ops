<script setup lang="ts">
import { ref, watch, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { clusterApi, nodeApi, jobApi } from '../api/endpoints'
import type { JoinPayload } from '../api/endpoints'
import { usePolling } from '../composables/usePolling'
import { useNodeDetail } from '../composables/useNodeDetail'
import { useLatestResult } from '../composables/useLatestResult'
import type { NodeRow, DrainPlanData, JoinReport, Job } from '../api/types'
import { fmtAge, fmtDateTime } from '../utils/format'
import { toast } from '../utils/toast'
import { useAuthStore } from '../stores/auth'
import StatusDot from '../components/common/StatusDot.vue'
import DualTrackBar from '../components/common/DualTrackBar.vue'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import EmptyState from '../components/common/EmptyState.vue'
import ReadFailure from '../components/common/ReadFailure.vue'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const nodes = ref<NodeRow[]>([])
const loading = ref(true), readError=ref(''),readBusy=ref(false)
let readVersion=0
const { name: detailName, detail, assets: detailAssets, loading: detailLoading,
  assetsLoading, error: detailError, assetsError, open, close: closeDetail } = useNodeDetail({ node: clusterApi.node, assets: nodeApi.assets })
onUnmounted(closeDetail)

// 排水
const drainNode = ref<string>('')
const { data: drainPlan, loading: drainPlanning, run: runDrainPlan } = useLatestResult<DrainPlanData>(() => drainNode.value)
const drainReason = ref('')
const drainJob = ref<Job | null>(null)
const drainJobId = ref('')

// 入群
const joinOpen = ref(false)
const joinForm = ref<JoinPayload>({ hostname: '', ip: '', sshPort: 22, sshUser: 'root', sshPassword: '', nodeToken: '', labels: [], taints: [], stageFirst: true, reason: '' })
const joinLabelsText = ref('')
const joinTaintsText = ref('')
const { data: joinReport, loading: joinChecking, run: runJoinPreflight } = useLatestResult<JoinReport>(() => {
  // Token and audit reason are supplied at execution; host/SSH/placement changes require a new preflight.
  const { nodeToken: _token, reason: _reason, ...target } = joinForm.value
  return JSON.stringify([joinOpen.value, target, joinLabelsText.value, joinTaintsText.value])
})
const joinError = ref('')
const joinSubmitting = ref(false)

async function load(opts:{silent?:boolean}={}) {
  const version=++readVersion
  if(!opts.silent)readBusy.value=true
  try {
    const data=await clusterApi.nodes()
    if(version===readVersion){nodes.value=data||[];readError.value=''}
  } catch(e) { if(version===readVersion)readError.value=(e as Error).message }
  finally{if(version===readVersion){loading.value=false;readBusy.value=false}}
}
void load()
usePolling(()=>load({silent:true}), { immediate: false })

if (route.query.name) void open(route.query.name as string)

function roleText(r: NodeRow): string {
  return r.roles.join('+')
}

// ---------- 封堵/解封 ----------

const cordonBusy = ref('')

async function toggleCordon(n: Pick<NodeRow, 'name' | 'unschedulable'>) {
  if (cordonBusy.value) return
  cordonBusy.value = n.name
  try {
    if (n.unschedulable) {
      await nodeApi.uncordon(n.name)
      toast(`节点 ${n.name} 已解封，恢复调度`, 'ok')
    } else {
      await nodeApi.cordon(n.name)
      toast(`节点 ${n.name} 已封堵（不再调度新 Pod）`, 'ok')
    }
    await load()
    if (detailName.value === n.name) await open(n.name)
  } catch (e) {
    toast((e as Error).message, 'error')
  } finally {
    cordonBusy.value = ''
  }
}

// ---------- 排水 ----------

function openDrain(name: string) {
  drainJobId.value = ''
  drainNode.value = name
  drainPlan.value = null
  drainReason.value = ''
  drainJob.value = null
}

async function genDrainPlan() {
  if (drainPlanning.value || !drainNode.value || drainJobId.value) return
  const name = drainNode.value
  try {
    await runDrainPlan(async () => {
      const plan = await nodeApi.drainPlan(name)
      return { ...plan, evictablePods: plan.evictablePods ?? [] }
    })
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

async function doDrain() {
  if (!drainNode.value || !drainReason.value.trim() || !drainPlan.value?.allowed || drainPlanning.value || drainSubmitting.value || drainJobId.value) return
  drainSubmitting.value = true
  try {
    const d = await nodeApi.drain(drainNode.value, drainReason.value.trim())
    toast(`排水任务已提交：${d.jobId}`, 'ok')
    drainJobId.value = d.jobId
  } catch (e) {
    toast((e as Error).message, 'error')
  } finally {
    drainSubmitting.value = false
  }
}
const drainSubmitting = ref(false)

watch([drainJobId, drainNode], ([id, node], _old, onCleanup) => {
  if (!id || !node) return
  let active = true
  const t = setInterval(async () => {
    try {
      const j = await jobApi.detail(id)
      if (!active) return
      drainJob.value = j
      if (j.state.startsWith('succeeded') || j.state.startsWith('failed') || j.state === 'partial' || j.state === 'cancelled') {
        clearInterval(t)
        void load()
      }
    } catch {
      clearInterval(t)
    }
  }, 2500)
  onCleanup(() => { active = false; clearInterval(t) })
})

const retireTarget = ref('')
const retireConfirm = ref('')
const retireBusy = ref(false)
const retireError = ref('')

function openRetire(name: string) {
  retireTarget.value = name
  retireConfirm.value = ''
  retireError.value = ''
}

async function confirmRetire() {
  const name = retireTarget.value
  if (!name || retireBusy.value || retireConfirm.value !== name) return
  retireBusy.value = true
  retireError.value = ''
  try {
    await nodeApi.retire(name)
    toast(`节点 ${name} 已退役（Node 对象已删除）`, 'ok')
    retireTarget.value = ''
    if (detailName.value === name) closeDetail()
    await load()
  } catch (e) {
    retireError.value = (e as Error).message
  } finally {
    retireBusy.value = false
  }
}

// ---------- 入群 ----------

function parseKV(text: string): string[] {
  return text.split(/[\n,]/).map((s) => s.trim()).filter(Boolean)
}

async function preflightJoin() {
  if (joinChecking.value || joinSubmitting.value || !joinOpen.value || !joinForm.value.hostname || !joinForm.value.ip || !joinForm.value.sshPassword) return
  joinError.value = ''
  const payload = { ...joinForm.value, labels: parseKV(joinLabelsText.value), taints: parseKV(joinTaintsText.value) }
  try {
    await runJoinPreflight(() => nodeApi.joinPreflight(payload))
  } catch (e) {
    joinError.value = (e as Error).message
  }
}

async function executeJoin() {
  if (!joinOpen.value || joinSubmitting.value || joinChecking.value || !joinReport.value?.allowed || !joinForm.value.nodeToken) return
  joinSubmitting.value = true
  joinError.value = ''
  try {
    const d = await nodeApi.join({ ...joinForm.value, labels: parseKV(joinLabelsText.value), taints: parseKV(joinTaintsText.value) })
    toast(`入群任务已提交：${d.jobId}（在操作中心跟踪）`, 'ok')
    joinOpen.value = false
    router.push(`/operations?job=${d.jobId}`)
  } catch (e) {
    joinError.value = (e as Error).message
  } finally {
    joinSubmitting.value = false
  }
}

</script>

<template>
  <div class="page-container">
    <header class="page-heading">
      <div>
        <h1>节点与容量</h1>
        <p>local-path 数据卷与节点绑定不可漂移 · 排水对承载 PVC 的节点阻断（走迁移方案）</p>
      </div>
      <div v-if="auth.can('node.join')" class="heading-actions">
        <button class="btn primary" @click="joinError = ''; joinOpen = true">＋ 新增工作节点</button>
      </div>
    </header>
    <ReadFailure :message="readError" :busy="readBusy" :stale="nodes.length>0" @retry="load"/>

    <div v-if="loading && !nodes.length" class="panel loading-block" role="status" aria-label="正在读取节点">
      <div v-for="n in 4" :key="n" class="skeleton"></div>
    </div>
    <div v-else-if="!nodes.length && !readError" class="panel">
      <EmptyState title="暂无集群节点" desc="请检查集群连接或新增工作节点。" />
    </div>
    <div v-else-if="nodes.length" class="panel">
      <table class="data">
        <thead>
          <tr>
            <th>名称</th><th>角色</th><th>IP</th><th>状态</th><th style="min-width: 180px">CPU</th><th style="min-width: 180px">内存</th><th class="num">Pod</th><th>版本</th><th>压力</th><th class="num">年龄</th><th v-if="auth.can('node.write')">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="n in nodes" :key="n.name" class="clickable" @click="open(n.name)">
            <td class="mono"><button type="button" class="name-link mono" @click.stop="open(n.name)">{{ n.name }}</button></td>
            <td><span class="badge" :style="{ background: n.roles.includes('control-plane') ? 'var(--warn-weak)' : 'var(--primary-weak)' }">{{ roleText(n) }}</span></td>
            <td class="mono">{{ n.internalIP }}</td>
            <td><StatusDot :severity="!n.ready ? 'danger' : n.unschedulable ? 'warning' : 'ok'" :label="!n.ready ? 'NotReady' : n.unschedulable ? '已封锁' : 'Ready'" /></td>
            <td><DualTrackBar :triple="n.resources" unit="cpu" compact /></td>
            <td><DualTrackBar :triple="n.resources" unit="mem" compact /></td>
            <td class="num">{{ n.podCount }}/{{ n.podCapacity }}</td>
            <td class="mono text-2">{{ n.version }}</td>
            <td>
              <span v-if="n.memoryPressure || n.diskPressure" class="sev-warning">内存/磁盘压力</span>
              <span v-else class="text-2">—</span>
            </td>
            <td class="num text-2">{{ fmtAge(n.createdAt) }}</td>
            <td v-if="auth.can('node.write')" @click.stop>
              <button class="btn link" :disabled="!!cordonBusy" @click="toggleCordon(n)">{{ cordonBusy === n.name ? '处理中…' : n.unschedulable ? '解封' : '封堵' }}</button>
              <button class="btn link" @click="openDrain(n.name)">排水</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 节点详情 -->
    <DetailDrawer :open="!!detailName" :title="detailName" :subtitle="detail ? `${detail.roles.join('+')} · ${detail.internalIP} · ${detail.osImage}` : ''" wide @close="closeDetail">
      <p v-if="detailLoading" role="status" class="text-2">正在加载节点详情…</p>
      <div v-else-if="detailError" class="inline-note error-note" role="alert">{{ detailError }}<button class="btn" @click="open(detailName)">重试</button></div>
      <template v-if="detail">
        <div class="kv">
          <div><span class="text-2">内核</span><span class="mono">{{ detail.kernel }}</span></div>
          <div><span class="text-2">容器运行时</span><span class="mono">{{ detail.containerRuntime }}</span></div>
          <div><span class="text-2">kubelet</span><span class="mono">{{ detail.version }}</span></div>
          <div><span class="text-2">创建</span><span>{{ fmtDateTime(detail.createdAt) }}</span></div>
          <div><span class="text-2">污点</span><span class="mono">{{ detail.taints?.length ? detail.taints.join('、') : '无' }}</span></div>
        </div>
        <h4>资源</h4>
        <div class="res-flex">
          <DualTrackBar :triple="detail.resources" unit="cpu" />
          <DualTrackBar :triple="detail.resources" unit="mem" />
        </div>
        <h4>节点上的 Pod（{{ detail.pods.length }}）</h4>
        <div class="table-wrap">
          <table class="data">
            <thead><tr><th>名称</th><th>命名空间</th><th>状态</th><th class="num">重启</th><th class="num">年龄</th></tr></thead>
            <tbody>
              <tr v-for="p in detail.pods" :key="p.namespace + '/' + p.name">
                <td class="mono">{{ p.name }}</td>
                <td class="mono text-2">{{ p.namespace }}</td>
                <td><StatusDot :severity="p.severity" :label="p.statusText" /></td>
                <td class="num">{{ p.restartCount }}</td>
                <td class="num text-2">{{ fmtAge(p.createdAt) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <h4>资产与操作历史</h4>
        <p v-if="assetsLoading" role="status" class="text-2">正在加载操作历史…</p>
        <div v-else-if="assetsError" class="inline-note error-note" role="alert">{{ assetsError }}<button class="btn" @click="open(detailName)">重试</button></div>
        <div v-else-if="detailAssets.length === 0" class="text-2" style="padding: 8px 0">暂无记录（入群/封堵/排水等操作会留痕）</div>
        <div v-else class="table-wrap">
          <table class="data">
            <thead><tr><th>时间</th><th>事件</th><th>操作者</th><th>备注</th></tr></thead>
            <tbody>
              <tr v-for="(a, i) in detailAssets" :key="i">
                <td class="mono text-2">{{ fmtDateTime(a.at) }}</td>
                <td><span class="badge" style="background: var(--primary-weak)">{{ a.event }}</span></td>
                <td>{{ a.actor || '系统' }}</td>
                <td class="text-2">{{ a.note || '' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="auth.can('node.write') && !detail.roles.includes('control-plane')" style="margin-top: 16px; display: flex; gap: 8px; flex-wrap: wrap">
          <button class="btn" :disabled="!!cordonBusy || retireBusy" @click="toggleCordon(detail)">{{ cordonBusy === detail.name ? '处理中…' : detail.unschedulable ? '解封节点' : '封堵节点' }}</button>
          <button class="btn" :disabled="retireBusy" @click="openDrain(detail.name); closeDetail()">排水…</button>
          <button class="btn danger" :disabled="!!cordonBusy || retireBusy" @click="openRetire(detail.name)">退役（删除 Node）</button>
        </div>
      </template>
    </DetailDrawer>

    <!-- 退役节点确认抽屉 -->
    <DetailDrawer :open="!!retireTarget" title="确认退役节点" :subtitle="retireTarget" @close="!retireBusy && (retireTarget = '')">
      <div class="inline-note">
        <div>
          <strong>将删除 Kubernetes 中的 Node 对象 {{ retireTarget }}</strong>
          <span>前提：已排水（无业务 Pod）、无 local-path 数据卷。主机上的 k3s 卸载属带外操作，请另行执行。</span>
        </div>
      </div>
      <label class="form-field" style="margin-top: 18px">
        <span>输入节点名称 <code>{{ retireTarget }}</code> 确认删除</span>
        <input v-model.trim="retireConfirm" class="field mono" :placeholder="retireTarget" aria-label="确认退役节点名称" autocomplete="off" :disabled="retireBusy" />
      </label>
      <p v-if="retireError" class="form-error" role="alert">{{ retireError }}</p>
      <template #footer>
        <button class="btn" :disabled="retireBusy" @click="retireTarget = ''">取消</button>
        <button class="btn danger" :disabled="retireBusy || retireConfirm !== retireTarget" @click="confirmRetire">{{ retireBusy ? '退役中…' : '确认删除节点' }}</button>
      </template>
    </DetailDrawer>

    <!-- 排水抽屉 -->
    <DetailDrawer :open="!!drainNode" :title="`排水 · ${drainNode}`" subtitle="封堵 → 驱逐业务 Pod → 验证清空（不卸载主机、不删 Node）" @close="!drainSubmitting && (drainNode = '')">
      <div class="field-row">
        <input v-model="drainReason" class="field" aria-label="排水原因" placeholder="排水原因（必填，记入审计）" />
        <button class="btn primary" :disabled="drainPlanning" @click="genDrainPlan">{{ drainPlanning ? '预检中…' : '生成排水预检' }}</button>
      </div>
      <template v-if="drainPlan">
        <div class="plan">
          <div v-if="!drainPlan.allowed">
            <div v-for="(b, i) in drainPlan.blockers" :key="i" class="sev-danger" style="margin-bottom: 6px">✕ {{ b }}</div>
            <div class="text-2" style="margin-top: 8px">预检未通过：此节点不可自动排水，请走数据迁移方案。</div>
          </div>
          <template v-else>
            <div>驱逐业务 Pod：<b>{{ drainPlan.evictablePods.length }}</b> 个（DaemonSet {{ drainPlan.daemonSetPods }} 个保留）</div>
            <div v-if="drainPlan.evictablePods.length" class="pods-list mono text-2">{{ drainPlan.evictablePods.join('、') }}</div>
            <div v-for="(w, i) in drainPlan.warnings" :key="i" class="sev-warning" style="font-size: 12px">⚠ {{ w }}</div>
          </template>
        </div>
        <button v-if="drainPlan.allowed" class="btn primary big" :disabled="!drainReason.trim() || drainSubmitting || drainPlanning || !!drainJobId" @click="doDrain">
          确认排水 {{ drainNode }}（驱逐 {{ drainPlan.evictablePods.length }} 个 Pod）
        </button>
      </template>
      <template v-if="drainJob">
        <h4>任务进度</h4>
        <div class="stage-list">
          <div v-for="s in drainJob.stages" :key="s.name" class="stage">
            <StatusDot :severity="s.state === 'succeeded' ? 'ok' : s.state.startsWith('failed') ? 'danger' : s.state === 'executing' ? 'warning' : 'unknown'" />
            <span>{{ s.name }}</span>
            <span class="text-2">{{ s.detail || s.state }}</span>
          </div>
        </div>
        <div v-if="drainJob.result" style="margin-top: 8px" :class="drainJob.state === 'succeeded' ? 'sev-ok' : 'sev-warning'">{{ drainJob.result }}</div>
      </template>
    </DetailDrawer>

    <!-- 入群向导 -->
    <DetailDrawer :open="joinOpen" title="新增工作节点" subtitle="添加工作节点，先检查连接与加入条件" wide @close="!joinSubmitting && (joinOpen = false)">
      <div class="form">
        <div class="row2">
          <label><span>节点名（--node-name）</span><input v-model="joinForm.hostname" class="field mono" placeholder="k8s-worker-03" @input="joinReport = null" /></label>
          <label><span>内网 IP</span><input v-model="joinForm.ip" class="field mono" placeholder="192.0.2.10" @input="joinReport = null" /></label>
        </div>
        <div class="row2">
          <label><span>SSH 端口</span><input v-model.number="joinForm.sshPort" type="number" class="field" /></label>
          <label><span>SSH 用户</span><input v-model="joinForm.sshUser" class="field mono" /></label>
        </div>
        <label><span>SSH 密码（仅驻内存，任务结束即弃）</span><input v-model="joinForm.sshPassword" type="password" class="field" /></label>
        <label><span>K3s node-token（执行阶段必填，节点必须能访问集群 API 地址）</span><input v-model="joinForm.nodeToken" type="password" class="field mono" placeholder="K10…" /></label>
        <div class="row2">
          <label><span>节点标签（每行 k=v）</span><textarea v-model="joinLabelsText" class="field mono" rows="2" placeholder="node-pool=worker"></textarea></label>
          <label><span>污点（每行 k=v:NoSchedule）</span><textarea v-model="joinTaintsText" class="field mono" rows="2" placeholder="workload=batch:NoSchedule"></textarea></label>
        </div>
        <label class="check-line"><input type="checkbox" v-model="joinForm.stageFirst" /> 加入后先封堵（cordon），人工验收后再解封（推荐）</label>
      </div>
      <div class="field-row">
        <button class="btn primary" :disabled="joinChecking || !joinForm.hostname || !joinForm.ip || !joinForm.sshPassword" @click="preflightJoin">
          {{ joinChecking ? 'SSH 预检中…' : '① 运行预检（只读）' }}
        </button>
      </div>
      <p v-if="joinError" class="form-error" role="alert">{{ joinError }}</p>
      <template v-if="joinReport">
        <div class="plan">
          <div v-for="c in joinReport.checks" :key="c.name" class="check-row">
            <span :class="c.status === 'pass' ? 'sev-ok' : c.status === 'fail' ? 'sev-danger' : 'sev-warning'">{{ c.status === 'pass' ? '✓' : c.status === 'fail' ? '✕' : '⚠' }}</span>
            <b>{{ c.name }}</b>
            <span class="text-2">{{ c.detail }}</span>
          </div>
        </div>
        <button class="btn primary big" :disabled="!joinReport.allowed || !joinForm.nodeToken || joinSubmitting" @click="executeJoin">
          {{ joinReport.allowed ? `② 确认安装 k3s-agent 并加入集群（${joinForm.hostname}）` : '预检未通过，不可执行' }}
        </button>
        <div v-if="joinReport.allowed && !joinForm.nodeToken" class="text-2 hint">执行需填写 node-token（任一控制面节点 /var/lib/rancher/k3s/server/node-token）</div>
      </template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.name-link.mono { font-size: 12px; font-weight: 500; }
.kv { display: flex; flex-wrap: wrap; gap: 20px; font-size: 13px; }
.kv > div { display: flex; flex-direction: column; gap: 3px; }
h4 { margin: 16px 0 8px; font-size: 14px; }
.res-flex { display: flex; gap: 32px; flex-wrap: wrap; }
.form { display: flex; flex-direction: column; gap: 12px; margin-bottom: 12px; }
.form label { display: flex; flex-direction: column; gap: 5px; font-size: 13px; }
.row2 { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.check-line { flex-direction: row !important; align-items: center; gap: 8px !important; }
.field-row { display: flex; gap: 8px; margin: 6px 0 12px; }
.field-row .field { flex: 1; }
.plan { border: 1px solid var(--border); border-radius: 6px; padding: 12px; margin-bottom: 12px; display: flex; flex-direction: column; gap: 8px; font-size: 13px; }
.pods-list { font-size: 11px; word-break: break-all; max-height: 120px; overflow: auto; }
.check-row { display: flex; gap: 8px; align-items: baseline; }
.check-row span:last-child { flex: 1; min-width: 0; }
.btn.big { padding: 8px 20px; font-size: 14px; }
.stage-list { display: flex; flex-direction: column; gap: 8px; }
.stage { display: flex; gap: 10px; font-size: 13px; align-items: center; }
.hint { font-size: 12px; margin-top: 6px; }
</style>
