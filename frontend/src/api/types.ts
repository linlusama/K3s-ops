// 与后端响应信封对齐的 DTO（阶段1只读）。

export interface Envelope<T> {
  data: T
  meta: {
    clusterId: string
    stale: boolean
    lastSyncAt: string
    servedAt: string
  }
}

export interface ApiError {
  error: { code: number; message: string; missingEnvironment?: string[] }
}

export type Severity = 'ok' | 'warning' | 'danger' | 'unknown'

export interface ComponentStatus {
  key: string // api|etcd|traefik|dns|metrics|storage|nodes
  status: 'healthy' | 'degraded' | 'down' | 'unknown'
  detail: string
}

export interface ResourceTriple {
  capacityMilli: number
  requestedMilli: number
  usedMilli: number
  capacityBytes: number
  requestedBytes: number
  usedBytes: number
  sampledAt?: string
  usageKnown: boolean
}

export interface PodSummary {
	uid?: string
	deleting?: boolean
	deletable?: boolean
	restartable?: boolean
  name: string
  namespace: string
  node?: string
  podIP?: string
  phase: string
  statusText: string
  severity: Severity
  reason?: string
  ready: string
  restartCount: number
  createdAt: string
  startedAt?: string
  cpuMilli?: number
  memBytes?: number
  containers: { name: string; image: string; ready: boolean; restarts: number; state: string; reason?: string }[]
}

export interface AttentionItem {
  kind: 'pod' | 'pvc' | 'component'
  severity: Severity
  namespace?: string
  name: string
  reason: string
  message?: string
  lastSeen?: string
}

export interface OverviewData {
  cluster: { id: string; name: string; version: string; apiServer: string }
  components: ComponentStatus[]
  stats: {
    nodes: { total: number; ready: number }
    namespaces: number
    environments: number
    pods: { total: number; running: number; attention: number }
  }
  resources: ResourceTriple
  attention: AttentionItem[]
}

export interface ClusterBrief {
  id: string
  name: string
  apiServer: string
  version: string
  nodeCount: number
}

export interface SyncStatus {
  connected: boolean
  stale: boolean
  lastSyncAt: string
  lastProbeAt: string
  lastProbeErr?: string
  etcdOk: boolean
  informers: Record<string, boolean>
}

export interface TimelineHour {
  hourStart: string
  warning: number
  normal: number
}

export interface NodeRow {
  name: string
  roles: string[]
  internalIP: string
  ready: boolean
  unschedulable: boolean
  version: string
  osImage: string
  taints: string[]
  podCount: number
  podCapacity: number
  resources: ResourceTriple
  memoryPressure: boolean
  diskPressure: boolean
  createdAt: string
}

export interface NodeDetail extends NodeRow {
  kernel: string
  containerRuntime: string
  labels: Record<string, string>
  pods: PodSummary[]
}

export interface EnvStats {
  deployments: { total: number; ready: number }
  statefulsets: { total: number; ready: number }
  pods: { total: number; attention: number }
  resources: ResourceTriple
}

export interface EnvRow {
  id: string
  name: string
  kind: 'business' | 'system' | 'unassigned'
  state?: 'active' | 'frozen'
  owner?: string
  description?: string
  namespaces: string[]
  stats: EnvStats
}

export interface NsRow {
  name: string
  displayName?: string
  owner?: string
  description?: string
  environmentName?: string
  status: string
  environmentId: string
  deployments: number
  statefulsets: number
  podCount: number
  attentionPods: number
  pvcCount: number
  resources: ResourceTriple
  createdAt: string
}

export interface WorkloadRow {
	applicationType?:'frontend'|'backend'|'unknown'
	uid?:string
	podFailed?:number
	podPending?:number
	podDeleting?:number
	restartPending?:boolean
	restartTargetID?:string
	rolloutID?:string
	rolloutComplete?:boolean
  kind: 'deployment' | 'statefulset'
  name: string
  namespace: string
  desired: number
  ready: number
  images: string[]
  podTotal: number
  podAttention: number
  labels?: Record<string, string>
  createdAt: string
}

export interface EventSummary {
  type: string
  reason: string
  note?: string
  kind?: string
  namespace?: string
  name?: string
  count?: number
  lastSeen: string
  source?: string
}

export interface WorkloadDetail extends WorkloadRow {
 canPower?:boolean
 resumeReplicas?:number
	canDeleteFailedPods?:boolean
	canRestartPods?:boolean
  pods: PodSummary[]
  events: EventSummary[]
  strategy?: string
}

