<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {applicationConfigApi,type ApplicationConfiguration,type ApplicationConfigurationPlan,type NacosBinding} from '../../api/appdeploy'
import type {ApplicationInstance} from '../../utils/applicationDirectory'
import {jobApi} from '../../api/endpoints'
import type {Job} from '../../api/types'
import {releaseRequestID} from '../../api/releases'
import {useAuthStore} from '../../stores/auth'
import {usePolling} from '../../composables/usePolling'
import ApplicationNacosFields from './ApplicationNacosFields.vue'
import ApplicationNacosInfo from './ApplicationNacosInfo.vue'
import ApplicationPublishConfigurationPanel from './ApplicationPublishConfigurationPanel.vue'
import JobProgress from './JobProgress.vue'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'
import StatusDot from './StatusDot.vue'
const props=defineProps<{instances:ApplicationInstance[]}>(),emit=defineEmits<{updated:[]}>(),auth=useAuthStore()
const identity=(i:ApplicationInstance)=>`${i.ns}/${i.wl.kind}/${i.wl.name}`
const target=ref(''),state=ref<ApplicationConfiguration|null>(null),loading=ref(false),error=ref(''),editing=ref(false),busy=ref(false)
const binding=ref<NacosBinding>(),reason=ref(''),plan=ref<ApplicationConfigurationPlan|null>(null),job=ref<Job|null>(null),jobId=ref(''),jobError=ref('')
const publishLocked=ref(false)
let generation=0,requestId=releaseRequestID(),disposed=false
const current=computed(()=>props.instances.find(i=>identity(i)===target.value))
const terminal=computed(()=>!!job.value&&['succeeded','failed_preflight','failed_execute','failed_verify','partial','cancelled'].includes(job.value.state))
const locked=computed(()=>busy.value||!!jobId.value&&!terminal.value)
const phase=computed(()=>job.value?.state==='succeeded'?'配置已保存':terminal.value?'变更未完成':job.value?.state==='verifying'?'正在验证运行与注册':'正在同步与应用')
watch(()=>props.instances.map(identity).join('|'),()=>{if(!props.instances.some(i=>identity(i)===target.value))target.value=props.instances[0]?identity(props.instances[0]):''},{immediate:true})
async function load(){
 const i=current.value;if(!i)return
 const ticket=++generation;loading.value=true;error.value=''
 try{const next=await applicationConfigApi.read(i.ns,i.wl.kind,i.wl.name);if(ticket===generation&&!disposed)state.value=next}
 catch(e){if(ticket===generation&&!disposed)error.value=(e as Error).message}
 finally{if(ticket===generation&&!disposed)loading.value=false}
}
watch(target,()=>{++generation;state.value=null;editing.value=false;job.value=null;jobId.value='';jobError.value='';plan.value=null;void load()},{immediate:true})
function edit(){binding.value=state.value?.desired?JSON.parse(JSON.stringify(state.value.desired.binding)):undefined;reason.value='';plan.value=null;editing.value=true;error.value='';requestId=releaseRequestID()}
watch([()=>JSON.stringify(binding.value),reason],()=>{plan.value=null;requestId=releaseRequestID()},{flush:'sync'})
async function preview(){
 const i=current.value;if(!i||busy.value)return
 busy.value=true;error.value=''
 try{plan.value=await applicationConfigApi.plan(i.ns,i.wl.kind,i.wl.name,binding.value,reason.value)}catch(e){error.value=(e as Error).message}finally{busy.value=false}
}
async function pollJob(){
 if(!jobId.value)return
 const id=jobId.value,ticket=generation
 try{const next=await jobApi.detail(id);if(disposed||ticket!==generation||id!==jobId.value)return;job.value=next;jobError.value='';if(terminal.value){await load();emit('updated')}}catch(e){if(!disposed&&ticket===generation)jobError.value=(e as Error).message}
}
async function submit(){
 const i=current.value;if(!i||!plan.value||busy.value)return
 busy.value=true;error.value=''
 try{const result=await applicationConfigApi.submit(i.ns,i.wl.kind,i.wl.name,binding.value,reason.value,plan.value.fingerprint,requestId);jobId.value=result.jobId;job.value=null;editing.value=false;plan.value=null;await pollJob()}
 catch(e){error.value=(e as Error).message}finally{busy.value=false}
}
usePolling(async()=>{if(jobId.value&&!terminal.value)await pollJob()},{immediate:false})
onUnmounted(()=>{disposed=true;++generation})
</script>
<template>
 <section class="application-configuration" aria-label="应用配置与 Nacos">
  <OpsSelect v-if="instances.length>1" v-model="target" class="target-picker" label="配置所属环境实例" :disabled="editing||locked||publishLocked" :options="instances.map(i=>({value:identity(i),label:i.ns,description:i.wl.kind+' · '+i.wl.name}))"/>
  <div v-else-if="current" class="target-label"><OpsIcon name="layers" :size="15"/><strong>{{current.ns}}</strong><span>{{current.wl.kind}} · {{current.wl.name}}</span></div>
  <ApplicationPublishConfigurationPanel v-if="current&&auth.can('jenkins.read')" :key="target" :instance="current" :disabled="editing||locked" @locked="publishLocked=$event" @updated="load();emit('updated')"/>
  <header class="section-header"><div><h3>配置中心与注册中心</h3><p>Nacos 关联随应用保存，后续 Jenkins 发布继续使用。</p></div><button v-if="state?.editable&&!editing" class="btn" :disabled="locked||publishLocked" @click="edit"><OpsIcon name="edit" :size="15"/>编辑关联</button></header>
  <p v-if="loading" class="note">正在读取当前关联…</p>
  <div v-if="error" class="form-error" role="alert">{{error}}<button v-if="!state" class="btn" :disabled="loading" @click="load">重新加载</button></div>
  <template v-if="state&&!loading">
   <template v-if="!editing">
    <div class="binding-status"><StatusDot :severity="state.desired||state.runtime?'ok':'unknown'" :label="state.desired||state.runtime?'已关联 Nacos':'未关联 Nacos'"/><span>{{!state.runtimeExists?'待首次部署':state.pending?'配置待应用':state.runtimeReady?'副本已就绪':'副本尚未就绪'}}</span></div>
    <ApplicationNacosInfo v-if="state.desired||state.runtime" :plan="state.desired||state.runtime" :verified="false"/>
    <p v-else class="empty-binding">尚未通过平台关联 Nacos。应用可能仍在使用代码里的默认环境配置。</p>
    <details v-if="state.pending&&state.runtime" class="runtime-details"><summary>查看集群当前生效的关联</summary><ApplicationNacosInfo :plan="state.runtime" :verified="false"/></details>
    <p v-if="state.pending" class="notice">{{state.runtimeExists?'流水线与集群的关联不同，需应用配置后才会生效。':'此配置已保存在流水线中，首次发布后会注入应用。'}}</p>
    <p v-if="!state.editable" class="note">{{state.reason}}</p>
   </template>
   <template v-else>
    <fieldset :disabled="busy"><ApplicationNacosFields v-model="binding" :profiles="state.profiles" :business="state.business" :namespace="state.namespace" :name="state.name"/><label class="change-reason"><span>修改说明</span><textarea v-model.trim="reason" class="field" rows="2" maxlength="1200" placeholder="说明本次关联调整的原因" aria-label="Nacos 关联修改说明"/></label></fieldset>
    <section v-if="plan" class="review" aria-label="核对关联变更"><h4>核对配置变更</h4><dl><div><dt>应用到</dt><dd>{{state.namespace}} / {{state.name}}</dd></div><div><dt>配置中心</dt><dd>{{plan.after?.binding.config?'启用':'关闭'}}</dd></div><div><dt>注册中心</dt><dd>{{plan.after?.binding.discovery?'启用':'关闭'}}</dd></div><div><dt>运行方式</dt><dd>{{plan.publish?`${plan.replicas} 个副本 · 保留当前镜像`:'仅保存，首次发布后生效'}}</dd></div></dl><ApplicationNacosInfo v-if="plan.after" :plan="plan.after"/><p v-for="warning in plan.warnings" :key="warning" class="note">{{warning}}</p></section>
    <div class="editor-actions"><button class="btn" :disabled="busy" @click="editing=false;error=''">取消</button><button v-if="!plan" class="btn primary" :disabled="busy||reason.length<2" @click="preview">{{busy?'正在校验…':'核对变更'}}<OpsIcon name="right" :size="14"/></button><button v-else class="btn primary" :disabled="busy" @click="submit">{{busy?'正在提交…':plan.publish?'保存并应用':'保存供首次发布'}}</button></div>
   </template>
  </template>
  <section v-if="jobId" class="config-task" aria-label="Nacos 配置变更进度"><StatusDot :severity="terminal?(job?.state==='succeeded'?'ok':'danger'):'warning'" :label="phase"/><JobProgress v-if="job" :stages="job.stages||[]"/><p v-if="job?.result" class="note">{{job.result}}</p><p v-if="jobError" class="form-error">{{jobError}}</p><router-link v-if="auth.can('page.operations')" class="btn" :to="{path:'/operations',query:{job:jobId}}">查看变更任务<OpsIcon name="right" :size="14"/></router-link><button v-if="jobError" class="btn" @click="pollJob">刷新任务</button></section>
 </section>
