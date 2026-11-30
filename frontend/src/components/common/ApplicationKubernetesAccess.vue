<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { applicationFilesApi, type ApplicationFileTarget, type ApplicationKubernetesAccess } from '../../api/applicationFiles'
import OpsIcon from './OpsIcon.vue'

const props = defineProps<{ target: ApplicationFileTarget }>()
const data = ref<ApplicationKubernetesAccess>()
const loading = ref(false)
const error = ref('')
let request: AbortController | undefined

const policies = {
  workload: '工作负载配置',
  serviceAccount: 'ServiceAccount 配置',
  default: '集群默认策略',
  unavailable: 'ServiceAccount 暂不可读',
}
const references = {
  environment: 'KUBECONFIG 环境变量',
  argument: '--kubeconfig 参数',
  volume: '卷挂载',
  'secret-key': '环境变量 · Secret 引用',
  'configmap-key': '环境变量 · ConfigMap 引用',
  'secret-volume': 'Secret 卷挂载',
  'configmap-volume': 'ConfigMap 卷挂载',
}
async function load() {
  if (loading.value) return
  const controller = new AbortController()
  request = controller
  loading.value = true
  error.value = ''
  try {
    const value = await applicationFilesApi.kubernetesAccess(props.target, controller.signal)
    if (!controller.signal.aborted) data.value = value
  } catch (cause) {
    if (!controller.signal.aborted) error.value = (cause as Error).message
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}
onMounted(load)
onUnmounted(() => request?.abort())
</script>

<template>
  <section class="k8s-access" aria-label="应用 Kubernetes 访问">
    <header>
      <div><h3>Kubernetes 访问</h3><p>{{ target.namespace }} / {{ target.name }} · 当前工作负载模板</p></div>
      <button class="btn" :disabled="loading" @click="load"><OpsIcon name="refresh" :size="14" />{{ loading ? '读取中…' : '刷新配置' }}</button>
    </header>
    <p v-if="error" class="inline-note error-note" role="alert">{{ error }}</p>
    <p v-else-if="loading && !data" class="inline-note" role="status">正在读取 ServiceAccount 和 kubeconfig 引用…</p>
    <template v-if="data">
      <dl class="access-details">
        <div><dt>集群</dt><dd><code>{{ data.clusterId }}</code></dd></div>
        <div><dt>ServiceAccount</dt><dd><code>{{ data.serviceAccount }}</code></dd></div>
        <div>
          <dt>ServiceAccount Token 自动挂载</dt>
          <dd>{{ data.automount === null ? '待确认' : data.automount ? '已启用' : '已关闭' }}</dd>
          <small>{{ policies[data.automountSource] }}</small>
        </div>
      </dl>
      <section aria-label="kubeconfig 引用">
        <h4>kubeconfig 引用 <small>{{ data.kubeconfig.length }} 项</small></h4>
        <div v-if="data.kubeconfig.length" class="reference-table">
          <table class="data">
            <thead><tr><th>容器</th><th>来源</th><th>资源 / 文件路径</th></tr></thead>
            <tbody>
              <tr v-for="(reference, index) in data.kubeconfig" :key="index">
                <td><code>{{ reference.container }}</code></td>
                <td>{{ references[reference.source] }}</td>
                <td>
                  <code v-if="reference.resource">{{ reference.resource }}{{ reference.key ? ' / ' + reference.key : '' }}</code>
                  <code v-for="file in reference.paths" :key="file">{{ file }}</code>
                  <span v-if="!reference.resource && !reference.paths?.length" class="text-2">运行时解析</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-else class="access-note">当前工作负载模板没有显式 kubeconfig 引用。</p>
        <p class="access-note">视图展示 ServiceAccount、配置来源和文件路径。认证材料由集群保管。</p>
      </section>
    </template>
  </section>
</template>

<style scoped>
.k8s-access{display:grid;gap:22px;margin:18px 0}
.k8s-access header{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap}
.k8s-access h3{font-size:16px;margin:0 0 6px}
.k8s-access header p,.access-note{font-size:12px;color:var(--text-2);margin:0;line-height:1.7}
.access-details,.reference-table{border:1px solid var(--border);border-radius:11px;background:var(--panel);overflow:auto;margin:0}
.access-details{display:grid;grid-template-columns:1fr 1.1fr 1.4fr}
.access-details div{padding:16px;min-width:0}
.access-details div+div{border-left:1px solid var(--border)}
.access-details dt,.access-details small,.k8s-access h4 small{font-size:11px;font-weight:400;color:var(--text-2)}
.access-details dd{font-size:13px;margin:7px 0 3px;overflow-wrap:anywhere}
.k8s-access h4{font-size:13px;margin:0 0 11px}
.k8s-access h4 small{margin-left:5px}
.reference-table table{min-width:430px}
.reference-table code{display:block;overflow-wrap:anywhere}
.access-note{margin-top:10px}
@media(max-width:650px){.access-details{grid-template-columns:1fr}.access-details div+div{border-left:0;border-top:1px solid var(--border)}}
</style>
