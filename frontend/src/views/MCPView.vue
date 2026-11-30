<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { mcpActionNames, mcpApi, type MCPOptions, type MCPToken } from '../api/mcp'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import OpsSelect from '../components/common/OpsSelect.vue'
import MCPTokenList from '../components/access/MCPTokenList.vue'
import { businessMeta } from '../utils/business'
import { copyText } from '../utils/clipboard'
import { defaultMCPActions, toggleMCPAction } from '../utils/mcpActions'
import { toast } from '../utils/toast'

const options = ref<MCPOptions>()
const tokens = ref<MCPToken[]>([])
const loading = ref(true)
const error = ref('')
const busy = ref(false)
const open = ref(false)
const secret = ref('')
const formError = ref('')
const mode = ref('web')
const applicationType = ref('all')
const name = ref('我的开发电脑')
const purpose = ref('本地 AI 操作与排障')
const days = ref(30)
const actions = ref<string[]>([])
const businesses = ref<string[]>([])
const namespaces = ref<string[]>([])

const allowed = computed(() => options.value?.actions.filter(action => action in mcpActionNames) || [])
const canManage = computed(() => options.value?.transportAllowed ?? options.value?.secure ?? false)
const server = computed(() => options.value?.publicURL || window.location.origin)
const secure = computed(() => server.value.startsWith('https://'))
const loginCommand = computed(() => 'ops-mcp login --server ' + server.value + (secure.value ? ' --ca-file /绝对路径/ops-ca.pem' : ''))
const modeOptions = computed(() => [
  { value: 'web', label: '跟随网页权限' },
  ...(allowed.value.includes('applications.read') ? [{ value: 'scoped', label: '自定义应用权限' }] : []),
])
const canCreate = computed(() =>
  !!options.value?.enabled && canManage.value && !busy.value &&
  (mode.value === 'web' || (!!businesses.value.length && !!namespaces.value.length)),
)

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [settings, records] = await Promise.all([mcpApi.options(), mcpApi.tokens()])
    options.value = settings
    tokens.value = records
  } catch (cause) {
    error.value = (cause as Error).message
  } finally {
    loading.value = false
  }
}
onMounted(load)
onUnmounted(() => { secret.value = '' })

function start() {
  secret.value = ''
  formError.value = ''
  mode.value = 'web'
  actions.value = defaultMCPActions(allowed.value)
  businesses.value = []
  namespaces.value = []
  applicationType.value = 'all'
  open.value = true
}
function toggleAction(action: string, checked: boolean) {
  const next = toggleMCPAction(actions.value, action, checked)
  if (next.some(value => !allowed.value.includes(value))) {
    formError.value = '该操作需要当前角色的读取和执行权限。'
    return
  }
  formError.value = ''
  actions.value = next
}
async function create() {
  if (!canCreate.value || !options.value) return
  busy.value = true
  formError.value = ''
  try {
    const clusters = [options.value.clusterId]
    const grant = mode.value === 'web'
      ? { inheritWebPermissions: true, limits: { clusters } }
      : {
          actions: actions.value,
          limits: {
            clusters,
            scope: {
              allBusinesses: false, businesses: businesses.value,
              allNamespaces: false, namespaces: namespaces.value,
              applicationTypes: applicationType.value === 'all' ? [] : [applicationType.value],
            },
          },
        }
    const created = await mcpApi.create({ name: name.value, purpose: purpose.value, expiresInDays: days.value, ...grant })
    secret.value = created.token
    tokens.value = [created.record, ...tokens.value]
  } catch (cause) {
    formError.value = (cause as Error).message
  } finally {
    busy.value = false
  }
}
async function revoke(id: string) {
  busy.value = true
  error.value = ''
  try {
    await mcpApi.revoke(id)
    tokens.value = tokens.value.map(record => record.id === id
      ? { ...record, status: 'revoked', revokedAt: new Date().toISOString() }
      : record,
    )
    toast('Token 已撤销', 'ok')
  } catch (cause) {
    error.value = (cause as Error).message
  } finally {
    busy.value = false
  }
}
async function copy(text: string) {
  try {
    await copyText(text)
    toast('已复制', 'ok')
  } catch {
    toast('浏览器未允许复制，请手动选择文本')
  }
}
function close() {
  if (busy.value) return
  open.value = false
  secret.value = ''
}
</script>

