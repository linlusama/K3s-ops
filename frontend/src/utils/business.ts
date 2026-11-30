import type { CatalogEntry } from '../api/types'

export const businessGroups = [
  { id:'common', name:'公共服务', code:'COMMON', description:'统一账户、消息与共享服务' },
  { id:'cyan', name:'Cyan · 课程', code:'CYAN', description:'课程相关业务与应用' },
  { id:'gold', name:'Gold · 商城', code:'GOLD', description:'商城相关业务与应用' },
  { id:'orange', name:'Orange · 门户', code:'ORANGE', description:'门户与 OEM 业务' },
  { id:'red', name:'Red · 服务台', code:'RED', description:'服务台相关业务与应用' },
  { id:'educhain', name:'Educhain · 教育', code:'EDUCHAIN', description:'教育业务与关联 CUI 套件' },
  { id:'cui', name:'CUI', code:'CUI', description:'会话、连接与消息套件' },
  { id:'learning', name:'学习中心', code:'LEARNING', description:'学习中心前端与服务' },
  { id:'study', name:'Study · 学习', code:'STUDY', description:'学习相关业务与应用' },
  { id:'distribution', name:'分销业务', code:'DISTRIBUTION', description:'ADMS 前端与服务' },
  { id:'python', name:'Python / AI', code:'PYTHON', description:'Python 与 AI 服务' },
  { id:'middleware', name:'基础组件', code:'INFRA', description:'数据库、缓存与中间件' },
  { id:'platform', name:'集群平台', code:'PLATFORM', description:'集群与运维平台资源' },
  { id:'unassigned', name:'待归类', code:'UNASSIGNED', description:'在应用列表点击“调整分组”指定业务归属' },
]
const folders:Record<string,string>={common:'common',public:'common',groupaccount:'common',courseapp:'cyan',shopapp:'gold',portalapp:'orange',supportapp:'red',educhain:'educhain',cui:'cui',learningcenter:'learning',demo:'study',distribution:'distribution',python:'python'}
export function businessMeta(id:string){return businessGroups.find(g=>g.id===id)||{id,name:id,code:id.toUpperCase(),description:'自定义业务分组'}}
export function businessFromJob(job=''){return folders[job.split('/')[0]!.toLowerCase()]||''}
// Registry projects are deliberately not ownership evidence: many unrelated apps share portalapp.
export function resolveBusiness(entry:Partial<CatalogEntry>|undefined,name=''):string{
  if(entry?.businessGroup)return entry.businessGroup
  const jobGroup=businessFromJob(entry?.jenkinsJob)
  if(jobGroup)return jobGroup
  const n=(name||entry?.name||'').toLowerCase()
  if(/^(mysql|redis|nacos|xxl-job|xxljob|elasticsearch|etcd|mongodb|clickhouse|milvus|tempo|minio|kafka|rabbitmq|rocketmq|zookeeper)(-|$)/.test(n))return 'middleware'
  if(/(^|-)(postgres|postgresql)(-|$)/.test(n))return 'middleware'
  if(/^(paddleocr|tesseract)(-|$)/.test(n))return 'python'
  if(/^(skywalking|prometheus|grafana|alertmanager|loki|otel)(-|$)/.test(n))return 'platform'
  if(/^cui-edu(-|$)/.test(n))return 'educhain'
  const prefixes:[RegExp,string][]=[[/^(courseapp|course-app)(-|$)/,'cyan'],[/^(shopapp|shop-app)(-|$)/,'gold'],[/^(orange|oem)(-|$)/,'orange'],[/^(supportapp|support-app)(-|$)/,'red'],[/^(educhain|edu-chain)(-|$)/,'educhain'],[/^cui(-|$)/,'cui'],[/^(learningcenter|learning-center)(-|$)/,'learning'],[/^(studyapp|study-app)(-|$)/,'study'],[/^adms(-|$)/,'distribution'],[/^(groupcenter|group-center|user-center|message-center)(-|$)/,'common'],[/^(k3s-ops|coredns|traefik|metrics-server|local-path)(-|$)/,'platform']]
  return prefixes.find(([re])=>re.test(n))?.[1]||'unassigned'
}
export function catalogKey(ns:string,kind:string,name:string){return `${ns}/${kind}/${name}`}
export function relatedBusiness(entries:CatalogEntry[],namespace:string,names:string[]):string{
  const groups=new Set(names.map(target=>{
    const parts=target.split('/'),name=parts.at(-1)||'',kind=parts.length>1?parts.at(-2):undefined
    const hits=entries.filter(e=>(!namespace||e.namespace===namespace)&&e.name===name&&(!kind||e.kind===kind))
    const ids=new Set(hits.map(e=>resolveBusiness(e)))
    return ids.size===1?[...ids][0]!:ids.size>1?'common':resolveBusiness(undefined,name)
  }))
  return groups.size===1?[...groups][0]!:groups.size>1?'common':'unassigned'
}
export interface BusinessSummary { id:string; count:number; attention:number; linked?:number }
export function summarizeBusinesses<T>(rows:T[],group:(row:T)=>string,attention:(row:T)=>boolean=()=>false,linked?:(row:T)=>boolean):BusinessSummary[]{
  const map=new Map<string,BusinessSummary>()
  for(const row of rows){const id=group(row)||'unassigned';if(!map.has(id))map.set(id,{id,count:0,attention:0,...(linked?{linked:0}:{})});const s=map.get(id)!;s.count++;if(attention(row))s.attention++;if(linked?.(row))s.linked!++}
  const rank=(id:string)=>{const i=businessGroups.findIndex(g=>g.id===id);return i<0?businessGroups.length:i}
  return [...map.values()].sort((a,b)=>rank(a.id)-rank(b.id)||a.id.localeCompare(b.id))
}
export function pageWindow<T>(rows:T[],page:number,size=20){const pages=Math.max(1,Math.ceil(rows.length/size)),current=Math.max(1,Math.min(page,pages));return{items:rows.slice((current-1)*size,current*size),page:current,pages,start:rows.length?(current-1)*size+1:0,end:Math.min(current*size,rows.length)}}