</template>
<style scoped>
.application-configuration{margin:8px 0 28px;padding-bottom:24px;border-bottom:1px solid var(--border)}.section-header{display:flex;justify-content:space-between;align-items:center;gap:16px}.section-header h3{font-size:16px;margin:0}.section-header p,.note{color:var(--text-2);font-size:12px;line-height:1.8;margin:8px 0}.section-header .btn{flex-shrink:0}.target-picker{margin:18px 0}.target-label{display:flex;align-items:center;gap:8px;font-size:12px;margin:20px 0;color:var(--text-2);flex-wrap:wrap}.target-label strong{color:var(--text-1)}.binding-status{display:flex;align-items:center;justify-content:space-between;gap:12px;font-size:12px;margin-top:20px}.binding-status>span{color:var(--text-2)}.empty-binding{padding:22px;border:1px dashed var(--border);border-radius:10px;color:var(--text-2);font-size:13px;line-height:1.8}.notice{padding:12px 15px;border-radius:9px;background:var(--warn-weak);color:var(--warn);font-size:12px;line-height:1.8}.runtime-details{font-size:12px;margin:14px 0}.runtime-details summary{cursor:pointer;color:var(--text-1);padding:8px 0}fieldset{border:0;padding:0;margin:0;min-width:0}.change-reason{display:grid;gap:10px;margin:22px 0;font-size:13px}.change-reason textarea{resize:vertical;min-height:72px;box-sizing:border-box;width:100%}.editor-actions{display:flex;justify-content:flex-end;gap:10px;margin-top:20px}.review{padding:20px;background:var(--bg);border:1px solid var(--border);border-radius:12px}.review h4{margin:0 0 16px;font-size:14px}.review dl{display:grid;grid-template-columns:1fr 1fr;gap:18px;margin:0}.review dt{font-size:11px;color:var(--text-2);margin-bottom:7px}.review dd{font-size:12px;margin:0;overflow-wrap:anywhere}.config-task{margin-top:24px;padding:18px;border:1px solid var(--border);border-radius:12px}.config-task>.btn{margin:16px 10px 0 0}.form-error{margin:14px 0;overflow-wrap:anywhere}.form-error .btn{margin-left:12px}@media(max-width:700px){.section-header{align-items:flex-start}.section-header p{max-width:230px}.binding-status{align-items:flex-start;flex-direction:column}.review{padding:15px}.review dl{grid-template-columns:1fr}}
</style>
