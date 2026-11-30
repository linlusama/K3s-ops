<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {environmentInformationApi,environmentInformationChanged,type EnvironmentInformation,type EditableInformation} from '../../api/environmentInformation'
import DetailDrawer from './DetailDrawer.vue'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'
import {toast} from '../../utils/toast'
const props=defineProps<{kind:'environment'|'namespace';id:string}>(),emit=defineEmits<{close:[];saved:[environmentId:string]}>()
const state=ref<EnvironmentInformation|null>(null),loading=ref(false),saving=ref(false),error=ref(''),conflict=ref(false)
const form=ref<EditableInformation>({displayName:'',owner:'',description:'',environmentId:''})
const normalized=computed(()=>({...form.value,displayName:form.value.displayName.trim(),owner:form.value.owner.trim(),description:form.value.description.trim()}))
const dirty=computed(()=>!!state.value&&['displayName','owner','description','environmentId'].some(k=>normalized.value[k as keyof EditableInformation]!==state.value![k as keyof EditableInformation]))
const reassigned=computed(()=>props.kind==='namespace'&&!!state.value&&form.value.environmentId!==state.value.environmentId)
let ticket=0,alive=true
async function load(){const current=++ticket;loading.value=true;error.value='';conflict.value=false;try{const v=await environmentInformationApi.read(props.kind,props.id);if(alive&&current===ticket){state.value=v;form.value={displayName:v.displayName,owner:v.owner,description:v.description,environmentId:v.environmentId}}}catch(e){if(alive&&current===ticket)error.value=(e as Error).message}finally{if(alive&&current===ticket)loading.value=false}}
watch(()=>[props.kind,props.id],()=>{state.value=null;void load()},{immediate:true})
async function save(){if(!state.value||saving.value||!dirty.value)return;saving.value=true;error.value='';try{await environmentInformationApi.save(props.kind,props.id,normalized.value,state.value.revision);window.dispatchEvent(new Event(environmentInformationChanged));toast('信息已保存');emit('saved',form.value.environmentId||'');emit('close')}catch(e){error.value=(e as Error).message;conflict.value=true}finally{saving.value=false}}
onUnmounted(()=>{alive=false;++ticket})
</script>
<template><DetailDrawer open :title="kind==='environment'?'编辑环境信息':'编辑命名空间信息'" :subtitle="id" @close="!saving&&emit('close')">
 <div class="information-editor"><div class="identity"><OpsIcon :name="kind==='environment'?'layers':'box'" :size="20"/><div><strong>{{kind==='environment'?'环境 ID':'Kubernetes 命名空间'}}</strong><code>{{id}}</code></div><span>资源标识固定</span></div>
 <p v-if="loading" class="hint" role="status">正在读取最新信息…</p>
 <form v-if="state&&!loading" id="information-editor-form" @submit.prevent="save">
  <label><span>{{kind==='environment'?'环境显示名称':'命名空间显示名称'}}</span><input v-model="form.displayName" class="field" :aria-label="kind==='environment'?'环境显示名称':'命名空间显示名称'" :required="kind==='environment'" :disabled="saving" maxlength="80" :placeholder="kind==='namespace'?id:'例如：开发环境'"/><small v-if="kind==='namespace'">留空时使用真实命名空间名称。</small></label>
  <label><span>负责人</span><input v-model="form.owner" class="field" aria-label="信息负责人" :disabled="saving" maxlength="100" placeholder="填写团队或负责人"/></label>
  <label><span>说明</span><textarea v-model="form.description" class="field" aria-label="信息说明" :disabled="saving" maxlength="1000" rows="4" placeholder="用途、使用约定或相关说明"/><small>{{form.description.length}} / 1000</small></label>
  <label v-if="kind==='namespace'"><span>所属环境</span><OpsSelect v-model="form.environmentId" label="命名空间所属环境" :disabled="saving||state.assignmentLocked" :options="(state.environments||[]).map(e=>({value:e.id,label:e.name,disabled:e.disabled}))"/><small v-if="state.assignmentLocked">系统命名空间归属固定，可编辑上面的登记信息。</small></label>
  <section v-if="kind==='environment'&&state.namespaces?.length" class="namespace-summary"><strong>关联命名空间</strong><span v-for="ns in state.namespaces" :key="ns">{{ns}}</span><small>可在对应命名空间的“编辑信息”中调整环境归属。</small></section>
  <p v-if="reassigned" class="assignment-note" role="status"><OpsIcon name="filter" :size="16"/>保存后，该命名空间内的应用、资源和观测数据将按新的环境范围展示。</p>
 </form>
 <div v-if="error" class="form-error" role="alert">{{error}}<button v-if="!loading" class="btn" :disabled="saving" @click="load">{{conflict?'重新读取信息':'重试读取'}}</button></div></div>
 <template #footer><button class="btn" :disabled="saving" @click="emit('close')">取消</button><button class="btn primary" type="submit" form="information-editor-form" :disabled="loading||saving||!state||!dirty||(kind==='environment'&&!form.displayName.trim())">{{saving?'保存中…':'保存信息'}}</button></template>
 </DetailDrawer></template>
<style scoped>.information-editor{display:grid;gap:24px}.identity{display:flex;align-items:center;gap:12px;border:1px solid var(--border);border-radius:11px;background:var(--bg);padding:17px;min-width:0}.identity>div{flex:1;min-width:0}.identity strong{font-size:12px;font-weight:550}.identity code{display:block;font-size:12px;margin-top:7px;overflow-wrap:anywhere;color:var(--text-2)}.identity>span{color:var(--text-2);font-size:10px}.information-editor form{display:grid;gap:23px}label{display:grid;gap:9px;font-size:13px;min-width:0}.field{width:100%;box-sizing:border-box}small,.hint{font-size:11px;color:var(--text-2);line-height:1.8}.hint{margin:0}label small{justify-self:end}.namespace-summary{display:flex;align-items:center;gap:8px;flex-wrap:wrap;font-size:12px}.namespace-summary strong{width:100%;margin-bottom:5px;font-weight:550}.namespace-summary>span{padding:5px 8px;border:1px solid var(--border);border-radius:6px;background:var(--bg);font-family:var(--mono)}.namespace-summary small{width:100%;margin-top:4px}.assignment-note{margin:0;padding:14px;display:flex;gap:8px;border:1px solid var(--border);border-radius:9px;background:var(--bg);font-size:12px;line-height:1.9;color:var(--text-2)}.assignment-note svg{flex-shrink:0;margin-top:3px}.form-error .btn{display:block;margin-top:12px}@media(max-width:600px){.identity{flex-wrap:wrap}.identity>span{margin-left:32px}}</style>
