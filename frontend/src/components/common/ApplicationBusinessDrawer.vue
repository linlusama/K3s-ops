<script setup lang="ts">
import {computed,ref} from 'vue'
import type {ApplicationInstance} from '../../utils/applicationDirectory'
import {applicationInstanceKey} from '../../utils/applicationManagement'
import type {ApplicationBusiness} from '../../api/applicationManagement'
import DetailDrawer from './DetailDrawer.vue'
import OpsSelect from './OpsSelect.vue'
import ApplicationBusinessEditor from './ApplicationBusinessEditor.vue'
const props=defineProps<{instances:ApplicationInstance[]}>(),emit=defineEmits<{close:[];updated:[business:string]}>()
const options=computed(()=>props.instances.map(i=>({value:applicationInstanceKey(i),label:i.ns+' · '+i.wl.name,description:i.wl.kind})))
const key=ref(options.value.length===1?options.value[0]!.value:'')
const target=computed(()=>{const i=props.instances.find(i=>applicationInstanceKey(i)===key.value);return i?{namespace:i.ns,kind:i.wl.kind,name:i.wl.name}:null})
const editor=ref<InstanceType<typeof ApplicationBusinessEditor>|null>(null)
function saved(result:ApplicationBusiness){emit('updated',result.business);emit('close')}
</script>
<template>
 <DetailDrawer open title="调整业务分组" subtitle="按命名空间保存应用归属，各资源页面使用同一份业务台账" @close="!editor?.saving&&emit('close')">
  <div class="group-form"><label><span>应用环境实例</span><OpsSelect v-model="key" label="分组应用实例" :options="options" :disabled="editor?.saving" placeholder="选择需要调整的环境实例"/></label>
   <ApplicationBusinessEditor ref="editor" :target="target" @saved="saved"/>
  </div>
  <template #footer><button class="btn" :disabled="editor?.saving" @click="emit('close')">取消</button><button class="btn primary" :disabled="!editor?.canSave" @click="editor?.save()">{{editor?.saving?'保存中…':'保存分组'}}</button></template>
 </DetailDrawer>
</template>
<style scoped>.group-form{display:grid;gap:23px}.group-form>label{display:grid;gap:10px;font-size:13px}</style>
