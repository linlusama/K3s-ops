<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {useRouter} from 'vue-router'
import type {ApplicationInstance} from '../../utils/applicationDirectory'
import {applicationInstanceKey,applicationJobFinished} from '../../utils/applicationManagement'
import {applicationManagementApi,type ApplicationIdentity,type ApplicationRemovalPlan,type ApplicationBusiness} from '../../api/applicationManagement'
import {jobApi} from '../../api/endpoints'
import {releaseRequestID} from '../../api/releases'
import {HttpError} from '../../api/http'
import type {Job} from '../../api/types'
import {useAuthStore} from '../../stores/auth'
import {toast} from '../../utils/toast'
import DetailDrawer from './DetailDrawer.vue'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'
import JobProgress from './JobProgress.vue'
import ApplicationMigrationDrawer from './ApplicationMigrationDrawer.vue'
import ApplicationBusinessEditor from './ApplicationBusinessEditor.vue'

const props=defineProps<{instances:ApplicationInstance[]}>()
const emit=defineEmits<{close:[];updated:[business?:string]}>()
const auth=useAuthStore(),router=useRouter()
const choices=computed(()=>props.instances.filter(i=>['deployment','statefulset'].includes(i.wl.kind)))
const key=ref(choices.value.length===1?applicationInstanceKey(choices.value[0]!):'')
const target=computed(()=>{const i=choices.value.find(i=>applicationInstanceKey(i)===key.value);return i?{namespace:i.ns,kind:i.wl.kind,name:i.wl.name}:null})
const options=computed(()=>choices.value.map(i=>({value:applicationInstanceKey(i),label:`${i.ns} · ${i.wl.name}`,description:i.wl.kind})))
const businessEditor=ref<InstanceType<typeof ApplicationBusinessEditor>|null>(null)
const mode=ref(auth.can('applications.rename')?'rename':auth.can('catalog.write')?'business':auth.can('applications.delete')?'delete':'migrate')
const identity=ref<ApplicationIdentity|null>(null),name=ref(''),reason=ref(''),confirmation=ref(''),error=ref('')
const busy=ref(false),loading=ref(false),plan=ref<ApplicationRemovalPlan|null>(null)
const requestId=ref(''),jobId=ref(''),job=ref<Job|null>(null),uncertain=ref(false)
const confirmationText=computed(()=>target.value?`${target.value.namespace}/${target.value.name}`:'')
const finished=computed(()=>!!job.value&&applicationJobFinished(job.value.state))
const cleanupResources=computed(()=>{
 const rows=[...(plan.value?.resources||[])],pipeline=plan.value?.pipeline
 if(pipeline&&pipeline.action!=='absent')rows.push({kind:'Jenkins',name:pipeline.job,action:pipeline.action,reason:pipeline.reason,uid:''})
 return rows
})
const toDelete=computed(()=>cleanupResources.value.filter(r=>r.action==='delete'))
const toKeep=computed(()=>cleanupResources.value.filter(r=>r.action==='retain'))
const locked=computed(()=>busy.value||!!jobId.value||uncertain.value||!!businessEditor.value?.saving)
let version=0,timer:ReturnType<typeof setTimeout>|undefined,disposed=false
function resetPlan(){plan.value=null;confirmation.value='';requestId.value=''}
watch([reason,key],resetPlan,{flush:'sync'})
async function loadIdentity(){
 const current=++version;identity.value=null;error.value='';name.value=''
 if(!target.value){loading.value=false;return}
 loading.value=true
 try{const v=await applicationManagementApi.identity(target.value);if(current===version&&!disposed){identity.value=v;name.value=v.displayName||''}}
 catch(e){if(current===version&&!disposed)error.value=(e as Error).message}
 finally{if(current===version&&!disposed)loading.value=false}
}
watch(key,()=>{reason.value='';job.value=null;jobId.value='';uncertain.value=false;void loadIdentity()},{immediate:true})
async function saveName(){
 if(!target.value||!identity.value||busy.value)return
 busy.value=true;error.value=''
 try{identity.value=await applicationManagementApi.rename(target.value,name.value.trim(),identity.value.revision);name.value=identity.value.displayName;emit('updated');toast('业务名称已保存');emit('close')}
 catch(e){error.value=(e as Error).message}
 finally{busy.value=false}
}
async function preview(){
 if(!target.value||busy.value)return
 busy.value=true;error.value='';resetPlan()
 const current=version,savedReason=reason.value
 try{const p=await applicationManagementApi.plan(target.value,savedReason.trim());if(current===version&&reason.value===savedReason&&!disposed){plan.value=p;requestId.value=releaseRequestID()}}
 catch(e){if(!disposed)error.value=(e as Error).message}
 finally{if(!disposed)busy.value=false}
}
async function poll(){
 if(disposed||!jobId.value)return
 try{const next=await jobApi.detail(jobId.value);if(disposed)return;job.value=next;error.value='';if(applicationJobFinished(next.state)){emit('updated');return}}
 catch(e){if(!disposed)error.value='任务状态暂未获取：'+(e as Error).message}
 if(!disposed)timer=setTimeout(poll,2500)
}
async function remove(){
 if(!target.value||!plan.value||busy.value||confirmation.value!==confirmationText.value)return
 busy.value=true;error.value=''
 try{
  const result=await applicationManagementApi.remove(target.value,{reason:plan.value.reason,fingerprint:plan.value.fingerprint,requestId:requestId.value,confirmation:confirmation.value})
  jobId.value=result.jobId;uncertain.value=false;await poll()
 }catch(e){
  error.value=(e as Error).message
  // Preserve the same idempotency key until the server confirms whether it accepted the request.
  uncertain.value=!(e instanceof HttpError)||e.code===0||e.code>=500
  if(e instanceof HttpError&&e.code===409)resetPlan()
 }finally{busy.value=false}
}
function backFromMigration(){if(auth.can('applications.rename'))mode.value='rename';else if(auth.can('catalog.write'))mode.value='business';else if(auth.can('applications.delete'))mode.value='delete';else emit('close')}
function close(){if(!busy.value&&!businessEditor.value?.saving)emit('close')}
function businessSaved(result:ApplicationBusiness){emit('updated',result.business);emit('close')}
function openTask(){const id=jobId.value;emit('close');void router.push({path:'/operations',query:{job:id}})}
onUnmounted(()=>{disposed=true;version++;if(timer)clearTimeout(timer)})
</script>

