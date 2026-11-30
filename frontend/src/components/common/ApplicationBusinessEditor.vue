<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {applicationManagementApi,type ApplicationBusiness,type ApplicationTarget} from '../../api/applicationManagement'
import {businessGroups,businessMeta} from '../../utils/business'
import {useAuthStore} from '../../stores/auth'
import {toast} from '../../utils/toast'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'

const props=defineProps<{target:ApplicationTarget|null}>()
const emit=defineEmits<{saved:[result:ApplicationBusiness]}>()
const auth=useAuthStore(),state=ref<ApplicationBusiness|null>(null),choice=ref(''),error=ref(''),loading=ref(false),saving=ref(false)
const targetKey=computed(()=>props.target?`${props.target.namespace}/${props.target.kind}/${props.target.name}`:'')
const groupOptions=computed(()=>{
 const rank=(id:string)=>{const index=businessGroups.findIndex(g=>g.id===id);return index<0?999:index}
 return [{value:'',label:'自动识别',description:'根据名称和已关联的流水线识别'},...(state.value?.groups||[]).slice().sort((a,b)=>rank(a)-rank(b)||a.localeCompare(b)).map(id=>({value:id,label:businessMeta(id).name}))]
})
const canSave=computed(()=>auth.can('catalog.write')&&!loading.value&&!saving.value&&!!state.value&&choice.value!==state.value.explicitBusiness)
let generation=0,alive=true
async function load(){
 const ticket=++generation,target=props.target
 state.value=null;choice.value='';error.value='';loading.value=false
 if(!target)return
 loading.value=true
 try{const data=await applicationManagementApi.business(target);if(alive&&ticket===generation){state.value=data;choice.value=data.explicitBusiness}}
 catch(e){if(alive&&ticket===generation)error.value=(e as Error).message}
 finally{if(alive&&ticket===generation)loading.value=false}
}
async function save(){
 const target=props.target,current=state.value,ticket=generation
 if(!target||!current||!canSave.value)return
 saving.value=true;error.value=''
 try{
  const result=await applicationManagementApi.setBusiness(target,choice.value,current.revision)
  if(alive&&ticket===generation){state.value=result;choice.value=result.explicitBusiness;toast('已归入 '+businessMeta(result.business).name);emit('saved',result)}
 }catch(e){if(alive&&ticket===generation)error.value=(e as Error).message}
 finally{if(alive&&ticket===generation)saving.value=false}
}
watch(targetKey,()=>void load(),{immediate:true,flush:'sync'})
onUnmounted(()=>{alive=false;++generation})
defineExpose({save,canSave,saving})
</script>
<template>
 <div class="business-editor" :aria-busy="loading||saving">
  <p v-if="loading" class="hint" role="status">正在读取当前归属…</p>
  <template v-if="state">
   <section class="current-group" aria-label="当前业务归属"><OpsIcon name="layers" :size="20"/><div><strong>{{businessMeta(state.business).name}}</strong><small>{{state.namespace}} · {{state.name}}</small></div><span>{{state.explicitBusiness?'手动指定':'自动识别'}}</span></section>
   <label class="group-label"><span>归属业务分组</span><OpsSelect v-model="choice" label="业务分组" :options="groupOptions" searchable :disabled="saving"/></label>
   <p class="hint">仅修改 <strong>{{state.namespace}}</strong> 中此应用的业务归属。保存后，“应用与发布”和“访问与连接”等页面会按新分组展示。</p>
   <p class="hint permission-note"><OpsIcon name="shield" :size="14"/>访问权限将按新的业务分组及名称空间范围生效。</p>
  </template>
  <div v-if="error" class="form-error" role="alert">{{error}}<button v-if="!loading&&!saving" type="button" class="btn" @click="load">重新读取归属</button></div>
 </div>
</template>
<style scoped>
.business-editor{display:grid;gap:22px;min-width:0}.current-group{display:flex;gap:12px;align-items:center;padding:18px;border:1px solid var(--border);border-radius:12px;background:var(--bg);min-width:0}.current-group>div{flex:1;min-width:0}.current-group strong,.current-group small{display:block;overflow-wrap:anywhere}.current-group strong{font-size:15px}.current-group small{color:var(--text-2);font-size:12px;margin-top:8px;line-height:1.7}.current-group>span{font-size:11px;color:var(--text-2);flex-shrink:0}.group-label{display:grid;gap:10px;font-size:14px;font-weight:550}.group-label:deep(.ops-select){display:flex;width:100%}.hint{margin:0;color:var(--text-2);font-size:13px;line-height:1.9}.hint strong{font-weight:550;color:var(--text-1)}.permission-note{display:flex;align-items:flex-start;gap:8px;padding:13px 14px;background:var(--side);border-radius:9px;font-size:12px}.permission-note svg{margin-top:4px}.form-error .btn{margin-top:12px;display:block}@media(max-width:500px){.current-group{flex-wrap:wrap}.current-group>span{margin-left:32px}}
</style>
