<script setup lang="ts">
import { useAuthStore } from '../stores/auth'
const auth=useAuthStore()
import { ref, computed, watch } from 'vue'
import { useRouter } from 'vue-router'
import { opsApi, jobApi } from '../api/endpoints'
import type { ScalePlan, Job, WorkloadRow } from '../api/types'
import { fmtCores, fmtBytes } from '../utils/format'
import { toast } from '../utils/toast'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import StatusDot from '../components/common/StatusDot.vue'
import { useLatestResult } from '../composables/useLatestResult'

/**
 * 扩缩容变更抽屉（设计文档 §4 变更抽屉统一模板）：
 * 当前值 → 目标值 → 影响与容量 → 预检结果 → 风险提示 → 执行 → 结果与任务入口。
 * 按钮文案具体化（"确认扩容至 N 副本"），预检不过不给执行按钮。
 */
const props = defineProps<{ open: boolean; ns: string; row: WorkloadRow | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'done'): void }>()

const router = useRouter()
const target = ref(1)
const reason = ref('')
const {data:plan,loading:planning,run:reviewPlan}=useLatestResult<ScalePlan>(()=>JSON.stringify([props.open,props.ns,props.row?.kind,props.row?.name,target.value]))
const submitting = ref(false)
const jobId = ref('')
const job = ref<Job | null>(null)

const isDeploy = computed(() => props.row?.kind === 'deployment')
const canExecute = computed(() => auth.can('scale.execute') && props.open && isDeploy.value && plan.value?.allowed === true && plan.value.target===target.value && !!reason.value.trim() && !submitting.value && !jobId.value)

watch(
  () => [props.open, props.row],
  () => {
    if (props.open && props.row) {
      target.value = props.row.desired || 1
      reason.value = ''
      plan.value = null
      jobId.value = ''
      job.value = null
    }
  },
  { immediate: true },
)

watch(jobId, (id,_,onCleanup) => {
  if (!id) return
  let active=true
  const t = setInterval(async () => {
    try {
      const j = await jobApi.detail(id)
      if(!active)return
      job.value = j
      if (j.state.startsWith('succeeded') || j.state === 'partial' || j.state.startsWith('failed') || j.state === 'cancelled') {
        clearInterval(t)
        emit('done')
      }
    } catch {
      clearInterval(t)
    }
  }, 2000)
  onCleanup(()=>{active=false;clearInterval(t)})
}, { immediate: false })

