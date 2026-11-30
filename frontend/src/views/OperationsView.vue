<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import ReleaseControls from '../components/common/ReleaseControls.vue'
import ApplicationDeploymentControls from '../components/common/ApplicationDeploymentControls.vue'
import BusinessNavigator from '../components/common/BusinessNavigator.vue'
import ListPager from '../components/common/ListPager.vue'
import { useBusinessStore } from '../stores/business'
import { businessMeta, summarizeBusinesses, pageWindow } from '../utils/business'
import {safeWebUrl} from '../utils/resourceEntries'
import { businessFromJob } from '../utils/business'

import { computed, ref, watch, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { releaseApi } from '../api/releases'
import {fetchTaskDetails,jobStateSeverity,jobStateLabels,jobTypeLabels,type TaskKind} from '../utils/taskDetails'
import { jobApi, envApi } from '../api/endpoints'
import { useAuthStore } from '../stores/auth'
import { usePolling } from '../composables/usePolling'
import type { Job, EnvRow } from '../api/types'
import { fmtAge, fmtDateTime } from '../utils/format'
import { toast } from '../utils/toast'
import StatusDot from '../components/common/StatusDot.vue'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import EmptyState from '../components/common/EmptyState.vue'
import OpsIcon from '../components/common/OpsIcon.vue'
import JobProgress from '../components/common/JobProgress.vue'
import type {DeploymentEndpoint} from '../api/appdeploy'
import { useScopeStore } from '../stores/scope'
import { useReleaseStore, releaseActive, releaseLabel, releaseStages, type TrackedRelease } from '../stores/releases'
import {lazyComponent} from '../utils/asyncComponent'

const OperationAuditPanel = lazyComponent(() => import('../components/common/OperationAuditPanel.vue'), { label: '操作审计' })
const ReleaseRunDetails = lazyComponent(() => import('../components/common/ReleaseRunDetails.vue'), { label: '发布执行详情' })
const ReleaseRecordsPanel = lazyComponent(() => import('../components/common/ReleaseRecordsPanel.vue'), { label: '发布单' })
const JenkinsConsole = lazyComponent(() => import('../components/common/JenkinsConsole.vue'), { label: 'Jenkins 构建日志' })
const ApplicationEndpoints = lazyComponent(() => import('../components/common/ApplicationEndpoints.vue'), { label: '访问入口' })
const ApplicationBuildInfo = lazyComponent(() => import('../components/common/ApplicationBuildInfo.vue'), { label: '构建信息' })
const ApplicationNacosInfo = lazyComponent(() => import('../components/common/ApplicationNacosInfo.vue'), { label: 'Nacos 配置' })

const route = useRoute(), router=useRouter(), scope=useScopeStore(), releases=useReleaseStore()
const business=useBusinessStore(),allList=ref(true),page=ref(1),releasePage=ref(1)
function jobBusiness(j:Job){if(['workload-power','application-create','application-config','application-environment','application-resources','application-scheduling','application-publish-config','application-delete','application-migrate','ingress-change'].includes(j.type)&&typeof j.params?.business==='string')return j.params.business;return j.namespace?business.related(j.namespace,j.target):'platform'}
function releaseBusiness(r:TrackedRelease){const id=business.related(r.namespace,r.app);return id==='unassigned'?businessFromJob(r.job)||id:id}
const allScopedReleases=computed(()=>auth.can('jenkins.read')?releases.records.filter(r=>!scopedNamespace.value||scopedNamespace.value.includes(r.namespace)):[])
const summaries=computed(()=>summarizeBusinesses([...relevantJobs.value.map(j=>({id:jobBusiness(j),attention:j.state.startsWith('failed')||j.state==='partial'})),...allScopedReleases.value.map(r=>({id:releaseBusiness(r),attention:r.status.phase==='failure'}))],r=>r.id,r=>r.attention))
const showList=computed(()=>!!scope.businessId||allList.value||!!query.value.trim()||filter.value!=='all')
const jobPage=computed(()=>pageWindow(filteredJobs.value,page.value)),trackedPage=computed(()=>pageWindow(filteredReleases.value,releasePage.value))
function businessOverview(){scope.setBusiness('');allList.value=false;query.value='';filter.value='all'}
const filter=ref('all'), query=ref(''), loadError=ref(''), envs=ref<EnvRow[]>([])
const scopedNamespace=computed(()=>scope.envId?envs.value.find(e=>e.id===scope.envId)?.namespaces||[]:null)
void envApi.list().then(d=>envs.value=d).catch(()=>{})
const isActive=(j:Job)=>!['succeeded','cancelled','partial'].includes(j.state)&&!j.state.startsWith('failed')
const relevantJobs=computed(()=>jobs.value.filter(j=>!scopedNamespace.value||!!j.namespace&&scopedNamespace.value.includes(j.namespace)))
const filteredJobs=computed(()=>relevantJobs.value.filter(j=>(!scope.businessId||jobBusiness(j)===scope.businessId)&&(filter.value==='all'||(filter.value==='active'?isActive(j):j.state.startsWith('failed')||j.state==='partial'))&&[j.target,j.params?.newName,j.params?.displayName,j.id,j.namespace,j.actor].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))
const filteredReleases=computed(()=>allScopedReleases.value.filter(r=>(!scope.businessId||releaseBusiness(r)===scope.businessId)&&(filter.value==='all'||(filter.value==='active'?releaseActive(r):r.status.phase==='failure'))&&[r.app,r.job,r.namespace].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))

const auth = useAuthStore()
const rejectReason = ref('')
const rejectTargetId = ref('')
const rejectError = ref('')
const loading = ref(true)
const tab = ref<'jobs' | 'audit' | 'records'>(route.query.tab==='records'&&auth.can('release-records.read')?'records':'jobs')
const jobs = ref<Job[]>([])
const activeCount = ref(0)
const detail = ref<Job | null>(null)
const detailEndpoints=computed(()=>Array.isArray(detail.value?.params?.accessEndpoints)?detail.value!.params.accessEndpoints as DeploymentEndpoint[]:[])
const savedRelease=ref<TrackedRelease|null>(null)
const releaseDetail=computed(()=>{const saved=savedRelease.value;if(!saved)return null;const current=releases.records.find(r=>r.id===saved.id);return {...saved,...current,branch:current?.branch||saved.branch,parameters:current?.parameters||saved.parameters}})
const busy = ref('')
let detailRequest=0,listRequest=0
onUnmounted(()=>{detailRequest++;listRequest++})
function closeTask(){detailRequest++;detail.value=null;savedRelease.value=null}
function showRelease(record:TrackedRelease){void open(record.id,'release')}

async function load() {
  const request=++listRequest
  try {
    const [d]=await Promise.all([jobApi.list(100),business.load(),!envs.value.length?envApi.list().then(rows=>envs.value=rows).catch(()=>{}):Promise.resolve()])
    if(request!==listRequest)return
    jobs.value = d.jobs ?? []
    activeCount.value = d.activeCount
    loadError.value=''
    if(detail.value){const id=detail.value.id,version=detailRequest;const next=await jobApi.detail(id);if(detail.value?.id===id&&version===detailRequest)detail.value=next}
  } catch { if(request===listRequest)loadError.value='任务更新失败，正在保留上次数据。' }
  finally { if(request===listRequest)loading.value=false }
}
usePolling(load, { immediate: true })

function switchTab(t: 'jobs' | 'audit' | 'records') {
  tab.value = t
  const query={...route.query};if(t==='jobs')delete query.tab;else query.tab=t
  void router.replace({path:route.path,query})
  void load()
}

async function open(id: string,kind?:TaskKind) {
  const request=++detailRequest
  detail.value=null;savedRelease.value=null
  try {
    const result=await fetchTaskDetails(id,{job:jobApi.detail,release:releaseApi.detail},kind)
    if(request!==detailRequest)return
    if(result.kind==='job')detail.value=result.task
    else savedRelease.value={...result.task,error:''}
  } catch(e){if(request===detailRequest)toast((e as Error).message,'error')}
}

function openReject(id: string) {
  if (busy.value) return
  rejectReason.value = ''
  rejectError.value = ''
  rejectTargetId.value = id
}

async function confirmReject() {
  if (!rejectTargetId.value || busy.value) return
  await act('reject', rejectTargetId.value)
}

async function act(kind: 'cancel' | 'retry' | 'rollback' | 'approve' | 'reject', id: string) {
  if(busy.value)return
  let nextId=id
  busy.value = kind + id
  if (kind === 'reject') rejectError.value = ''
  try {
    if (kind === 'cancel') await jobApi.cancel(id)
    else if (kind === 'retry') nextId=(await jobApi.retry(id)).jobId
    else if (kind === 'approve') await jobApi.approve(id)
    else if (kind === 'reject') { await jobApi.reject(id, rejectReason.value); rejectTargetId.value = '' }
    else await jobApi.rollback(id)
    toast(`任务 ${id}：${
      kind === 'cancel' ? '已取消' : kind === 'retry' ? '已重试（新任务创建）' : kind === 'approve' ? '审批通过，开始执行' : kind === 'reject' ? '已拒绝' : '已回滚'
    }`, 'ok')
    await open(nextId,'job')
    await load()
  } catch (e) {
    if (kind === 'reject') rejectError.value = (e as Error).message
    else toast((e as Error).message, 'error')
  } finally {
    busy.value = ''
  }
}

watch([()=>scope.businessId,()=>scope.envId,query,filter],()=>{page.value=1;releasePage.value=1})
watch([()=>route.query.tab,()=>auth.accessKey],([value])=>{tab.value=value==='records'&&auth.can('release-records.read')?'records':value==='audit'&&auth.can('audit.read')?'audit':'jobs'},{immediate:true})
watch(()=>route.query.job,id=>{if(typeof id==='string')void open(id)},{immediate:true})
function republish(r:Pick<TrackedRelease,'job'|'namespace'>){closeTask();void router.push({path:'/applications',query:{publishJob:r.job,ns:r.namespace}})}
</script>

<template>
  <div class="page-container">
    <div class="page-heading"><div><h1>{{tab==='audit'?'操作审计':'任务记录'}}</h1><p v-if="tab==='audit'">记录操作账号、时间、对象与结果 · 按授权业务和名称空间查看</p><p v-else-if="tab==='records'">发布内容、Jenkins 构建与 SQL 变更记录 · 支持服务器 / Docker</p><p v-else>跟踪执行阶段、结果与操作记录 · {{envs.find(e=>e.id===scope.envId)?.name || '全部业务环境'}}</p></div><div class="segmented" aria-label="任务与审计"><button :aria-pressed="tab==='jobs'" @click="switchTab('jobs')">变更任务</button><button v-if="auth.can('release-records.read')" :aria-pressed="tab==='records'" @click="switchTab('records')">发布单</button><button v-if="auth.can('audit.read')" :aria-pressed="tab==='audit'" @click="switchTab('audit')">操作审计</button></div></div>
    <div v-if="loadError" class="inline-note error-note" role="alert">{{loadError}}<button class="btn" :disabled="loading" @click="load">{{loading?'刷新中…':'重试'}}</button></div>
    <p v-if="releases.syncError" class="form-error">{{releases.syncError}}</p><template v-if="tab==='jobs'"><div class="toolbar"><div class="segmented" aria-label="任务状态筛选"><button :aria-pressed="filter==='all'" @click="filter='all'">全部任务</button><button :aria-pressed="filter==='active'" @click="filter='active'">进行中</button><button :aria-pressed="filter==='attention'" @click="filter='attention'">需要排查</button></div><SearchField class="search-field" v-model="query" label="搜索变更任务" placeholder="搜索应用、任务或命名空间"/></div>
      <BusinessNavigator v-model="scope.businessId" :summaries="summaries" :expanded="!showList" unit="个任务" :loading="loading" :error="business.error" @retry="business.load(true)" @overview="businessOverview" @all="scope.setBusiness('');allList=true" />
      <template v-if="showList"><p class="text-2" style="font-size:12px">平台任务为最近 100 条；发布历史保存在服务器，跨页面与登录会话持续跟踪。</p>
      <div v-if="loading && !jobs.length && !filteredReleases.length" class="panel loading-block" role="status" aria-label="正在加载变更任务"><div v-for="n in 4" :key="n" class="skeleton"></div></div>
      <section v-if="filteredReleases.length" class="release-tracking"><div class="section-heading"><h2>Jenkins 发布</h2><span class="text-2">最近发布与回滚</span></div><div class="panel task-surface"><article v-for="r in trackedPage.items" :key="r.id" class="task-card"><div class="task-head"><div><div class="task-title"><h2>{{r.app}}</h2><span v-if="r.mode==='rollback'" class="version-badge">版本回滚</span><StatusDot :severity="r.status.phase==='success'?'ok':r.status.phase==='failure'?'danger':releaseActive(r)?'warning':'unknown'" :label="releaseLabel(r.status.phase,!!r.mode)" /><span v-if="r.number" class="text-2">#{{r.number}}</span></div><p>{{businessMeta(releaseBusiness(r)).name}} · {{r.job}} · {{r.namespace || '任务指定环境'}} · {{fmtAge(r.createdAt)}}</p></div><button v-if="releaseActive(r)" class="btn" :disabled="releases.polling" @click="releases.poll">{{releases.polling?'同步中…':'刷新状态'}}</button><button class="btn" @click="showRelease(r)">查看详情</button><button class="btn" @click="router.push('/applications')">查看业务<OpsIcon name="right" :size="14" /></button></div><JobProgress :stages="releaseStages(r)" /><details v-if="r.mode" class="release-details"><summary>版本与操作详情</summary><p>{{r.actor}} · {{r.reason}}</p><p v-if="r.targetLabel">目标版本：{{r.targetLabel}}</p><div v-for="t in r.before" :key="t.namespace+t.name"><p>{{t.namespace}} / {{t.name}} · {{t.container}}</p><code>{{t.image}}</code><p v-if="r.mode==='rollback'">→ {{r.targetDigest}}</p><p v-else-if="r.after?.find(a=>a.namespace===t.namespace&&a.name===t.name)">→ {{r.after.find(a=>a.namespace===t.namespace&&a.name===t.name)?.image}}</p></div><p>执行任务：{{r.executionJob}}</p></details><ReleaseControls :record="r" :republish="auth.can('page.applications')" @republish="republish(r)"/><p v-if="r.error" class="form-error">{{r.error}}</p></article></div><ListPager v-model:page="releasePage" :total="filteredReleases.length" /></section>
      <div v-if="filteredJobs.length" class="panel task-surface"><article v-for="j in jobPage.items" :key="j.id" class="task-card"><div class="task-head"><div><div class="task-title"><h2>{{j.target}}<template v-if="j.type==='application-migrate'"> → {{j.params?.newName}}</template></h2><StatusDot :severity="jobStateSeverity(j.state)" :label="jobStateLabels[j.state]||j.state" /></div><p>{{businessMeta(jobBusiness(j)).name}} · {{jobTypeLabels[j.type]||j.type}} · {{j.namespace||'集群'}} · {{j.actor}} · {{fmtAge(j.createdAt)}}</p></div><button class="btn" @click="open(j.id,'job')">查看详情<OpsIcon name="right" :size="14" /></button></div><p v-if="j.reason" class="task-reason">{{j.reason}}</p><JobProgress v-if="j.stages?.length" :stages="j.stages" /><p v-if="j.result" class="task-result" :class="{'sev-danger':jobStateSeverity(j.state)==='danger'}">{{j.result}}</p><ApplicationDeploymentControls v-if="['application-create','application-config'].includes(j.type)" :job-id="j.id" :state="j.state" @updated="load"/><div class="task-actions"><button v-if="['application-create','application-config'].includes(j.type)&&['cancelled','failed_verify'].includes(j.state)&&j.params?.jenkinsJob&&auth.can('jenkins.trigger')&&auth.can('page.applications')" class="btn" @click="republish({job:String(j.params.jenkinsJob),namespace:j.namespace||''})">重新发布</button><button v-if="j.type==='application-create'&&j.state==='failed_execute'&&auth.can('applications.create')&&auth.can('job.control')&&auth.can('page.applications')" class="btn" :disabled="busy!==''" @click="act('retry',j.id)">使用当前配置重试</button><template v-if="j.state==='pending_approval'&&auth.can('approve')&&auth.username!==j.actor"><button class="btn" :disabled="busy!==''" @click="act('approve',j.id)">审批通过</button><button class="btn danger" :disabled="busy!==''" @click="openReject(j.id)">拒绝</button></template><span v-if="j.state==='pending_approval'&&auth.username===j.actor" class="text-2">等待其他管理员审批</span><button v-if="isActive(j)&&j.state!=='pending_approval'&&!['application-create','application-config','application-environment','application-resources','application-scheduling','application-publish-config','application-delete','application-migrate','ingress-change'].includes(j.type)&&auth.can('job.control')" class="btn" :disabled="busy!==''" @click="act('cancel',j.id)">取消任务</button><button v-if="(j.state.startsWith('failed')||j.state==='partial')&&j.type==='scale'&&auth.can('job.control')&&auth.can('scale.execute')&&auth.can('page.workloads')" class="btn" :disabled="busy!==''" @click="act('retry',j.id)">重试</button></div></article></div>
      <ListPager v-model:page="page" :total="filteredJobs.length" />
      <div v-if="!loading&&!loadError&&!filteredJobs.length&&!filteredReleases.length" class="panel"><EmptyState title="没有匹配的变更任务" desc="发起发布、扩缩容或配置变更后，可在这里查看。" /><div class="empty-actions"><button v-if="query||filter!=='all'" class="btn" @click="query='';filter='all'">清除筛选</button></div></div>
    </template>

    </template>

    <ReleaseRecordsPanel v-if="tab==='records'&&auth.can('release-records.read')"/>
    <OperationAuditPanel v-if="tab==='audit'&&auth.can('audit.read')" @task="id=>open(id)"/>

    <DetailDrawer :open="!!releaseDetail" :title="releaseDetail?.mode==='rollback'?'回滚任务':'发布任务'" :subtitle="releaseDetail?releaseDetail.app+' · '+releaseDetail.namespace:''" @close="closeTask">
      <template v-if="releaseDetail"><ReleaseRunDetails :record="releaseDetail"/><ReleaseControls :record="releaseDetail" :republish="auth.can('page.applications')" @republish="republish(releaseDetail)"/></template>
    </DetailDrawer>
    <!-- 任务详情 -->
    <DetailDrawer :open="!!detail" :title="detail ? `${jobTypeLabels[detail.type] ?? detail.type} · ${detail.target}` : ''" :subtitle="detail ? `${detail.namespace} · 发起人 ${detail.actor} · ${fmtDateTime(detail.createdAt)} · 原因：${detail.reason || '—'}` : ''" wide @close="closeTask">
      <template v-if="detail"><ApplicationBuildInfo :job="detail"/><JenkinsConsole v-if="auth.can('jenkins.read')&&['application-create','application-config'].includes(detail.type)&&detail.params?.jenkinsJob" :source="'/api/v1/jobs/'+encodeURIComponent(detail.id)+'/jenkins-console'" :active="isActive(detail)"/><ApplicationNacosInfo :job="detail"/><ApplicationEndpoints :endpoints="detailEndpoints" :ready="detail.state==='succeeded'"/>
        <div class="state-line">
          <StatusDot :severity="jobStateSeverity(detail.state)" :label="jobStateLabels[detail.state] ?? detail.state" />
          <span class="text-2">{{ detail.result }}</span>
        </div>
        <div v-if="['application-create','application-config'].includes(detail.type)" class="inline-note"><OpsIcon name="branch" :size="17"/><span>Jenkins 流水线：{{detail.params?.jenkinsJob}}<br>构建号：{{detail.params?.number||'待分配'}} · 队列和运行结果将自动同步。可在这里取消发布，确认 Jenkins 停止后即可重发。</span><a v-if="safeWebUrl(String(detail.params?.jenkinsUrl||''))" class="btn" :href="safeWebUrl(String(detail.params?.jenkinsUrl||''))" target="_blank" rel="noopener noreferrer">打开 Jenkins<OpsIcon name="external" :size="14"/></a></div>
        <ApplicationDeploymentControls v-if="['application-create','application-config'].includes(detail.type)" :job-id="detail.id" :state="detail.state" @updated="load"/><h4>执行阶段</h4>
        <div class="stage-list">
          <div v-for="s in detail.stages" :key="s.name" class="stage">
            <StatusDot :severity="s.state === 'succeeded' ? 'ok' : s.state.startsWith('failed') ? 'danger' : s.state === 'executing' ? 'warning' : 'unknown'" />
            <div class="s-main">
              <div class="s-head"><b>{{ s.name }}</b> <span class="text-2 mono">{{ s.startedAt ? fmtDateTime(s.startedAt) : '' }}{{ s.endedAt ? ' → ' + fmtDateTime(s.endedAt) : '' }}</span></div>
              <div v-if="s.detail" class="text-2" :class="{ 'sev-danger': s.state.startsWith('failed') }">{{ s.detail }}</div>
            </div>
          </div>
        </div>
        <h4 v-if="(detail.logs ?? []).length">日志</h4>
        <pre v-if="(detail.logs ?? []).length" class="logs mono">{{ (detail.logs ?? []).map((l) => fmtDateTime(l.at) + '  ' + l.text).join('\n') }}</pre>
        <div class="actions"><button v-if="['application-create','application-config'].includes(detail.type)&&['cancelled','failed_verify'].includes(detail.state)&&detail.params?.jenkinsJob&&auth.can('jenkins.trigger')&&auth.can('page.applications')" class="btn" @click="republish({job:String(detail.params.jenkinsJob),namespace:detail.namespace||''})">重新发布</button>
 <button v-if="detail.type==='application-create'&&detail.state==='failed_execute'&&auth.can('applications.create')&&auth.can('job.control')&&auth.can('page.applications')" class="btn" :disabled="busy!==''" @click="act('retry',detail.id)">使用当前配置重试</button>
          <button v-if="detail.type === 'configmap-change' && detail.state !== 'cancelled' && auth.can('job.control') && auth.can('config.write') && auth.can('page.config')" class="btn" @click="act('rollback', detail.id)">回滚到变更前</button>
          <button v-if="detail.type === 'scale' && (detail.state.startsWith('failed') || detail.state === 'partial') && auth.can('job.control') && auth.can('scale.execute') && auth.can('page.workloads')" class="btn" @click="act('retry', detail.id)">重试</button>
        </div>
      </template>
    </DetailDrawer>
    <DetailDrawer :open="!!rejectTargetId" title="拒绝审批任务" :subtitle="rejectTargetId" @close="busy === '' && (rejectTargetId = '')">
      <div class="inline-note">拒绝后本次审批任务将中止，需要由发起人重新提交。</div>
      <label class="form-field" style="margin-top: 18px">
        <span>拒绝原因（可空）</span>
        <textarea v-model="rejectReason" class="field" rows="3" aria-label="拒绝原因" placeholder="说明拒绝本次变更的原因（可选）" :disabled="busy !== ''" />
      </label>
      <p v-if="rejectError" class="form-error" role="alert">{{ rejectError }}</p>
      <template #footer>
        <button class="btn" :disabled="busy !== ''" @click="rejectTargetId = ''">取消</button>
        <button class="btn danger" :disabled="busy !== ''" @click="confirmReject">{{ busy ? '提交中…' : '确认拒绝' }}</button>
      </template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.release-details{margin-top:16px;font-size:12px;color:var(--text-2);line-height:1.8}.release-details summary{cursor:pointer;width:fit-content}.release-details code{overflow-wrap:anywhere;background:none}.version-badge{font-size:11px;padding:4px 7px;background:var(--bg);border:1px solid var(--border);border-radius:5px}
.bar { display: flex; align-items: center; gap: 14px; margin-bottom: 14px; flex-wrap: wrap; }
.title { font-size: 20px; margin: 0; }
.note { font-size: 12px; }
.result-cell { max-width: 300px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.summary { max-width: 280px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.state-line { display: flex; gap: 12px; align-items: center; margin-bottom: 12px; font-size: 13px; }
h4 { margin: 14px 0 8px; font-size: 14px; }
.stage-list { display: flex; flex-direction: column; gap: 10px; }
.stage { display: flex; gap: 10px; }
.s-head { display: flex; gap: 10px; align-items: baseline; }
.s-main { flex: 1; min-width: 0; }
.logs { background: var(--bg); border: 1px solid var(--border); border-radius: 6px; padding: 10px 12px; font-size: 12px; max-height: 240px; overflow: auto; white-space: pre-wrap; }
.actions { margin-top: 16px; display: flex; gap: 8px; }

.task-card{padding:23px;border-bottom:1px solid var(--border)}.task-card:last-child{border:0}.task-head{display:flex;justify-content:space-between;align-items:flex-start;gap:20px}.task-title{display:flex;align-items:center;gap:13px;flex-wrap:wrap}.task-title h2{font-size:15px;margin:0;font-weight:600;overflow-wrap:anywhere}.task-head p{font-size:12px;color:var(--text-2);margin:8px 0 0;overflow-wrap:anywhere}.task-head>.btn{flex-shrink:0}.task-reason{font-size:12px;color:var(--text-2);margin:15px 0 0}.task-result{font-size:12px;margin:18px 0 0;color:var(--text-2)}.task-actions{display:flex;align-items:center;gap:8px;margin-top:18px;font-size:12px}.task-actions:empty{display:none}.release-tracking{margin-bottom:26px}.release-tracking .section-heading .text-2{font-size:12px}.inline-note.error-note{margin-bottom:20px}.empty-actions{text-align:center;padding:0 20px 20px}.task-surface{overflow:hidden}.task-card:deep(.job-progress small){display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}.task-card .sev-danger{color:var(--danger)}
@media(max-width:700px){.task-card{padding:18px}.task-head{gap:12px}.task-head>.btn{padding:7px 9px}.task-title{gap:8px}.task-title h2{font-size:14px}}
</style>
