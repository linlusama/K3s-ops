<script setup lang="ts">
import {ref,computed} from 'vue'
import {workloadApi} from '../../api/endpoints'
import type {PodSummary,PodMutationResult} from '../../api/types'
import {useAuthStore} from '../../stores/auth'
import {toast} from '../../utils/toast'
import DetailDrawer from '../common/DetailDrawer.vue'
import StatusDot from '../common/StatusDot.vue'
import OpsIcon from '../common/OpsIcon.vue'
import {podRestartMode,type PodRestartMode} from '../../utils/podRuntime'
const props=withDefaults(defineProps<{action:'delete'|'restart';pod:PodSummary;kind:string;name:string;workloadUid:string;allowed?:boolean;replicas?:number;strategy?:string}>(),{replicas:1})
const emit=defineEmits<{changed:[result:PodMutationResult]}>()
const selectedMode=ref<PodRestartMode>('instance')
const restarting=computed(()=>props.action==='restart'),restartMode=computed(()=>open.value?selectedMode.value:podRestartMode(props.kind,props.strategy,props.pod)),rolling=computed(()=>restarting.value&&restartMode.value==='rolling'),recovering=computed(()=>restarting.value&&restartMode.value==='recover'),title=computed(()=>recovering.value?'重建异常实例':rolling.value?'滚动重启应用':restarting.value?'重启当前实例':'删除失败 Pod')
const auth=useAuthStore(),open=ref(false),busy=ref(false),error=ref(''),reason=ref(props.action==='restart'?'按当前镜像和配置重启 Pod':'清理发布失败的 Pod')
const available=computed(()=>props.allowed&&auth.can(restarting.value?'pods.restart':'pods.delete')&&(restarting.value?props.pod.restartable&&props.replicas>0:props.pod.deletable)&&props.pod.uid&&props.workloadUid&&!props.pod.deleting&&(!recovering.value||podRestartMode(props.kind,props.strategy,props.pod)==='recover'))
function review(){selectedMode.value=podRestartMode(props.kind,props.strategy,props.pod);open.value=true;error.value=''}
async function execute(){
 if(busy.value||!available.value)return
 busy.value=true;error.value=''
 try{
  const operation=restarting.value?workloadApi.restartPod:workloadApi.deleteFailedPod
  const result=await operation(props.pod.namespace,props.kind,props.name,props.pod.name,{podUID:props.pod.uid!,workloadUID:props.workloadUid,reason:reason.value.trim(),...(restarting.value?{mode:restartMode.value}:{})})
  emit('changed',result);open.value=false;toast(result.warning||result.message,result.warning?'info':'ok')
 }catch(e){error.value=(e as Error).message}
 finally{busy.value=false}
}
</script>
<template>
 <button v-if="available" class="btn pod-instance-action" :class="{danger:!restarting}" :aria-label="title+' '+pod.name" @click="review"><OpsIcon :name="restarting?'refresh':'trash'" :size="13"/>{{title}}</button>
 <DetailDrawer :open="open" :title="title" :subtitle="pod.namespace+' / '+pod.name" @close="!busy&&(open=false)">
  <div class="pod-review"><StatusDot :severity="pod.severity" :label="pod.statusText"/><dl class="key-values"><dt>所属应用</dt><dd>{{kind}} / {{name}}</dd><dt>命名空间</dt><dd>{{pod.namespace}}</dd><dt>节点</dt><dd>{{pod.node||'尚未调度'}}</dd><template v-if="restarting"><dt>应用副本</dt><dd>{{replicas}} 个 · {{rolling?'逐步替换整个应用的实例':'本次仅重启当前实例'}}</dd></template></dl></div>
  <div v-if="rolling" class="inline-note">保留旧实例，先启动新实例；等待就绪并稳定后，再逐步下线旧实例。镜像、业务配置和最终副本数保持不变。进度将持续跟踪到本轮更新完成。</div>
  <div v-else-if="recovering" class="inline-note">仅重建当前未就绪实例，由控制器按原镜像和配置补建；保留其他副本与持久化数据，并遵守集群可用性策略。若实例已恢复就绪，请刷新后再操作。节点重启后的依赖启动失败可以使用此入口恢复。</div>
  <div v-else-if="restarting" class="inline-note">该服务使用实例重建方式。当前 Pod 正常终止后，由控制器按现有镜像和配置重建，并遵守集群可用性保护策略。</div>
  <div v-else class="inline-note">仅删除这个失败实例，保留应用、副本配置与持久化数据。控制器会按副本配置补建 Pod；镜像或配置问题仍需修复，否则新实例也可能失败。</div>
  <p v-if="restarting&&!rolling&&!recovering&&replicas===1" class="single-replica"><OpsIcon name="alert" :size="14"/>当前仅有 1 个副本，实例重建期间会出现服务空窗。</p>
  <p v-if="!available&&!busy" class="form-error" role="status">实例状态已变化，请关闭对话框后查看最新运行状态。</p>
  <label class="operation-reason">操作说明<textarea v-model="reason" class="field" maxlength="300" rows="3" :aria-label="(restarting?'重启':'删除')+' Pod 操作说明'"/></label>
  <p v-if="error" class="form-error" role="alert">{{error}}</p>
  <template #footer><button class="btn" :disabled="busy" @click="open=false">取消</button><button class="btn" :class="{danger:!restarting,primary:restarting}" :disabled="busy||!available" @click="execute">{{busy?(restarting?'正在提交…':'正在删除…'):(recovering?'确认重建异常实例':rolling?'确认滚动重启':restarting?'确认重启实例':'确认删除 Pod')}}</button></template>
 </DetailDrawer>
</template>
<style scoped>.pod-instance-action{font-size:11px;white-space:nowrap}.operation-reason{display:grid;gap:10px;margin-top:23px;font-size:13px}.pod-review .key-values{margin-top:20px}.pod-review dd{overflow-wrap:anywhere}.single-replica{display:flex;align-items:flex-start;gap:8px;padding:12px 14px;background:var(--warn-weak);border-radius:8px;color:var(--warn);font-size:12px;line-height:1.8}.single-replica svg{margin-top:3px;flex-shrink:0}</style>
