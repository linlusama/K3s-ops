import {test} from 'node:test'
import assert from 'node:assert/strict'
import {workloadRuntimeHealth,applyFailedPodDeletion} from '../src/utils/podRuntime.ts'

const pod=(uid,overrides={})=>({uid,name:'api-0',namespace:'dev',phase:'Running',statusText:'CrashLoopBackOff',severity:'danger',ready:'0/1',deletable:true,...overrides})
const runtime=(overrides={})=>({uid:'workload-old',namespace:'dev',kind:'statefulset',name:'api',ready:0,desired:1,podTotal:1,podAttention:1,podFailed:1,podPending:0,podDeleting:0,pods:[pod('pod-old')],...overrides})

test('unready instances recover separately while healthy Deployments keep rolling restart',async()=>{
 const {podRestartMode}=await import('../src/utils/podRuntime.ts')
 for(const overrides of [{},{phase:'Pending',ready:'0/0'},{statusText:'NotReady',severity:'warning'},{phase:'Running',ready:'1/2'}]){
  assert.equal(podRestartMode('deployment','RollingUpdate',pod('old',overrides)),'recover')
 }
 const ready=pod('healthy',{ready:'1/1',severity:'ok',statusText:'Running'})
 assert.equal(podRestartMode('deployment','RollingUpdate',ready),'rolling')
 assert.equal(podRestartMode('deployment',undefined,ready),'rolling')
 assert.equal(podRestartMode('deployment','Recreate',ready),'instance')
 assert.equal(podRestartMode('statefulset','RollingUpdate',ready),'instance')
})

test('instance recovery clears previous rolling tracking and waits for real readiness',async()=>{
 const {applyPodMutation,reconcileRuntimeSnapshot}=await import('../src/utils/podRuntime.ts')
 const before=runtime({restartPending:true,restartTargetID:'old-round'})
 const accepted=applyPodMutation(before,{action:'restart',podUID:'pod-old',restartMode:'recover',state:'deleting'})
 assert.equal(accepted.restartTargetID,undefined)
 assert.equal(accepted.restartPending,true)
 assert.equal(accepted.pods[0].uid,'pod-old')
 const waiting=reconcileRuntimeSnapshot(runtime({podFailed:0,podPending:1}),accepted)
 assert.equal(waiting.restartPending,true)
 const recovered=reconcileRuntimeSnapshot(runtime({ready:1,podFailed:0,podAttention:0}),waiting)
 assert.equal(!!recovered.restartPending,false)
})

test('delete acknowledgement transitions through deleting and waiting without faking healthy replicas',()=>{
 const deleting=applyFailedPodDeletion(runtime(),{podUID:'pod-old',state:'deleting'})
 assert.equal(deleting.pods[0].statusText,'Terminating');assert.equal(deleting.pods[0].deletable,false)
 assert.deepEqual(workloadRuntimeHealth(deleting),{sev:'warning',text:'实例删除中'})
 const removed=applyFailedPodDeletion(deleting,{podUID:'pod-old',state:'deleted'})
 assert.equal(removed.pods.length,0);assert.equal(removed.podFailed,0);assert.equal(removed.ready,0)
 assert.deepEqual(workloadRuntimeHealth(removed),{sev:'warning',text:'等待实例创建'})
})

test('same-name StatefulSet replacement is preserved by UID and cannot be hidden by an old delete result',()=>{
 const replacement=runtime({pods:[pod('pod-new',{severity:'ok',ready:'1/1',deletable:false})],ready:1,podFailed:0,podAttention:0})
 const next=applyFailedPodDeletion(replacement,{podUID:'pod-old',state:'deleted'})
 assert.equal(next.pods[0].uid,'pod-new');assert.equal(next.ready,1);assert.equal(workloadRuntimeHealth(next).sev,'ok')
})

test('fresh post-delete readback supplies real pending, failed and recovered instance status',()=>{
 for(const [data,want] of [[runtime({podFailed:0,podPending:1}),'等待副本就绪'],[runtime(),'运行异常'],[runtime({ready:1,podFailed:0,podAttention:0}),'正常']]){
  const result=applyFailedPodDeletion(runtime(),{podUID:'pod-old',state:'deleted',runtime:data})
  assert.equal(result,data);assert.equal(workloadRuntimeHealth(result).text,want)
 }
 assert.notEqual(workloadRuntimeHealth(runtime({podTotal:0,podFailed:0,desired:0})).sev,'ok')
})

test('a readback for another workload or namespace cannot replace the current runtime',()=>{
 for(const foreign of [{uid:'new-controller'},{namespace:'test-b'},{name:'another-app'}]){
  const result=applyFailedPodDeletion(runtime(),{podUID:'pod-old',state:'deleted',runtime:runtime(foreign)})
  assert.equal(result.uid,'workload-old');assert.equal(result.namespace,'dev');assert.equal(result.name,'api')
 }
})

