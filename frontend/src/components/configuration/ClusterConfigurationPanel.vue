<script setup lang="ts">
import SearchField from '../common/SearchField.vue'
import OpsSelect from '../common/OpsSelect.vue'
import OpsIcon from '../common/OpsIcon.vue'
import { computed, ref, watch, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { resourceApi, envApi, opsApi } from '../../api/endpoints'
import { usePolling } from '../../composables/usePolling'
import { useScopeStore } from '../../stores/scope'
import type { CmRow, CmDetail, SecretRow, SecretDetail, NsRow, CMPreview } from '../../api/types'
import { fmtAge, fmtDateTime } from '../../utils/format'
import { toast } from '../../utils/toast'
import { copyText } from '../../utils/clipboard'
import { useAuthStore } from '../../stores/auth'
import DetailDrawer from '../common/DetailDrawer.vue'
import EmptyState from '../common/EmptyState.vue'
import ConfigurationTaskResult from './ConfigurationTaskResult.vue'
import { useLatestResult } from '../../composables/useLatestResult'
import { nextTick } from 'vue'

const props=defineProps<{kind:'configmap'|'secret'}>()
const tab=computed(()=>props.kind==='configmap'?'cm':'secret')
const auth = useAuthStore()
const route = useRoute(),router=useRouter()
const nss = ref<NsRow[]>([])
const ns = ref((route.query.ns as string) || 'test-b')
const scope = useScopeStore()
const query=ref(''),initialLoading=ref(true),loading=ref(false),loadError=ref(''),lastJobId=ref('')
let listRequest=0,detailRequest=0,alive=true,contextReady=false
const environmentNamespaces=new Map<string,string[]>()
async function initializeContext(){
 try{
  const [namespaces,environments]=await Promise.all([envApi.namespaces(),envApi.list()])
  if(!alive)return
  nss.value=namespaces||[]
  for(const e of environments)environmentNamespaces.set(e.id,e.namespaces)
  const explicit=typeof route.query.ns==='string'?route.query.ns:''
  const preferred=explicit||environmentNamespaces.get(scope.envId)?.[0]||'test-b'
  if(explicit&&!nss.value.some(n=>n.name===explicit)){loadError.value='该命名空间不存在或当前账号无权访问，请选择其他空间。';initialLoading.value=false;contextReady=true;return}
  contextReady=true
  const chosen=nss.value.find(n=>n.name===preferred)?.name||nss.value[0]?.name
  if(!chosen){loadError.value='当前账号没有可访问的命名空间。';initialLoading.value=false;return}
  if(ns.value===chosen)void load();else ns.value=chosen
 }catch(e){if(alive){loadError.value=(e as Error).message;initialLoading.value=false}}
}
watch(()=>scope.envId,id=>{const first=environmentNamespaces.get(id)?.find(n=>nss.value.some(row=>row.name===n));if(first)ns.value=first})
watch(()=>route.query.ns,value=>{if(typeof value==='string'&&nss.value.some(n=>n.name===value))ns.value=value})
onUnmounted(()=>{alive=false;listRequest++;detailRequest++;editGeneration++;clearTimeout(keyTimer);manual.value=undefined})
const cms = ref<CmRow[]>([])
const secrets = ref<SecretRow[]>([])
const cmDetail = ref<CmDetail | null>(null)
const secretDetail = ref<SecretDetail | null>(null)
// 按键复制明文：值只经过局部变量直达剪贴板，不进响应式状态；自动复制被浏览器拒绝时才放进只读输入框让用户手动 ⌘C / Ctrl+C。
const copiedKey = ref(''), copyingKey = ref(''), manual = ref<{ label: string; value: string } | undefined>(), manualField = ref<HTMLInputElement>()
let keyTimer: ReturnType<typeof setTimeout> | undefined
async function copySecretKey(key: string) {
  if (!secretDetail.value || copyingKey.value || !auth.can('secrets.reveal')) return
  copyingKey.value = key
  try {
    const result = await resourceApi.revealSecretKey(secretDetail.value.namespace, secretDetail.value.name, key, 'copy')
    // 去掉值末尾的换行（Secret 值常带存储时混入的 \n，粘到请求头或 .env 里会导致鉴权失败）
    const trimmed = result.encoding === 'utf-8' && /\r?\n$/.test(result.value), value = trimmed ? result.value.replace(/(?:\r?\n)+$/, '') : result.value
    try {
      await copyText(value)
      if (trimmed) toast(`复制 ${key}：已去掉值末尾的换行`, 'info')
      copiedKey.value = key; clearTimeout(keyTimer); keyTimer = setTimeout(() => { copiedKey.value = '' }, 1800)
    } catch (e) {
      manual.value = { label: `复制 ${key} 的值`, value }
      await nextTick(); manualField.value?.focus(); manualField.value?.select()
      toast(`${(e as Error).message}已放进下方输入框，请按 ⌘C / Ctrl+C 复制。`, 'error')
    }
  } catch (e) { toast((e as Error).message, 'error') } finally { copyingKey.value = '' }
}

// 编辑模式
const editOpen = ref(false)
const editNamespace = ref('')
const editName = ref('')
const editKeys = ref<{ key: string; value: string }[]>([])
const editReason = ref('')
const {data:editPreview,loading:editPreviewing,run:reviewConfig}=useLatestResult<CMPreview>(()=>JSON.stringify([editOpen.value,editNamespace.value,editName.value,editKeys.value]))
const editSubmitting = ref(false)
let editGeneration = 0, editStale = false

const filteredCms=computed(()=>cms.value.filter(c=>(c.name+' '+(c.keys||[]).join(' ')).toLowerCase().includes(query.value.trim().toLowerCase())))
const filteredSecrets=computed(()=>secrets.value.filter(s=>s.name.toLowerCase().includes(query.value.trim().toLowerCase())))
async function fetchConfigs(silent=false) {
 if(!contextReady||!nss.value.some(n=>n.name===ns.value))return
 const request=++listRequest,namespace=ns.value
 if(!silent)loading.value=true
 try{
  if(tab.value==='cm'){
   const rows=await resourceApi.configmaps(namespace)
   if(request===listRequest)cms.value=rows||[]
  }else{
   const rows=await resourceApi.secrets(namespace)
   if(request===listRequest)secrets.value=rows||[]
  }
  if(request===listRequest)loadError.value=''
 }catch(e){if(request===listRequest){loadError.value=(e as Error).message}}
 finally{if(request===listRequest){initialLoading.value=false;loading.value=false}}
}
const load=()=>fetchConfigs(false)
usePolling(()=>fetchConfigs(true), { immediate: false })
void initializeContext()
watch(ns,()=>{listRequest++;detailRequest++;editGeneration++;initialLoading.value=true;loadError.value='';cms.value=[];secrets.value=[];cmDetail.value=null;secretDetail.value=null;if(editSubmitting.value){editStale=true}else{editStale=false;editOpen.value=false;editPreview.value=null};query.value='';void router.replace({query:{...route.query,ns:ns.value}});void load()},{flush:'sync'})

async function openCm(name:string) {
 if(!auth.can('config.read'))return
 const request=++detailRequest,namespace=ns.value
 cmDetail.value=null
 try{const result=await resourceApi.configmap(namespace,name);if(request===detailRequest&&namespace===ns.value)cmDetail.value=result}
 catch(e){if(request===detailRequest)toast((e as Error).message,'error')}
}
async function openSecret(name:string) {
 if(!auth.can('secrets.read'))return
 const request=++detailRequest,namespace=ns.value
 secretDetail.value=null
 try{const result=await resourceApi.secret(namespace,name);if(request===detailRequest&&namespace===ns.value)secretDetail.value=result}
 catch(e){if(request===detailRequest)toast((e as Error).message,'error')}
}

function openEdit(cm: CmDetail) {
  editGeneration++
  editStale = false
  editNamespace.value = cm.namespace || ns.value
  editName.value = cm.name
  editKeys.value = Object.entries(cm.data).map(([key, value]) => ({ key, value }))
  editReason.value = ''
  editPreview.value = null
  editOpen.value = true
}

function addKey() {
  editKeys.value.push({ key: '', value: '' })
}
function removeKey(i: number) {
  editKeys.value.splice(i, 1)
}

function toData(): Record<string, string> | null {
  const out: Record<string, string> = Object.create(null)
  for (const k of editKeys.value) {
    const key = k.key.trim()
    if (!key) {toast('请填写键名，或删除空白键。','error');return null}
    if (key in out) {
      toast(`键名重复：${key}`, 'error')
      return null
    }
    out[key] = k.value
  }
  return out
}

async function preview() {
  if(editPreviewing.value||editSubmitting.value)return
  const data = toData()
  if (data == null) return
  try {
    const namespace=editNamespace.value,name=editName.value
    await reviewConfig(()=>opsApi.cmPreview(namespace,name,data))
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

async function submit() {
  const data = toData()
  if (data == null || !editReason.value.trim() || !editPreview.value?.allowed || editPreviewing.value || editSubmitting.value) return
  const generation = editGeneration, namespace = editNamespace.value, name = editName.value
  editStale = false
  editSubmitting.value = true
  try {
    const d = await opsApi.cmChange(namespace, name, data, editReason.value.trim())
    lastJobId.value = d.jobId
    if (generation !== editGeneration) {
      toast('配置任务已提交', 'ok')
      return
    }
    toast('配置任务已提交，执行结果会在当前页面更新。', 'ok')
    editOpen.value = false
    cmDetail.value=null
  } catch (e) {
    const msg = (e as Error).message
    if (generation !== editGeneration) toast(`命名空间已切换，本次变更未提交：${msg}`, 'error')
    else toast(msg, 'error')
  } finally {
    editSubmitting.value = false
    if (editStale) {
      editStale = false
      editOpen.value = false
      editPreview.value = null
    }
  }
}
</script>

<template>
  <div class="cluster-configuration">
    <ConfigurationTaskResult :job-id="lastJobId" @completed="load"/>
    <div class="bar">
      <OpsSelect v-model="ns" label="Kubernetes 命名空间" :options="nss.map(n=>({value:n.name,label:n.name}))" />
      <SearchField class="search-field" v-model="query" :label="tab==='cm'?'搜索集群配置':'搜索凭据'" :placeholder="tab==='cm'?'搜索名称或键名':'搜索凭据名称'"/>
      <span class="text-2 note">{{tab==='cm'?filteredCms.length:filteredSecrets.length}} 项</span>
      <button class="btn" :disabled="loading" @click="load">{{loading?'加载中…':'刷新列表'}}</button>
    </div>
    <div v-if="loadError" class="form-error" role="alert">{{loadError}} <button class="btn" :disabled="loading" @click="contextReady?load():initializeContext()">重试</button></div>
    <div v-if="initialLoading&&!cms.length&&!secrets.length" class="panel loading-block"><div class="skeleton"></div></div>
    <div v-else-if="(tab==='cm'?cms.length:secrets.length)||!loadError" class="panel">
      <template v-if="tab === 'cm'">
        <EmptyState v-if="filteredCms.length === 0" :title="query?'没有匹配的集群配置':'该命名空间暂无集群配置'" />
        <table v-else class="data">
          <thead><tr><th>名称</th><th>键</th><th class="num">数据量</th><th class="num">创建时间</th><th class="num">操作</th></tr></thead>
          <tbody>
            <tr v-for="c in filteredCms" :key="c.name" :class="{clickable:auth.can('config.read')}" @click="openCm(c.name)">
              <td class="mono"><button v-if="auth.can('config.read')" type="button" class="name-link mono" @click.stop="openCm(c.name)">{{ c.name }}</button><template v-else>{{ c.name }}</template></td>
              <td class="text-2 keys">{{ (c.keys||[]).join('、') }}</td>
              <td class="num">{{ (c.dataBytes / 1024).toFixed(1) }} Ki</td>
              <td class="num text-2">{{ fmtAge(c.createdAt) }}</td><td class="num"><button v-if="auth.can('config.read')" class="btn" @click.stop="openCm(c.name)">查看配置</button></td>
            </tr>
          </tbody>
        </table>
      </template>
      <template v-else>
        <EmptyState v-if="filteredSecrets.length === 0" :title="query?'没有匹配的凭据':'该命名空间暂无凭据'" />
        <table v-else class="data">
          <thead><tr><th>名称</th><th class="num">创建时间</th><th class="num">操作</th></tr></thead>
          <tbody>
            <tr v-for="s in filteredSecrets" :key="s.name" :class="{clickable:auth.can('secrets.read')}" @click="openSecret(s.name)">
              <td class="mono"><button v-if="auth.can('secrets.read')" type="button" class="name-link mono" @click.stop="openSecret(s.name)">{{ s.name }}</button><template v-else>{{ s.name }}</template></td>
              <td class="num text-2">{{ fmtAge(s.createdAt) }}</td><td class="num"><button v-if="auth.can('secrets.read')" class="btn" @click.stop="openSecret(s.name)">查看键名</button></td>
            </tr>
          </tbody>
        </table>
      </template>
    </div>

    <DetailDrawer :open="!!cmDetail" :title="cmDetail?.name ?? ''" :subtitle="`${ns} · ConfigMap`" wide @close="detailRequest++;cmDetail = null">
      <template v-if="cmDetail">
        <div v-for="(v, k) in cmDetail.data" :key="k" class="kv">
          <div class="k mono">{{ k }}</div>
          <pre class="v mono">{{ v }}</pre>
        </div>
        <button v-if="auth.can('config.write')" class="btn primary" style="margin-top: 6px" @click="openEdit(cmDetail)">编辑配置</button>
      </template>
    </DetailDrawer>

    <!-- 编辑抽屉 -->
    <DetailDrawer :open="editOpen" :title="`编辑 · ${editName}`" :subtitle="`${editNamespace} · ConfigMap 变更（走任务与审计）`" wide @close="!editSubmitting && (editOpen = false)">
      <template v-if="editOpen">
        <div class="edit-list">
          <div v-for="(k, i) in editKeys" :key="i" class="edit-row">
            <input v-model="k.key" class="field mono key" :aria-label="`配置键名 ${i + 1}`" placeholder="键" @change="editPreview = null" />
            <textarea v-model="k.value" class="field mono val" rows="3" :aria-label="k.key ? `配置 ${k.key} 的值` : `配置键值 ${i + 1}`" placeholder="值" @change="editPreview = null"></textarea>
            <button type="button" class="btn" @click="removeKey(i)" :aria-label="k.key ? `删除键 ${k.key}` : `删除第 ${i + 1} 项`" title="删除此键">✕</button>
          </div>
        </div>
        <button class="btn" @click="addKey">+ 新增键</button>
        <div class="field-row">
          <input v-model="editReason" class="field" aria-label="变更原因" placeholder="变更原因（必填，记入审计）" />
          <button class="btn" :disabled="editPreviewing" @click="preview">{{ editPreviewing ? '生成中…' : '差异预览' }}</button>
        </div>

        <template v-if="editPreview">
          <div class="diff">
            <div v-if="editPreview.allowed">
              <div v-if="editPreview.added?.length" class="diff-line add">+ 新增：{{ editPreview.added.join('、') }}</div>
              <div v-if="editPreview.changed?.length" class="diff-line chg">~ 修改：{{ editPreview.changed.join('、') }}</div>
              <div v-if="editPreview.removed?.length" class="diff-line del">− 删除：{{ editPreview.removed.join('、') }}（保存后这些键将被移除）</div>
            </div>
            <div v-else>
              <div v-for="(b, i) in editPreview.blockers" :key="i" class="diff-line del">✕ {{ b }}</div>
            </div>
            <div v-if="editPreview.affectedWorkloads?.length" class="diff-line info">影响：{{ editPreview.affectedWorkloads.join('、') }}</div>
            <div class="diff-line info">{{ editPreview.restartHint }}</div>
          </div>
          <button class="btn primary" :disabled="!editPreview.allowed || !editReason.trim() || editSubmitting" @click="submit">
            {{ editSubmitting ? '提交中…' : `确认发布变更（${(editPreview.added?.length ?? 0) + (editPreview.changed?.length ?? 0) + (editPreview.removed?.length ?? 0)} 处）` }}
          </button>
        </template>
      </template>
    </DetailDrawer>

    <DetailDrawer :open="!!secretDetail" :title="secretDetail?.name ?? ''" :subtitle="`${ns} · ${secretDetail?.type ?? ''}`" @close="detailRequest++;secretDetail = null">
      <template v-if="secretDetail">
        <div class="protected">
          <OpsIcon name="shield" :size="22"/>
          <div>
            <b>值受保护</b>
            <p class="text-2">平台不展示 Secret 值；有权限的账号可按键复制到剪贴板，每次复制都会记录审计。密钥修改请联系管理员，按现有变更流程处理。</p>
          </div>
        </div>
        <h4>键名（{{ secretDetail.keys.length }}）</h4>
        <div class="keys-list mono">
          <span v-for="k in secretDetail.keys" :key="k" class="key"><span class="key-name">{{ k }}</span><button v-if="auth.can('secrets.reveal')" class="btn" :disabled="copyingKey===k" :aria-label="'复制 '+k+' 的值'" @click="copySecretKey(k)"><OpsIcon :name="copiedKey===k?'check':'copy'" :size="12"/>{{ copiedKey===k?'已复制':copyingKey===k?'复制中':'复制' }}</button></span>
        </div>
        <div v-if="manual" class="manual-copy"><input ref="manualField" readonly spellcheck="false" :value="manual.value" :aria-label="manual.label" @focus="($event.target as HTMLInputElement).select()"/><button class="btn" @click="manual=undefined">关闭</button></div>
        <p v-if="secretDetail.keys.length&&!auth.can('secrets.reveal')" class="text-2 meta2">当前账号无权复制密钥明文；如需使用请联系管理员调整角色权限。</p>
        <div class="text-2 meta2">类型 {{ secretDetail.type }} · 创建 {{ fmtDateTime(secretDetail.createdAt) }}</div>
      </template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.name-link.mono { font-size: 12px; font-weight: 500; }
.bar { display: flex; align-items: center; gap: 12px; margin-bottom: 14px; flex-wrap: wrap; }
.title { font-size: 20px; margin: 0; }
.note { font-size: 12px; margin-left: auto; }
.keys { max-width: 640px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.kv { margin-bottom: 16px; }
.kv .k { font-size: 13px; font-weight: 500; margin-bottom: 6px; }
.kv .v {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 10px 12px;
  max-height: 300px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  margin: 0;
  font-size: 12px;
  line-height: 1.6;
}
.protected {
  display: flex;
  gap: 12px;
  background: var(--unknown-weak);
  border-radius: var(--radius);
  padding: 14px;
  margin-bottom: 16px;
}
.lock { font-size: 20px; }
.protected p { margin: 4px 0 0; font-size: 13px; }
h4 { margin: 14px 0 8px; font-size: 14px; }
.keys-list { display: flex; flex-wrap: wrap; gap: 6px; }
.keys-list .key { display: inline-flex; align-items: center; gap: 6px; padding: 2px 3px 2px 8px; }
.keys-list .key .btn { padding: 1px 6px; font-size: 11px; min-height: 0; }
.manual-copy { display: flex; gap: 8px; align-items: center; margin: 10px 0 0; }
.manual-copy input { flex: 1; min-width: 0; font-size: 12px; padding: 6px 8px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); color: var(--text-1); }
.key { background: var(--bg); border: 1px solid var(--border); border-radius: 4px; padding: 3px 8px; font-size: 12px; }
.meta2 { font-size: 12px; margin-top: 14px; }
.edit-list { display: flex; flex-direction: column; gap: 10px; margin-bottom: 10px; }
.edit-row { display: flex; gap: 8px; align-items: flex-start; }
.edit-row .key { width: 160px; flex-shrink: 0; }
.edit-row .val { flex: 1; resize: vertical; font-size: 12px; }
.field-row { display: flex; gap: 8px; margin: 14px 0; }
.diff { border: 1px solid var(--border); border-radius: 6px; padding: 12px; margin-bottom: 14px; display: flex; flex-direction: column; gap: 6px; }
.diff-line { font-size: 13px; }
.diff-line.add { color: var(--ok); }
.diff-line.chg { color: var(--warn); }
.diff-line.del { color: var(--danger); }
.diff-line.info { color: var(--text-2); font-size: 12px; }
@media(max-width:700px){.bar .search-field{flex:1;min-width:160px}.edit-row{flex-wrap:wrap}.edit-row .key{width:calc(100% - 46px)}.edit-row .val{order:3;flex-basis:100%}.field-row{flex-wrap:wrap}.keys{max-width:180px}}
</style>