<template>
  <div class="page-container mcp-page">
    <div class="page-heading">
      <div><h1>个人 MCP 接入</h1><p>使用你的 Ops 账号查询、操作并跟踪任务，按当前网页权限执行。</p></div>
      <button class="btn primary" :disabled="loading || !options?.enabled || !canManage" @click="start">创建个人 Token</button>
    </div>
    <p v-if="loading" class="panel notice" role="status">正在读取个人接入信息…</p>
    <p v-if="error" class="form-error" role="alert">{{ error }} <button class="btn" @click="load">重试</button></p>
    <template v-if="options">
      <div v-if="!canManage" class="notice">
        <strong>请通过平台配置的入口管理 Token</strong>
        <p>在该入口使用同一个 Ops 账号登录。</p>
        <a v-if="options.publicURL" class="btn" :href="options.publicURL + '/mcp'">打开 MCP 入口</a>
      </div>
      <p v-else-if="!options.enabled" class="notice">当前账号需要至少一个已授权页面，才能创建个人 Token。</p>
      <div class="mcp-grid">
        <section>
          <div class="section-title"><h2>我的 Token</h2><button class="btn" :disabled="busy || loading" @click="load">刷新</button></div>
          <p class="hint">「跟随网页权限」按最新角色检查页面、动作、业务和命名空间。Token 原文仅在创建时显示。</p>
          <MCPTokenList :tokens="tokens" :busy="busy" :can-revoke="canManage" @revoke="revoke" />
        </section>
        <section class="guide">
          <h2>本地接入</h2>
          <ol>
            <li>
              <strong>下载最新版客户端</strong>
              <p>选择系统对应的安装包，解压后将程序放到固定目录。</p>
              <div class="downloads">
                <a v-for="file in options.downloads" :key="file" :href="server + '/mcp/downloads/' + file">{{ file }}</a>
                <a v-if="secure" :href="server + options.caURL">ops-ca.pem</a>
              </div>
            </li>
            <li>
              <strong>创建并登录</strong>
              <p>选择「跟随网页权限」，在终端执行命令后按提示粘贴 Token。</p>
              <pre>{{ loginCommand }}</pre>
              <button class="btn" @click="copy(loginCommand)">复制登录命令</button>
            </li>
            <li>
              <strong>接入本地 AI</strong>
              <p>执行下面的命令，将输出添加到支持 stdio MCP 的 AI 工具并重新加载。</p>
              <pre>ops-mcp doctor
