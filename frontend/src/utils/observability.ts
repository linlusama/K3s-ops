import type { ObservedAlarm, ObservedService, TraceSpan } from '../api/observability'
import type {LogNavigation} from './workspaceUX'

// Keep the opaque trace identifier and a small, absolute interval together.
// A historical trace must not accidentally search only the last hour's logs.
export function traceLogTarget(traceId:string,service:ObservedService,timing?:{startTime:number;endTime:number;serviceInstanceName?:string},now=Date.now()):LogNavigation{
 const target:LogNavigation={namespace:service.namespace,kind:service.kind,name:service.name,business:service.business,traceId,fromTrace:true}
 const instance=timing?.serviceInstanceName
 if(instance&&(/^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$/.test(instance)&&instance.length<=253||service.pods.some(p=>p.name===instance)))target.pod=instance
 if(timing&&Number.isFinite(timing.startTime)&&Number.isFinite(timing.endTime)&&timing.startTime>0&&timing.endTime>=timing.startTime&&timing.startTime<now){
  const a=timing.startTime-120000,b=Math.min(now,Math.max(timing.endTime+120000,a+1000))
  if(b>a&&b-a<=7*86400000){target.start=new Date(a).toISOString();target.end=new Date(b).toISOString()}
 }
 return target
}

export function serviceAttention(s: ObservedService) { return s.ready < s.desired || s.successRate !== null && s.successRate < 99 }
export function serviceState(s: ObservedService, available = true): {severity: 'ok'|'warning'|'danger'|'unknown'; label: string} {
  if(s.ready < s.desired) return {severity:s.ready===0&&s.desired>0?'danger':'warning', label:'副本未就绪'}
  if(!available) return {severity:'unknown', label:'采集不可用'}
  if(!s.reporting) return {severity:'unknown', label:s.instrumented?'等待上报':'未接入链路'}
  if(s.successRate!==null&&s.successRate<99) return {severity:'warning',label:'存在失败请求'}
  if(s.cpm===null) return {severity:'unknown',label:'暂无请求样本'}
  return {severity:'ok',label:'已上报'}
}
export function mergeObservationAlarms(k8s: ObservedAlarm[], apm: ObservedAlarm[]) {
  const unique = new Map([...k8s,...apm].map(a=>[a.source+'/'+a.id,a]))
  return [...unique.values()].sort((a,b)=>Number(!!a.resolvedAt)-Number(!!b.resolvedAt)||(a.severity==='danger'?0:1)-(b.severity==='danger'?0:1)||Date.parse(b.since)-Date.parse(a.since))
}

// Segment-local IDs can repeat. Cross-process parentage uses the segment reference.
export function traceWaterfall(spans: TraceSpan[]) {
  const valid=spans.filter(s=>Number.isFinite(s.startTime)&&Number.isFinite(s.endTime)&&s.endTime>=s.startTime)
  if(!valid.length)return {start:0,duration:0,rows:[] as {span:TraceSpan;depth:number;offset:number;width:number}[]}
  const start=Math.min(...valid.map(s=>s.startTime)),end=Math.max(...valid.map(s=>s.endTime)),duration=Math.max(1,end-start)
  const key=(s:TraceSpan)=>s.segmentId+'/'+s.spanId
  const byId=new Map(valid.map(s=>[key(s),s])),children=new Map<string,TraceSpan[]>(),roots:TraceSpan[]=[]
  for(const s of valid){const ref=s.refs?.[0],parent=s.parentSpanId>=0?s.segmentId+'/'+s.parentSpanId:ref?ref.parentSegmentId+'/'+ref.parentSpanId:''
    if(parent&&parent!==key(s)&&byId.has(parent)){const list=children.get(parent)||[];list.push(s);children.set(parent,list)}else roots.push(s)}
  const rows:{span:TraceSpan;depth:number;offset:number;width:number}[]=[],seen=new Set<string>()
  function add(s:TraceSpan,depth:number){if(seen.has(key(s)))return;seen.add(key(s));rows.push({span:s,depth:Math.min(depth,12),offset:(s.startTime-start)/duration*100,width:(s.endTime-s.startTime)/duration*100});for(const c of (children.get(key(s))||[]).sort((a,b)=>a.startTime-b.startTime))add(c,depth+1)}
  roots.sort((a,b)=>a.startTime-b.startTime).forEach(s=>add(s,0));valid.forEach(s=>add(s,0))
  return {start,duration,rows}
}
export function metricText(value: number | null | undefined, unit = '') { return value===null||value===undefined||!Number.isFinite(value)?'—':new Intl.NumberFormat('zh-CN',{maximumFractionDigits:2}).format(value)+unit }
