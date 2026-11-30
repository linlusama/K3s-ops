<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, useId } from 'vue'
import {
  workloadNodePortsApi, type NodePortMapping, type NodePortProtocol, type NodePortSuggestion, type WorkloadNodePorts,
} from '../../api/workloadNodePorts'
import type { EnvironmentTarget } from '../../api/workloadEnvironment'
import { useAuthStore } from '../../stores/auth'
import { copyText } from '../../utils/clipboard'
import { toast } from '../../utils/toast'
import OpsIcon from './OpsIcon.vue'
import OpsSelect from './OpsSelect.vue'

const props = defineProps<{ target: EnvironmentTarget }>()
const emit = defineEmits<{ directory: [nodePort: number] }>()
const auth = useAuthStore()
const state = ref<WorkloadNodePorts>()
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const showForm = ref(false)
const portInput = ref<HTMLInputElement>()
const portId = useId()
const portText = ref('')
const protocol = ref<NodePortProtocol>('TCP')
const closing = ref('')
const controller = new AbortController()
const protocols = [
  { value: 'TCP', label: 'TCP', description: '以主机和端口连接' },
  { value: 'UDP', label: 'UDP', description: '以主机和端口连接' },
  { value: 'HTTP', label: 'HTTP', description: '生成可在浏览器打开的地址' },
  { value: 'HTTPS', label: 'HTTPS', description: '适用于容器已提供 TLS 的端口' },
]
const portNumber = computed(() => Number(portText.value))
const validPort = computed(() => /^\d{1,5}$/.test(portText.value) && portNumber.value >= 1 && portNumber.value <= 65535)
const duplicate = computed(() => state.value?.items.find(item =>
  item.targetPort === portNumber.value && (item.protocol === 'UDP') === (protocol.value === 'UDP')))
const canCreate = computed(() => state.value?.editable && !state.value.createReason)

