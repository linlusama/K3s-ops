<script setup lang="ts">
import { computed,ref,onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { envApi, opsApi } from '../api/endpoints'
import { usePolling } from '../composables/usePolling'
import type { EnvRow, EnvPlanData } from '../api/types'
import { toast } from '../utils/toast'
import { useAuthStore } from '../stores/auth'
import EnvironmentCard from '../components/overview/EnvironmentCard.vue'
import ReadFailure from '../components/common/ReadFailure.vue'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import { useLatestResult } from '../composables/useLatestResult'
import EnvironmentInformationDrawer from '../components/common/EnvironmentInformationDrawer.vue'
import OpsIcon from '../components/common/OpsIcon.vue'
import EmptyState from '../components/common/EmptyState.vue'
import {registeredEnvironments} from '../utils/environmentDirectory'

const auth = useAuthStore()
const router = useRouter()
const envs = ref<EnvRow[]>([])
const businessEnvironments=computed(()=>registeredEnvironments(envs.value).filter(e=>e.kind==='business'))
const systemEnvironments=computed(()=>registeredEnvironments(envs.value).filter(e=>e.kind==='system'))
const independentCount=computed(()=>new Set(envs.value.filter(e=>e.kind==='unassigned').flatMap(e=>e.namespaces)).size)
const freezeBusy=ref('')
const loading=ref(true),readError=ref(''),readBusy=ref(false)
let loadVersion=0
const editing=ref<string|null>(null)
// 创建环境
const createOpen = ref(false)
const form = ref({ envId: '', name: '', namespace: '', owner: '' })
const {data:envPlan,loading:planning,run:reviewEnvironment}=useLatestResult<EnvPlanData>(()=>JSON.stringify([createOpen.value,form.value]))
const creating = ref(false)

async function fetchEnvs(silent=false) {
  const version=++loadVersion
  if(!silent)readBusy.value=true
  try {const environments=await envApi.list();if(version===loadVersion){envs.value=environments||[];readError.value=''}}
  catch(e){if(version===loadVersion)readError.value=(e as Error).message}
  finally{if(version===loadVersion){loading.value=false;readBusy.value=false}}
}
const load=()=>fetchEnvs(false)
void load()
usePolling(()=>fetchEnvs(true),{immediate:false})
onUnmounted(()=>loadVersion++)

function openCreate() {
  form.value = { envId: '', name: '', namespace: '', owner: '' }
  envPlan.value = null
  createOpen.value = true
}

async function genPlan() {
  if(planning.value||creating.value)return
  try {
    const payload={...form.value}
    await reviewEnvironment(()=>opsApi.envPlan(payload))
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

async function create() {
  if(!envPlan.value?.allowed||planning.value||creating.value)return
  creating.value = true
  try {
    const d = await opsApi.envCreate(form.value)
    toast(`环境创建任务已提交：${d.jobId}`, 'ok')
    createOpen.value = false
  } catch (e) {
    toast((e as Error).message, 'error')
  } finally {
    creating.value = false
  }
}

async function toggleFreeze(e: EnvRow) {
  if(freezeBusy.value)return
  freezeBusy.value=e.id
  try {
    if (e.state === 'frozen') {
      await opsApi.envUnfreeze(e.id)
      toast(`环境 ${e.name} 已解冻`, 'ok')
    } else {
      await opsApi.envFreeze(e.id)
      toast(`环境 ${e.name} 已冻结（只禁平台写入，不影响运行中服务）`, 'ok')
    }
    await load()
  } catch (err) {
    toast((err as Error).message, 'error')
  }finally{freezeBusy.value=''}
}
</script>

<template>
  <div class="page-container environment-page">
    <header class="page-heading"><div><div class="eyebrow">ENVIRONMENTS</div><h1>环境管理</h1><p>管理开发、测试等运行环境，以及各环境关联的命名空间。</p></div><div class="heading-actions"><router-link class="btn" to="/namespaces"><OpsIcon name="layers" :size="15"/>命名空间</router-link><button v-if="auth.can('env.write')" class="btn primary" @click="openCreate"><OpsIcon name="plus" :size="15"/>创建环境</button></div></header>
    <ReadFailure :message="readError" :busy="readBusy" :stale="envs.length>0" @retry="load"/>
    <div v-if="loading&&!envs.length" class="loading-block" role="status">正在读取环境…</div>
    <template v-else>
      <section aria-label="业务环境"><div class="section-heading"><h2>业务环境 <span>{{businessEnvironments.length}}</span></h2><small>按环境查看状态、负责人和资源概况</small></div>
        <div class="environment-grid"><article v-for="e in businessEnvironments" :key="e.id" class="env-cell"><EnvironmentCard :env="e"/><footer><button v-if="auth.can('env.write')" class="btn" :aria-label="`编辑 ${e.name} 信息`" @click="editing=e.id">编辑信息</button><button v-if="auth.can('env.write')" class="btn" :disabled="!!freezeBusy" @click="toggleFreeze(e)">{{freezeBusy===e.id?'处理中…':e.state==='frozen'?'解冻环境':'冻结环境'}}</button><button class="btn namespace-link" :aria-label="`查看 ${e.name} 的命名空间`" @click="router.push({path:'/namespaces',query:{environmentId:e.id}})">查看命名空间 <OpsIcon name="right" :size="13"/></button></footer></article></div>
        <EmptyState v-if="!businessEnvironments.length&&!readError" title="暂无业务环境" desc="创建环境后，在这里管理环境信息和关联的命名空间。"/>
      </section>
      <section v-if="systemEnvironments.length" class="system-section" aria-label="系统域"><div class="section-heading"><h2>系统域</h2><small>集群基础组件使用的运行环境</small></div><div class="environment-grid"><article v-for="e in systemEnvironments" :key="e.id" class="env-cell"><EnvironmentCard :env="e"/><footer><button v-if="auth.can('env.write')" class="btn" :aria-label="`编辑 ${e.name} 信息`" @click="editing=e.id">编辑信息</button><button class="btn namespace-link" :aria-label="`查看 ${e.name} 的命名空间`" @click="router.push({path:'/namespaces',query:{environmentId:e.id}})">查看命名空间 <OpsIcon name="right" :size="13"/></button></footer></article></div></section>
      <aside v-if="independentCount" class="independent-note"><OpsIcon name="layers" :size="18"/><div><strong>{{independentCount}} 个命名空间尚未归属环境</strong><p>可以在命名空间页查看详情、编辑信息或调整环境归属。</p></div><router-link class="btn" :to="{path:'/namespaces',query:{environmentId:'unassigned'}}">查看未归属命名空间<OpsIcon name="right" :size="13"/></router-link></aside>
    </template>
    <EnvironmentInformationDrawer v-if="editing" kind="environment" :id="editing" @close="editing=null" @saved="load"/>

    <!-- 创建环境 -->
    <DetailDrawer :open="createOpen" title="创建环境" subtitle="计划 → 审阅 → 执行（建命名空间 + 打标 + 登记映射）" @close="!creating && (createOpen = false)">
      <div class="form">
        <label><span>环境 ID（英文，如 staging）</span><input v-model="form.envId" class="field mono" placeholder="staging" @input="envPlan = null" /></label>
        <label><span>环境名称</span><input v-model="form.name" class="field" placeholder="预发环境" @input="envPlan = null" /></label>
        <label><span>初始命名空间</span><input v-model="form.namespace" class="field mono" placeholder="staging" @input="envPlan = null" /></label>
        <label><span>负责人</span><input v-model="form.owner" class="field" placeholder="运维组" /></label>
      </div>
      <button class="btn" :disabled="planning || creating || !form.envId || !form.name || !form.namespace" @click="genPlan">
        {{ planning ? '生成计划中…' : '生成创建计划' }}
      </button>
      <template v-if="envPlan">
        <div class="plan">
          <div v-if="envPlan.allowed">
            <div>✓ 将{{ envPlan.willCreateNamespace ? `创建命名空间 ${envPlan.namespace}` : `登记已存在的命名空间 ${envPlan.namespace}（不重建）` }}</div>
            <div class="text-2 mono plan-labels">{{ JSON.stringify(envPlan.labels) }}</div>
          </div>
          <div v-else>
            <div v-for="(b, i) in envPlan.blockers" :key="i" class="sev-danger">✕ {{ b }}</div>
          </div>
        </div>
        <button class="btn primary" :disabled="!envPlan.allowed || creating" @click="create">
          {{ creating ? '提交中…' : `确认创建环境 ${form.name}` }}
        </button>
      </template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.eyebrow{font-size:9px;font-weight:600;letter-spacing:2px;color:var(--text-2);margin-bottom:12px}.heading-actions{display:flex;align-items:center;gap:10px;flex-wrap:wrap}.section-heading{display:flex;align-items:center;justify-content:space-between;gap:14px;margin:0 0 17px}.section-heading h2{font-size:15px;font-weight:600;margin:0}.section-heading h2 span{font-size:12px;font-weight:400;margin-left:8px;color:var(--text-2)}.section-heading small{font-size:11px;color:var(--text-2)}.environment-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:18px}.env-cell{min-width:0;display:flex;flex-direction:column;gap:12px}.env-cell :deep(.env-card){flex:1}.env-cell footer{display:flex;gap:7px;flex-wrap:wrap}.env-cell footer .btn{font-size:11px;min-height:33px;padding:7px 10px}.namespace-link{margin-left:auto}.system-section{margin-top:34px;padding-top:28px;border-top:1px solid var(--border)}.independent-note{margin-top:32px;display:flex;align-items:center;gap:14px;padding:20px;border:1px solid var(--border);border-radius:12px;background:var(--panel)}.independent-note>svg{color:var(--text-2);flex-shrink:0}.independent-note>div{flex:1}.independent-note strong{font-size:13px;font-weight:550}.independent-note p{font-size:12px;color:var(--text-2);margin:7px 0 0;line-height:1.7}.independent-note .btn{font-size:12px}
.form{display:flex;flex-direction:column;gap:14px;margin-bottom:18px}.form label{display:flex;flex-direction:column;gap:7px;font-size:13px}.plan{border:1px solid var(--border);border-radius:9px;padding:15px;margin:16px 0;display:flex;flex-direction:column;gap:8px;font-size:13px}.plan-labels{font-size:11px;overflow-wrap:anywhere}
@media(max-width:1250px){.environment-grid{grid-template-columns:repeat(2,minmax(0,1fr))}}@media(max-width:750px){.environment-grid{grid-template-columns:1fr}.section-heading{align-items:flex-start;flex-direction:column;gap:7px}.independent-note{flex-wrap:wrap}.independent-note>.btn{margin-left:32px}.system-section{margin-top:27px}}
</style>
