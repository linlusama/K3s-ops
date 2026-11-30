<script setup lang="ts">
import {onUnmounted,ref,watch} from 'vue'
import {jobApi} from '../../api/endpoints'
import type {Job} from '../../api/types'
import {useAuthStore} from '../../stores/auth'
import StatusDot from '../common/StatusDot.vue'
const props=defineProps<{jobId:string}>(),emit=defineEmits<{completed:[]}>(),auth=useAuthStore()
const job=ref<Job|null>(null),error=ref('')
let version=0,timer:ReturnType<typeof setTimeout>|undefined
watch(()=>props.jobId,async id=>{
 const request=++version;clearTimeout(timer);job.value=null;error.value=''
 if(!id)return
 async function load(){
  try{
   const value=await jobApi.detail(id)
   if(request!==version)return
   job.value=value;error.value=''
   if(['succeeded','cancelled','partial'].includes(value.state)||value.state.startsWith('failed')){emit('completed');return}
  }catch(e){if(request!==version)return;error.value=(e as Error).message}
  if(request===version)timer=setTimeout(load,2500)
 }
 await load()
},{immediate:true})
onUnmounted(()=>{version++;clearTimeout(timer)})
</script>
<template><div v-if="jobId" class="task-result" role="status"><div><StatusDot :severity="job?.state==='succeeded'?'ok':job?.state.startsWith('failed')||job?.state==='partial'?'danger':'warning'" :label="job?.state==='succeeded'?'配置已发布':job?.state.startsWith('failed')||job?.state==='partial'?'发布需排查':job?.state==='cancelled'?'已取消':'正在处理'"/><p>{{error||job?.result||'任务已提交，正在同步执行结果。'}}</p></div><router-link v-if="auth.can('page.operations')" class="btn" :to="{path:'/operations',query:{job:jobId}}">查看任务</router-link></div></template>
<style scoped>.task-result{display:flex;align-items:center;justify-content:space-between;gap:16px;background:var(--side);border:1px solid var(--border);border-radius:12px;padding:16px 18px;margin-bottom:18px}.task-result p{margin:7px 0 0;color:var(--text-2);font-size:12px;line-height:1.6;overflow-wrap:anywhere}.task-result .btn{flex-shrink:0}@media(max-width:600px){.task-result{align-items:flex-start;flex-direction:column}}</style>