test('restart acknowledgement stays pending until the replacement is actually ready',async()=>{
 const {applyPodMutation,reconcileRuntimeSnapshot}=await import('../src/utils/podRuntime.ts')
 const ready=runtime({ready:1,podFailed:0,podAttention:0,pods:[pod('pod-old',{severity:'ok',ready:'1/1',restartable:true})]})
 const restarting=applyPodMutation(ready,{action:'restart',podUID:'pod-old',state:'deleting'})
 assert.equal(restarting.restartPending,true);assert.equal(restarting.pods[0].restartable,false)
 assert.equal(workloadRuntimeHealth(restarting).text,'实例重启中')
 const waiting=reconcileRuntimeSnapshot(runtime({ready:0,podTotal:0,podFailed:0,pods:[]}),restarting)
 assert.equal(workloadRuntimeHealth(waiting).text,'实例重启中')
 const recovered=reconcileRuntimeSnapshot(ready,waiting)
 assert.equal(recovered.restartPending,undefined);assert.equal(workloadRuntimeHealth(recovered).text,'正常')
 const failed=reconcileRuntimeSnapshot(runtime(),waiting)
 assert.equal(workloadRuntimeHealth(failed).text,'运行异常')
})

test('restart tracking cannot cross a controller replacement or another namespace',async()=>{
 const {reconcileRuntimeSnapshot}=await import('../src/utils/podRuntime.ts')
 for(const change of [{uid:'another-controller'},{namespace:'test-b'},{name:'another-app'}]){
  const next=reconcileRuntimeSnapshot(runtime({...change,podFailed:0}),runtime({restartPending:true}))
  assert.equal(next.restartPending,undefined)
 }
})

test('rolling restart does not remove the serving Pod or finish on the old ready count',async()=>{
 const {applyPodMutation,reconcileRuntimeSnapshot}=await import('../src/utils/podRuntime.ts')
 const before=runtime({kind:'deployment',ready:1,podFailed:0,podAttention:0,pods:[pod('pod-old',{severity:'ok',ready:'1/1'})]})
 const accepted=applyPodMutation(before,{action:'restart',state:'rolling',podUID:'pod-old',restartMode:'rolling',restartID:'round-2',runtime:{...before,rolloutID:'round-2',rolloutComplete:false}})
 assert.equal(accepted.pods[0].deleting,undefined)
 assert.equal(accepted.restartPending,true)
 assert.equal(accepted.restartTargetID,'round-2')
 const stale=reconcileRuntimeSnapshot({...before,rolloutID:'round-1',rolloutComplete:true},accepted)
 assert.equal(stale.restartPending,true)
 const stable=reconcileRuntimeSnapshot({...before,rolloutID:'round-2',rolloutComplete:false},stale)
 assert.equal(stable.restartPending,true)
 const draining=reconcileRuntimeSnapshot({...before,rolloutID:'round-2',rolloutComplete:true,podDeleting:1},stable)
 assert.equal(draining.restartPending,true)
 const finished=reconcileRuntimeSnapshot({...before,rolloutID:'round-2',rolloutComplete:true},stable)
 assert.equal(!!finished.restartPending,false)
 assert.equal(finished.pods[0].uid,'pod-old')
})


test('stopping overrides stale failed/ready counts and stays pending until all instances exit',()=>{
 assert.deepEqual(workloadRuntimeHealth(runtime({desired:0})),{sev:'warning',text:'停止中'})
 assert.deepEqual(workloadRuntimeHealth(runtime({desired:0,podTotal:0,pods:[]})),{sev:'unknown',text:'已停止'})
 assert.deepEqual(workloadRuntimeHealth({desired:0,ready:0,podTotal:0,podAttention:0}),{sev:'unknown',text:'已停止'})
})
test('accepted power operation preserves instance identity and previous replica count without inventing readiness',async()=>{
 const {applyWorkloadPower}=await import('../src/utils/podRuntime.ts')
 const before=runtime(),result={action:'stop',desired:0,resumeReplicas:3}
 const stopped=applyWorkloadPower(before,result)
 assert.equal(stopped.desired,0);assert.equal(stopped.resumeReplicas,3);assert.equal(stopped.pods,before.pods)
 assert.equal(workloadRuntimeHealth(stopped).text,'停止中')
 const resumed=applyWorkloadPower({...stopped,ready:0,podTotal:0,pods:[],podFailed:0},{action:'resume',desired:3,resumeReplicas:3})
 assert.equal(workloadRuntimeHealth(resumed).text,'等待实例创建');assert.equal(resumed.ready,0)
 const foreign=runtime({uid:'another'})
 assert.equal(applyWorkloadPower(before,{...result,runtime:foreign}).uid,before.uid)
})
