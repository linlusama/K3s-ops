<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import ReadFailure from '../components/common/ReadFailure.vue'
import BusinessNavigator from '../components/common/BusinessNavigator.vue'
import ListPager from '../components/common/ListPager.vue'
import { useBusinessStore } from '../stores/business'
import { businessMeta, summarizeBusinesses, pageWindow } from '../utils/business'
import { useScopeStore } from '../stores/scope'
import { businessGroups, resolveBusiness } from '../utils/business'

import OpsSelect from '../components/common/OpsSelect.vue'
import { ref, onMounted, computed, watch } from 'vue'
import { catalogApi, nodeApi, jenkinsApi } from '../api/endpoints'
import type { CatalogEntry, PluginMeta, JenkinsJob } from '../api/types'
import { useAuthStore } from '../stores/auth'
import { toast } from '../utils/toast'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import EmptyState from '../components/common/EmptyState.vue'

const auth = useAuthStore()
const business=useBusinessStore(),scope=useScopeStore()
const entries=computed(()=>business.entries),allList=ref(true),page=ref(1),query=ref('')
const summaries=computed(()=>summarizeBusinesses(entries.value,e=>resolveBusiness(e)))
const filtered=computed(()=>entries.value.filter(e=>(!scope.businessId||resolveBusiness(e)===scope.businessId)&&[e.name,e.namespace,e.jenkinsJob,e.owner].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))
const catalogPage=computed(()=>pageWindow(filtered.value,page.value))
const showList=computed(()=>!!scope.businessId||allList.value||!!query.value.trim())
function businessOverview(){scope.setBusiness('');allList.value=false;query.value=''}
watch([()=>scope.businessId,query],()=>{page.value=1})
const businessOptions=computed(()=>{const options=businessGroups.map(g=>({value:g.id,label:g.name}));const id=editing.value?.businessGroup;if(id&&!options.some(o=>o.value===id))options.push({value:id,label:id});return options})
const editing = ref<CatalogEntry | null>(null)
const saving = ref(false)
const catalogLoading = ref(!business.entries.length)
const plugins = ref<PluginMeta[]>([])
const pluginsError=ref('')
const pluginsLoading = ref(true)
const pluginsBusy = ref(false)
const jobs=ref<JenkinsJob[]>([]),jobsError=ref('')
const jobOptions=computed(()=>{
  const options=[{value:'',label:'不关联发布任务'},...jobs.value.map(j=>({value:j.name,label:j.name}))]
  const configured=editing.value?.jenkinsJob
  if(configured&&!jobs.value.some(j=>j.name===configured))options.push({value:configured,label:configured+'（当前列表未找到）'})
  return options
})
async function loadJobs(){try{jobs.value=await jenkinsApi.jobs();jobsError.value=''}catch(e){jobsError.value=(e as Error).message}}


async function loadPlugins() {
  if (pluginsBusy.value) return
  pluginsBusy.value = true
  pluginsLoading.value = true
  try {
    plugins.value = (await nodeApi.plugins())||[];pluginsError.value=''
  } catch(e) { pluginsError.value='插件信息读取失败：'+(e as Error).message }
  finally { pluginsBusy.value = false; pluginsLoading.value = false }
}

async function load() {
  catalogLoading.value = true
  try {
    await business.load(true)
  } catch { /* 保留旧数据 */ }
  finally { catalogLoading.value = false }
}
onMounted(() => {
  void load()
  void loadPlugins()
  if(auth.can('jenkins.read'))void loadJobs()
})

function openEdit(e: CatalogEntry) {
  editing.value = { ...e, businessGroup:resolveBusiness(e) }
}

function openNew() {
  editing.value = { namespace: 'test-b', kind: 'deployment', name: '', owner: '', businessGroup:scope.businessId||'unassigned', multiInstance: 'pending', minReplicas: 1, maxReplicas: 0 }
}

async function save() {
  if (!editing.value) return
  saving.value = true
  try {
    await catalogApi.upsert(editing.value)
    toast('台账已保存', 'ok')
    editing.value = null
    await load()
  } catch (e) {
    toast((e as Error).message, 'error')
  } finally {
    saving.value = false
  }
}

