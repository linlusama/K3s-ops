import type {LogRange} from '../utils/logTimeRange'
import { api,get,getToken,HttpError } from './http'
import type { EventSummary, PodSummary, TimelineHour } from './types'

export type ObservationRange = '1h' | '6h' | '24h' | '7d'
export interface ObservationScope { ns?: string; environment?: string; business?: string; range: ObservationRange }
export interface LogFieldFilter { key: string; operator: 'equals' | 'contains' | 'notEquals' | 'exists'; value: string }
export interface LogSource { key: string; namespace: string; kind: string; name: string; business: string; pods: {name: string; containers: string[]}[] }
export interface LogEntry { id: string; timestamp: string; namespace: string; workload: string; pod: string; container: string; level: string; message: string; raw: string; fields: Record<string,string>; line: number; endLine: number; before: string[]; after: string[]; truncated: boolean }
export interface LogQueryOptions { source: string; pod: string; container: string; keyword: string; traceId?:string; level: string; fields: LogFieldFilter[]; previous: boolean; range?:LogRange; start?:string; end?:string }
export interface LogQueryResult { entries: LogEntry[]; matched: number; scannedLines: number; sources: number; successfulSources: number; warnings: string[]; complete?:boolean; scanMode?:'timeWindow'; scanLimited: boolean; resultLimited: boolean; range: LogRange; timeWindow?:{range:LogRange;start?:string;end?:string}; previous: boolean; queriedAt: string }
export interface ObservedService {
  key: string; id: string; name: string; displayName: string; namespace: string; kind: string; business: string
  agentName: string; instrumented: boolean; reporting: boolean; ready: number; desired: number
  pods: {name: string; node: string; ready: string; status: string}[]
  cpm: number | null; latency: number | null; successRate: number | null
  p95?: number | null; p99?: number | null; qps?: number | null
}
export interface ObservedAlarm {
  id: string; source: 'SkyWalking' | 'Kubernetes'; title: string; detail: string; severity: string
  namespace: string; name: string; kind: string; business: string; serviceId: string; since: string; resolvedAt?: string; occurrences?: number
}
export interface ObservationOverview {
  alerts: ObservedAlarm[]; events: EventSummary[]; eventCount: number; timeline: TimelineHour[]
  topPods: {pod: PodSummary; kind: string; workload: string; metricsAvailable: boolean}[]
  metricsAvailable: boolean; sampledAt: string; updatedAt: string; range: ObservationRange
}
export interface SkywalkingServices {
  available: boolean; services: ObservedService[]; warnings: string[]; range: ObservationRange; timezone: string; updatedAt: string
}
export interface TopologyNode { id: string; name: string; type: string; isReal: boolean }
export interface TopologyCall { id: string; source: string; target: string }
export interface ServiceObservation {
  service: ObservedService; trends: Record<string, [number, number][]>; warnings: string[]
  topology: {nodes: TopologyNode[]; calls: TopologyCall[]}; range: ObservationRange
}
export interface BasicTrace { segmentId: string; endpointNames: string[]; duration: number; start: string; isError: boolean; traceIds: string[] }
export interface TraceEndpoint {id:string;name:string}
export interface EndpointMetrics {cpm:number|null;latency:number|null;p95:number|null;p99:number|null;qps:number|null;successRate:number|null}
export interface TraceRequest {
 method?:string;url?:string;statusCode?:string
 parameters:{name:string;value:string;source:string;redacted:boolean}[]
 parameterState:'captured'|'notCaptured'|'incomplete'
 body?:string;bodySource?:'decoded-argument';bodyFormat?:'json'|'form'|'text';bodyState:'captured'|'notCaptured'|'unavailable'|'tooLarge';truncated:boolean
}
export interface TraceSpan {
  traceId: string; segmentId: string; spanId: number; parentSpanId: number
  refs: {parentSegmentId: string; parentSpanId: number}[]; serviceCode: string; serviceInstanceName: string
  startTime: number; endTime: number; endpointName: string; type: string; peer: string; component: string; isError: boolean
  tags: {key: string; value: string}[];layer?:string;request?:TraceRequest
}
export interface TraceDetail { traceId: string; spans: TraceSpan[]; redacted: boolean }
const base = '/api/v1/clusters/k3s-main'
function query(scope: ObservationScope, extra: Record<string, string | number> = {}) {
  const q = new URLSearchParams()
  Object.entries({...scope,...extra}).forEach(([k,v])=>{if(v!==undefined&&v!=='')q.set(k,String(v))})
  return '?'+q
}
export const observationApi = {
  logSources: (s: ObservationScope) => get<{sources: LogSource[]}>(base+'/observability/log-sources'+query(s)),
  logs: (s: ObservationScope, options: LogQueryOptions,signal?:AbortSignal) => api<LogQueryResult>(base+'/observability/logs'+query(s,{...options,previous:String(options.previous),fields:JSON.stringify(options.fields)}),{signal}).then(r=>r.data),
  /** 导出日志文件（附件下载）；鉴权走 Bearer 头，因此不能直接用链接地址。 */
  logExport: async (s: ObservationScope, options: LogQueryOptions, signal?: AbortSignal): Promise<{blob: Blob; filename: string}> => {
    const headers: Record<string,string> = {Accept: 'text/plain'}
    const token = getToken()
    if (token) headers.Authorization = `Bearer ${token}`
    let resp: Response
    try {
      resp = await fetch(base+'/observability/logs/export'+query(s,{...options,previous:String(options.previous),fields:JSON.stringify(options.fields||[])}),{headers,signal})
    } catch {
      throw new HttpError(0, '网络错误：无法连接平台后端')
    }
    if (!resp.ok) {
      let message = `导出失败（HTTP ${resp.status}）`
      try {
        const data = await resp.json() as {error?:{message?:string}}
        if (data?.error?.message) message = data.error.message
      } catch { /* 非 JSON 错误体，保留默认提示 */ }
      throw new HttpError(resp.status, message)
    }
    const disposition = resp.headers.get('Content-Disposition') || ''
    const encoded = disposition.match(/filename\*=UTF-8''([^;]+)/i)
    const plain = disposition.match(/filename="?([^";]+)"?/i)
    const filename = encoded?.[1] ? decodeURIComponent(encoded[1]) : plain?.[1] || 'logs.txt'
    return {blob: await resp.blob(), filename}
  },
  overview: (s: ObservationScope) => get<ObservationOverview>(base+'/observability/overview'+query(s)),
  services: (s: ObservationScope) => get<SkywalkingServices>(base+'/skywalking/services'+query(s)),
  service: (s: ObservationScope, service: string) => get<ServiceObservation>(base+'/skywalking/service'+query(s,{service})),
  endpoints: (s:ObservationScope,service:string,keyword='')=>get<{endpoints:TraceEndpoint[];mayHaveMore:boolean}>(base+'/skywalking/endpoints'+query(s,{service,keyword})),
  endpointMetrics:(s:ObservationScope,service:string,endpoints:string[],signal?:AbortSignal)=>api<{metrics:Record<string,EndpointMetrics>;warnings:string[]}>(base+'/skywalking/endpoint-metrics'+query(s,{service}),{method:'POST',body:JSON.stringify({endpoints}),signal}).then(r=>r.data),
  traces: (s: ObservationScope, service: string, options: {state: string; order: string; page: number; minDuration?: number;endpoint?:string;cursor?:number}) =>
    get<{traces: BasicTrace[]; page: number; hasMore: boolean;nextCursor:number|null;scanLimited:boolean}>(base+'/skywalking/traces'+query(s,{service,...options} as Record<string,string|number>)),
  trace: (s: ObservationScope, service: string, traceId: string) => get<TraceDetail>(base+'/skywalking/trace'+query(s,{service,traceId})),
  alarms: (s: ObservationScope) => get<{alarms: ObservedAlarm[]; mayHaveMore: boolean}>(base+'/skywalking/alarms'+query(s)),
}
