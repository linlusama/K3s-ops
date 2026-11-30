<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import {
  applicationHistoryApi, type ApplicationHistory, type HistoricalBuild, type HistoryTarget,
} from '../../api/applicationHistory'
import { releaseApi, type ReleaseRecord } from '../../api/releases'
import { usePolling } from '../../composables/usePolling'
import { releaseActive, releaseLabel, type TrackedRelease } from '../../stores/releases'
import { pageWindow } from '../../utils/business'
import { fmtDateTime } from '../../utils/format'
import { safeWebUrl } from '../../utils/resourceEntries'
import { jobStateLabels, jobStateSeverity, jobTypeLabels } from '../../utils/taskDetails'
import DetailDrawer from './DetailDrawer.vue'
import JenkinsConsole from './JenkinsConsole.vue'
import ListPager from './ListPager.vue'
import OpsIcon from './OpsIcon.vue'
import ReleaseRunDetails from './ReleaseRunDetails.vue'
import StatusDot from './StatusDot.vue'

const props = defineProps<{ target: HistoryTarget }>()
const history = ref<ApplicationHistory>()
const loading = ref(false)
const error = ref('')
const releasePage = ref(1)
const jobPage = ref(1)
type Run = { source: 'platform'; record: ReleaseRecord } | { source: 'jenkins'; build: HistoricalBuild }
const selected = ref<Run>()
const detail = ref<TrackedRelease>()
const detailError = ref('')
const pageSize = 15
let request: AbortController | undefined
let detailRequest: AbortController | undefined

const pipelineHints = {
  '': '',
  unlinked: '当前应用未关联 Jenkins 流水线。',
  restricted: '当前角色无法读取这条关联流水线的原始构建。',
  shared: '同一命名空间内多个应用共用这条流水线，列表仅收录有明确应用归属的记录。',
  unavailable: 'Jenkins 历史暂时无法读取，可刷新重试。',
  ready: '',
}
const pipeline = computed(() => history.value?.pipeline)
const pipelineURL = computed(() => safeWebUrl(pipeline.value?.url || ''))
const runs = computed<Run[]>(() => {
  if (!history.value) return []
  const rows: Run[] = [
    ...history.value.releases.map(record => ({ source: 'platform' as const, record })),
    ...history.value.builds.map(build => ({ source: 'jenkins' as const, build })),
  ]
  return rows.sort((left, right) => runTime(right) - runTime(left))
})
const releaseWindow = computed(() => pageWindow(runs.value, releasePage.value, pageSize))
const jobs = computed(() => history.value?.jobs ?? [])
const jobWindow = computed(() => pageWindow(jobs.value, jobPage.value, pageSize))
const active = computed(() => history.value && (
  history.value.releases.some(record => releaseActive(record)) ||
  history.value.builds.some(build => build.building) ||
  jobs.value.some(job => ['created', 'preflight', 'pending_approval', 'ready', 'executing', 'verifying', 'cancelling'].includes(job.state))
))

function runTime(run: Run): number {
  return run.source === 'platform' ? Date.parse(run.record.createdAt) || 0 : run.build.timestamp
}
function runDate(run: Run): string {
  const date = new Date(runTime(run))
  return runTime(run) > 0 && Number.isFinite(+date) ? date.toISOString() : ''
}
function branch(build: HistoricalBuild): string {
  return build.parameters.GIT_BRANCH?.trim() || build.parameters.BRANCH?.trim() || ''
}
function buildResult(build: HistoricalBuild): { label: string; severity: string } {
  if (build.building) return { label: 'Jenkins 执行中', severity: 'warning' }
  switch (build.result) {
    case 'SUCCESS': return { label: 'Jenkins 执行成功', severity: 'ok' }
    case 'FAILURE': return { label: 'Jenkins 执行失败', severity: 'danger' }
    case 'UNSTABLE': return { label: 'Jenkins 执行不稳定', severity: 'warning' }
    case 'ABORTED': return { label: '已取消', severity: 'unknown' }
    case 'NOT_BUILT': return { label: '未执行', severity: 'unknown' }
    default: return { label: '状态待确认', severity: 'warning' }
  }
}
function releaseSeverity(phase: string): string {
  if (phase === 'success' || phase === 'built') return 'ok'
  if (phase === 'failure') return 'danger'
  return phase === 'aborted' ? 'unknown' : 'warning'
}

