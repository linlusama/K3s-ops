<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { workloadSchedulingApi, type SchedulingInput, type SchedulingPlan, type WorkloadScheduling } from '../../api/workloadScheduling'
import type { EnvironmentChangeProgress, EnvironmentTarget } from '../../api/workloadEnvironment'
import type { PodSummary } from '../../api/types'
import { releaseRequestID } from '../../api/releases'
import { useAuthStore } from '../../stores/auth'
import JobProgress from './JobProgress.vue'
import OpsIcon from './OpsIcon.vue'
import OpsSelect, { type SelectOption } from './OpsSelect.vue'

// The parent keys this panel by the selected application and namespace.
const props = defineProps<{ target: EnvironmentTarget; pods?: PodSummary[] }>()
const emit = defineEmits<{ updated: [] }>()
const auth = useAuthStore()
const state = ref<WorkloadScheduling>()
type SchedulingMode = 'auto' | 'preferred' | 'fixed'
const mode = ref<SchedulingMode>('auto')
const targetNode = ref('')
const error = ref('')
const loading = ref(false)
const busy = ref(false)
const checked = ref<SchedulingInput>()
const plan = ref<SchedulingPlan>()
const progress = ref<EnvironmentChangeProgress>()
const jobId = ref('')
let disposed = false
let pollVersion = 0
let timer: ReturnType<typeof setTimeout> | undefined

const terminalStates = new Set(['succeeded', 'failed_preflight', 'failed_execute', 'failed_verify', 'partial', 'cancelled', 'interrupted'])
const running = computed(() => !!jobId.value && (!progress.value || !terminalStates.has(progress.value.state)))
function configuredMode(config: WorkloadScheduling): SchedulingMode {
  return config.targetNode ? (config.fallback ? 'preferred' : 'fixed') : 'auto'
}
const modes = computed<SelectOption[]>(() => [
  { value: 'auto', label: '自动调度', description: state.value?.autoReason || '由 Kubernetes 选择符合条件的节点' },
  { value: 'preferred', label: '优先节点（可回退）', description: state.value?.fallbackReason || '首选节点不可用时，调度到其他符合条件的工作节点' },
  { value: 'fixed', label: '固定节点', description: '适用于有明确节点要求的应用' },
])
const modeReason = computed(() => mode.value === 'preferred' ? state.value?.fallbackReason : mode.value === 'auto' ? state.value?.autoReason : '')
const currentRule = computed(() => {
  const current = state.value
  if (!current?.targetNode) return '自动调度'
  return current.fallback ? `优先 ${current.targetNode}（可回退）` : `固定 ${current.targetNode}`
})
const choices = computed<SelectOption[]>(() => {
  const current = state.value
  if (!current) return []
  const options = current.nodes.map(node => {
    const preferred = mode.value === 'preferred'
    const block = preferred ? node.preferenceReason : node.reason
    const description = preferred
      ? (node.preferenceReason || (node.standby ? '待机中 · 当前将使用其他工作节点' : node.reason || '可优先调度'))
      : (node.reason || (node.needsAccess ? '待机节点 · 为此应用添加容忍' : node.standby ? '待机节点 · 应用已有容忍' : '可选工作节点'))
    return { value: node.name, label: node.name, disabled: !!block, description }
  })
  if (current.targetNode && !options.some(option => option.value === current.targetNode)) {
    options.push({ value: current.targetNode, label: current.targetNode, description: '当前配置 · 节点不可选', disabled: true })
  }
  return options
})
const targetOption = computed(() => choices.value.find(option => option.value === targetNode.value))
const selectedNode = computed(() => mode.value === 'auto' ? '' : targetNode.value)
const canPreview = computed(() => {
  const current = state.value
  return current?.editable && !modeReason.value &&
    (mode.value !== configuredMode(current) || selectedNode.value !== current.targetNode) &&
    (mode.value === 'auto' || (!!targetOption.value && !targetOption.value.disabled)) &&
    !loading.value && !busy.value && !running.value
})
const currentPlacements = computed(() => {
  const counts = new Map<string, number>()
  for (const pod of props.pods ?? []) {
    if (pod.deleting || pod.phase === 'Succeeded' || pod.phase === 'Failed') continue
    const key = pod.node || '等待调度'
    counts.set(key, (counts.get(key) ?? 0) + 1)
  }
  return [...counts].sort(([a], [b]) => a.localeCompare(b))
})

function clearPlan() {
  plan.value = undefined
  checked.value = undefined
}

function choose(node: string) {
  targetNode.value = node
  clearPlan()
  error.value = ''
}