const miZh: Record<string, string> = { tested: '已验收', pending: '待验证', 'single-only': '单实例' }
const miTone: Record<string, string> = { tested: 'sev-ok', pending: 'sev-warning', 'single-only': 'sev-danger' }
</script>

<template>
  <div class="page-container">
    <header class="page-heading">
      <div>
        <h1>平台设置</h1>
        <p>登记业务归属与发布任务，设置副本范围和多实例要求</p>
      </div>
      <div v-if="auth.can('catalog.write')" class="heading-actions">
        <button class="btn primary" @click="openNew">新增台账条目</button>
      </div>
    </header>
    <ReadFailure :message="pluginsError" :busy="pluginsBusy" :stale="plugins.length>0" @retry="loadPlugins"/>

    <div class="toolbar"><SearchField v-model="query" style="max-width:320px" label="搜索服务台账" placeholder="搜索应用、任务或负责人"/></div>
    <BusinessNavigator v-model="scope.businessId" :summaries="summaries" :expanded="!showList" unit="个台账条目" :error="business.error" @retry="business.load(true)" @overview="businessOverview" @all="scope.setBusiness('');allList=true" />
    <div v-if="showList" class="panel">
      <h3 class="panel-title">服务台账（{{ filtered.length }}）</h3>
      <div v-if="catalogLoading && !entries.length" class="loading-block" aria-label="正在加载服务台账"><div v-for="n in 4" :key="n" class="skeleton"></div></div>
      <div v-else-if="business.error && !entries.length" class="empty-pad"><p>{{ business.error }}</p><button class="btn" :disabled="catalogLoading" @click="load">重试</button></div>
      <EmptyState v-else-if="filtered.length === 0" :title="query||scope.businessId?'没有匹配的台账条目':'台账为空'" :desc="query||scope.businessId?'可清除筛选或搜索条件后重试。':'所有未登记服务按「待验证」处理：只读可见，扩容被阻断。'">
        <button v-if="query||scope.businessId" class="btn" @click="query='';scope.setBusiness('');allList=true">清除筛选</button>
      </EmptyState>
      <table v-else class="data">
        <thead><tr><th>命名空间</th><th>工作负载</th><th>业务归属</th><th>负责人</th><th>Jenkins 任务</th><th>多实例</th><th class="num">min</th><th class="num">max</th><th>备注</th><th></th></tr></thead>
        <tbody>
          <tr v-for="e in catalogPage.items" :key="e.namespace + e.kind + e.name">
            <td class="mono">{{ e.namespace }}</td>
            <td class="mono">{{ e.kind === 'deployment' ? 'Deploy' : e.kind==='statefulset'?'STS':'Service' }}/{{ e.name }}</td>
            <td>{{businessMeta(resolveBusiness(e)).name}}</td><td>{{ e.owner || '—' }}</td><td class="mono notes" :title="e.jenkinsJob">{{e.jenkinsJob || '未关联'}}</td>
            <td><span :class="miTone[e.multiInstance]">●</span> {{ miZh[e.multiInstance] ?? e.multiInstance }}</td>
            <td class="num">{{ e.minReplicas || '—' }}</td>
            <td class="num">{{ e.maxReplicas || '自动' }}</td>
            <td class="text-2 notes">{{ e.notes || '—' }}</td>
            <td><button v-if="auth.can('catalog.write')" class="btn link" @click="openEdit(e)">编辑</button></td>
          </tr>
        </tbody>
      </table>
    </div>

    <ListPager v-if="showList" v-model:page="page" :total="filtered.length" />

    <div class="panel" style="margin-top: 16px">
      <h3 class="panel-title">插件注册表（{{ plugins.length }}）</h3>
      <div v-if="pluginsLoading && !plugins.length" class="loading-block" aria-label="正在加载插件信息"><div v-for="n in 3" :key="n" class="skeleton"></div></div>
      <div v-else-if="pluginsError && !plugins.length" class="empty-pad"><p>{{ pluginsError }}</p><button class="btn" :disabled="pluginsBusy" @click="loadPlugins">重试</button></div>
      <EmptyState v-else-if="plugins.length === 0" title="暂无插件信息" />
      <table v-else class="data">
        <thead><tr><th>模块</th><th>能力</th><th>状态</th></tr></thead>
        <tbody>
          <tr v-for="p in plugins" :key="p.id">
            <td>{{ p.name }} <span class="mono text-2">{{ p.id }}</span></td>
            <td class="text-2">{{ p.capacity }}</td>
            <td>
              <span v-if="p.status === 'built-in'" class="badge" style="background: var(--ok-weak)">● 已内置</span>
              <span v-else-if="p.status === 'built-in-no-cred'" class="badge" style="background: var(--warn-weak)">◐ 已内置·缺凭据</span>
              <span v-else class="badge" style="background: var(--unknown-weak)">○ 规划中</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="auth.can('access.manage')" class="panel" style="margin-top:16px;padding:20px;display:flex;align-items:center;justify-content:space-between"><span>账号、角色与功能授权</span><router-link to="/access" class="btn">管理账号与角色</router-link></div>

    <DetailDrawer :open="!!editing" :title="(editing?.name ? '编辑 · ' + editing.name : '新增台账条目')" :subtitle="editing ? `${editing.namespace} · ${editing.kind}` : ''" @close="!saving && (editing = null)">
      <template v-if="editing">
        <div class="form">
          <label><span>命名空间</span><input v-model="editing.namespace" class="field" /></label>
          <label><span>类型</span>
            <OpsSelect v-model="editing.kind" label="工作负载类型" :options="[{value:'deployment',label:'Deployment'},{value:'statefulset',label:'StatefulSet'},{value:'service',label:'Service'}]" />
          </label>
          <label><span>名称</span><input v-model="editing.name" class="field mono" placeholder="工作负载名" /></label>
          <div class="job-field"><span>业务归属</span><OpsSelect :model-value="editing.businessGroup||'unassigned'" label="业务归属" :options="businessOptions" @update:model-value="editing.businessGroup=$event" /><small class="text-2">应用、资源入口和任务将使用同一归属；不改变命名空间和发布目标。</small></div><label><span>负责人</span><input v-model="editing.owner" class="field" /></label>
          <div class="job-field"><span>Jenkins 发布任务</span><OpsSelect :model-value="editing.jenkinsJob||''" label="关联 Jenkins 发布任务" :options="jobOptions" @update:model-value="editing.jenkinsJob=$event" /><small class="text-2">选择完整任务路径，确认流水线的部署目标与当前工作负载一致。</small><p v-if="jobsError" class="form-error">{{jobsError}}<button class="btn" @click="loadJobs">重试</button></p></div>
          <label><span>多实例状态</span>
            <OpsSelect :model-value="editing.multiInstance" label="多实例状态" :options="[{value:'pending',label:'待验证',description:'扩容前需要通过验收'},{value:'tested',label:'已通过多实例验收',description:'允许在副本范围内扩容'},{value:'single-only',label:'单实例约束'}]" @update:model-value="editing.multiInstance=$event as CatalogEntry['multiInstance']" />
          </label>
          <div class="row2">
            <label><span>最小副本</span><input v-model.number="editing.minReplicas" type="number" min="0" class="field" /></label>
            <label><span>最大副本（0=自动）</span><input v-model.number="editing.maxReplicas" type="number" min="0" class="field" /></label>
          </div>
          <label><span>备注（改造原因等）</span><textarea v-model="editing.notes" class="field" rows="3"></textarea></label>
        </div>
        <div class="warn-note">允许多实例前，请确认会话共享、定时任务幂等、消息消费组及本地文件的兼容性。</div>
        <button class="btn primary" :disabled="saving || !editing.name" @click="save">{{ saving ? '保存中…' : '保存台账' }}</button>
      </template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.notes { max-width: 260px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.perm-note { font-size: 12px; padding: 10px 16px 14px; }
.form { display: flex; flex-direction: column; gap: 12px; }
.job-field { display:grid; gap:8px; font-size:13px; }.form label { display: flex; flex-direction: column; gap: 5px; font-size: 13px; }
.row2 { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.warn-note { color: var(--warn); background: var(--warn-weak); border-radius: 6px; padding: 10px 12px; font-size: 13px; margin: 14px 0; }
</style>
