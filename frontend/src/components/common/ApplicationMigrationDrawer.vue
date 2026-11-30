<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {useRouter} from 'vue-router'
import {applicationManagementApi,type ApplicationTarget,type ApplicationMigrationPlan} from '../../api/applicationManagement'
import {jobApi} from '../../api/endpoints'
import {HttpError} from '../../api/http'
import {releaseRequestID} from '../../api/releases'
import {applicationJobFinished} from '../../utils/applicationManagement'
import type {Job} from '../../api/types'
import {useAuthStore} from '../../stores/auth'
import DetailDrawer from './DetailDrawer.vue'
import JobProgress from './JobProgress.vue'
import OpsIcon from './OpsIcon.vue'

const props=defineProps<{target:ApplicationTarget;displayName?:string}>()
const emit=defineEmits<{close:[];back:[];updated:[]}>()
const auth=useAuthStore(),router=useRouter()
const suggestedName=props.displayName||''
const newName=ref(suggestedName.length<=50&&/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(suggestedName)&&suggestedName!==props.target.name?suggestedName:''),displayName=ref(props.displayName||''),reason=ref(''),keepAliases=ref(true),confirmation=ref('')
const plan=ref<ApplicationMigrationPlan|null>(null),busy=ref(false),error=ref(''),uncertain=ref(false),requestId=ref(''),jobId=ref(''),job=ref<Job|null>(null)
const validName=computed(()=>newName.value.length<=50&&/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(newName.value)&&newName.value!==props.target.name)
const confirmationText=computed(()=>`${props.target.namespace}/${props.target.name} -> ${newName.value}`)
const terminal=computed(()=>!!job.value&&applicationJobFinished(job.value.state))
const locked=computed(()=>busy.value||uncertain.value||!!jobId.value)
const actions:Record<string,string>={'create-verify-replace':'创建并验证后替换',recreate:'由新 Deployment 自动创建',create:'创建新入口','create-switch':'创建并切换路由','compatibility-alias':'保留旧地址并转向新 Pod','delete-after-switch':'切换后回收旧入口','update-deployment-target':'原任务部署目标同步到新名称',move:'迁移业务台账'}
let disposed=false,timer:ReturnType<typeof setTimeout>|undefined
watch([newName,displayName,reason,keepAliases],()=>{plan.value=null;confirmation.value='';requestId.value='';error.value=''}, {flush:'sync'})
async function preview(){
 if(!validName.value||busy.value)return
 busy.value=true;error.value='';plan.value=null
 try{plan.value=await applicationManagementApi.migrationPlan(props.target,{newName:newName.value,displayName:displayName.value.trim(),keepAliases:keepAliases.value,reason:reason.value.trim()});requestId.value=releaseRequestID()}
 catch(e){error.value=(e as Error).message}finally{busy.value=false}
}
async function poll(){
 if(disposed||!jobId.value)return
 try{const result=await jobApi.detail(jobId.value);if(disposed)return;job.value=result;error.value='';if(applicationJobFinished(result.state)){emit('updated');return}}
 catch(e){if(!disposed)error.value='任务状态暂未获取：'+(e as Error).message}
 if(!disposed)timer=setTimeout(poll,2500)
}
async function submit(){
 if(!plan.value||busy.value||confirmation.value!==confirmationText.value)return
 busy.value=true;error.value=''
 try{const result=await applicationManagementApi.migrate(props.target,{newName:plan.value.newName,displayName:plan.value.displayName,keepAliases:plan.value.keepAliases,reason:plan.value.reason,fingerprint:plan.value.fingerprint,requestId:requestId.value,confirmation:confirmation.value});jobId.value=result.jobId;uncertain.value=false;await poll()}
 catch(e){error.value=(e as Error).message;uncertain.value=!(e instanceof HttpError)||e.code===0||e.code>=500;if(e instanceof HttpError&&e.code===409){plan.value=null;confirmation.value=''}}finally{busy.value=false}
}
function close(){if(!busy.value)emit('close')}
function task(){const id=jobId.value;emit('close');void router.push({path:'/operations',query:{job:id}})}
onUnmounted(()=>{disposed=true;if(timer)clearTimeout(timer)})
</script>
<template>
 <DetailDrawer open title="迁移资源名称" :subtitle="`${target.namespace} · ${target.kind}/${target.name}`" @close="close">
  <div class="migration-form">
   <div v-if="error" class="message error" role="alert">{{error}}</div>
   <template v-if="!jobId">
    <p class="help">新建并验证新名称的 Deployment、Pod 和入口，随后更新发布目标并回收旧资源。</p>
    <label class="field"><span>新资源名称</span><input v-model="newName" :disabled="locked" maxlength="50" spellcheck="false" autocomplete="off" :placeholder="target.name+'-new'" aria-label="新资源名称"/><small>小写字母、数字和连字符，最多 50 位。Pod 将使用此前缀。</small></label>
    <div class="identity-preview"><span>{{target.name}}</span><OpsIcon name="right" :size="16"/><strong>{{newName||'新资源名称'}}</strong><small>Deployment / Service / Pod 前缀</small></div>
    <label class="field"><span>业务展示名称 <small>可选</small></span><input v-model="displayName" :disabled="locked" maxlength="80" :placeholder="newName||target.name" aria-label="迁移后的业务展示名称"/></label>
    <label class="alias-choice"><input v-model="keepAliases" type="checkbox" :disabled="locked"/><span><strong>保留旧 Service 兼容入口</strong><small>旧 DNS 与 NodePort 继续访问新 Pod；新 Service 会获得独立地址。取消勾选后，旧入口会在切换后回收。</small></span></label>
    <label class="field"><span>迁移原因</span><textarea v-model="reason" :disabled="locked" maxlength="1200" rows="3" placeholder="说明资源改名的原因" aria-label="迁移原因"/></label>
    <template v-if="plan">
     <section class="review"><h3>迁移范围 <span>{{plan.identity.namespace}}</span></h3><ol><li v-for="(change,i) in plan.changes" :key="i"><span class="kind">{{change.kind}}</span><div><code>{{change.before}}</code><template v-if="change.after!==change.before"><span class="arrow">→</span><code>{{change.after}}</code></template><small>{{actions[change.action]||change.action}}</small></div></li></ol></section>
     <ul class="notes"><li v-for="warning in plan.warnings" :key="warning">{{warning}}</li></ul>
     <label class="field confirm"><span>输入以下内容确认迁移</span><code>{{confirmationText}}</code><input v-model="confirmation" :disabled="locked" spellcheck="false" autocomplete="off" aria-label="资源迁移确认" :placeholder="confirmationText"/></label>
    </template>
    <p v-if="uncertain" class="message">提交结果尚未确认。请使用“核对提交结果”继续核对同一请求。</p>
   </template>
   <section v-else class="result" aria-live="polite"><div class="result-title"><OpsIcon :name="job?.state==='succeeded'?'check':terminal?'alert':'loader'" :class="{'is-spinning':!terminal}"/><h3>{{job?.state==='succeeded'?'资源名称已迁移':terminal?'迁移结果需要核对':'正在迁移资源名称'}}</h3></div><p class="help">{{job?.result||'任务已提交，正在暂停发布并准备新资源。'}}</p><JobProgress v-if="job?.stages" :stages="job.stages"/><p class="help task-note">{{terminal?'操作结果与备份已保留。':'关闭窗口后任务会继续执行，请在变更任务中跟踪。'}}</p><code>{{jobId}}</code></section>
  </div>
  <template #footer>
   <button class="btn" :disabled="busy" @click="jobId?close():emit('back')">{{jobId?'关闭':'返回管理'}}</button>
   <button v-if="jobId&&auth.can('page.operations')" class="btn primary" @click="task">查看变更任务<OpsIcon name="right" :size="15"/></button>
   <button v-else-if="!jobId&&!plan" class="btn primary" :disabled="!validName||reason.trim().length<2||busy" @click="preview">{{busy?'正在核对…':'预览资源迁移'}}</button>
   <button v-else-if="!jobId" class="btn primary" :disabled="busy||confirmation!==confirmationText" @click="submit">{{busy?'正在提交…':uncertain?'核对提交结果':'确认开始迁移'}}</button>
  </template>
 </DetailDrawer>