function chooseMode(value: string) {
  if (value !== 'auto' && value !== 'preferred' && value !== 'fixed') return
  mode.value = value
  clearPlan()
  error.value = ''
}

async function load() {
  loading.value = true
  error.value = ''
  clearPlan()
  try {
    const config = await workloadSchedulingApi.read(props.target)
    if (disposed) return
    state.value = config
    mode.value = configuredMode(config)
    targetNode.value = config.targetNode
    if (config.activeChange) {
      progress.value = config.activeChange
      jobId.value = config.activeChange.id
      startPolling()
    }
  } catch (e) {
    if (!disposed) {
      state.value = undefined
      error.value = (e as Error).message
    }
  } finally {
    if (!disposed) loading.value = false
  }
}

async function preview() {
  if (!canPreview.value || !state.value) return
  const input = {
    targetNode: selectedNode.value, fallback: mode.value === 'preferred', revision: state.value.revision,
    requestId: releaseRequestID(), reason: '调整应用工作节点',
  }
  busy.value = true
  error.value = ''
  clearPlan()
  try {
    const result = await workloadSchedulingApi.plan(props.target, input)
    if (disposed) return
    checked.value = input
    plan.value = result
  } catch (e) {
    if (!disposed) error.value = (e as Error).message
  } finally {
    if (!disposed) busy.value = false
  }
}

function startPolling() {
  clearTimeout(timer)
  void poll(++pollVersion)
}

async function poll(version: number) {
  const id = jobId.value
  try {
    const change = await workloadSchedulingApi.progress(props.target, id)
    if (disposed || version !== pollVersion) return
    progress.value = change
    error.value = ''
    if (terminalStates.has(change.state)) {
      emit('updated')
      await load()
      return
    }
    timer = setTimeout(() => void poll(version), 2500)
  } catch (e) {
    if (disposed || version !== pollVersion) return
    error.value = (e as Error).message
    timer = setTimeout(() => void poll(version), 5000)
  }
}

async function submit() {
  if (!plan.value || !checked.value || !canPreview.value) return
  const input = { ...checked.value, fingerprint: plan.value.fingerprint }
  busy.value = true
  error.value = ''
  try {
    const accepted = await workloadSchedulingApi.submit(props.target, input)
    if (disposed) return
    jobId.value = accepted.jobId
    progress.value = undefined
    clearPlan()
    startPolling()
  } catch (e) {
    if (!disposed) error.value = (e as Error).message
  } finally {
    if (!disposed) busy.value = false
  }
}

async function stopWaiting() {
  if (!progress.value?.canStopWaiting || busy.value || !state.value?.editable) return
  clearTimeout(timer)
  ++pollVersion
  busy.value = true
  error.value = ''
  try {
    const stopped = await workloadSchedulingApi.stopWaiting(props.target, jobId.value)
    if (disposed) return
    progress.value = stopped
    emit('updated')
    await load()
  } catch (e) {
    if (!disposed) {
      error.value = (e as Error).message
      timer = setTimeout(() => void poll(pollVersion), 2500)
    }
  } finally {
    if (!disposed) busy.value = false
  }
}

onMounted(load)
onUnmounted(() => {
  disposed = true
  ++pollVersion
  clearTimeout(timer)
})
</script>

