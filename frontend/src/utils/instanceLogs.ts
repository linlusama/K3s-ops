import {logTimeOptions,logTimeSelection,type LogRange} from './logTimeRange.ts'
import type {LogEntry,LogQueryOptions,LogQueryResult} from '../api/observability'

export interface InstanceLogSelection {container?:string;range?:LogRange;start?:string;end?:string;previous?:boolean;tailLines?:number}
export interface InstanceLogNavigation extends InstanceLogSelection {namespace:string;pod:string;environment?:string;business?:string}

export function instanceLogLocation(target:InstanceLogNavigation){
 const query:Record<string,string>={tab:'logs',logView:'instance',ns:target.namespace,pod:target.pod,logRange:target.range||'1h',environment:target.environment||'',business:target.business||''}
 if(target.container)query.container=target.container
 if(target.start)query.logStart=target.start
 if(target.end)query.logEnd=target.end
 if(target.previous)query.previous='1'
 if(target.tailLines)query.tailLines=String(target.tailLines)
 return {path:'/observability',query}
}

export function instanceLogTargetFromQuery(query:Record<string,unknown>):{target?:InstanceLogNavigation;error:string}{
 const text=(v:unknown,max:number)=>typeof v==='string'&&v.length<=max?v:''
 const namespace=text(query.ns,63),pod=text(query.pod,253),container=text(query.container,63)
 const label=/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/,dns=/^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$/
 if(!label.test(namespace)||!dns.test(pod)||!pod.split('.').every(part=>label.test(part)))return {error:'实例日志目标无效，请从原实例重新打开。'}
 if(query.container!==undefined&&(!container||!label.test(container)))return {error:'目标容器无效，请从原日志记录重新打开。'}
 const range=query.logRange===undefined?'1h':text(query.logRange,10)
 if(!logTimeOptions.some(o=>o.value===range))return {error:'实例日志的时间范围无效，请重新选择。'}
 if(query.previous!==undefined&&(typeof query.previous!=='string'||!['0','1','true','false',''].includes(query.previous)))return {error:'实例日志的运行记录参数无效，请重新打开。'}
 const previous=query.previous==='1'||query.previous==='true'
 const tailLines=query.tailLines===undefined?undefined:Number(query.tailLines)
 if(query.tailLines!==undefined&&(typeof query.tailLines!=='string'||![100,500,2000,5000].includes(tailLines!)))return {error:'实例日志行数无效，请重新选择。'}
 let start=text(query.logStart,40),end=text(query.logEnd,40)
 if(range==='custom'){
  const result=logTimeSelection('custom',start,end)
  if(result.error)return {error:result.error}
  start=result.value!.start!;end=result.value!.end!
 }else if(query.logStart!==undefined||query.logEnd!==undefined)return {error:'固定起止时间必须使用自定义日志范围。'}
 return {target:{namespace,pod,container,range:range as LogRange,previous,...(tailLines?{tailLines}:{}),...(range==='custom'?{start,end}:{})},error:''}
}

/** Use the record and the successful query snapshot, never a subsequently edited form. */
export function instanceLogForRecord(entry:Pick<LogEntry,'namespace'|'pod'|'container'>&Partial<Pick<LogEntry,'timestamp'>>,options:Pick<LogQueryOptions,'range'|'start'|'end'|'previous'>,result:Pick<LogQueryResult,'timeWindow'|'queriedAt'>):InstanceLogNavigation{
 const target:InstanceLogNavigation={namespace:entry.namespace,pod:entry.pod,container:entry.container,previous:options.previous,range:options.range||'1h'}
 let start=result.timeWindow?.start||options.start,end=result.timeWindow?.end||options.end||result.queriedAt
 // A seven-day scan can finish seconds after its relative start was resolved.
 // Keep a valid seven-day window containing the selected record in that case.
 const maxWindow=7*86400000
 if(target.range==='7d'&&start&&end&&Date.parse(end)-Date.parse(start)>maxWindow){
  const recordTime=Date.parse(entry.timestamp||'')
  if(Number.isFinite(recordTime)&&recordTime<Date.parse(end)-maxWindow)end=new Date(Date.parse(start)+maxWindow).toISOString()
  else start=new Date(Date.parse(end)-maxWindow).toISOString()
 }
 if(target.range!=='all'&&start&&end&&Number.isFinite(Date.parse(start))&&Number.isFinite(Date.parse(end))){target.range='custom';target.start=start;target.end=end}
 return target
}