<template>
 <ApplicationMigrationDrawer v-if="mode==='migrate'&&target" :target="target" :display-name="identity?.displayName" @back="backFromMigration" @close="emit('close')" @updated="emit('updated')"/>
 <DetailDrawer v-else open title="管理业务应用" :subtitle="identity ? `${identity.namespace} · ${identity.kind}/${identity.name}` : '选择本次操作的环境实例'" @close="close">
  <div class="management-form">
   <label class="field"><span>当前环境实例</span><OpsSelect v-model="key" :options="options" label="选择要管理的环境实例" placeholder="请选择环境与应用" :disabled="locked"/></label>
   <p v-if="!key" class="help">先选择具体环境，名称和业务归属按环境实例分别保存。</p>
   <nav v-if="!jobId" class="segmented" aria-label="应用管理方式">
    <button v-if="auth.can('applications.rename')" :aria-pressed="mode==='rename'" :disabled="locked" @click="mode='rename';error=''">修改展示名称</button>
    <button v-if="auth.can('catalog.write')" :aria-pressed="mode==='business'" :disabled="locked" @click="mode='business';error=''">业务归属</button>
    <button v-if="auth.can('applications.migrate')" :aria-pressed="false" :disabled="locked||!identity" @click="mode='migrate';error=''">迁移资源名称</button>
    <button v-if="auth.can('applications.delete')" :aria-pressed="mode==='delete'" :disabled="locked" @click="mode='delete';error=''">删除应用</button>
   </nav>
   <p v-if="loading" class="help" role="status">正在核对应用信息…</p>
   <div v-if="error" class="message error" role="alert">{{error}}<button v-if="!identity&&!loading&&target" class="btn" @click="loadIdentity">重新加载</button></div>
   <template v-if="identity&&!jobId">
    <template v-if="mode==='rename'">
     <label class="field"><span>业务名称</span><input v-model="name" :disabled="busy" maxlength="80" :placeholder="identity.name" aria-label="业务名称"/><small>最多 80 个字符；留空恢复资源名称。</small></label>
     <div class="identity-card"><OpsIcon name="box" :size="19"/><div><strong>{{name.trim()||identity.name}}</strong><code>{{identity.name}}</code><small>{{identity.namespace}} · {{identity.kind}}</small></div></div>
     <p class="help">仅设置业务展示名称。需要修改 Deployment、Service 和 Pod 名称前缀时，请选择“迁移资源名称”。</p>
    </template>
    <ApplicationBusinessEditor v-else-if="mode==='business'&&target" ref="businessEditor" :target="target" @saved="businessSaved"/>
    <template v-else-if="mode==='delete'">
     <div class="message"><OpsIcon name="circle" :size="18"/><span>删除当前环境的应用、专属入口及平台自动生成的专属 Jenkins 流水线。数据、配置、镜像和平台操作记录保留。</span></div>
     <label class="field"><span>删除原因</span><textarea v-model="reason" rows="3" maxlength="1200" placeholder="例如：服务下线，入口已迁移" :disabled="locked"/><small>记录到变更任务和操作日志。</small></label>
     <template v-if="plan">
      <section class="review"><h3>本次删除 <span>{{toDelete.length}} 项</span></h3><p class="help">应用登记与业务关联将同步清理。{{!toDelete.length?'运行资源和专属流水线已不存在。':''}}</p><ul><li v-for="r in toDelete" :key="r.kind+r.name"><span class="resource-kind">{{r.kind}}</span><div><code>{{r.name}}</code><small v-if="r.kind==='Jenkins'">{{r.reason}}</small></div></li></ul></section>
      <section v-if="toKeep.length" class="review"><h3>保留的关联资源 <span>{{toKeep.length}} 项</span></h3><ul><li v-for="r in toKeep" :key="r.kind+r.name"><span class="resource-kind">{{r.kind}}</span><div><code>{{r.name}}</code><small>{{r.reason}}</small></div></li></ul></section>
      <section class="retained"><h3><OpsIcon name="check" :size="16"/>保留的资源</h3><ul><li v-for="item in plan.preserved" :key="item">{{item}}</li></ul></section>
      <ul class="warnings"><li v-for="item in plan.warnings" :key="item">{{item}}</li></ul>
      <label class="field confirm"><span>输入 <code>{{confirmationText}}</code> 确认</span><input v-model="confirmation" :disabled="locked" autocomplete="off" spellcheck="false" aria-label="删除确认" :placeholder="confirmationText"/></label>
     </template>
     <p v-if="uncertain" class="message" role="status">尚未收到提交结果。请点击“确认提交结果”，使用同一请求核对，避免重复发起。</p>
    </template>
   </template>
   <section v-if="jobId" class="task-result" aria-live="polite">
    <div class="result-heading"><OpsIcon :name="job?.state==='succeeded'?'check':finished?'alert':'loader'" :class="{'is-spinning':!finished}" :size="23"/><h3>{{job?.state==='succeeded'?'应用已删除':finished?'删除需要核对':'正在删除应用'}}</h3></div>
    <p class="help">{{job?.result||'已提交删除任务，正在核对资源回收结果。'}}</p>
    <JobProgress v-if="job?.stages" :stages="job.stages"/>
    <p class="help task-help">{{finished?'任务已结束，操作记录保留在“变更任务”。':'关闭窗口后任务继续执行，可在“变更任务”查看结果。'}}</p>
    <code class="task-id">{{jobId}}</code>
   </section>
  </div>
  <template #footer>
   <button class="btn" :disabled="busy||businessEditor?.saving" @click="close">{{jobId?'关闭':'取消'}}</button>
   <button v-if="jobId&&auth.can('page.operations')" class="btn primary" @click="openTask">查看变更任务<OpsIcon name="right" :size="15"/></button>
   <button v-else-if="!jobId&&mode==='business'" class="btn primary" :disabled="!businessEditor?.canSave" @click="businessEditor?.save()">{{businessEditor?.saving?'正在保存…':'保存归属'}}</button>
   <button v-else-if="!jobId&&mode==='rename'" class="btn primary" :disabled="!identity||busy||name.trim()===(identity?.displayName||'')" @click="saveName">{{busy?'正在保存…':'保存名称'}}</button>
   <button v-else-if="!jobId&&!plan" class="btn primary" :disabled="!identity||busy||reason.trim().length<2" @click="preview">{{busy?'正在核对…':'核对删除范围'}}</button>
   <button v-else-if="!jobId" class="btn danger" :disabled="busy||confirmation!==confirmationText" @click="remove">{{busy?'正在提交…':uncertain?'确认提交结果':'确认删除应用'}}</button>
  </template>
 </DetailDrawer>
