import type {TraceEndpoint,TraceSpan} from '../api/observability'

export type EndpointCategory='business'|'health'|'task'|'other'
export type SpanCategory='http'|'health'|'rpc'|'database'|'cache'|'message'|'task'|'internal'
export const endpointCategories=[{id:'business',label:'业务接口'},{id:'health',label:'健康检查'},{id:'task',label:'后台任务'},{id:'other',label:'其他入口'}] as const
export const spanCategoryLabels:Record<SpanCategory,string>={http:'HTTP 请求',health:'健康检查',rpc:'RPC 调用',database:'数据库',cache:'缓存',message:'消息',task:'后台任务',internal:'内部调用'}

export function endpointIdentity(name:string){
 const clean=name.split(/[?#]/,1)[0]||name,http=clean.match(/^(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|TRACE|CONNECT)\s*:?\s*(\/.*)$/i)
 const isHTTP=!!http||clean.startsWith('/'),method=http?.[1]?.toUpperCase()||(isHTTP?'HTTP':''),path=http?.[2]||clean
 const health=isHTTP&&/^\/(?:actuator(?:\/|$)|health(?:z)?\/?$|ready(?:z)?\/?$|live(?:z)?\/?$|metrics\/?$|prometheus\/?$)/i.test(path)
 if(isHTTP){const parts=path.split('/').filter(Boolean),module=parts.length?'/'+parts.slice(0,2).join('/'):'根路径';return {category:(health?'health':'business') as EndpointCategory,kind:health?'health':'http',method,title:path,module}}
 if(/quartz|xxl[-_.]?job|scheduled|scheduler|^job[/:]|^task[/:]/i.test(clean))return {category:'task' as EndpointCategory,kind:'task',method:'JOB',title:clean,module:'调度任务'}
 const rpc=clean.match(/(?:^|\/)((?:[A-Za-z_$][\w$]*\.)+)([A-Za-z_$][\w$]*)\.([^/]+\([^)]*\))$/)
 if(rpc)return {category:'business' as EndpointCategory,kind:'rpc',method:'RPC',title:rpc[3]||clean,module:rpc[2]||'RPC 服务'}
 return {category:'other' as EndpointCategory,kind:'internal',method:'其他',title:clean,module:'其他入口'}
}
export function endpointGroups(endpoints:TraceEndpoint[],category:EndpointCategory|'all',keyword=''){
 const query=keyword.trim().toLowerCase(),groups=new Map<string,{name:string;items:{endpoint:TraceEndpoint;identity:ReturnType<typeof endpointIdentity>}[]}>()
 for(const endpoint of endpoints){const identity=endpointIdentity(endpoint.name);if(category!=='all'&&identity.category!==category||query&&!endpoint.name.toLowerCase().includes(query))continue
  const key=identity.module,list=groups.get(key)||{name:key,items:[]};list.items.push({endpoint,identity});groups.set(key,list)
 }
 return [...groups.values()].sort((a,b)=>a.name.localeCompare(b.name)).map(g=>({...g,items:g.items.sort((a,b)=>a.endpoint.name.localeCompare(b.endpoint.name))}))
}
export function spanCategory(span:Pick<TraceSpan,'endpointName'|'component'|'layer'>):SpanCategory{
 const endpoint=endpointIdentity(span.endpointName)
 if(endpoint.kind==='health'||endpoint.kind==='task')return endpoint.kind
 const layer=(span.layer||'').toLowerCase(),component=(span.component||'').toLowerCase()
 if(layer==='http'||/tomcat|springmvc|netty.http/.test(component))return 'http'
 if(layer==='rpcframework'||/dubbo|grpc|thrift/.test(component)||endpoint.kind==='rpc')return 'rpc'
 if(layer==='database'||/jdbc|mysql|postgres|hikaricp|mongodb|oracle/.test(component))return 'database'
 if(layer==='cache'||/redis|lettuce|jedis|redisson|memcached|ehcache/.test(component))return 'cache'
 if(layer==='mq'||/kafka|rabbitmq|rocketmq|pulsar|activemq/.test(component))return 'message'
 return 'internal'
}

export function requestSpanKey(span:TraceSpan){return span.segmentId+'/'+span.spanId}
export function hasRequestParameters(span:TraceSpan){return !!span.request&&(!!span.request.body||span.request.parameters.length>0)}
// Request inspection has its own selection: an error in a DB span must not hide
// the HTTP/RPC entry's input, and the current service wins among captured inputs.
export function requestSpans(spans:TraceSpan[],agentName:string){
 return spans.filter(s=>!!s.request).map((span,index)=>({span,index,rank:(hasRequestParameters(span)?0:100)+(span.serviceCode===agentName?0:10)+(span.type==='Entry'?0:2)+(span.request?.body?0:1)})).sort((a,b)=>a.rank-b.rank||a.index-b.index).map(v=>v.span)
}
