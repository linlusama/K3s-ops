import type {LogTimeSelection} from '../utils/logTimeRange'
import {releaseRequestID,type ReleaseRecord} from './releases'
// 按域分组的 API 函数（路径与后端 internal/api/router.go 一一对应）。
import { get, post, del, put } from './http'
import { normalizeJenkinsParams } from '../utils/jenkinsParams'
import type {
  ClusterBrief, OverviewData, SyncStatus, TimelineHour, NodeRow, NodeDetail,
  EnvRow, NsRow, WorkloadRow, WorkloadDetail, PodDetailData, PodLogsData,
  ServiceRow, IngressRow, PvcRow, PvRow, ScRow, CmRow, CmDetail, SecretRow, SecretDetail,
  FailedPodDeleteResult,
  PodMutationResult,WorkloadPowerResult,
  EventSummary, SearchData,
  LoginData, CatalogEntry, ScalePlan, Job, AuditEntry, CMPreview, EnvPlanData,
  DrainPlanData, JoinReport, NodeAssetEvent, PluginMeta,
  HistoryData, AlertsData, JenkinsStatus, JenkinsJob, JenkinsParam, ReleaseStatus, STSMaintPlan,
  NacosInstanceInfo, NacosNamespace, NacosConfigItem, NacosConfigDetail, MiddlewareStatus, HarborRepo, HarborTag, ExposedRow,
} from './types'

const CID = 'k3s-main'
const base = `/api/v1`

export const authApi = {
  login: (username: string, password: string) =>
    post<LoginData>(`${base}/auth/login`, { username, password }),
  logout: () => del<{ ok: boolean }>(`${base}/auth/logout`),
  me: () => get<Pick<LoginData, 'username' | 'role' | 'roles' | 'roleName' | 'permissions' | 'scope' | 'actionScopes'>>(`${base}/auth/me`),
}

export const clusterApi = {
  list: () => get<ClusterBrief[]>(`${base}/clusters`),
  overview: () => get<OverviewData>(`${base}/clusters/${CID}/overview`),
  syncStatus: () => get<SyncStatus>(`${base}/clusters/${CID}/sync-status`),
  usage: () => get<OverviewData['resources']>(`${base}/clusters/${CID}/metrics/usage`),
  timeline: (hours = 24) => get<TimelineHour[]>(`${base}/clusters/${CID}/events/timeline?hours=${hours}`),
  nodes: () => get<NodeRow[]>(`${base}/clusters/${CID}/nodes`),
  node: (name: string) => get<NodeDetail>(`${base}/clusters/${CID}/nodes/${encodeURIComponent(name)}`),
  history: (scope: string, range: string) =>
    get<HistoryData>(`${base}/clusters/${CID}/metrics/history?scope=${encodeURIComponent(scope)}&range=${range}`),
  alertsData: () => get<AlertsData>(`${base}/clusters/${CID}/alerts`),
  pvs: () => get<PvRow[]>(`${base}/clusters/${CID}/persistentvolumes`),
  scs: () => get<ScRow[]>(`${base}/clusters/${CID}/storageclasses`),
}

export const envApi = {
  list: () => get<EnvRow[]>(`${base}/environments`),
  namespaces: (environmentId?: string) =>
    get<NsRow[]>(`${base}/namespaces${environmentId ? `?environmentId=${environmentId}` : ''}`),
}

const nsBase = (ns: string) => `${base}/namespaces/${encodeURIComponent(ns)}`

export const workloadApi = {
 power:(ns:string,kind:string,name:string,body:{action:'stop'|'resume';workloadUID:string;expectedReplicas:number;reason:string;requestId:string})=>post<WorkloadPowerResult>(`${nsBase(ns)}/workloads/${kind}/${encodeURIComponent(name)}/power`,body),
  list: (ns: string, type: 'deployment' | 'statefulset' | 'all' = 'all') =>
    get<WorkloadRow[]>(`${nsBase(ns)}/workloads?type=${type}`),
  detail: (ns: string, kind: string, name: string, opts?:{fresh?:boolean}) =>
    get<WorkloadDetail>(`${nsBase(ns)}/workloads/${kind}/${encodeURIComponent(name)}${opts?.fresh?'?fresh=1':''}`),
  deleteFailedPod: (ns:string,kind:string,name:string,pod:string,body:{podUID:string;workloadUID:string;reason:string})=>
    post<FailedPodDeleteResult>(`${nsBase(ns)}/workloads/${kind}/${encodeURIComponent(name)}/pods/${encodeURIComponent(pod)}/deletions`,body),
  restartPod: (ns:string,kind:string,name:string,pod:string,body:{podUID:string;workloadUID:string;reason:string;mode?:'rolling'|'instance'|'recover'})=>
    post<PodMutationResult>(`${nsBase(ns)}/workloads/${kind}/${encodeURIComponent(name)}/pods/${encodeURIComponent(pod)}/restarts`,body),
}