ops-mcp config</pre>
              <p>在 AI 中用 <code>ops_page_actions</code> 查询可用操作，再用 <code>ops_page_call</code> 按网页流程执行。</p>
            </li>
          </ol>
        </section>
      </div>
    </template>

    <DetailDrawer :open="open" :title="secret ? '保存个人 Token' : '创建个人 Token'"
      :subtitle="secret ? 'Token 原文仅显示一次' : '为这台电脑创建一个接入凭据'" @close="close">
      <div v-if="secret" class="token-secret">
        <p>在终端执行登录命令，按隐藏输入提示粘贴 Token。</p>
        <textarea :value="secret" readonly rows="4" aria-label="仅显示一次的个人 Token" spellcheck="false" />
        <button class="btn primary" @click="copy(secret)">复制 Token</button>
      </div>
      <form v-else id="mcp-create" class="mcp-form" @submit.prevent="create">
        <label>名称<input v-model="name" class="field" required maxlength="100"></label>
        <label>用途<input v-model="purpose" class="field" maxlength="300"></label>
        <label>有效天数<input v-model.number="days" class="field" type="number" min="1" max="90" required></label>
        <div class="permission-mode">
          <label>Token 权限</label>
          <OpsSelect v-model="mode" label="Token 权限" :options="modeOptions" @update:model-value="formError = ''" />
          <p v-if="mode === 'web'" class="hint">沿用账号在网页上的查看与操作权限。角色调整会应用到后续请求。</p>
        </div>
        <template v-if="mode === 'scoped'">
          <fieldset><legend>允许的应用操作</legend>
            <label v-for="action in allowed" :key="action" class="choice">
              <input type="checkbox" :checked="actions.includes(action)" :disabled="action === 'applications.read'"
                @change="toggleAction(action, ($event.target as HTMLInputElement).checked)">
              {{ mcpActionNames[action] }}
            </label>
          </fieldset>
          <label>应用类型
            <OpsSelect v-model="applicationType" label="Token 授权应用类型" :options="[
              {value:'all',label:'全部应用类型'}, {value:'frontend',label:'仅前端应用'}, {value:'backend',label:'仅后端应用'},
            ]" />
          </label>
          <fieldset><legend>业务范围</legend><div class="choices">
            <label v-for="business in options?.businesses" :key="business" class="choice">
              <input v-model="businesses" type="checkbox" :value="business">{{ businessMeta(business).name }}
            </label>
          </div></fieldset>
          <fieldset><legend>命名空间</legend><div class="choices">
            <label v-for="namespace in options?.namespaces" :key="namespace" class="choice">
              <input v-model="namespaces" type="checkbox" :value="namespace">{{ namespace }}
            </label>
          </div></fieldset>
        </template>
        <p v-if="formError" class="form-error" role="alert">{{ formError }}</p>
      </form>
      <template #footer>
        <button class="btn" :disabled="busy" @click="close">{{ secret ? '我已保存，关闭' : '取消' }}</button>
        <button v-if="!secret" class="btn primary" form="mcp-create" type="submit" :disabled="!canCreate">{{ busy ? '创建中…' : '创建 Token' }}</button>
      </template>
    </DetailDrawer>
  </div>
</template>
<style scoped>
.mcp-page{max-width:1500px;margin:auto}.mcp-grid{display:grid;grid-template-columns:1fr 1fr;gap:42px}.section-title{display:flex;justify-content:space-between;align-items:center}h2{font-size:18px;margin:0 0 16px}.hint,.guide p,.token-secret p{font-size:12px;color:var(--text-2);line-height:1.9}.hint{margin-bottom:20px}.notice{border:1px solid var(--border);border-radius:12px;background:var(--bg);padding:20px;margin-bottom:28px;font-size:13px;line-height:1.8}.notice p{margin:8px 0 16px}.guide{padding-left:35px;border-left:1px solid var(--border)}ol{padding-left:20px;margin:0}li{padding-left:6px;margin-bottom:25px;font-size:13px;line-height:1.7}pre{font-size:11px;background:var(--bg);padding:13px;border:1px solid var(--border);border-radius:8px;white-space:pre-wrap;overflow-wrap:anywhere}.downloads{display:grid;gap:5px;font-size:12px}.downloads a{color:var(--text-2);text-decoration:underline;text-underline-offset:3px}.mcp-form{display:grid;gap:21px}.mcp-form>label{display:grid;gap:9px;font-size:13px}fieldset{border:1px solid var(--border);border-radius:10px;padding:16px}legend{font-size:13px;padding:0 7px}.choices{display:flex;gap:12px 18px;flex-wrap:wrap}.choice{display:flex;gap:8px;align-items:center;font-size:12px;min-height:29px}.choice small{color:var(--text-2)}input[type=checkbox]{accent-color:var(--text-1);width:16px;height:16px}.token-secret textarea{width:100%;padding:14px;background:var(--bg);border:1px solid var(--border);border-radius:8px;font-size:12px;word-break:break-all;margin:10px 0 20px;resize:none}@media(max-width:1000px){.mcp-grid{grid-template-columns:1fr}.guide{padding:25px 0 0;border:0;border-top:1px solid var(--border)}}
.permission-mode{display:grid;gap:9px;font-size:13px}.permission-mode p{margin:0}
</style>