async function load() {
  loading.value = true
  error.value = ''
  try {
    state.value = await workloadNodePortsApi.read(props.target, controller.signal)
  } catch (e) {
    if (!controller.signal.aborted) error.value = (e as Error).message
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

async function openForm() {
  error.value = ''
  closing.value = ''
  showForm.value = true
  await nextTick()
  portInput.value?.focus()
}

function choosePort(option: NodePortSuggestion) {
  portText.value = String(option.port)
  protocol.value = option.transport
  if (option.transport === 'TCP' && /^https?(-|$)/i.test(option.name || '')) {
    protocol.value = option.name!.toLowerCase().startsWith('https') ? 'HTTPS' : 'HTTP'
  }
}

async function addMapping() {
  const current = state.value
  if (!current || !canCreate.value || !validPort.value || duplicate.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await workloadNodePortsApi.create(props.target, {
      workloadUID: current.workloadUID, targetPort: portNumber.value, protocol: protocol.value,
    })
    if (controller.signal.aborted) return
    current.items = [...current.items.filter(item => item.service !== result.service), result]
      .sort((a, b) => a.targetPort - b.targetPort || a.protocol.localeCompare(b.protocol))
    showForm.value = false
    portText.value = ''
    protocol.value = 'TCP'
    toast(`NodePort ${result.nodePort} 已分配`, 'ok')
  } catch (e) {
    if (!controller.signal.aborted) error.value = (e as Error).message
  } finally {
    if (!controller.signal.aborted) busy.value = false
  }
}

async function removeMapping(mapping: NodePortMapping) {
  const current = state.value
  if (!current?.editable || busy.value || closing.value !== mapping.service) return
  busy.value = true
  error.value = ''
  try {
    await workloadNodePortsApi.remove(props.target, mapping)
    if (controller.signal.aborted) return
    current.items = current.items.filter(item => item.service !== mapping.service)
    closing.value = ''
    toast(`NodePort ${mapping.nodePort} 已关闭`, 'ok')
  } catch (e) {
    if (!controller.signal.aborted) error.value = (e as Error).message
  } finally {
    if (!controller.signal.aborted) busy.value = false
  }
}

function beginClose(mapping: NodePortMapping) {
  error.value = ''
  showForm.value = false
  closing.value = mapping.service
}

async function copyAddress(address: string) {
  try {
    await copyText(address)
    toast('连接地址已复制', 'ok')
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

onMounted(load)
onUnmounted(() => controller.abort())
</script>

<template>
  <section class="nodeport-panel" aria-label="应用端口映射">
    <header class="panel-heading">
      <div>
        <h3>端口映射</h3>
        <p>指定容器正在监听的端口，由集群自动分配 NodePort。</p>
      </div>
      <button v-if="canCreate && !showForm" type="button" class="btn primary" :disabled="busy || loading" @click="openForm">
        <OpsIcon name="plus" :size="15" />添加端口映射
      </button>
    </header>

    <div v-if="loading && !state" class="empty-message" role="status">正在读取端口映射…</div>
    <div v-if="error" class="feedback" role="alert">
      <span>{{ error }}</span>
      <button type="button" class="btn" :disabled="loading || busy" @click="load">刷新映射</button>
    </div>

    <template v-if="state">
      <p v-if="state.reason || state.createReason" class="access-reason">{{ state.reason || state.createReason }}</p>
      <form v-if="showForm && canCreate" class="mapping-form" @submit.prevent="addMapping">
        <div class="mapping-fields">
          <label class="port-field" :for="portId">
            <span>容器端口</span>
            <input :id="portId" ref="portInput" v-model.trim="portText" inputmode="numeric" maxlength="5"
              placeholder="例如 8080" autocomplete="off" required :disabled="busy" aria-describedby="nodeport-port-help" />
          </label>
          <div class="port-field">
            <span>访问协议</span>
            <OpsSelect v-model="protocol" :options="protocols" label="访问协议" :disabled="busy" />
          </div>
        </div>
        <div v-if="state.ports.length" class="suggestions">
          <span>容器已声明</span>
          <button v-for="(option, index) in state.ports" :key="index" type="button" class="btn suggestion" :disabled="busy"
            :title="option.container + (option.name ? ' · ' + option.name : '')" @click="choosePort(option)">
            {{ option.port }}/{{ option.transport }}
          </button>
        </div>
        <p id="nodeport-port-help" class="form-hint">
          {{ duplicate ? `此端口已有 ${duplicate.protocol} 映射，NodePort 为 ${duplicate.nodePort}。`
            : portText && !validPort ? '请输入 1–65535 的整数。'
            : '同一应用的就绪副本共用此入口。请确认服务允许从节点网络访问。' }}
        </p>
        <div class="form-actions">
          <button type="button" class="btn" :disabled="busy" @click="showForm = false">取消</button>
          <button type="submit" class="btn primary" :disabled="!validPort || !!duplicate || busy || loading">
            {{ busy ? '正在分配…' : '暴露端口' }}
          </button>
        </div>
      </form>

      <ul v-if="state.items.length" class="mapping-list">
        <li v-for="mapping in state.items" :key="mapping.serviceUID">
          <div class="mapping-row">
            <div class="mapping-main">
              <div class="mapping-route">
                <span class="protocol-tag">{{ mapping.protocol }}</span>
                <strong>NodePort {{ mapping.nodePort }}</strong>
                <span class="port-arrow" aria-hidden="true">→</span>
                <span>容器端口 <strong>{{ mapping.targetPort }}</strong></span>
              </div>
              <code v-if="mapping.address" class="mapping-address">{{ mapping.address }}</code>
              <span v-else class="access-reason">等待可用的节点地址</span>
            </div>
            <div class="mapping-actions">
              <button v-if="mapping.address" type="button" class="btn" :aria-label="'复制 NodePort ' + mapping.nodePort + ' 的地址'"
                @click="copyAddress(mapping.address)"><OpsIcon name="copy" :size="14" />复制地址</button>
              <button v-if="auth.can('page.entries')" type="button" class="btn" @click="emit('directory', mapping.nodePort)">
                <OpsIcon name="network" :size="14" />查看访问入口
              </button>
              <button v-if="state.editable && closing !== mapping.service" type="button" class="btn" :disabled="busy"
                :aria-label="'关闭 NodePort ' + mapping.nodePort" @click="beginClose(mapping)">关闭映射</button>
            </div>
          </div>
          <div v-if="closing === mapping.service" class="close-confirm">
            <span>关闭后，{{ mapping.nodePort }} 端口的连接将中断。</span>
            <button type="button" class="btn" :disabled="busy" @click="closing = ''">取消</button>
            <button type="button" class="btn danger" :disabled="busy || loading" @click="removeMapping(mapping)">
              {{ busy ? '正在关闭…' : '确认关闭' }}
            </button>
          </div>
        </li>
      </ul>
      <div v-else-if="!showForm" class="empty-message">当前环境实例没有自定义端口映射。</div>
    </template>
  </section>
</template>

<style scoped>
.nodeport-panel { display: grid; gap: 16px; }
.panel-heading { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; flex-wrap: wrap; }
.panel-heading h3 { margin: 0 0 7px; font-size: 17px; }
.panel-heading p, .access-reason, .form-hint { margin: 0; color: var(--text-2); font-size: 13px; line-height: 1.6; }
.mapping-form, .mapping-list, .empty-message, .feedback { border: 1px solid var(--border); border-radius: var(--radius); }
.mapping-form { background: var(--surface-subtle); padding: 16px; display: grid; gap: 12px; }
.mapping-fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; max-width: 560px; }
.port-field { display: grid; gap: 7px; min-width: 0; font-size: 13px; font-weight: 600; }
.port-field input {
  width: 100%; min-height: 36px; padding: 7px 10px; color: var(--text-1); background: var(--panel);
  border: 1px solid var(--control-border); border-radius: 8px; font: inherit;
}
.port-field input:focus { outline: 0; border-color: var(--focus-border); box-shadow: 0 0 0 3px var(--focus-halo); }
.suggestions, .form-actions, .mapping-actions, .close-confirm, .feedback { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.suggestions { font-size: 12px; color: var(--text-2); }
.suggestion { min-height: 27px; padding: 3px 7px; font-variant-numeric: tabular-nums; }
.form-actions { justify-content: flex-end; }
.mapping-list { list-style: none; padding: 0; margin: 0; }
.mapping-list li + li { border-top: 1px solid var(--border); }
.mapping-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; padding: 15px; }
.mapping-main { display: grid; gap: 7px; min-width: 0; }
.mapping-route { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; font-size: 13px; font-variant-numeric: tabular-nums; }
.protocol-tag { padding: 2px 6px; border: 1px solid var(--info-border); border-radius: 5px; color: var(--info); background: var(--info-weak); font-size: 11px; font-weight: 650; }
.port-arrow { color: var(--text-2); }
.mapping-address { font-size: 12px; color: var(--text-2); overflow-wrap: anywhere; user-select: all; }
.close-confirm { margin: 0 15px 12px; padding: 10px 12px; border-radius: 8px; background: var(--surface-subtle); font-size: 13px; }
.close-confirm > span, .feedback > span { flex: 1; }
.empty-message, .feedback { padding: 13px 15px; font-size: 13px; }
.empty-message { color: var(--text-2); background: var(--surface-subtle); }
.feedback { background: var(--danger-weak); border-color: var(--danger-border); color: var(--danger); }
@media (max-width: 520px) {
  .mapping-fields { grid-template-columns: 1fr; }
  .mapping-actions .btn { min-height: 32px; }
}
</style>