</template>
<style scoped>
.migration-form{display:grid;gap:22px}.field{display:grid;gap:9px;font-size:14px;font-weight:550;min-width:0}.field input,.field textarea{width:100%;box-sizing:border-box;border:1px solid var(--control-border);border-radius:9px;background:var(--panel);padding:11px 13px;color:var(--text-1);font:inherit;font-weight:400;min-height:44px}.field textarea{resize:vertical;line-height:1.8}.help,.field small{font-size:13px;font-weight:400;color:var(--text-2);line-height:1.8;margin:0}.identity-preview{display:flex;align-items:center;gap:10px;flex-wrap:wrap;border:1px solid var(--border);border-radius:11px;padding:17px;font-size:13px;background:var(--bg);overflow-wrap:anywhere}.identity-preview>span{color:var(--text-2)}.identity-preview small{flex-basis:100%;font-size:11px;color:var(--text-2);margin-top:3px}.alias-choice{display:flex;gap:11px;border:1px solid var(--border);border-radius:11px;padding:16px;align-items:flex-start}.alias-choice input{margin-top:3px;accent-color:var(--primary)}.alias-choice strong{font-size:13px}.alias-choice small{display:block;font-size:12px;line-height:1.8;color:var(--text-2);margin-top:7px}.message{padding:14px 16px;font-size:13px;line-height:1.8;border-radius:10px;background:var(--bg)}.error{background:var(--danger-weak);color:var(--danger)}.review{border:1px solid var(--border);border-radius:12px;overflow:hidden}.review h3{font-size:14px;margin:0;padding:15px;background:var(--bg);border-bottom:1px solid var(--border)}h3>span{font-weight:400;font-size:12px;color:var(--text-2);margin-left:8px}.review ol{list-style:none;margin:0;padding:0}.review li{display:flex;gap:12px;padding:14px 15px;border-bottom:1px solid var(--border);font-size:12px}.review li:last-child{border:0}.kind{color:var(--text-2);min-width:72px}.review li>div{min-width:0}.review small{display:block;color:var(--text-2);margin-top:6px;line-height:1.8}code{overflow-wrap:anywhere;font-size:12px}.arrow{margin:0 6px;color:var(--text-2)}.notes{font-size:13px;line-height:1.9;color:var(--text-2);padding-left:18px;margin:0}.confirm{padding-top:20px;border-top:1px solid var(--border)}.result-title{display:flex;align-items:center;gap:10px}.result-title h3{font-size:20px;margin:0}.result>.help{margin-top:16px}.result .task-note{margin-top:28px}.result>code{display:block;color:var(--text-2);margin-top:7px}
</style>