</template>

<style scoped>
.management-form{display:grid;gap:22px}.field{display:grid;gap:9px;font-size:14px;font-weight:550;min-width:0}.field input,.field textarea{width:100%;min-height:44px;padding:11px 13px;border:1px solid var(--control-border);border-radius:9px;background:var(--panel);font:inherit;font-weight:400;color:var(--text-1);box-sizing:border-box}.field textarea{resize:vertical;line-height:1.7}.field small,.help{font-weight:400;font-size:13px;color:var(--text-2);line-height:1.8;margin:0}.field:deep(.ops-select){display:flex;width:100%}.segmented{justify-self:start;flex-wrap:wrap;max-width:100%;gap:3px}.segmented button{white-space:nowrap}.identity-card{display:flex;align-items:flex-start;gap:13px;padding:18px;border:1px solid var(--border);border-radius:12px;background:var(--bg)}.identity-card div{display:grid;gap:7px;min-width:0}.identity-card strong{font-size:17px}.identity-card small,.identity-card code{font-size:12px;color:var(--text-2)}code,.identity-card strong{overflow-wrap:anywhere}.message{display:flex;align-items:flex-start;gap:10px;padding:14px 16px;border-radius:10px;background:var(--surface-subtle);font-size:13px;line-height:1.8}.message svg{flex-shrink:0;margin-top:3px}.message.error{display:block;background:var(--danger-weak);color:var(--danger)}.message .btn{margin-top:8px}.review{border:1px solid var(--border);border-radius:12px;overflow:hidden}.review h3{padding:14px 16px;margin:0;background:var(--bg);font-size:14px;border-bottom:1px solid var(--border)}h3 span{font-size:12px;font-weight:400;color:var(--text-2);margin-left:8px}.review ul{list-style:none;margin:0;padding:0}.review li{display:flex;align-items:baseline;gap:12px;padding:13px 16px;border-bottom:1px solid var(--border);font-size:13px}.review li:last-child{border:0}.review li>div{min-width:0}.review .help{padding:14px 16px}.resource-kind{font-size:11px;min-width:74px;color:var(--text-2)}.review small{display:block;font-size:12px;color:var(--text-2);margin-top:5px}.retained h3{display:flex;align-items:center;gap:7px;color:var(--ok);font-size:14px;margin:0}.retained ul,.warnings{padding-left:20px;margin:9px 0 0;font-size:13px;line-height:1.9;color:var(--text-2)}.warnings{margin:0}.confirm{padding-top:20px;border-top:1px solid var(--border)}.confirm code{font-size:12px}.result-heading{display:flex;gap:10px;align-items:center}.result-heading h3{font-size:20px;margin:0}.result-heading+p{margin-top:16px}.task-help{margin-top:28px}.task-id{display:block;margin-top:7px;font-size:12px;color:var(--text-2)}.btn.danger{background:var(--danger);color:var(--on-danger);border-color:var(--danger)}button.btn.danger:hover:not(:disabled){background:var(--danger);color:var(--on-danger);border-color:var(--danger);filter:brightness(.93)}
</style>
