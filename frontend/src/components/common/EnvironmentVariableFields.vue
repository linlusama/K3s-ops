<script setup lang="ts">
import type {EnvironmentChange} from '../../api/workloadEnvironment'
import OpsSelect from './OpsSelect.vue'
const value=defineModel<EnvironmentChange>({required:true})
defineProps<{existing?:boolean;disabled?:boolean}>()
const sources=[{value:'value',label:'独立值'},{value:'sensitive',label:'保密值（专属 Secret）'},{value:'configmap',label:'引用 ConfigMap'},{value:'secret',label:'引用 Secret'}]
function changeSource(source: string) {
 if (source === value.value.source) return
 value.value = {...value.value, source: source as EnvironmentChange['source'], value: '', resource: '', key: ''}
}
</script>
<template>
 <fieldset class="environment-fields" :disabled="disabled">
  <label v-if="!existing">变量名<input v-model.trim="value.name" class="field mono" aria-label="环境变量名称" maxlength="253" placeholder="例如 SERVICE_BASE_URL"></label>
  <div class="source-control"><span>值的来源</span><OpsSelect :model-value="value.source" :options="sources" label="环境变量来源" :disabled="disabled" @update:model-value="changeSource"/></div>
  <label v-if="value.source==='value'" class="wide">值<textarea v-model="value.value" class="field mono" rows="3" maxlength="8192" aria-label="环境变量值" placeholder="填写当前应用在此名称空间使用的值"/></label>
  <label v-else-if="value.source==='sensitive'" class="wide">新保密值<input v-model="value.value" type="password" class="field" autocomplete="new-password" maxlength="8192" aria-label="环境变量新保密值"><small>保存到此应用的专属 Secret，原值始终隐藏。</small></label>
  <template v-else><label>资源名称<input v-model.trim="value.resource" class="field mono" aria-label="环境变量引用资源" autocomplete="off"></label><label>键名<input v-model.trim="value.key" class="field mono" aria-label="环境变量引用键名" autocomplete="off"></label></template>
 </fieldset>
</template>
<style scoped>
.environment-fields{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px;border:0;padding:0;margin:0;min-width:0}.environment-fields label,.source-control{display:flex;flex-direction:column;gap:6px;min-width:0;font-size:12px}.wide{grid-column:1/-1}.source-control :deep(.ops-select){max-width:100%;width:100%}.environment-fields textarea{resize:vertical;min-height:78px;max-height:240px}.environment-fields small{font-size:11px;color:var(--text-2);line-height:1.8}.environment-fields .field{width:100%;min-width:0}@media(max-width:650px){.environment-fields{grid-template-columns:minmax(0,1fr)}}
</style>