async function load() {
  if (loading.value) return
  const controller = new AbortController()
  request = controller
  loading.value = true
  error.value = ''
  try {
    const data = await applicationHistoryApi.list(props.target, controller.signal)
    if (!controller.signal.aborted) {
      history.value = data
      const open = selected.value
      if (open?.source === 'platform' && detail.value) {
        const current = data.releases.find(record => record.id === open.record.id)
        if (current) {
          detail.value = {
            ...detail.value, ...current,
            branch: current.branch || detail.value.branch,
            parameters: current.parameters || detail.value.parameters,
            jenkinsUrl: current.jenkinsUrl || detail.value.jenkinsUrl,
          }
        }
      }
      if (open?.source === 'jenkins') {
        const current = data.builds.find(build => build.number === open.build.number)
        if (current) selected.value = { source: 'jenkins', build: current }
      }
    }
  } catch (err) {
    if (!controller.signal.aborted) error.value = (err as Error).message
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

function closeRun() {
  detailRequest?.abort()
  selected.value = undefined
  detail.value = undefined
  detailError.value = ''
}
async function openRun(run: Run) {
  closeRun()
  selected.value = run
  if (run.source !== 'platform') return
  detail.value = { ...run.record, error: '' }
  const controller = new AbortController()
  detailRequest = controller
  try {
    const record = await releaseApi.detail(run.record.id, controller.signal)
    if (!controller.signal.aborted) detail.value = { ...record, error: '' }
  } catch (err) {
    if (!controller.signal.aborted) detailError.value = (err as Error).message
  }
}

void load()
usePolling(() => { if (active.value) return load() }, { immediate: false })
onUnmounted(() => {
  request?.abort()
  detailRequest?.abort()
})
</script>

<template>
  <section class="application-history" aria-label="应用变更记录">
    <header class="history-heading">
      <div>
        <h4>变更记录</h4>
        <p>{{ target.namespace }} · {{ target.name }}</p>
      </div>
      <div class="history-actions">
        <a v-if="pipelineURL" class="btn" :href="pipelineURL" target="_blank" rel="noopener noreferrer">
          流水线 <OpsIcon name="external" :size="13" />
        </a>
        <button class="btn" :disabled="loading" @click="load">
          <OpsIcon name="refresh" :size="14" :class="{ 'is-spinning': loading }" />
          {{ loading ? '读取中…' : '刷新记录' }}
        </button>
      </div>
    </header>
    <p v-if="error" class="inline-note error-note" role="alert">{{ error }}</p>
    <p v-else-if="loading && !history" class="inline-note" role="status">正在读取此应用的变更记录…</p>
    <template v-if="history">
      <section v-if="history.showReleases" class="history-section" aria-label="发布与回滚">
        <h5>发布与回滚 <small>{{ runs.length }} 条</small></h5>
        <p v-if="pipeline && pipelineHints[pipeline.state]" class="history-note" role="status">{{ pipelineHints[pipeline.state] }}</p>
        <p v-if="!runs.length" class="history-empty">此应用在当前命名空间暂无可查看的发布记录。</p>
        <template v-else>
          <div class="history-table">
            <table class="data">
              <thead>
                <tr><th>分支 / 构建</th><th>来源</th><th>发起人</th><th>结果</th><th>发起时间</th><th>操作</th></tr>
              </thead>
              <tbody>
                <tr v-for="run in releaseWindow.items" :key="run.source === 'platform' ? run.record.id : 'jenkins-' + run.build.number">
                  <template v-if="run.source === 'platform'">
                    <td>
                      <strong>{{ run.record.workloadImage ? 'Kubernetes 镜像发布' : run.record.mode === 'rollback' ? '镜像回滚' : run.record.branch || '分支未记录' }}</strong>
                      <small v-if="!run.record.workloadImage" class="mono">{{ run.record.executionJob || run.record.job }} · {{ run.record.number ? '#' + run.record.number : '构建号待分配' }}</small>
                    </td>
                    <td><span class="history-source">平台</span></td>
                    <td>{{ run.record.actor || '未记录' }}</td>
                    <td><StatusDot :severity="releaseSeverity(run.record.status.phase)" :label="releaseLabel(run.record.status.phase, !!run.record.mode)" /></td>
                  </template>
                  <template v-else>
                    <td>
                      <strong>{{ branch(run.build) || '分支未记录' }}</strong>
                      <small class="mono">#{{ run.build.number }}<template v-if="run.build.parameters.ACTION?.includes('IMAGE_ONLY')"> · 仅构建镜像</template></small>
                    </td>
                    <td><span class="history-source">Jenkins</span></td>
                    <td>{{ run.build.actor || '未记录' }}</td>
                    <td><StatusDot v-bind="buildResult(run.build)" /></td>
                  </template>
                  <td class="history-time" :title="runDate(run) ? new Date(runDate(run)).toLocaleString('zh-CN') : ''">{{ fmtDateTime(runDate(run)) }}</td>
                  <td><button class="btn" @click="openRun(run)">{{ run.source === 'jenkins' ? '构建日志' : '发布详情' }}</button></td>
                </tr>
              </tbody>
            </table>
          </div>
          <ListPager v-model:page="releasePage" :size="pageSize" :total="runs.length" />
        </template>
      </section>
      <section v-if="history.showJobs" class="history-section" aria-label="配置与运维">
        <h5>配置与运维 <small>{{ jobs.length }} 条</small></h5>
        <p v-if="!jobs.length" class="history-empty">此应用在当前命名空间暂无配置或运维任务。</p>
        <template v-else>
          <div class="history-table">
            <table class="data">
              <thead>
                <tr><th>操作类型</th><th>发起人</th><th>结果</th><th>发起时间</th><th>操作</th></tr>
              </thead>
              <tbody>
                <tr v-for="job in jobWindow.items" :key="job.id">
                  <td>{{ jobTypeLabels[job.type] || job.type }}</td>
                  <td>{{ job.actor || '未记录' }}</td>
                  <td><StatusDot :severity="jobStateSeverity(job.state)" :label="jobStateLabels[job.state] || job.state" /></td>
                  <td class="history-time">{{ fmtDateTime(job.createdAt) }}</td>
                  <td><router-link class="btn" :to="{ path: '/operations', query: { job: job.id } }">任务详情</router-link></td>
                </tr>
              </tbody>
            </table>
          </div>
          <ListPager v-model:page="jobPage" :size="pageSize" :total="jobs.length" />
        </template>
      </section>
      <p v-if="history.limited" class="history-note">每个来源读取最近 100 条。可在关联流水线查看更早构建。</p>
    </template>
  </section>

  <DetailDrawer :open="!!selected" :title="selected?.source === 'jenkins' ? 'Jenkins 构建详情' : '发布详情'"
    :subtitle="target.name + ' · ' + target.namespace" wide @close="closeRun">
    <p v-if="detailError" class="inline-note error-note" role="alert">{{ detailError }}</p>
    <ReleaseRunDetails v-if="detail" :record="detail" />
    <template v-if="selected?.source === 'jenkins'">
      <StatusDot v-bind="buildResult(selected.build)" />
      <dl class="build-meta">
        <dt>流水线</dt><dd>{{ pipeline?.job }} · #{{ selected.build.number }}</dd>
        <dt>分支</dt><dd>{{ branch(selected.build) || '未记录' }}</dd>
        <dt>发起人</dt><dd>{{ selected.build.actor || '未记录' }}</dd>
        <dt>发起时间</dt><dd>{{ fmtDateTime(runDate(selected)) }}</dd>
      </dl>
      <JenkinsConsole :source="applicationHistoryApi.buildConsole(target, selected.build.number)"
        :active="selected.build.building" :href="selected.build.url" />
    </template>
  </DetailDrawer>
</template>

<style scoped>
.history-heading,.history-actions{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.history-heading{justify-content:space-between;margin:2px 0 20px}
.history-heading h4{font-size:15px;margin:0 0 5px}
.history-heading p,.history-note{font-size:12px;color:var(--text-2);margin:0}
.history-section{margin-bottom:24px}
.history-section h5{font-size:13px;margin:0 0 10px}
.history-section h5 small{font-size:11px;font-weight:400;color:var(--text-2);margin-left:6px}
.history-note{margin:0 0 10px;line-height:1.6}
.history-table,.history-empty{border:1px solid var(--border);border-radius:9px;background:var(--panel)}
.history-table{overflow:auto}
.history-table table{min-width:600px}
.history-table th,.history-table td{font-size:12px;padding:11px 12px}
.history-table td:first-child{max-width:245px;overflow-wrap:anywhere}
.history-table strong{display:block;font-weight:600}
.history-table small{display:block;font-size:11px;color:var(--text-2);line-height:1.5;margin-top:4px}
.history-table .btn{font-size:11px;min-height:30px;white-space:nowrap}
.history-time,.history-source{white-space:nowrap;color:var(--text-2);font-variant-numeric:tabular-nums}
.history-source{display:inline-flex;border:1px solid var(--border);border-radius:5px;padding:2px 6px;font-size:11px}
.history-empty{color:var(--text-2);padding:18px 15px;margin:0;font-size:12px}
.build-meta{display:grid;grid-template-columns:80px minmax(0,1fr);gap:10px 12px;margin:15px 0;font-size:13px}
.build-meta dt{color:var(--text-2)}
.build-meta dd{margin:0;overflow-wrap:anywhere}
</style>
