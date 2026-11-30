<script setup lang="ts">
import SearchField from '../common/SearchField.vue'
import OpsSelect from '../common/OpsSelect.vue'
// Nacos 配置浏览与发布（§5.3）：1.4.1 / 2.5.3 双实例，命名空间→配置列表→详情/编辑发布（任务化+回滚）。
import { computed, ref, watch, onMounted, nextTick, onUnmounted } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { nacosApi } from '../../api/endpoints'
import type { NacosInstanceInfo, NacosNamespace, NacosConfigItem, NacosConfigDetail } from '../../api/types'
import { usePolling } from '../../composables/usePolling'
import { toast } from '../../utils/toast'
import { useAuthStore } from '../../stores/auth'
import DetailDrawer from '../common/DetailDrawer.vue'
import EmptyState from '../common/EmptyState.vue'
import ListPager from '../common/ListPager.vue'
import ConfigurationTaskResult from './ConfigurationTaskResult.vue'
import {useScopeStore} from '../../stores/scope'

const auth = useAuthStore(),scope=useScopeStore()
const instancesLoading=ref(true),tenantsReady=ref(false),lastJobId=ref(''),reviewed=ref(''),acknowledged=ref(false)
const router = useRouter()
const route=useRoute()
let autoCreateOpened=false,queryTenantApplied=false

const instances = ref<NacosInstanceInfo[]>([])
const configured = ref(false)
const inst = ref('')
const tenants = ref<NacosNamespace[]>([])
const tenant = ref('')
const items = ref<NacosConfigItem[]>([])
const total = ref(0)
const loading = ref(false)
const filter = ref('')
const page=ref(1),loadError=ref('')
let tenantRequest=0,configRequest=0,detailRequest=0,alive=true
onUnmounted(()=>{alive=false;tenantRequest++;configRequest++;detailRequest++})

// 详情/编辑
const detail = ref<NacosConfigDetail | null>(null)
const editMode = ref(false)
const editContent = ref('')
const editReason = ref('')
const publishing = ref(false)
const newConfig=ref(false),newDataID=ref(''),newGroup=ref('DEFAULT_GROUP'),newType=ref('yaml')
function openCreate(){if(!tenantsReady.value||publishing.value)return;detailRequest++;newConfig.value=true;newDataID.value='';newGroup.value=route.query.instance===inst.value&&route.query.tenant===tenant.value&&typeof route.query.group==='string'?route.query.group:'DEFAULT_GROUP';newType.value='yaml';editContent.value='';editReason.value='';editMode.value=true;detail.value={dataId:'',group:newGroup.value,tenant:tenant.value,content:''}}

async function loadInstances() {
  try {
    const d = await nacosApi.instances()
    if(!alive)return
    loadError.value=''
    configured.value = d.configured
    instances.value = d.instances
    if (!inst.value && d.instances.length) inst.value = d.instances.find(i=>i.id===route.query.instance)?.id||d.instances.find(i=>i.id===(scope.envId==='dev'?'nacos-dev':'nacos2'))?.id||[...d.instances].sort((a,b)=>a.id.localeCompare(b.id))[0]!.id
  } catch (e) {loadError.value=(e as Error).message}
  finally{instancesLoading.value=false}
}

async function loadTenants() {
  if (!inst.value) return
  const request=++tenantRequest,instance=inst.value
  try {
    const rows=await nacosApi.namespaces(instance)
    if(request!==tenantRequest||instance!==inst.value)return
    // 追加 public（空 tenant）
    tenants.value = [...new Map([{ namespaceId: '', namespaceName: 'public(默认)' }, ...(rows||[])].map(t=>[t.namespaceId,t])).values()]
    // 默认选第一个真实命名空间（public 通常为空）
    if (!tenant.value) {
      const first = tenants.value.find(t=>t.namespaceId===scope.envId||t.namespaceId===(scope.envId==='test'?'test-b':scope.envId))||tenants.value.find((t) => t.namespaceId !== '')
      tenant.value = (!queryTenantApplied&&tenants.value.some(t=>t.namespaceId===route.query.tenant)?String(route.query.tenant):first?.namespaceId) ?? ''
      queryTenantApplied=true
    }
    tenantsReady.value=true
  } catch (e) {
    if(request===tenantRequest)loadError.value=(e as Error).message
  }
}