export const podApi = {
  detail: (ns: string, name: string) => get<PodDetailData>(`${nsBase(ns)}/pods/${encodeURIComponent(name)}`),
  logs: (ns: string, name: string, opts: { container?: string; tailLines?: number; previous?: boolean; timestamps?:boolean; range?:string; start?:string; end?:string } = {}) => {
    const q = new URLSearchParams()
    if (opts.container) q.set('container', opts.container)
    q.set('tailLines', String(opts.tailLines ?? 500))
    if (opts.previous) q.set('previous', 'true')
    if(opts.timestamps)q.set('timestamps','true')
    for(const key of ['range','start','end'] as const)if(opts[key])q.set(key,opts[key]!)
    return get<PodLogsData>(`${nsBase(ns)}/pods/${encodeURIComponent(name)}/logs?${q}`)
  },
  /** SSE 流地址（EventSource 用，cookie 鉴权） */
  logStreamURL: (ns: string, name: string, container?: string, tail = 200, time?:LogTimeSelection) => {
    const q = new URLSearchParams({ tailLines: String(tail), timestamps:'true' })
    if(time)for(const [key,value] of Object.entries(time))if(value)q.set(key,value)
    if (container) q.set('container', container)
    return `${nsBase(ns)}/pods/${encodeURIComponent(name)}/logs/stream?${q}`
  },
}

export const resourceApi = {
  services: (ns: string) => get<ServiceRow[]>(`${nsBase(ns)}/services`),
  ingresses: (ns: string) => get<IngressRow[]>(`${nsBase(ns)}/ingresses`),
  pvcs: (ns: string) => get<PvcRow[]>(`${nsBase(ns)}/pvcs`),
  configmaps: (ns: string) => get<CmRow[]>(`${nsBase(ns)}/configmaps`),
  configmap: (ns: string, name: string) => get<CmDetail>(`${nsBase(ns)}/configmaps/${encodeURIComponent(name)}`),
  secrets: (ns: string) => get<SecretRow[]>(`${nsBase(ns)}/secrets`),
  secret: (ns: string, name: string) => get<SecretDetail>(`${nsBase(ns)}/secrets/${encodeURIComponent(name)}`),
  // 按键取明文（需 secrets.reveal 权限；审计只记录键名，不记录值）
  revealSecretKey: (ns: string, name: string, key: string, purpose: 'copy' | 'download' | 'prefetch' = 'copy') =>
    post<{ namespace: string; resource: string; key: string; value: string; encoding: 'utf-8' | 'base64'; readAt: string }>(
      `${nsBase(ns)}/secrets/${encodeURIComponent(name)}/keys/${encodeURIComponent(key)}/reveal`, { purpose }),
  events: (ns: string, hours = 24, severity?: string) =>
    get<EventSummary[]>(`${nsBase(ns)}/events?hours=${hours}${severity ? `&severity=${severity}` : ''}`),
}

export const searchApi = {
  query: (q: string) => get<SearchData>(`${base}/search?q=${encodeURIComponent(q)}`),
}

// ---- 阶段2：受控写操作 ----

