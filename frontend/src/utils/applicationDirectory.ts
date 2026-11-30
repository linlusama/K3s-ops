import type {WorkloadRow} from '../api/types'
import type {ApplicationRecord} from '../api/appdeploy'
import {workloadRuntimeHealth} from './podRuntime.ts'

export interface ApplicationInstance {env:string;ns:string;wl:WorkloadRow;creation?:ApplicationRecord;runtime?:'missing'|'unavailable'}
export interface ApplicationGroup {name:string;key?:string;instances:ApplicationInstance[]}
const target=(ns:string,kind:string,name:string)=>`${ns}/${kind}/${name}`

// The same logical application can belong to different businesses in different
// namespaces. Keep each ownership partition independently selectable.
export function partitionApplicationBusinesses(groups:ApplicationGroup[],business:(i:ApplicationInstance)=>string):ApplicationGroup[]{
 return groups.flatMap(g=>{const partitions=new Map<string,ApplicationInstance[]>();for(const i of g.instances){const id=business(i);if(!partitions.has(id))partitions.set(id,[]);partitions.get(id)!.push(i)}return [...partitions].map(([id,instances])=>({name:g.name,key:JSON.stringify([g.name,id]),instances}))})
}

// A creation record is not a running workload. Keep its lifecycle alongside the
// resource identity, so zero Pods can never accidentally be displayed as healthy.
export function applicationDirectory(instances:ApplicationInstance[],records:ApplicationRecord[],namespaces:Map<string,string>,unavailable=new Set<string>()):ApplicationGroup[]{
 const groups=new Map<string,ApplicationGroup>(),seen=new Map<string,ApplicationInstance>()
 function add(name:string,i:ApplicationInstance){if(!groups.has(name))groups.set(name,{name,instances:[]});groups.get(name)!.instances.push(i);seen.set(target(i.ns,i.wl.kind,i.wl.name),i)}
 for(const instance of instances){const i={...instance};add(i.wl.labels?.['app.kubernetes.io/name']||i.wl.labels?.app||i.wl.name,i)}
 for(const record of records){
  if(!namespaces.has(record.namespace))continue
  const key=target(record.namespace,record.kind,record.name),existing=seen.get(key)
  if(existing){existing.creation=record;continue}
  add(record.name,{env:namespaces.get(record.namespace)!,ns:record.namespace,runtime:unavailable.has(record.namespace)?'unavailable':'missing',creation:record,wl:{applicationType:record.applicationType,kind:record.kind,name:record.name,namespace:record.namespace,desired:0,ready:0,images:[],podTotal:0,podAttention:0,createdAt:record.createdAt}})
 }
 return [...groups.values()].sort((a,b)=>a.name.localeCompare(b.name))
}

export function creationHealth(i:ApplicationInstance):{sev:string;text:string}|null{
 if(!i.runtime)return null
 if(i.runtime==='unavailable')return {sev:'warning',text:'运行状态未获取'}
 const r=i.creation
 if(!r)return {sev:'unknown',text:'尚未部署'}
 if(['failed_preflight','failed_execute','failed_verify','partial'].includes(r.state))return {sev:'danger',text:r.type==='application-config'?'配置更新失败':'创建失败'}
 if(r.state==='cancelled')return {sev:'unknown',text:'创建已取消'}
 if(r.state==='cancelling')return {sev:'warning',text:'正在取消发布'}
 if(r.state==='succeeded')return r.publish?{sev:'danger',text:'工作负载缺失'}:{sev:'unknown',text:'待首次部署'}
 return {sev:'warning',text:r.state==='verifying'?'正在验证':r.type==='application-config'?'配置更新中':'创建中'}
}

export function applicationHealth(g:ApplicationGroup):{sev:string;text:string}{
 const statuses=g.instances.map(i=>{
  const missing=creationHealth(i);if(missing)return missing
  const current=workloadRuntimeHealth(i.wl);if(current.sev!=='ok')return current
  // Terminal task results describe their own attempt. Current runtime health
  // comes from the workload; failures remain visible as separate task notices.
  if(i.creation&&!['succeeded','cancelled','failed_verify','failed_execute','failed_preflight','partial'].includes(i.creation.state)){
   if(i.creation.state==='cancelling')return {sev:'warning',text:'正在取消发布'}
   return {sev:'warning',text:'部署验证中'}
  }
  return {sev:'ok',text:'正常'}
 })
 for(const sev of ['danger','warning','unknown']){const hit=statuses.find(s=>s.sev===sev);if(hit)return hit}
 return {sev:'ok',text:'正常'}
}

// A later verified deployment is distinct from current Pod health. Healthy Pods
// alone do not prove that a failed creation or business verification recovered.
export function historicalDeployment(i:ApplicationInstance):boolean{
 const r=i.creation
 if(i.runtime||!r||r.type==='application-config'||!['failed_verify','failed_execute','failed_preflight','partial'].includes(r.state))return false
 const digest=(image:string)=>image.match(/^(.*)@sha256:([a-f0-9]{64})$/)
 const verified=r.verifiedDeployment
 if(verified&&Number.isFinite(Date.parse(verified.verifiedAt))&&Date.parse(verified.verifiedAt)>Date.parse(r.updatedAt)&&digest(verified.image)&&i.wl.images.length&&i.wl.images.every(image=>image===verified.image))return true
 const previous=digest(r.image||'')
 if(!previous||!i.wl.images.length)return false
 return i.wl.images.every(image=>{const current=digest(image);return !!current&&current[1]===previous[1]&&current[2]!==previous[2]})
}

export function historicalFailure(g:ApplicationGroup):ApplicationRecord|undefined{
 return g.instances.find(historicalDeployment)?.creation
}

export function creationFailure(g:ApplicationGroup):ApplicationRecord|undefined{
 return g.instances.filter(i=>!i.runtime).map(i=>i.creation).filter((r):r is ApplicationRecord=>!!r&&r.type!=='application-config'&&['failed_preflight','failed_execute','failed_verify','partial'].includes(r.state)).sort((a,b)=>b.updatedAt.localeCompare(a.updatedAt))[0]
}

function configurationFailureFor(i:ApplicationInstance):ApplicationRecord|undefined{
 const r=i.creation
 return !i.runtime&&r?.type==='application-config'&&['failed_preflight','failed_execute','failed_verify','partial'].includes(r.state)?r:undefined
}

export function configurationFailure(g:ApplicationGroup):ApplicationRecord|undefined{
 return g.instances.map(configurationFailureFor).filter((r):r is ApplicationRecord=>!!r).sort((a,b)=>b.updatedAt.localeCompare(a.updatedAt))[0]
}

export function pendingCreation(g:ApplicationGroup):ApplicationRecord|undefined{
 return g.instances.filter(i=>i.runtime).map(i=>i.creation).filter((r):r is ApplicationRecord=>!!r).sort((a,b)=>b.createdAt.localeCompare(a.createdAt))[0]
}