async function loadConfigs() {
  if (!inst.value||!tenantsReady.value) return
  const request=++configRequest,instance=inst.value,space=tenant.value,currentPage=page.value
  loading.value = true
  try {
    const d = await nacosApi.configs(instance,space,currentPage)
    if(request!==configRequest||instance!==inst.value||space!==tenant.value)return
    items.value = d.items||[]
    total.value = d.total
    loadError.value=''
  } catch (e) {
    if(request===configRequest)loadError.value=(e as Error).message
  } finally {
    if(request===configRequest)loading.value = false
  }
}

usePolling(loadConfigs, { immediate: false })
onMounted(loadInstances)

watch(inst, async () => {
  loading.value=false;loadError.value='';tenantsReady.value=false;tenantRequest++;configRequest++;detailRequest++;detail.value=null;tenants.value=[];total.value=0;page.value=1
  const instance=inst.value
  tenant.value = ''
  items.value = []
  await loadTenants()
  if(alive&&instance===inst.value&&tenantsReady.value){void loadConfigs();if(route.query.create==='1'&&!autoCreateOpened&&auth.can('nacos.write')){autoCreateOpened=true;await nextTick();if(instance===inst.value)openCreate()}syncContextQuery()}
})
watch(tenant, () => {detailRequest++;detail.value=null;items.value=[];total.value=0;page.value=1;if(tenantsReady.value)syncContextQuery();void loadConfigs()},{flush:'sync'})
watch(()=>scope.envId,()=>{const target=instances.value.find(i=>i.id===(scope.envId==='dev'?'nacos-dev':'nacos2'));if(target)inst.value=target.id})
watch(page,()=>void loadConfigs())

function syncContextQuery(){
 const group=route.query.instance===inst.value&&route.query.tenant===tenant.value?route.query.group:undefined
 void router.replace({query:{...route.query,instance:inst.value,tenant:tenant.value,group,create:undefined}})
}
async function reload(){if(!instances.value.length)return loadInstances();if(!tenantsReady.value)await loadTenants();return loadConfigs()}
const filtered = () => {
  const f = filter.value.trim().toLowerCase()
  if (!f) return items.value
  return items.value.filter((i) => i.dataId.toLowerCase().includes(f) || i.group.toLowerCase().includes(f))
}

async function openConfig(item: NacosConfigItem) {
 newConfig.value=false
 if(!auth.can('nacos.read'))return
  const request=++detailRequest,instance=inst.value,space=tenant.value
  detail.value = null
  editMode.value = false
  try {
    const result=await nacosApi.config(instance,space,item.group,item.dataId)
    if(request===detailRequest)detail.value=result
  } catch (e) {
    if(request===detailRequest)toast((e as Error).message, 'error')
  }
}

function startEdit() {
  if (!detail.value) return
  editContent.value = detail.value.content
  editReason.value = ''
  editMode.value = true
}

async function publish() {
  if (!detail.value || !editReason.value.trim() || publishing.value) return
  if(newConfig.value&&(!newDataID.value.trim()||!newGroup.value.trim()||!editContent.value.trim())){toast('请填写 Data ID、Group 和配置内容','error');return}
  const item=detail.value, instance=inst.value, space=tenant.value, request=detailRequest, creating=newConfig.value, targetDataID=newConfig.value?newDataID.value.trim():detail.value.dataId, targetGroup=newConfig.value?newGroup.value.trim():detail.value.group
  if(reviewed.value!==reviewKey.value||!acknowledged.value)return
  publishing.value = true
  try {
    const d = await nacosApi.publish({
      inst: instance, tenant: space, group: targetGroup,
      dataId: targetDataID, content: editContent.value, reason: editReason.value.trim(),create:creating,type:creating?newType.value:undefined,
    })
    lastJobId.value=d.jobId
    toast('配置任务已提交，执行结果会在当前页面更新。', 'ok')
    if(request===detailRequest&&detail.value===item){detail.value=null;editMode.value=false;newConfig.value=false}
  } catch (e) {
    toast((e as Error).message, 'error')
  } finally {
    publishing.value = false
  }
}
const reviewKey=computed(()=>JSON.stringify([inst.value,tenant.value,newConfig.value,detail.value?.dataId,detail.value?.group,newDataID.value,newGroup.value,newType.value,editContent.value,editReason.value]))
watch(reviewKey,()=>{reviewed.value='';acknowledged.value=false},{flush:'sync'})
const contentBytes=(value:string)=>new TextEncoder().encode(value).length
function review(){
 if(!detail.value||!editReason.value.trim()||!editContent.value.trim()){toast('请填写配置内容和发布原因','error');return}
 if(newConfig.value&&(!newDataID.value.trim()||!newGroup.value.trim())){toast('请填写 Data ID 和 Group','error');return}
 if(!newConfig.value&&editContent.value===detail.value.content){toast('配置内容没有变化','error');return}
 reviewed.value=reviewKey.value;acknowledged.value=false
}
</script>

