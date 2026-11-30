<script setup lang="ts">
import {ref,computed} from 'vue'
import {jobApi} from '../../api/endpoints'
import {useAuthStore} from '../../stores/auth'
import {toast} from '../../utils/toast'
const props=defineProps<{jobId:string;state:string}>(),emit=defineEmits<{updated:[]}>()
const auth=useAuthStore(),busy=ref(false),error=ref('')
const active=computed(()=>!['succeeded','cancelled','partial'].includes(props.state)&&!props.state.startsWith('failed'))
async function cancel(){
 if(busy.value)return
 busy.value=true;error.value=''
 try{const r=await jobApi.cancel(props.jobId);toast(r.pending?'正在确认 Jenkins 已停止':'发布已取消，可在应用发布入口重新发布','ok');emit('updated')}
 catch(e){error.value=(e as Error).message}
 finally{busy.value=false}
}
</script>
<template><div v-if="active&&auth.can('job.control')&&auth.can('jenkins.trigger')" class="deployment-controls"><button class="btn danger" :disabled="busy||state==='cancelling'" @click="cancel">{{busy||state==='cancelling'?'正在取消…':'取消发布'}}</button><small>停止本次 Jenkins 执行与后续验证，保留已部署资源。</small><p v-if="error" class="form-error" role="alert">{{error}}</p></div></template>
<style scoped>.deployment-controls{display:grid;gap:8px;margin:14px 0}.deployment-controls .btn{width:fit-content;font-size:12px}.deployment-controls small{font-size:11px;color:var(--text-2);line-height:1.8}.deployment-controls p{margin:0}</style>
