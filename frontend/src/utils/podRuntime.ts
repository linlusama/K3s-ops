import type {WorkloadRow,WorkloadDetail,FailedPodDeleteResult,WorkloadPowerResult,PodSummary} from '../api/types'

export type PodRestartMode='rolling'|'instance'|'recover'
export function podRestartMode(kind:string,strategy:string|undefined,pod:Pick<PodSummary,'phase'|'ready'|'severity'>):PodRestartMode{
 const counts=/^(\d+)\/(\d+)$/.exec(pod.ready)
 const ready=pod.phase==='Running'&&pod.severity==='ok'&&!!counts&&Number(counts[2])>0&&counts[1]===counts[2]
 if(!ready)return 'recover'
 return kind==='deployment'&&(!strategy||strategy==='RollingUpdate')?'rolling':'instance'
}

export function workloadRuntimeHealth(w:WorkloadRow):{sev:string;text:string}{
 if(w.desired===0)return w.podTotal>0?{sev:'warning',text:'停止中'}:{sev:'unknown',text:'已停止'}
 if(w.podFailed===undefined)return w.podAttention>0||w.ready<w.desired?{sev:'danger',text:'运行异常'}:{sev:'ok',text:'正常'}
 if(w.podFailed>0)return {sev:'danger',text:'运行异常'}
 if(w.restartPending)return {sev:'warning',text:'实例重启中'}
 if((w.podDeleting||0)>0)return {sev:'warning',text:'实例删除中'}
 if(w.podTotal===0)return {sev:'warning',text:'等待实例创建'}
 if((w.podPending||0)>0||w.ready<w.desired)return {sev:'warning',text:'等待副本就绪'}
 return {sev:'ok',text:'正常'}
}

export function applyPodMutation(current:WorkloadDetail,result:FailedPodDeleteResult):WorkloadDetail{
 const previous=result.action==='restart'?{...current,restartPending:true,restartTargetID:result.restartID||undefined}:current
 if(result.runtime&&sameWorkload(result.runtime,current))return reconcileRuntimeSnapshot(result.runtime,previous)
 if(result.state==='rolling')return previous
 // A delete acknowledgement without a fresh read must not fabricate healthy
 // replicas or remove a same-name replacement with a different UID.
 const pods=current.pods.flatMap(p=>p.uid!==result.podUID?[p]:result.state==='deleted'?[]:[{...p,deleting:true,deletable:false,restartable:false,severity:'warning' as const,statusText:'Terminating'}])
 const active=pods.filter(p=>!p.deleting),failed=active.filter(p=>p.severity==='danger').length,pending=active.filter(p=>p.severity==='warning').length
 return reconcileRuntimeSnapshot({...previous,pods,podTotal:pods.length,podFailed:failed,podPending:pending,podDeleting:pods.length-active.length,podAttention:failed+pending,ready:Math.min(current.ready,active.filter(p=>p.phase==='Running'&&p.ready.split('/')[0]===p.ready.split('/')[1]&&p.severity==='ok').length)},previous)
}

export const applyFailedPodDeletion=applyPodMutation
function sameWorkload(a:WorkloadRow,b:WorkloadRow){return a.uid===b.uid&&a.namespace===b.namespace&&a.kind===b.kind&&a.name===b.name}
export function reconcileRuntimeSnapshot(next:WorkloadDetail,previous?:WorkloadDetail|null):WorkloadDetail{
 const tracking=previous&&sameWorkload(next,previous)?previous:undefined
 const target=next.restartTargetID||tracking?.restartTargetID
 const pending=!!(next.restartPending||tracking?.restartPending)
 const restarting=pending&&(target?!(next.rolloutID===target&&next.rolloutComplete===true&&(next.podDeleting||0)===0):(next.ready<next.desired||(next.podDeleting||0)>0||(next.podPending||0)>0))
 return restarting?{...next,restartPending:true,...(target?{restartTargetID:target}:{})}:next.restartPending||next.restartTargetID?{...next,restartPending:false,restartTargetID:undefined}:next
}

export function runtimeRow(d:WorkloadDetail):WorkloadRow{
 const {applicationType,uid,kind,name,namespace,desired,ready,images,podTotal,podAttention,podFailed,podPending,podDeleting,restartPending,restartTargetID,rolloutID,rolloutComplete,labels,createdAt}=d
 return {...(applicationType?{applicationType}:{}),uid,kind,name,namespace,desired,ready,images,podTotal,podAttention,podFailed,podPending,podDeleting,restartPending,restartTargetID,rolloutID,rolloutComplete,labels,createdAt}
}

export function applyWorkloadPower(current:WorkloadDetail,result:WorkloadPowerResult):WorkloadDetail {
 if(result.runtime&&sameWorkload(result.runtime,current))return reconcileRuntimeSnapshot(result.runtime,current)
 return {...current,desired:result.desired,resumeReplicas:result.resumeReplicas,restartPending:false}
}