<template>
  <div class="nacos-configuration">
    <div class="bar">
      <OpsSelect v-model="inst" label="Nacos 实例" :options="instances.map(i=>({value:i.id,label:(i.id==='nacos-dev'?'开发环境 · ':i.id==='nacos2'?'测试环境 · ':'测试兼容 · ')+'Nacos '+i.version,description:i.id}))" />
      <OpsSelect v-model="tenant" label="Nacos 配置空间" :options="tenants.map(t=>({value:t.namespaceId,label:t.namespaceName}))" />
      <SearchField v-model="filter" label="筛选当前页业务配置" placeholder="当前页：Data ID / Group" style="width: 220px"/>
      <a v-if="instances.find((i) => i.id === inst)" :href="instances.find((i) => i.id === inst)!.console || instances.find((i) => i.id === inst)!.url + '/index.html'" target="_blank" class="btn console-link" rel="noopener noreferrer">打开控制台 ↗</a>
      <span class="text-2 note">共 {{ total }} 条配置</span><button v-if="configured&&auth.can('nacos.write')" class="btn primary" :disabled="!tenantsReady||publishing" @click="openCreate">新建配置</button>
    </div>

    <ConfigurationTaskResult :job-id="lastJobId" @completed="loadConfigs"/>
    <div v-if="instancesLoading" class="panel loading-block"><div class="skeleton"></div></div>
    <p v-if="loadError" class="form-error" role="alert">{{loadError}} <button class="btn" @click="reload">重试</button></p>
    <div v-if="!instancesLoading&&!loadError&&!configured" class="panel" style="padding: 20px; color: var(--text-2)">
      暂未连接 Nacos。请在平台设置中核对配置中心连接。
    </div>
    <div v-else-if="configured" class="panel">
      <EmptyState v-if="!loading && !loadError && filtered().length === 0" :title="filter?'当前页没有匹配的配置':'该命名空间下没有配置'" />
      <table v-else class="data">
        <thead><tr><th>Data ID</th><th>Group</th><th>类型</th><th class="num">操作</th></tr></thead>
        <tbody>
          <tr v-if="loading"><td colspan="4"><div class="skeleton" style="width: 40%"></div></td></tr>
          <tr v-for="it in filtered()" :key="it.group + '/' + it.dataId" :class="{clickable:auth.can('nacos.read')}" @click="openConfig(it)">
            <td class="mono">{{ it.dataId }}</td>
            <td class="mono text-2">{{ it.group }}</td>
            <td class="text-2">{{ it.type || '—' }}</td>
            <td class="num"><button v-if="auth.can('nacos.read')" class="btn" @click.stop="openConfig(it)">查看配置</button></td>
          </tr>
        </tbody>
      </table>
    </div>
    <ListPager v-model:page="page" :total="total" :size="100" />

    <DetailDrawer :open="!!detail" :title="newConfig?'新建 Nacos 配置':detail?.dataId ?? ''" :subtitle="detail ? `Nacos ${instances.find((i) => i.id === inst)?.version} · ${detail.tenant || 'public'} · ${detail.group}` : ''" wide @close="detailRequest++; detail = null; editMode = false">
      <template v-if="detail">
        <template v-if="!editMode">
          <pre class="content mono">{{ detail.content }}</pre>
          <button v-if="auth.can('nacos.write')" class="btn primary" @click="startEdit">编辑并发布</button>
        </template>
        <template v-else>
          <div v-if="newConfig" class="new-config-fields"><label>Data ID<input v-model.trim="newDataID" class="field mono" aria-label="新配置 Data ID" placeholder="例如 report-api.yaml"></label><label>Group<input v-model.trim="newGroup" class="field mono" aria-label="新配置 Group" placeholder="例如 SAMPLE_SHOP_GROUP"></label><OpsSelect v-model="newType" label="新配置类型" :options="[{value:'yaml',label:'YAML'},{value:'properties',label:'Properties'},{value:'json',label:'JSON'}]"/></div><textarea v-model="editContent" aria-label="Nacos 配置内容" class="field mono editor" rows="18"></textarea>
          <div class="edit-bar">
            <input v-model="editReason" class="field" aria-label="配置发布原因" placeholder="发布原因（必填，记入审计）" style="flex:1" :disabled="publishing"/>
            <button class="btn" :disabled="publishing" @click="newConfig?detail=null:editMode=false">取消编辑</button>
            <button class="btn primary" :disabled="publishing||!editReason.trim()||!editContent.trim()" @click="review">核对发布</button>
          </div>
          <div v-if="reviewed" class="publish-review">
            <h3>核对本次配置发布</h3>
            <dl><div><dt>目标实例</dt><dd>{{inst}} · {{tenant||'public'}}</dd></div><div><dt>配置分组</dt><dd class="mono">{{newConfig?newGroup:detail.group}}</dd></div><div><dt>配置名称</dt><dd class="mono">{{newConfig?newDataID:detail.dataId}}</dd></div><div><dt>内容大小</dt><dd>{{contentBytes(detail.content)}} → {{contentBytes(editContent)}} 字节</dd></div></dl>
            <p>发布后将通知订阅应用；是否热加载取决于应用实现。发布前的内容会保存到变更任务，可从任务中回滚。</p>
            <label class="review-ack"><input v-model="acknowledged" type="checkbox" :disabled="publishing"/>我已核对实例、配置空间与配置内容</label>
            <button class="btn primary" :disabled="publishing||!acknowledged" @click="publish">{{publishing?'提交中…':newConfig?'确认创建配置':'确认发布配置'}}</button>
          </div>
        </template>
      </template>
    </DetailDrawer>
  </div>