export const opsApi = {
  scalePlan: (ns: string, kind: string, name: string, replicas: number) =>
    post<ScalePlan>(`${nsBase(ns)}/workloads/${kind}/${encodeURIComponent(name)}/scale-plans`, { replicas }),
  scale: (ns: string, kind: string, name: string, replicas: number, reason: string) =>
    post<{ jobId: string }>(`${nsBase(ns)}/workloads/${kind}/${encodeURIComponent(name)}/scale`, { replicas, reason }),
  stsMaintPlan: (ns: string, name: string) =>
    get<STSMaintPlan>(`${nsBase(ns)}/statefulsets/${encodeURIComponent(name)}/maint-plan`),
  stsRestart: (ns: string, name: string, reason: string, pod?: string) =>
    post<{ jobId: string }>(`${nsBase(ns)}/statefulsets/${encodeURIComponent(name)}/restart`, { reason, pod: pod ?? '' }),
  cmPreview: (ns: string, name: string, data: Record<string, string>) =>
    post<CMPreview>(`${nsBase(ns)}/configmaps/${encodeURIComponent(name)}/preview`, { data, reason: 'preview' }),
  cmChange: (ns: string, name: string, data: Record<string, string>, reason: string) =>
    post<{ jobId: string }>(`${nsBase(ns)}/configmaps/${encodeURIComponent(name)}/changes`, { data, reason }),
  envPlan: (p: { envId: string; name: string; namespace: string; owner?: string }) =>
    post<EnvPlanData>(`${base}/clusters/${CID}/environment-plans`, p),
  envCreate: (p: { envId: string; name: string; namespace: string; owner?: string }) =>
    post<{ jobId: string }>(`${base}/clusters/${CID}/environments`, p),
  envFreeze: (envId: string) => post<{ state: string }>(`${base}/clusters/${CID}/environments/${envId}/freeze`, {}),
  envUnfreeze: (envId: string) => post<{ state: string }>(`${base}/clusters/${CID}/environments/${envId}/unfreeze`, {}),
}

export const jobApi = {
  list: (limit = 100) => get<{ jobs: Job[]; activeCount: number }>(`${base}/jobs?limit=${limit}`),
  detail: (id: string) => get<Job>(`${base}/jobs/${encodeURIComponent(id)}`),
  cancel: (id: string) => post<{ cancelled: boolean; pending?:boolean }>(`${base}/jobs/${encodeURIComponent(id)}/cancel`, {}),
  retry: (id: string,requestId=releaseRequestID()) => post<{ jobId: string }>(`${base}/jobs/${encodeURIComponent(id)}/retry`, {requestId}),
  rollback: (id: string) => post<{ rolledBack: boolean }>(`${base}/jobs/${encodeURIComponent(id)}/rollback`, {}),
  approve: (id: string) => post<{ approved: boolean }>(`${base}/jobs/${encodeURIComponent(id)}/approve`, {}),
  reject: (id: string, reason: string) => post<{ rejected: boolean }>(`${base}/jobs/${encodeURIComponent(id)}/reject`, { reason }),
  audit: (params: { actor?: string; action?: string; target?: string; limit?: number } = {}) => {
    const q = new URLSearchParams()
    if (params.actor) q.set('actor', params.actor)
    if (params.action) q.set('action', params.action)
    if (params.target) q.set('target', params.target)
    q.set('limit', String(params.limit ?? 200))
    return get<AuditEntry[]>(`${base}/audit?${q}`)
  },
}

export const catalogApi = {
  list: () => get<CatalogEntry[]>(`${base}/catalog`),
  upsert: (e: CatalogEntry) => put<CatalogEntry>(`${base}/catalog`, e),
}

// ---- 阶段3：节点生命周期 ----

export interface JoinPayload {
  hostname: string
  ip: string
  sshPort?: number
  sshUser: string
  sshPassword: string
  nodeToken?: string
  labels?: string[]
  taints?: string[]
  stageFirst?: boolean
  reason?: string
}

export const nodeApi = {
  cordon: (name: string) => post<{ cordoned: boolean }>(`${base}/clusters/${CID}/nodes/${encodeURIComponent(name)}/cordon`, {}),
  uncordon: (name: string) => post<{ cordoned: boolean }>(`${base}/clusters/${CID}/nodes/${encodeURIComponent(name)}/uncordon`, {}),
  drainPlan: (name: string) => get<DrainPlanData>(`${base}/clusters/${CID}/nodes/${encodeURIComponent(name)}/drain-plan`),
  drain: (name: string, reason: string) =>
    post<{ jobId: string }>(`${base}/clusters/${CID}/nodes/${encodeURIComponent(name)}/drain`, { reason }),
  retire: (name: string) => post<{ retired: boolean }>(`${base}/clusters/${CID}/nodes/${encodeURIComponent(name)}/retire`, {}),
  joinPreflight: (p: JoinPayload) => post<JoinReport>(`${base}/clusters/${CID}/node-joins/preflight`, p),
  join: (p: JoinPayload) => post<{ jobId: string }>(`${base}/clusters/${CID}/node-joins`, p),
  assets: (node?: string) =>
    get<NodeAssetEvent[]>(`${base}/clusters/${CID}/node-assets${node ? `?node=${encodeURIComponent(node)}` : ''}`),
  plugins: () => get<PluginMeta[]>(`${base}/clusters/${CID}/plugins`),
}