<template>
  <section class="scheduling-panel" aria-label="应用调度">
    <header class="section-heading">
      <div>
        <h3>调度配置</h3>
        <p class="text-2">为当前命名空间的应用选择工作节点。</p>
      </div>
      <button class="btn" :disabled="loading || busy || running" @click="load">
        <OpsIcon name="refresh" :size="14" />刷新配置
      </button>
    </header>

    <p v-if="loading" class="text-2" role="status">正在读取调度配置…</p>
    <p v-if="error" class="inline-note error-note" role="alert">{{ error }}</p>
    <template v-if="state">
      <div class="panel scheduling-summary">
        <div><span>命名空间</span><strong>{{ target.namespace }}</strong></div>
        <div><span>当前规则</span><strong>{{ currentRule }}</strong></div>
        <div><span>实例分布 · {{ state.replicas }} 个期望副本</span>
          <ul v-if="currentPlacements.length">
            <li v-for="[name, count] in currentPlacements" :key="name">{{ name }} <small>× {{ count }}</small></li>
          </ul>
          <strong v-else>{{ pods ? '暂无运行实例' : '正在读取实例' }}</strong>
        </div>
      </div>
      <p v-if="state.reason" class="inline-note">{{ state.reason }}</p>
      <div v-if="state.editable" class="panel scheduling-form">
        <div class="scheduling-field">
          <label>调度规则</label>
          <OpsSelect :model-value="mode" :options="modes" label="调度规则"
            :disabled="busy || running || loading" @update:model-value="chooseMode" />
          <small v-if="modeReason">{{ modeReason }}</small>
        </div>
        <div v-if="mode !== 'auto'" class="scheduling-field">
          <label>{{ mode === 'preferred' ? '首选节点' : '固定节点' }}</label>
          <OpsSelect :model-value="targetNode" :options="choices" :label="mode === 'preferred' ? '首选节点' : '固定节点'" searchable
            :disabled="busy || running || loading" @update:model-value="choose" />
          <small v-if="targetOption?.disabled || (targetNode && targetOption?.description?.startsWith('待机'))">
            {{ targetOption.description }}
          </small>
        </div>
        <button v-if="!plan" class="btn primary" :disabled="!canPreview" @click="preview">预览调度变更</button>
      </div>
      <section v-if="plan" class="panel scheduling-review" aria-label="调度变更预览">
        <h4>核对调度变更</h4>
        <div v-for="change in plan.differences" :key="change.name" class="placement-diff">
          <span>{{ change.before }}</span><span aria-hidden="true">→</span><strong>{{ change.after }}</strong>
        </div>
        <ul><li v-for="warning in plan.warnings" :key="warning">{{ warning }}</li></ul>
        <div class="scheduling-actions">
          <button class="btn" :disabled="busy" @click="clearPlan">返回修改</button>
          <button class="btn primary" :disabled="busy || !canPreview" @click="submit">
            {{ state.replicas ? '确认并滚动更新' : '保存调度规则' }}
          </button>
        </div>
      </section>
    </template>
    <section v-if="jobId" class="panel scheduling-progress" aria-label="调度进度">
      <div class="section-heading">
        <div>
          <h4>{{ running ? '调度进行中' : '调度结果' }}</h4>
          <p role="status">{{ progress?.result || (running ? '正在读取任务进度…' : '') }}</p>
        </div>
        <RouterLink v-if="auth.can('page.operations')" class="btn"
          :to="{ path: '/operations', query: { job: jobId } }">查看任务</RouterLink>
      </div>
      <JobProgress v-if="progress?.stages.length" :stages="progress.stages" />
      <button v-if="progress?.canStopWaiting && state?.editable" class="btn stop-waiting" :disabled="busy" @click="stopWaiting">
        停止等待
      </button>
    </section>
  </section>
</template>

<style scoped>
.scheduling-panel { display: grid; gap: 14px; }
.section-heading { margin: 0; }
h3, h4, p { margin: 0; }
.section-heading p { margin-top: 4px; font-size: 12px; }
.scheduling-summary { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) minmax(0, 2fr); }
.scheduling-summary > div { padding: 14px 16px; min-width: 0; overflow-wrap: anywhere; }
.scheduling-summary > div + div { border-left: 1px solid var(--border); }
.scheduling-summary span { display: block; margin-bottom: 5px; color: var(--text-2); font-size: 11px; }
.scheduling-summary ul { display: flex; flex-wrap: wrap; gap: 5px 12px; list-style: none; padding: 0; margin: 0; font-size: 13px; }
.scheduling-summary small { color: var(--text-2); }
.scheduling-form { display: flex; flex-wrap: wrap; gap: 14px; align-items: end; padding: 15px 16px; }
.scheduling-field { display: grid; flex: 1; min-width: min(220px, 100%); gap: 6px; }
.scheduling-field label { font-size: 12px; font-weight: 550; }
.scheduling-field small { color: var(--text-2); }
.scheduling-field :deep(.ops-select) { width: 100%; }
.scheduling-review, .scheduling-progress { padding: 16px; }
.placement-diff { display: flex; gap: 10px; align-items: center; margin-top: 10px; flex-wrap: wrap; overflow-wrap: anywhere; }
.placement-diff span { color: var(--text-2); }
.scheduling-review ul { margin: 10px 0; padding-left: 18px; color: var(--text-2); font-size: 12px; }
.scheduling-actions { display: flex; flex-wrap: wrap; justify-content: end; gap: 8px; }
.stop-waiting { margin-top: 14px; }
@media (max-width: 540px) {
  .scheduling-summary { grid-template-columns: 1fr 1fr; }
  .scheduling-summary > div:last-child { grid-column: 1 / -1; border-left: 0; border-top: 1px solid var(--border); }
}
</style>