</template>

<style scoped>
.new-config-fields{display:grid;grid-template-columns:1fr 1fr 130px;gap:14px;align-items:end;margin-bottom:18px}.new-config-fields label{font-size:12px;display:grid;gap:8px}@media(max-width:700px){.new-config-fields{grid-template-columns:1fr}}

.bar { display: flex; align-items: center; gap: 12px; margin-bottom: 14px; flex-wrap: wrap; }
.title { font-size: 20px; margin: 0; }
.note { font-size: 12px; margin-left: auto; }
.console-link { font-size: 12px; text-decoration: none; }
.console-link:hover { color: var(--primary); }
.content { background: var(--bg); border: 1px solid var(--border); border-radius: 6px; padding: 12px; font-size: 12px; max-height: 420px; overflow: auto; white-space: pre-wrap; word-break: break-all; }
.editor { width: 100%; resize: vertical; font-size: 12px; line-height: 1.6; }
.edit-bar { display: flex; gap: 8px; margin-top: 10px; }
.publish-review{border:1px solid var(--border);border-radius:12px;padding:20px;margin-top:22px;background:var(--side)}.publish-review h3{font-size:15px;margin:0 0 16px}.publish-review dl{margin:0;display:grid;gap:12px}.publish-review dl>div{display:grid;grid-template-columns:85px minmax(0,1fr);gap:10px;font-size:13px}.publish-review dt{color:var(--text-2)}.publish-review dd{margin:0;overflow-wrap:anywhere}.publish-review p{color:var(--text-2);font-size:12px;line-height:1.8;margin:18px 0}.review-ack{display:flex;gap:9px;align-items:center;font-size:12px;margin-bottom:18px}@media(max-width:700px){.edit-bar{flex-wrap:wrap}.edit-bar input{min-width:100%}.publish-review{padding:16px}.bar .note{margin-left:0}}
</style>