export interface WorkloadPowerResult {
 action:'stop'|'resume'
 jobId:string
 desired:number
 resumeReplicas:number
 message:string
 runtime?:WorkloadDetail
 warning?:string
}

export interface PodMutationResult {
  action?:'delete'|'restart'
  podUID:string
  state:'deleted'|'deleting'|'rolling'
  restartMode?:'rolling'|'instance'|'recover'
  restartID?:string
  message:string
  runtime?:WorkloadDetail
  warning?:string
}
export type FailedPodDeleteResult=PodMutationResult

export interface PodDetailData {
  pod: PodSummary
  ownerKind: string
  ownerName: string
  node: string
  labels: Record<string, string>
  events: EventSummary[]
}

export interface ServiceRow {
  aliasFor?: string
  workloads?: string[]
  name: string
  type: string
  clusterIP: string
  externalIPs?: string[]
  ports: string[]
  portDetails?: {name?: string; port: number; targetPort?: string | number; nodePort?: number; protocol?: string}[]
  nodeAddresses?: string[]
  selector?: Record<string, string>
  readyEndpoints: number
  totalEndpoints: number
}

export interface IngressRow {
  name: string
  hosts: string[]
  tls: boolean
  rules: { host: string; path: string; backendSvc: string; backendPort?: string }[]
  createdAt: string
}

export interface PvcRow {
  name: string
  status: string
  capacity: string
  accessModes: string[]
  storageClass?: string
  boundPV?: string
  mountedBy?: string[]
  createdAt: string
}

export interface PvRow {
  name: string
  capacity: string
  accessModes: string[]
  reclaimPolicy: string
  status: string
  claim?: string
  storageClass?: string
  localPath?: string
  nodeAffinity?: string
}

export interface ScRow {
  name: string
  provisioner: string
  expandable: boolean
  isDefault: boolean
}

export interface CmRow {
  name: string
  keys: string[]
  dataBytes: number
  createdAt: string
}

export interface CmDetail {
  name: string
  namespace: string
  data: Record<string, string>
  createdAt: string
}

export interface SecretRow {
  name: string
  labels?: Record<string, string>
  createdAt: string
}

export interface SecretDetail {
  name: string
  namespace: string
  type: string
  keys: string[]
  labels?: Record<string, string> | null
  createdAt: string
  protected: boolean
}

export interface SearchHit {
  kind: string
  namespace?: string
  name: string
  subtitle?: string
  target?: string
}

export interface SearchData {
  query: string
  results: SearchHit[]
  total: number
}

export interface PodLogsData {
  pod: string
  container: string
  lines: string[]
  truncated: boolean
}

// ---- 阶段2：受控写操作 ----

export type Role = string

export interface LoginData {
  actionScopes?: Record<string,import("./access").DataScope|null>
  scope?: import("./access").DataScope | null
  permissions: string[]
  roleName: string
  token: string
  username: string
  displayName: string
  role: Role
  roles?: Role[]
}

export interface CatalogEntry {
 directoryCode?:string
 directoryCategory?:string
 directoryPurpose?:string
  displayName?: string
  namespace: string
  kind: string
  name: string
  owner?: string
  businessGroup?: string
  jenkinsJob?: string
  multiInstance: 'tested' | 'pending' | 'single-only'
  minReplicas: number
  maxReplicas: number
  notes?: string
}

export interface ScalePlan {
  namespace: string
  kind: string
  name: string
  current: number
  target: number
  ready: number
  allowed: boolean
  blockers?: string[]
  warnings?: string[]
  perPodCpuMilli?: number
  perPodMemBytes?: number
  clusterFreeCpuMilli?: number
  clusterFreeMemBytes?: number
  catalog: CatalogEntry
}

export interface JobStage {
  name: string
  state: string
  startedAt?: string
  endedAt?: string
  detail?: string
}

export interface Job {
  id: string
  type: string
  actor: string
  namespace?: string
  target: string
  params?: Record<string, unknown>
  reason?: string
  state: string
  stages: JobStage[]
  logs: { at: string; text: string }[] | null
  result?: string
  createdAt: string
  updatedAt: string
}