// ---- 阶段4b：Jenkins 与审批 ----

export const jenkinsApi = {
 releaseContext:(job:string,ns='')=>get<{parameters:Record<string,string>;branch?:string;source:string}>(`${base}/clusters/${CID}/jenkins/release-context?`+new URLSearchParams({job,ns})),
  status: () => get<JenkinsStatus>(`${base}/clusters/${CID}/jenkins/status`),
  jobs: () => get<JenkinsJob[]>(`${base}/clusters/${CID}/jenkins/jobs`),
  params: (fullName: string) =>
    get<{ job: string; params: JenkinsParam[] }>(
      `${base}/clusters/${CID}/jenkins/params?job=${fullName.split('/').map(encodeURIComponent).join('/')}`,
    ).then(data=>({...data,params:normalizeJenkinsParams(data.params)})),
  trigger: (fullName: string, params: Record<string, string>, reason?: string, requestId?: string) =>
    post<ReleaseRecord | { queued: boolean; queueUrl: string }>(`${base}/clusters/${CID}/jenkins/trigger`, { job: fullName, params, reason, requestId }),
  releaseStatus: (fullName: string, queue: string, number: number) =>
    get<ReleaseStatus>(
      `${base}/clusters/${CID}/jenkins/release-status?job=${fullName.split('/').map(encodeURIComponent).join('/')}` +
        `&queue=${encodeURIComponent(queue)}&number=${number}`,
    ),
}

// ---- P8 插件 ----

export const nacosApi = {
  instances: () => get<{ instances: NacosInstanceInfo[]; configured: boolean }>(`${base}/clusters/${CID}/nacos/instances`),
  namespaces: (inst: string) => get<NacosNamespace[]>(`${base}/clusters/${CID}/nacos/${encodeURIComponent(inst)}/namespaces`),
  configs: (inst: string, tenant: string, page = 1) =>
    get<{ items: NacosConfigItem[]; total: number; page: number }>(
      `${base}/clusters/${CID}/nacos/${encodeURIComponent(inst)}/configs?tenant=${encodeURIComponent(tenant)}&page=${page}`,
    ),
  config: (inst: string, tenant: string, group: string, dataId: string) =>
    get<NacosConfigDetail>(
      `${base}/clusters/${CID}/nacos/${encodeURIComponent(inst)}/config?tenant=${encodeURIComponent(tenant)}&group=${encodeURIComponent(group)}&dataId=${encodeURIComponent(dataId)}`,
    ),
  publish: (p: { inst: string; tenant: string; group: string; dataId: string; content: string; type?: string; reason: string; create?:boolean }) =>
    post<{ jobId: string }>(`${base}/clusters/${CID}/nacos/publish`, p),
}

export const mwApi = {
  health: () => get<MiddlewareStatus[]>(`${base}/clusters/${CID}/middleware/health`),
}

export const harborApi = {
  status: () => get<{ enabled: boolean; url: string }>(`${base}/clusters/${CID}/harbor/status`),
  projects: () => get<{ name: string; project_id: number }[]>(`${base}/clusters/${CID}/harbor/projects`),
  repositories: (project: string) => get<HarborRepo[]>(`${base}/clusters/${CID}/harbor/repositories?project=${encodeURIComponent(project)}`),
  tags: (repo: string) => get<HarborTag[]>(`${base}/clusters/${CID}/harbor/tags?repo=${encodeURIComponent(repo)}`),
}

export const promApi = {
  status: () => get<{ up: boolean; url: string }>(`${base}/clusters/${CID}/prometheus/status`),
  query: (q: string) =>
    get<{ resultType: string; result: { metric: Record<string, string>; value: [number, string] }[] }>(
      `${base}/clusters/${CID}/prometheus/query?q=${encodeURIComponent(q)}`,
    ),
}

export const exposedApi = {
  list: (ns = 'test-b') => get<{ entryIP: string; namespace: string; items: ExposedRow[] }>(`${base}/clusters/${CID}/exposed-endpoints?ns=${encodeURIComponent(ns)}`),
}
