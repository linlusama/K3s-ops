import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { releaseApi, releaseRequestID, type ReleaseRecord } from '../api/releases'
import { jenkinsApi } from '../api/endpoints'
import type { ReleaseStatus, JobStage } from '../api/types'

export interface TrackedRelease {jenkinsUrl?:string;commit?:string; branch?:string;parameters?:Record<string,string>; id: string; app: string; job: string; namespace: string; queueUrl: string; number: number; createdAt: string; status: ReleaseStatus; error: string; mode?:string; actor?:string; reason?:string; executionJob?:string; before?:ReleaseRecord['before']; after?:ReleaseRecord['after']; targetLabel?:string; targetDigest?:string; workloadImage?:string }
const key='k3sops_release_tracking_v1'
export const releaseActive=(r:Pick<TrackedRelease,'status'>)=>['queued','building','verifying','unknown','cancelling'].includes(r.status.phase)
export const releaseLabel=(phase:string,verified=false)=>({queued:'排队中',building:'执行中',verifying:'运行验证中',cancelling:'正在取消',built:'构建已完成',success:verified?'运行已验证':'构建成功',failure:verified?'发布失败':'构建失败',aborted:'已取消',unknown:'状态待同步'}[phase] || phase)
export function releaseStages(r:TrackedRelease):JobStage[]{
  const phase=r.status.phase,hasBuild=r.number>0
  if(r.workloadImage){
    return [
      {name:'镜像预检',state:'succeeded',detail:'目标镜像摘要和应用已确认'},
      {name:'Kubernetes 发布与验证',state:phase==='success'?'succeeded':phase==='failure'?'failed_verify':'executing',detail:r.status.detail||'正在核对目标镜像与副本状态'},
    ]
  }
  if(r.mode){
    const done=['success','built'].includes(phase),failed=phase==='failure'
    return [
      {name:'检查与提交',state:'succeeded',detail:r.mode==='rollback'?'目标镜像已确认':'发布目标已确认'},
      {name:'Jenkins 执行',state:done||phase==='verifying'?'succeeded':failed?'failed_execute':phase==='aborted'?'cancelled':['building','cancelling'].includes(phase)?'executing':'waiting',detail:r.number?`构建 #${r.number}`:'等待 Jenkins 分配构建'},
      {name:'运行验证',state:phase==='success'?'succeeded':['verifying','cancelling'].includes(phase)?'executing':phase==='aborted'?'cancelled':failed?'failed_verify':'waiting',detail:r.status.detail||'等待执行结果'},
    ] as JobStage[]
  }
  return [
    {name:'等待执行',state:hasBuild?'succeeded':phase==='queued'?'executing':phase==='aborted'?'cancelled':'unknown',detail:hasBuild?`已进入构建 #${r.number}`:phase==='queued'?(r.status.detail||'已进入 Jenkins 队列'):phase==='aborted'?'排队项已取消':'正在核对队列与构建历史'},
    {name:'构建与发布',state:phase==='building'?'executing':phase==='success'?'succeeded':phase==='failure'?'failed_execute':phase==='aborted'?'cancelled':phase==='unknown'?'unknown':'waiting',detail:r.status.detail||(phase==='success'?'构建成功，仍需验证运行状态':phase==='building'?'Jenkins 正在执行流水线':phase==='failure'?'构建失败，请查看 Jenkins 日志':phase==='aborted'?'任务已中止':phase==='unknown'?'状态同步中，可点击刷新状态重新核对':'等待 Jenkins 开始执行')},
  ]
}
export const useReleaseStore=defineStore('releases',()=>{
  const records=ref<TrackedRelease[]>([])
  // 只保存恢复跟踪所需的任务定位，不保存构建参数、密码或凭据。
  try {
    const saved: unknown=JSON.parse(sessionStorage.getItem(key)||'[]')
    if(Array.isArray(saved))records.value=saved.filter((r):r is TrackedRelease=>!!r&&typeof r.job==='string'&&typeof r.id==='string'&&typeof r.app==='string'&&typeof r.queueUrl==='string'&&typeof r.namespace==='string'&&typeof r.createdAt==='string'&&Number.isFinite(r.number)&&['queued','building','success','failure','aborted','unknown'].includes(r.status?.phase)).slice(0,20)
  } catch { /* 损坏状态不阻止页面加载 */ }
  const active=computed(()=>records.value.filter(releaseActive))
  const submitting=new Set<string>()
  const requests=new Map<string,{fingerprint:string;id:string}>()
  const revisions=new Map<string,number>(),cancelling=new Set<string>()
  const syncError=ref('')
  function accept(r:ReleaseRecord){revisions.set(r.id,(revisions.get(r.id)||0)+1);records.value=[{...r,error:''},...records.value.filter(v=>v.id!==r.id)];save()}
  const polling=ref(false)
  let sessionVersion=0
  let recordSequence=0
  function nextRecordId(){
    // 仅用作当前标签页的跟踪键，不是凭据或后端幂等键；兼容内网 HTTP。
    let id:string
    do{id=`release-${Date.now().toString(36)}-${++recordSequence}`}while(records.value.some(r=>r.id===id))
    return id
  }
  function save(){try{sessionStorage.setItem(key,JSON.stringify(records.value.filter(r=>!r.mode)))}catch{/* 存储不可用时保留内存状态 */}}
  function reset(){sessionVersion++;records.value=[];submitting.clear();requests.clear();revisions.clear();cancelling.clear();syncError.value='';try{sessionStorage.removeItem(key)}catch{/* 内存状态已经清空 */}}
  async function cancel(id:string){
    if(cancelling.has(id))return
    cancelling.add(id)
    const version=sessionVersion
    try{const record=await releaseApi.cancel(id);if(version===sessionVersion)accept(record);return record}
    finally{if(version===sessionVersion)cancelling.delete(id)}
  }
  function latest(job:string){return records.value.find(r=>r.job===job)}
  async function trigger(app:string,job:string,params:Record<string,string>,reason:string,namespace=''){
    if(submitting.has(job)||active.value.some(r=>r.job===job))throw new Error('该 Jenkins 任务仍在执行，请先查看当前状态。')
    submitting.add(job)
    const version=sessionVersion
    try{
      // 先完成本地初始化，避免 Jenkins 已受理后因浏览器 API 不兼容误报失败。
      const record:TrackedRelease={id:nextRecordId(),app,job,namespace:params.TEST_ENV||params.TARGET_ENV||namespace,queueUrl:'',number:0,createdAt:new Date().toISOString(),status:{job,phase:'queued'},error:''}
      const fingerprint=JSON.stringify({params,reason,namespace})
      let request=requests.get(job)
      if(!request||request.fingerprint!==fingerprint){request={fingerprint,id:releaseRequestID()};requests.set(job,request)}
      const response=await jenkinsApi.trigger(job,params,reason,request.id)
      if(version!==sessionVersion)throw new Error('Jenkins 已受理发布，但登录会话已结束。请重新登录后核对 Jenkins 任务，勿重复提交。')
      if('id' in response){accept(response);requests.delete(job);void poll();return response}
      record.queueUrl=response.queueUrl
      records.value=[record,...records.value].slice(0,20);save();void poll();return record
    }finally{if(version===sessionVersion)submitting.delete(job)}
  }
  async function poll(){
    if(polling.value)return
    polling.value=true
    const version=sessionVersion
    const knownIDs=new Set(records.value.map(r=>r.id))
    const versions=new Map(revisions)
    try{
      try{const rows=await releaseApi.list();if(version===sessionVersion){records.value=[...records.value.filter(r=>r.mode&&!knownIDs.has(r.id)&&!rows.some(v=>v.id===r.id)),...rows.map(r=>revisions.get(r.id)!==versions.get(r.id)?records.value.find(v=>v.id===r.id)||{...r,error:''}:{...r,error:''}),...records.value.filter(r=>!r.mode&&!rows.some(v=>v.job===r.job&&v.queueUrl===r.queueUrl))];syncError.value=''}}
      catch{if(version===sessionVersion)syncError.value='发布历史暂时无法同步，正在保留上次数据。'}
      await Promise.all(active.value.filter(r=>!r.mode).map(async r=>{try{const st=await jenkinsApi.releaseStatus(r.job,r.queueUrl,r.number);r.status=st;if(st.number)r.number=st.number;r.error=''}catch{r.error='暂时无法获取构建状态，自动刷新后重试。'}}))
      if(version===sessionVersion)save()
    }finally{polling.value=false}
  }
  return{records,active,latest,trigger,cancel,poll,polling,reset,accept,syncError}
})
