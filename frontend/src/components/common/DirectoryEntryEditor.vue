<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {directoryApi,type DirectoryInformation,type DirectoryInput} from '../../api/directory'
import type {ResourceEntryGroup} from '../../utils/resourceEntries'
import {directoryTarget} from '../../utils/directoryEntries'
import {resourceIdentity} from '../../utils/resourceIdentity'
import {businessGroups,businessMeta} from '../../utils/business'
import {useAuthStore} from '../../stores/auth'
import {toast} from '../../utils/toast'
import DetailDrawer from './DetailDrawer.vue'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'
const props=defineProps<{service:ResourceEntryGroup}>(),emit=defineEmits<{close:[];saved:[state:DirectoryInformation]}>()
const auth=useAuthStore(),target=computed(()=>directoryTarget(props.service)),automatic=computed(()=>resourceIdentity(props.service.name))
const state=ref<DirectoryInformation|null>(null),loading=ref(false),busy=ref(false),error=ref('')
const form=ref<DirectoryInput>({displayName:'',code:'',category:'',purpose:'',business:''})
const groupOptions=computed(()=>{
 const order=(id:string)=>{const index=businessGroups.findIndex(g=>g.id===id);return index<0?999:index}
 return [{value:'',label:'自动识别',description:state.value?businessMeta(state.value.automaticBusiness).name:'',disabled:!!state.value&&!state.value.groups.includes(state.value.automaticBusiness)},...(state.value?.groups||[]).slice().sort((a,b)=>order(a)-order(b)).map(id=>({value:id,label:businessMeta(id).name}))]
})
const categoryOptions=[{value:'',label:'自动识别'},{value:'frontend',label:'业务前端'},{value:'backend',label:'后端 API'},{value:'tools',label:'运维工具'},{value:'connection',label:'客户端连接'}]
function fields(data:DirectoryInformation):DirectoryInput{return {displayName:data.displayName,code:data.code,category:data.category,purpose:data.purpose,business:data.explicitBusiness}}
function payload():DirectoryInput{
 const original=state.value,raw={...form.value,displayName:form.value.displayName.trim(),code:form.value.code.trim(),purpose:form.value.purpose.trim()}
 if(original){for(const [field,fallback] of [['displayName',automatic.value.title],['code',automatic.value.code],['purpose',automatic.value.purpose]] as const){if(!original[field]&&raw[field]===fallback)raw[field]=''}}
 return raw
}
const changed=computed(()=>!!state.value&&JSON.stringify(payload())!==JSON.stringify(fields(state.value)))
let generation=0,alive=true
async function load(){
 const ticket=++generation,t=target.value;state.value=null;error.value=''
 if(!t)return;loading.value=true
 try{const data=await directoryApi.read(t);if(alive&&ticket===generation){state.value=data;form.value={...fields(data),displayName:data.displayName||automatic.value.title,code:data.code||automatic.value.code,purpose:data.purpose||automatic.value.purpose}}}
 catch(e){if(alive&&ticket===generation)error.value=(e as Error).message}
 finally{if(alive&&ticket===generation)loading.value=false}
}
async function save(){
 if(!target.value||!state.value||!changed.value||busy.value||!auth.can('entries.write'))return
 const t=target.value,ticket=generation,input={...payload(),revision:state.value.revision};busy.value=true;error.value=''
 try{const data=await directoryApi.save(t,input);if(alive&&ticket===generation){toast('服务目录信息已保存');emit('saved',data);emit('close')}}
 catch(e){if(alive&&ticket===generation)error.value=(e as Error).message}
 finally{if(alive&&ticket===generation)busy.value=false}
}
watch(()=>target.value?`${target.value.namespace}/${target.value.kind}/${target.value.name}`:'',()=>void load(),{immediate:true,flush:'sync'})
onUnmounted(()=>{alive=false;++generation})
</script>
<template>
 <DetailDrawer open title="编辑服务信息" :subtitle="target?target.namespace+' · '+target.kind+'/'+target.name:''" @close="!busy&&emit('close')">
  <div class="directory-edit-form">
   <p v-if="loading" class="edit-help" role="status">正在读取当前服务信息…</p>
   <template v-if="state">
    <div class="edit-context"><OpsIcon name="layers" :size="20"/><div><strong>{{state.namespace}}</strong><small>{{state.kind}} / {{state.name}}</small></div><span>当前环境实例</span></div>
    <label>展示名称<input v-model="form.displayName" class="field" aria-label="服务展示名称" maxlength="80" :disabled="busy"/><small>{{state.kind==='service'?'保存当前 Service 的目录名称；清空后恢复自动识别。':'目录和关联应用共用此名称；清空后恢复自动识别。'}}</small></label>
    <label>业务标识<input v-model="form.code" class="field mono" aria-label="服务业务标识" maxlength="80" :disabled="busy"/><small>用于目录展示与搜索，支持字母、数字、横线、下划线和点。</small></label>
    <div class="edit-columns"><label>业务归属<OpsSelect v-model="form.business" label="服务业务归属" :options="groupOptions" searchable :disabled="busy"/></label><label>服务类型<OpsSelect v-model="form.category" label="服务类型" :options="categoryOptions" :disabled="busy"/><small>用于服务目录的展示与筛选。</small></label></div>
    <label>用途说明<textarea v-model="form.purpose" class="field" rows="3" aria-label="服务用途说明" maxlength="240" :disabled="busy"/><small>最多 240 个字符；清空后恢复自动说明。</small></label>
    <p class="edit-help"><OpsIcon name="shield" :size="14"/>保存到 {{state.namespace}} 的此服务，名称与业务归属会同步到关联页面，并记录操作审计。</p>
    <p class="edit-help">地址和端口来自实际 Service / Ingress。访问配置请从连接详情进入网络资源或网关路由；底层资源改名请使用应用管理的“迁移资源名称”。</p>
   </template>
   <p v-if="error" class="form-error" role="alert">{{error}}<button class="btn" :disabled="busy||loading" @click="load">重新读取</button></p>
  </div>
  <template #footer><button class="btn" :disabled="busy" @click="emit('close')">取消</button><button class="btn primary" :disabled="loading||busy||!changed||!auth.can('entries.write')" @click="save">{{busy?'正在保存…':'保存服务信息'}}</button></template>
 </DetailDrawer>