async function genPlan() {
  if (!props.row || planning.value || submitting.value || jobId.value) return
  if(!Number.isInteger(target.value)||target.value<0||target.value>20){toast('目标副本必须是 0–20 的整数。','error');return}
  try {
    const row=props.row,ns=props.ns,replicas=target.value
    await reviewPlan(()=>opsApi.scalePlan(ns,row.kind,row.name,replicas))
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

async function execute() {
  if (!props.row || !canExecute.value) return
  submitting.value = true
  try {
    const d = await opsApi.scale(props.ns, props.row.kind, props.row.name, target.value, reason.value.trim())
    jobId.value = d.jobId
    toast(`已提交任务 ${d.jobId}，可在操作中心跟踪`, 'ok')
  } catch (e) {
    toast((e as Error).message, 'error')
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <DetailDrawer :open="open" :title="row ? `调整副本 · ${row.name}` : ''" :subtitle="`${ns} · ${row?.kind}`" @close="!submitting && emit('close')">
    <template v-if="row">
      <!-- 当前 → 目标 -->
      <div class="cur-target">
        <div class="cell">
          <div class="k text-2">当前副本</div>
          <div class="v">{{ row.ready }}/{{ row.desired }} 就绪</div>
        </div>
        <div class="arrow">→</div>
        <div class="cell">
          <div class="k text-2">目标副本</div>
          <div class="v target-input">
            <input v-model.number="target" aria-label="目标副本" :disabled="submitting || !!jobId" type="number" min="0" max="20" class="field" style="width: 90px" />
          </div>
        </div>
      </div>

      <div class="slider-zone">
        <input type="range" aria-label="快速调整目标副本" :disabled="submitting || !!jobId" :min="Math.max(0, row.desired - 3)" :max="Math.min(20,row.desired + 3)" v-model.number="target" />
        <span class="text-2 hint">滑杆仅快速预览，以输入框为准</span>
      </div>

      <div class="field-row">
        <input v-model="reason" class="field" aria-label="扩缩容操作原因" placeholder="操作原因（必填，将记入审计）" />
        <button class="btn primary" :disabled="planning || submitting || !!jobId || !isDeploy" @click="genPlan">
          {{ planning ? '预检中…' : '生成预检' }}
        </button>
      </div>
      <div v-if="!isDeploy" class="blocker">StatefulSet 不支持通用副本调整，请在工作负载详情中使用专属维护入口。</div>

      <!-- 预检结果 -->
      <template v-if="plan">
        <div class="section">
          <h4>预检结果 <StatusDot :severity="plan.allowed ? 'ok' : 'danger'" :label="plan.allowed ? '通过' : '未通过'" /></h4>
          <div v-if="plan.blockers?.length" class="blocker-list">
            <div v-for="(b, i) in plan.blockers" :key="i" class="blocker">✕ {{ b }}</div>
          </div>
          <div v-if="plan.warnings?.length" class="warning-list">
            <div v-for="(w, i) in plan.warnings" :key="i" class="warning">⚠ {{ w }}</div>
          </div>
          <div class="facts">
            <div>台账：<b :class="plan.catalog.multiInstance === 'tested' ? 'sev-ok' : 'sev-warning'">{{ plan.catalog.multiInstance === 'tested' ? '已通过多实例验收' : plan.catalog.multiInstance }}</b>（min {{ plan.catalog.minReplicas || '—' }} / max {{ plan.catalog.maxReplicas || '自动' }}）</div>
            <div v-if="plan.perPodCpuMilli">每副本申请：{{ fmtCores(plan.perPodCpuMilli) }} CPU / {{ fmtBytes(plan.perPodMemBytes) }} 内存</div>
            <div v-if="plan.clusterFreeCpuMilli && target > plan.current">集群余量：{{ fmtCores(plan.clusterFreeCpuMilli) }} CPU / {{ fmtBytes(plan.clusterFreeMemBytes) }}（估算，最终以调度器判定为准）</div>
          </div>
        </div>

        <!-- 执行 -->
        <div class="section">
          <h4>执行</h4>
          <button v-if="auth.can('scale.execute')" class="btn primary big" :disabled="!canExecute" @click="execute">
            确认{{ target > plan.current ? '扩容' : '缩容' }}至 {{ target }} 副本
          </button>
          <div v-if="!reason.trim() && plan.allowed" class="text-2 hint">请先填写操作原因</div>
        </div>
      </template>

      <!-- 任务结果 -->
      <template v-if="job">
        <div class="section">
          <h4>任务 <span class="mono text-2">{{ job.id }}</span></h4>
          <div class="stage-list">
            <div v-for="s in job.stages" :key="s.name" class="stage">
              <StatusDot :severity="s.state === 'succeeded' ? 'ok' : s.state.startsWith('failed') ? 'danger' : s.state === 'executing' ? 'warning' : 'unknown'" />
              <span class="name">{{ s.name }}</span>
              <span class="detail text-2">{{ s.detail || s.state }}</span>
            </div>
          </div>
          <div v-if="job.result" :class="job.state === 'succeeded' ? 'sev-ok' : 'sev-warning'" style="margin-top: 8px">{{ job.result }}</div>
          <button v-if="auth.can('page.operations')" class="btn" style="margin-top: 10px" @click="router.push(`/operations?job=${job.id}`)">在操作中心查看 →</button>
        </div>
      </template>
    </template>
  </DetailDrawer>
</template>

<style scoped>
.cur-target { display: flex; align-items: center; gap: 20px; margin-bottom: 12px; }
.cell .k { font-size: 12px; }
.cell .v { font-size: 22px; font-weight: 600; margin-top: 2px; }
.arrow { color: var(--text-2); font-size: 20px; }
.slider-zone { display: flex; align-items: center; gap: 12px; margin-bottom: 14px; }
.slider-zone input[type='range'] { flex: 1; accent-color: var(--primary); }
.hint { font-size: 12px; }
.field-row { display: flex; gap: 8px; margin-bottom: 14px; }
.field-row .field { flex: 1; }
.section { border-top: 1px solid var(--border); padding-top: 12px; margin-top: 12px; }
h4 { margin: 0 0 8px; font-size: 14px; display: flex; align-items: center; gap: 8px; }
.blocker { color: var(--danger); background: var(--danger-weak); border-radius: 6px; padding: 8px 12px; font-size: 13px; margin-bottom: 6px; }
.warning { color: var(--warn); background: var(--warn-weak); border-radius: 6px; padding: 8px 12px; font-size: 13px; margin-bottom: 6px; }
.facts { display: flex; flex-direction: column; gap: 6px; font-size: 13px; margin-top: 8px; }
.btn.big { padding: 8px 20px; font-size: 14px; }
.stage-list { display: flex; flex-direction: column; gap: 8px; }
.stage { display: flex; align-items: center; gap: 10px; font-size: 13px; }
.stage .name { width: 80px; }
.stage .detail { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
