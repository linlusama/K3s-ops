<script setup lang="ts">
import {computed,ref,watch} from 'vue'
import {useReleaseStore,releaseActive,type TrackedRelease} from '../../stores/releases'
import {useAuthStore} from '../../stores/auth'
import {toast} from '../../utils/toast'
import OpsIcon from './OpsIcon.vue'
const props=defineProps<{record:TrackedRelease;republish?:boolean}>()
const emit=defineEmits<{republish:[]}>()
const store=useReleaseStore(),auth=useAuthStore(),busy=ref(false),retryAfterStop=ref(false),error=ref('')
const canCancel=computed(()=>!props.record.workloadImage&&!!props.record.mode&&auth.can(props.record.mode==='rollback'?'jenkins.rollback':'jenkins.trigger'))
const active=computed(()=>releaseActive(props.record)),stopping=computed(()=>props.record.status.phase==='cancelling')
watch(()=>props.record.status.phase,()=>{if(retryAfterStop.value&&!active.value){retryAfterStop.value=false;emit('republish')}})
async function stop(retry=false){
 if(busy.value)return
 busy.value=true;error.value='';retryAfterStop.value=retry
 try{const r=await store.cancel(props.record.id);if(r){if(!releaseActive(r)&&retryAfterStop.value){retryAfterStop.value=false;emit('republish')}toast(releaseActive(r)?'取消请求已提交，正在确认 Jenkins 停止':'发布已取消，可以修改参数重新发布','ok')}}
 catch(e){retryAfterStop.value=false;error.value=(e as Error).message;void store.poll()}
 finally{busy.value=false}
}
</script>
<template>
 <div v-if="canCancel&&(active||republish)" class="release-controls">
  <template v-if="active"><div class="release-control-buttons"><button class="btn danger" :disabled="busy||stopping" @click="stop()"><OpsIcon name="close" :size="13"/>{{busy||stopping?'正在取消…':'取消发布'}}</button><button v-if="republish&&auth.can('jenkins.trigger')" class="btn" :disabled="busy||stopping" @click="stop(true)">停止后重新发布</button></div><small>{{stopping?'正在等待本次队列或构建确认停止，随后即可重发。':'无需等待验证超时。取消会停止本次 Jenkins 执行，保留已部署资源。'}}</small></template>
  <button v-else-if="republish&&auth.can('jenkins.trigger')&&['failure','aborted'].includes(record.status.phase)" class="btn" @click="emit('republish')"><OpsIcon name="play" :size="13"/>重新发布</button>
  <p v-if="error" class="form-error" role="alert">{{error}}</p>
 </div>
</template>
<style scoped>.release-controls{display:grid;gap:9px;margin-top:15px}.release-control-buttons{display:flex;gap:8px;flex-wrap:wrap}.release-controls .btn{font-size:12px;width:fit-content}.release-controls small{font-size:11px;color:var(--text-2);line-height:1.8}.release-controls .form-error{margin:0}</style>