</template>
<style scoped>
.directory-edit-form{display:grid;gap:22px}.directory-edit-form label{display:grid;gap:9px;min-width:0;font-size:13px;font-weight:550}.directory-edit-form label small{color:var(--text-2);font-size:11px;line-height:1.8;font-weight:400}.directory-edit-form input,.directory-edit-form textarea{box-sizing:border-box;width:100%;min-height:42px;font-size:13px}.directory-edit-form textarea{resize:vertical}.edit-columns{display:grid;grid-template-columns:1fr 1fr;gap:15px}.edit-columns :deep(.ops-select),.edit-columns :deep(.select-trigger){width:100%}.edit-context{display:flex;gap:12px;align-items:center;padding:16px;border:1px solid var(--border);border-radius:10px;background:var(--side);min-width:0}.edit-context>div{flex:1;min-width:0;display:grid;gap:7px}.edit-context strong{font-size:14px}.edit-context small{font-size:11px;overflow-wrap:anywhere;color:var(--text-2)}.edit-context>span{font-size:10px;color:var(--text-2)}.edit-help{margin:0;color:var(--text-2);font-size:12px;line-height:1.9}.edit-help:has(svg){display:flex;align-items:flex-start;gap:8px}.edit-help svg{margin-top:4px}.form-error .btn{display:block;margin-top:10px}@media(max-width:500px){.edit-columns{grid-template-columns:1fr}.edit-context>span{display:none}}
</style>