export interface AuditEntry {
 id?:string
 event?:string
 label?:string
 category?:string
 business?:string
 resourceKind?:string
 method?:string
 route?:string
 statusCode?:number
 durationMs?:number
 attemptedActor?:string
 requestId?:string
  actorUserId?: string
  tokenId?: string
  source?: string
  client?: string
  planId?: string
  at: string
  actor: string
  action: string
  clusterId?: string
  namespace?: string
  target?: string
  summary?: string
  jobId?: string
  result: string
  sourceIp?: string
}

export interface CMPreview {
  namespace: string
  name: string
  added?: string[]
  removed?: string[]
  changed?: string[]
  affectedWorkloads?: string[]
  restartHint: string
  allowed: boolean
  blockers?: string[]
}

export interface EnvPlanData {
  envId: string
  name: string
  namespace: string
  willCreateNamespace: boolean
  labels: Record<string, string>
  allowed: boolean
  blockers?: string[]
}

// ---- 阶段3：节点生命周期 ----

export interface DrainPlanData {
  node: string
  isControlPlane: boolean
  cordoned: boolean
  evictablePods: string[]
  daemonSetPods: number
  localPathPVCs?: string[]
  pdbCount: number
  allowed: boolean
  blockers?: string[]
  warnings?: string[]
}

export interface JoinCheck {
  name: string
  status: 'pass' | 'fail' | 'warn'
  detail: string
}

export interface JoinReport {
  host: string
  checks: JoinCheck[]
  allowed: boolean
}

export interface NodeAssetEvent {
  at: string
  node: string
  event: string
  actor?: string
  jobId?: string
  note?: string
}

export interface PluginMeta {
  id: string
  name: string
  status: 'built-in' | 'built-in-no-cred' | 'planned'
  capacity: string
}

// ---- 阶段4a：历史曲线与告警 ----

export interface HistorySeries {
  name: string
  points: [number, number][]
}

export interface HistoryData {
  scope: string
  range: string
  series: HistorySeries[]
}

export interface AlertItem {
  id: string
  severity: 'danger' | 'warning' | string
  title: string
  target: string
  detail: string
  since: string
  lastSeen: string
}

export interface AlertsData {
  firing: AlertItem[]
  recentlyResolved: (AlertItem & { resolvedAt: string })[]
}

// ---- 阶段4b：Jenkins 与审批 ----

export interface JenkinsStatus {
  enabled: boolean
  url: string
  user: string
}

export interface JenkinsJob {
  name: string
  url: string
  status: string
  color: string
  lastBuild?: { number: number; url: string; timestamp: number; result: string; duration: number; building?: boolean } | null
}

export interface JenkinsParam {
  name: string
  type: string // StringParameterDefinition | ChoiceParameterDefinition | ...
  defaultValue: string
  description?: string
  choices?: string[]
}

export interface ReleaseStatus {
  job: string
  phase: 'queued' | 'building' | 'verifying' | 'cancelling' | 'built' | 'success' | 'failure' | 'aborted' | 'unknown'
  detail?: string
  number?: number
  duration?: number
}

// ---- P7：有状态服务维护 ----

export interface PVCBinding {
  pvc: string
  capacity: string
  boundPV: string
  node: string
  mountedBy: string
  storageClass: string
}

export interface STSMaintPlan {
  namespace: string
  name: string
  kind: string
  replicas: number
  ready: number
  images: string[]
  pvcs: PVCBinding[]
  pods: string[]
  scaleZeroWarning: boolean
  blockers?: string[]
  warnings?: string[]
}

// ---- P8 插件 ----

export interface NacosInstanceInfo { id: string; version: string; url: string; console: string }
export interface NacosNamespace { namespaceId: string; namespaceName: string }
export interface NacosConfigItem { dataId: string; group: string; tenant?: string; appName?: string; type?: string }
export interface NacosConfigDetail { dataId: string; group: string; tenant: string; content: string }

export interface MiddlewareStatus {
  kind: string
  status: string
  detail: string
  version?: string
  addr: string
  latencyMs: number
}

export interface HarborRepo { name: string; pull_count: number; artifact_count: number; update_time: string }
export interface HarborTag { tag: string; digest: string; pushTime: string; pullTime: string }

// ---- P10：对外暴露地址 ----

export interface ExposedRow {
  aliasFor?: string
  accessType?: 'nodeport' | 'ingress'
  protocol?: 'TCP' | 'UDP' | 'HTTP' | 'HTTPS'
  workloads?: string[]
  name: string
  namespace: string
  group: 'frontend' | 'middleware' | 'backend' | 'platform'
  addresses: string[]
  servicePort: number
  nodePort: number
  clusterDNS: string
  note?: string
}
