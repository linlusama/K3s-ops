<script setup lang="ts">
import {computed,ref,watch} from 'vue'
import {workloadApi} from '../../api/endpoints'
import {releaseRequestID} from '../../api/releases'
import type {WorkloadDetail,WorkloadPowerResult} from '../../api/types'
import {useAuthStore} from '../../stores/auth'
import {toast} from '../../utils/toast'
import DetailDrawer from '../common/DetailDrawer.vue'
import OpsIcon from '../common/OpsIcon.vue'
const props=defineProps<{workload:WorkloadDetail}>()
const emit=defineEmits<{changed:[result:WorkloadPowerResult]}>()
const auth=useAuthStore(),open=ref(false),busy=ref(false),error=ref(''),reason=ref(''),confirmation=ref(''),requestId=ref('')
const snapshot=ref<WorkloadDetail>(),resuming=computed(()=>snapshot.value?.desired===0)
const title=computed(()=>resuming.value?'恢复运行':'停止运行')
const available=computed(()=>props.workload.canPower&&auth.can('applications.stop')&&!!props.workload.uid)
const identity=computed(()=>snapshot.value?snapshot.value.namespace+'/'+snapshot.value.name:'')
const unchanged=computed(()=>snapshot.value?.uid===props.workload.uid&&snapshot.value?.namespace===props.workload.namespace&&snapshot.value?.name===props.workload.name&&snapshot.value?.desired===props.workload.desired)
function review(){snapshot.value={...props.workload};open.value=true;error.value='';reason.value='';confirmation.value='';requestId.value=releaseRequestID()}
watch(()=>[props.workload.uid,props.workload.namespace,props.workload.name],()=>{if(!busy.value)open.value=false})
async function execute(){
 if(busy.value||!available.value||!unchanged.value||!snapshot.value||reason.value.trim().length<2||confirmation.value!==identity.value)return
 busy.value=true;error.value=''
 try{
  const w=snapshot.value,result=await workloadApi.power(w.namespace,w.kind,w.name,{action:resuming.value?'resume':'stop',workloadUID:w.uid!,expectedReplicas:w.desired,reason:reason.value.trim(),requestId:requestId.value})
  emit('changed',result);open.value=false;toast(result.warning||result.message,result.warning?'info':'ok')
 }catch(e){error.value=(e as Error).message}
 finally{busy.value=false}
}
</script>
<template>
 <button v-if="available" class="btn workload-power" :class="{danger:workload.desired>0}" @click="review"><OpsIcon :name="workload.desired===0?'play':'pause'" :size="14"/>{{workload.desired===0?'恢复运行':'停止运行'}}</button>
 <DetailDrawer :open="open" :title="title" :subtitle="identity" @close="!busy&&(open=false)">
  <template v-if="snapshot">
   <div class="power-impact"><OpsIcon :name="resuming?'play':'pause'" :size="22"/><div><strong>{{resuming?'恢复 '+(snapshot.resumeReplicas||1)+' 个副本':'停止当前环境的全部 '+snapshot.desired+' 个副本'}}</strong><p>{{resuming?'使用当前镜像和配置启动，等待实例就绪。':'副本数调整为 0，Pod 正常终止，当前环境的应用将不可用。'}}</p></div></div>
   <dl class="key-values"><dt>应用</dt><dd>{{snapshot.name}}</dd><dt>名称空间</dt><dd>{{snapshot.namespace}}</dd><dt>当前副本</dt><dd>{{snapshot.desired}}</dd><dt>目标副本</dt><dd>{{resuming?(snapshot.resumeReplicas||1):0}}</dd></dl>
   <p class="inline-note">{{resuming?'恢复使用停止前记住的副本数；没有停止记录时默认启动 1 个副本。':'保留应用、访问入口、配置、数据卷和 Jenkins 流水线，并记住停止前的副本数。后续重新发布仍会按发布配置启动应用。'}}</p>
   <label class="power-label">操作说明<textarea v-model="reason" class="field" rows="3" maxlength="300" aria-label="停止或恢复操作说明" placeholder="说明本次操作的原因，记入任务和审计记录" :disabled="busy"/></label>
   <label class="power-label">输入 {{identity}} 确认<input v-model="confirmation" class="field" aria-label="确认停止或恢复的应用" autocomplete="off" :disabled="busy"/></label>
   <p v-if="!unchanged" class="form-error" role="status">运行状态已变化，请关闭窗口，刷新后重新操作。</p><p v-if="error" class="form-error" role="alert">{{error}}</p>
  </template>
  <template #footer><button class="btn" :disabled="busy" @click="open=false">取消</button><button class="btn" :class="{danger:!resuming,primary:resuming}" :disabled="busy||!available||!unchanged||reason.trim().length<2||confirmation!==identity" @click="execute">{{busy?'正在提交…':'确认'+title}}</button></template>
 </DetailDrawer>
</template>
<style scoped>
.workload-power{white-space:nowrap}.power-impact{display:flex;align-items:flex-start;gap:14px;padding:18px;border:1px solid var(--border);border-radius:12px;background:var(--surface-subtle)}.power-impact>svg{margin-top:2px}.power-impact strong{font-size:16px}.power-impact p{margin:8px 0 0;color:var(--text-2);font-size:13px;line-height:1.8}.power-label{display:grid;gap:10px;margin-top:22px;font-size:13px;line-height:1.8;overflow-wrap:anywhere}.key-values{margin:24px 0}.key-values dd{overflow-wrap:anywhere}
</style>
