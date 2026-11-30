<script setup lang="ts">
import { computed, reactive, ref, useId, watch } from 'vue'
import type { DeploymentEnv } from '../../api/appdeploy'
import { resourceApi } from '../../api/endpoints'
import type { CmRow, SecretRow } from '../../api/types'
import { useAuthStore } from '../../stores/auth'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'

const props = defineProps<{
  namespace: string
  required: string[]
  invalid: string[]
  issue: string
  checking: boolean
  readError: string
}>()
const emit = defineEmits<{ retry: [] }>()
const env = defineModel<DeploymentEnv[]>({ required: true })
const auth = useAuthStore()
const section = ref<HTMLElement | null>(null)
const listId = useId()
const configMaps = ref<CmRow[]>([])
const secrets = ref<SecretRow[]>([])
const secretKeys = reactive(new Map<string, string[]>())
let scopeRevision = 0
const sources = [
  { value: 'value', label: '普通值' },
  { value: 'configmap', label: 'ConfigMap 引用' },
  { value: 'secret', label: 'Secret 引用' },
]

watch([() => props.namespace, () => auth.accessKey], async ([namespace], _, onCleanup) => {
  const revision = ++scopeRevision
  onCleanup(() => { scopeRevision++ })
  configMaps.value = []
  secrets.value = []
  secretKeys.clear()
  if (!namespace) return
  const [maps, entries] = await Promise.allSettled([
    resourceApi.configmaps(namespace),
    auth.can('page.config') ? resourceApi.secrets(namespace) : Promise.resolve([] as SecretRow[]),
  ])
  if (scopeRevision !== revision) return
  if (maps.status === 'fulfilled') configMaps.value = maps.value
  if (entries.status === 'fulfilled') secrets.value = entries.value
}, { immediate: true })

const selectedSecrets = computed(() => {
  const names = new Set(secrets.value.map(secret => secret.name))
  return [...new Set(env.value.filter(row => row.source === 'secret' && names.has(row.resource)).map(row => row.resource))]
})
watch(selectedSecrets, () => { for (const name of selectedSecrets.value) void loadSecretKeys(name) }, { immediate: true })

async function loadSecretKeys(name: string) {
  if (!name || !auth.can('page.config') || !auth.can('secrets.read') || secretKeys.has(name)) return
  const revision = scopeRevision
  secretKeys.set(name, [])
  try {
    const detail = await resourceApi.secret(props.namespace, name)
    if (scopeRevision === revision && detail.type !== 'kubernetes.io/service-account-token') {
      secretKeys.set(name, detail.keys)
    }
  } catch {
    // Manual references remain available when the metadata is not readable.
  }
}

function keySuggestions(row: DeploymentEnv) {
  if (row.source === 'secret') return secretKeys.get(row.resource) ?? []
  return configMaps.value.find(item => item.name === row.resource)?.keys?.filter(key => !key.endsWith('(binary)')) ?? []
}

function isRequired(row: DeploymentEnv, index: number) {
  return props.required.includes(row.name) && env.value.findIndex(candidate => candidate.name === row.name) === index
}

function changeSource(row: DeploymentEnv, source: DeploymentEnv['source']) {
  row.source = source
  row.resource = ''
  row.key = ''
  row.value = ''
}

function changeResource(row: DeploymentEnv, resource: string) {
  if (row.resource === resource) return
  row.resource = resource
  row.key = ''
}

function focus(name: string) {
  const row = [...(section.value?.querySelectorAll<HTMLElement>('[data-env-name]') ?? [])]
    .find(item => item.dataset.envName === name)
  const field = row?.querySelector<HTMLInputElement>('input[data-env-input][aria-invalid="true"]')
    ?? row?.querySelector<HTMLInputElement>('input[data-env-input]')
  const target = field ?? section.value
  target?.scrollIntoView({ block: 'center' })
  field?.focus({ preventScroll: true })
}
defineExpose({ focus })
</script>

