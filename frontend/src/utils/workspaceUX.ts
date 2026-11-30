import type {JenkinsParam} from '../api/types'
import type {LogFieldFilter} from '../api/observability'
import {logTimeOptions,type LogRange} from './logTimeRange.ts'
import {canAccessPage} from './configurationCenter.ts'

export const workspaceNavigation=[
 {id:'daily',label:'日常工作',collapsible:false,items:[
  {path:'/overview',label:'工作台',icon:'overview'},
  {path:'/applications',label:'应用与发布',icon:'layers'},
  {path:'/observability',label:'监控与排障',icon:'activity'},
  {path:'/operations',label:'任务记录',icon:'branch'},
  {path:'/entries',label:'访问与连接',icon:'grid'},
  {path:'/config',label:'配置中心',icon:'settings'},
 ]},
 {id:'resources',label:'集群资源',collapsible:true,items:[
  {path:'/environments',label:'环境管理',icon:'grid'},
  {path:'/namespaces',label:'命名空间',icon:'layers'},
  {path:'/workloads',label:'工作负载',icon:'box'},
  {path:'/nodes',label:'节点与容量',icon:'server'},
  {path:'/network',label:'服务与网络',icon:'network'},
  {path:'/ingresses',label:'网关路由',icon:'globe'},
  {path:'/storage',label:'存储与数据',icon:'database'},
 ]},
 {id:'administration',label:'平台管理',collapsible:true,items:[
  {path:'/operations?tab=audit',label:'操作审计',icon:'shield'},
  {path:'/settings',label:'平台设置',icon:'settings'},
  {path:'/access',label:'账号与权限',icon:'shield'},
 ]},
]
export function visibleNavigation(permissions:readonly string[]){return workspaceNavigation.map(group=>({...group,items:group.items.filter(item=>canAccessPage(item.path.split('?')[0]!,permissions)&&(!item.path.includes('?tab=audit')||permissions.includes('audit.read')))})).filter(group=>group.items.length)}
export function navigationActive(path:string,currentPath:string,tab:unknown){
 if(path==='/operations?tab=audit')return currentPath==='/operations'&&tab==='audit'
 if(path==='/operations'&&tab==='audit')return false
 return currentPath===path||currentPath.startsWith(path+'/')
}
export function contextMode(path:string){
 if(['/nodes','/access','/environments','/namespaces','/forbidden','/search'].includes(path))return 'cluster'
 if(['/storage','/config','/overview'].includes(path))return 'environment'
 if(path==='/settings')return 'business'
 if(path==='/mcp')return 'personal'
 return 'business-environment'
}
export interface LogNavigation {namespace:string;name?:string;kind?:string;pod?:string;keyword?:string;traceId?:string;start?:string;end?:string;range?:string;environment?:string;business?:string;fromTrace?:boolean;container?:string;level?:string;fields?:LogFieldFilter[];previous?:boolean;contextOnly?:boolean}
export function logLocation(target:LogNavigation){
 const query:Record<string,string>={tab:'logs',ns:target.namespace,range:target.range||'1h',environment:target.environment||'',business:target.business||'',run:'1'}
 if(target.kind&&target.name)query.source=`${target.namespace}/${target.kind.toLowerCase()}/${target.name}`
 if(target.pod)query.pod=target.pod
 if(target.keyword)query.keyword=target.keyword.slice(0,256)
 if(target.traceId)query.traceId=target.traceId
 if(target.start)query.logStart=target.start
 if(target.end)query.logEnd=target.end
 if(target.fromTrace)query.fromTrace='1'
 if(target.contextOnly)query.logMode='context'
 if(target.container)query.container=target.container
 if(target.level)query.level=target.level
 if(target.previous)query.previous='1'
 if(target.fields?.length)query.fields=JSON.stringify(target.fields)
 if(target.range)query.logRange=target.range
 return {path:'/observability',query}
}
export function queryText(value:unknown,max=256){return typeof value==='string'&&value.length<=max?value:''}
export function logTargetFromQuery(query:Record<string,unknown>){
 const target:{source:string;pod:string;keyword:string;level:string;run:boolean;traceId?:string;start?:string;end?:string;error?:string;fromTrace?:boolean;container?:string;previous?:boolean;fields?:LogFieldFilter[];range?:LogRange;contextOnly?:boolean}={source:queryText(query.source,800),pod:queryText(query.pod,253),keyword:queryText(query.keyword),level:typeof query.level==='string'&&['ERROR','WARN','INFO','DEBUG','TRACE','FATAL','UNKNOWN'].includes(query.level)?query.level:'',run:query.run==='1'}
 if(query.traceId!==undefined){const id=queryText(query.traceId);if(!id||/[\r\n\0]/.test(id)){target.error='Trace ID 无效，请重新选择调用链路。';target.run=false}else target.traceId=id}
 if(query.logStart!==undefined||query.logEnd!==undefined){
  const start=queryText(query.logStart,40),end=queryText(query.logEnd,40),a=Date.parse(start),b=Date.parse(end)
  if(!Number.isFinite(a)||!Number.isFinite(b)||a>=b||b-a>7*86400000){target.error='链路日志的时间范围无效，请重新选择起止时间。';target.run=false}
  else{target.start=new Date(a).toISOString();target.end=new Date(b).toISOString()}
 }
 if(query.fromTrace==='1')target.fromTrace=true
 if(query.logMode==='context'){if(!target.fromTrace||!target.traceId||!target.start||!target.end||!target.pod){target.error='调用时段日志缺少原实例或调用时间，请从链路重新打开。';target.run=false}else target.contextOnly=true}
 if(query.logRange!==undefined){const range=queryText(query.logRange,10);if(logTimeOptions.some(o=>o.value===range))target.range=range as LogRange;else{target.error='日志时间范围无效，请重新选择。';target.run=false}}
 if(target.range==='custom'&&(!target.start||!target.end)){target.error='自定义日志范围缺少起止时间，请重新选择。';target.run=false}
 if(query.container!==undefined&&query.container!==''){const container=queryText(query.container,63);if(!/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(container)){target.error='日志容器无效，请重新选择。';target.run=false}else target.container=container}
 if(query.previous!==undefined){if(typeof query.previous!=='string'||!['0','1','false','true'].includes(query.previous)){target.error='日志运行记录无效，请重新选择。';target.run=false}else if(query.previous==='1'||query.previous==='true')target.previous=true}
 if(target.fromTrace&&query.pod!==undefined&&!target.pod){target.error='链路的原实例参数无效，请重新打开。';target.run=false}
 if(query.fields!==undefined){try{const fields=JSON.parse(queryText(query.fields,8192));if(!Array.isArray(fields)||fields.length>6||fields.some(f=>!f||typeof f.key!=='string'||f.key.length>128||!['equals','notEquals','contains','exists'].includes(f.operator)||typeof f.value!=='string'||f.value.length>256))throw Error();target.fields=fields}catch{target.error='日志字段条件无效，请重新选择。';target.run=false}}
 return target
}
export function instanceKey(instance:{ns:string;wl:{kind:string;name:string}}){return `${instance.ns}/${instance.wl.kind}/${instance.wl.name}`}

/** Keep an application release on the explicitly selected environment instance. */
export function releaseParametersForInstance(params:JenkinsParam[],namespace:string){
 const definitions=params.map(p=>({...p,choices:p.choices?.filter(c=>c.toUpperCase()!=='ROLLBACK')}))
 const mismatch=definitions.find(p=>['TEST_ENV','TARGET_ENV'].includes(p.name)&&namespace&&p.choices?.length&&!p.choices.includes(namespace))
 return {unsupportedParameter:mismatch?.name,params:definitions.map(p=>namespace&&['TEST_ENV','TARGET_ENV'].includes(p.name)?{...p,defaultValue:namespace,choices:p.choices?.length?[namespace]:undefined}:p)}
}
