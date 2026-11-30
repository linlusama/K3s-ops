import type {LogEntry} from '../api/observability'
export const logLevels=['ERROR','WARN','INFO','DEBUG','TRACE','FATAL','UNKNOWN'] as const
export function logLevel(value:string){const v=value.toUpperCase();return v==='WARNING'?'WARN':logLevels.includes(v as typeof logLevels[number])?v:'UNKNOWN'}
export function logFieldValue(entry:LogEntry,key:string):string{
 if(key==='traceId')return entry.fields?.traceId||entry.fields?.trace_id||entry.fields?.TraceID||entry.fields?.['trace.id']||''
 if(['namespace','workload','pod','container','level'].includes(key))return String(entry[key as 'namespace']||'')
 return entry.fields?.[key]??''
}
export function logFieldSummary(entries:LogEntry[]){
 const keys=new Set(['level','namespace','workload','pod','container','traceId',...entries.flatMap(e=>Object.keys(e.fields||{}))])
 return [...keys].map(key=>{const count=entries.filter(e=>logFieldValue(e,key)!=='').length;return {key,count,percent:entries.length?Math.round(count/entries.length*100):0}}).filter(f=>f.count>0).sort((a,b)=>b.count-a.count||a.key.localeCompare(b.key))
}
export interface LogBucket {time:number;error:number;warn:number;info:number;other:number;total:number}
export function logHistogram(entries:LogEntry[],count=48){
 const valid=entries.map(entry=>({entry,time:Date.parse(entry.timestamp)})).filter(x=>Number.isFinite(x.time));if(!valid.length)return {buckets:[] as LogBucket[],start:0,end:0,max:0,timed:0}
 const times=valid.map(x=>x.time);let start=Math.min(...times),end=Math.max(...times)
 if(start===end){start-=1000;end+=1000}
 const size=Math.max(1,Math.min(64,Math.floor(count)||1)),buckets:LogBucket[]=Array.from({length:size},(_,i)=>({time:start+(end-start)*i/size,error:0,warn:0,info:0,other:0,total:0}))
 for(const {entry,time} of valid){const i=Math.min(size-1,Math.max(0,Math.floor((time-start)/(end-start)*size))),b=buckets[i]!,level=logLevel(entry.level);b.total++;if(level==='ERROR'||level==='FATAL')b.error++;else if(level==='WARN')b.warn++;else if(level==='INFO')b.info++;else b.other++}
 return {buckets,start,end,max:Math.max(...buckets.map(b=>b.total)),timed:valid.length}
}
export function logTimestamp(value:string){
 const d=new Date(value);if(!value||!Number.isFinite(d.getTime()))return '无时间'
 const p=(n:number)=>String(n).padStart(2,'0');return `${p(d.getMonth()+1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${String(d.getMilliseconds()).padStart(3,'0')}`
}
/** Axis positions match the actual returned-record time extent, in the browser's local zone. */
export function logHistogramTicks(start:number,end:number,count=7){
 if(!Number.isFinite(start)||!Number.isFinite(end)||end<=start)return []
 const size=Math.max(2,Math.min(9,Math.floor(count)||7)),first=new Date(start),last=new Date(end)
 const date=first.toDateString()!==last.toDateString(),seconds=end-start<3600000,p=(value:number)=>String(value).padStart(2,'0')
 return Array.from({length:size},(_,i)=>{
  const time=start+(end-start)*i/(size-1),d=new Date(time)
  const label=(date?`${p(d.getMonth()+1)}-${p(d.getDate())} `:'')+`${p(d.getHours())}:${p(d.getMinutes())}`+(seconds?`:${p(d.getSeconds())}`:'')
  return {time,percent:100*i/(size-1),label,datetime:d.toISOString(),full:logTimestamp(d.toISOString())}
 })
}