<template>
  <section ref="section" class="environment-fields" aria-label="应用环境变量">
    <div class="section-head">
      <h3>环境变量</h3>
      <button type="button" class="btn" :disabled="env.length >= 100"
        @click="env.push({ name: '', source: 'value', value: '', resource: '', key: '' })">
        <OpsIcon name="plus" :size="14" />添加变量
      </button>
    </div>
    <p class="section-note">密码和令牌请使用 {{ namespace }} 中的 Secret 引用。流水线只保存引用名称和键。</p>
    <p v-if="checking" class="section-note" role="status">正在读取所选 Nacos 配置需要的数据库变量…</p>
    <div v-else-if="readError" class="read-error">
      <span>{{ readError }}</span>
      <button type="button" class="btn" @click="emit('retry')">重新识别</button>
    </div>
    <p v-if="required.length" class="section-note">已列出所选 Nacos 配置要求的变量。请选择此应用实际使用的数据库连接。</p>
    <p v-if="issue" class="environment-error" role="alert">{{ issue }}</p>
    <p v-if="!env.length && !checking" class="empty-env">尚未添加环境变量。</p>
    <datalist :id="listId + '-configmaps'">
      <option v-for="item in configMaps" :key="item.name" :value="item.name" />
    </datalist>
    <datalist :id="listId + '-secrets'">
      <option v-for="item in secrets" :key="item.name" :value="item.name" />
    </datalist>
    <div v-for="(row, index) in env" :key="index" class="env-row" :data-env-name="row.name">
      <label>
        <span>变量名 <small v-if="isRequired(row, index)">Nacos 必填</small></span>
        <input v-model.trim="row.name" class="field mono" placeholder="例如 APP_ENV"
          :readonly="isRequired(row, index)" :aria-label="'变量名 ' + (index + 1)">
      </label>
      <div class="control">
        <span>来源</span>
        <OpsSelect :model-value="row.source" :options="sources" :label="'变量来源 ' + (row.name || index + 1)"
          @update:model-value="changeSource(row, $event as DeploymentEnv['source'])" />
      </div>
      <label v-if="row.source === 'value'" class="env-value">
        <span>变量值</span>
        <input v-model="row.value" data-env-input class="field mono" placeholder="变量值"
          :aria-invalid="invalid.includes(row.name)" :aria-label="'变量值 ' + (row.name || index + 1)">
      </label>
      <template v-else>
        <label>
          <span>{{ row.source === 'secret' ? 'Secret 名称' : 'ConfigMap 名称' }}</span>
          <input :value="row.resource" data-env-input class="field mono" placeholder="选择或输入名称"
            :list="listId + (row.source === 'secret' ? '-secrets' : '-configmaps')"
            :aria-invalid="invalid.includes(row.name) && !row.resource"
            :aria-label="'引用资源 ' + (row.name || index + 1)"
            @input="changeResource(row, ($event.target as HTMLInputElement).value.trim())"
            @change="row.source === 'secret' && loadSecretKeys(row.resource)">
        </label>
        <label>
          <span>引用键</span>
          <input v-model.trim="row.key" data-env-input class="field mono" placeholder="选择或输入键"
            :list="listId + '-keys-' + index" :aria-invalid="invalid.includes(row.name) && !!row.resource"
            :aria-label="'引用键 ' + (row.name || index + 1)">
          <datalist :id="listId + '-keys-' + index">
            <option v-for="key in keySuggestions(row)" :key="key" :value="key" />
          </datalist>
        </label>
      </template>
      <button v-if="!isRequired(row, index)" type="button" class="btn icon-btn remove-env"
        :aria-label="'删除变量 ' + (row.name || index + 1)" @click="env.splice(index, 1)">
        <OpsIcon name="close" :size="15" />
      </button>
    </div>
  </section>
</template>

<style scoped>
.environment-fields{margin-top:28px;padding-block:20px;border-top:1px solid var(--border)}
.section-head{display:flex;align-items:center;justify-content:space-between;gap:12px}
.section-head h3{margin:0;font-size:15px}
.section-note,.empty-env,.read-error,.environment-error{font-size:12px;line-height:1.65}
.section-note,.empty-env,.read-error{color:var(--text-2)}
.empty-env{padding:15px 16px;border:1px dashed var(--control-border);border-radius:9px;margin:16px 0 0}
.read-error{display:flex;align-items:center;gap:10px;margin:12px 0}
.read-error .btn{flex-shrink:0}
.environment-error{color:var(--danger);margin:12px 0}
.env-row{display:grid;grid-template-columns:minmax(0,1.2fr) minmax(110px,.8fr) minmax(0,1fr) minmax(0,1fr) 35px;gap:10px;align-items:end;padding:15px 0;border-bottom:1px solid var(--border)}
.env-row label,.control{display:flex;flex-direction:column;gap:8px;font-size:12px;min-width:0}
.env-row label span{display:flex;align-items:center;gap:8px}
.env-row small{font-size:10px;color:var(--text-2)}
.env-row input{width:100%;min-width:0;box-sizing:border-box}
.env-row input[readonly]{background:var(--bg)}
.env-row input[aria-invalid="true"]{border-color:var(--danger)}
.env-value{grid-column:span 2}
@media(max-width:700px){
  .env-row{grid-template-columns:minmax(0,1fr) minmax(0,1fr) 35px}
  .env-row>label:first-child{grid-column:1}
  .env-row .control{grid-column:2}
  .env-row .env-value{grid-column:1/3}
  .env-row .remove-env{grid-column:3;grid-row:1/3;align-self:center}
}
</style>
