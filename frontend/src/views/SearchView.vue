<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { searchApi } from '../api/endpoints'
import type { SearchData,SearchHit } from '../api/types'
import EmptyState from '../components/common/EmptyState.vue'
import { useLatestResult } from '../composables/useLatestResult'
import {useScopeStore} from '../stores/scope'

const route = useRoute()
const router = useRouter()
const scope=useScopeStore()
const q = ref((route.query.q as string) || '')
const {data,loading,run}=useLatestResult<SearchData>(()=>q.value.trim())
const results=computed(()=>data.value?.results||[]),total=computed(()=>data.value?.total||0),error=ref('')

async function search() {
  error.value=''
  if (q.value.trim().length < 2) return
  try {
    const term=q.value.trim()
    await run(()=>searchApi.query(term))
  } catch (e) {
    error.value=(e as Error).message
  }
}
function submitSearch(){const term=q.value.trim();if(route.query.q===term)void search();else void router.push({query:{q:term}})}
function openResult(result:SearchHit){if(result.target){scope.set('');scope.setBusiness('');void router.push(result.target)}}
watch(
  () => route.query.q,
  (v) => {
    q.value = (v as string) || ''
    void search()
  },
  { immediate: true },
)

const kindName: Record<string, string> = {
  node: '节点',
  deployment: 'Deployment',
  statefulset: 'StatefulSet',
  pod: 'Pod',
  service: 'Service',
  ingress: 'Ingress',
  pvc: 'PVC',
  image: '镜像',
}
</script>

<template>
  <div class="page-container">
    <header class="page-heading">
      <div>
        <h1>全局搜索</h1>
        <p>在有权限的全部名称空间中搜索。支持端口（如 30888）、IP:端口、完整访问地址，以及「名称空间 端口」组合查询。</p>
      </div>
    </header>
    <div class="control-bar">
      <SearchField v-model="q" style="flex: 1; max-width: 540px" placeholder="服务、Pod、NodePort 端口或访问地址" @update:model-value="error=''" submit :minlength="2" :busy="loading" @search="submitSearch" label="搜索集群资源"/>
    </div>

    <p v-if="q.trim().length<2" class="text-2">请输入至少 2 个字符。</p>
    <p v-if="error" class="form-error" role="alert">{{error}} <button class="btn" @click="search">重试</button></p>
    <EmptyState v-if="!loading && !error && data && total === 0" :title="`没有匹配「${q}」的结果`" desc="可尝试仅输入 NodePort 端口或更短的服务名。支持 Service / 容器端口、IP、域名、镜像和 PVC；结果仅包含当前账号有权限的资源。" />
    <div class="panel">
      <table class="data search-results">
        <thead><tr><th>类型</th><th>名称</th><th>命名空间</th><th>IP / 端口 / 匹配信息</th><th></th></tr></thead>
        <tbody>
          <tr v-for="(r, i) in results" :key="i" class="clickable" @click="openResult(r)">
            <td><span class="badge" style="background: var(--primary-weak)">{{ kindName[r.kind] ?? r.kind }}</span></td>
            <td class="mono"><button v-if="r.target" type="button" class="result-name" @click.stop="openResult(r)">{{r.name}}</button><template v-else>{{r.name}}</template></td>
            <td class="mono text-2">{{ r.namespace || '—' }}</td>
            <td class="text-2 result-description">{{ r.subtitle || '—' }}</td>
            <td class="text-2">→</td>
          </tr>
        </tbody>
      </table>
      <div v-if="loading" style="padding: 16px"><div class="skeleton" style="width: 60%"></div></div>
    </div>
  </div>
</template>

<style scoped>
.control-bar { display: flex; align-items: center; gap: 12px; margin-bottom: 18px; flex-wrap: wrap; }
.result-name{border:0;background:transparent;padding:3px 0;color:var(--text-1);font:inherit;text-align:left;cursor:pointer}.result-name:hover{text-decoration:underline}.result-name:focus-visible{outline:2px solid var(--primary);outline-offset:4px;border-radius:3px}.result-description{min-width:220px;max-width:620px;white-space:normal;line-height:1.8;overflow-wrap:anywhere}
@media(max-width:650px){.search-results,.search-results tbody{display:block}.search-results thead{display:none}.search-results tr{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:8px 12px;padding:16px;border-bottom:1px solid var(--border)}.search-results tr:last-child{border-bottom:0}.search-results td{padding:0;border:0}.search-results td:nth-child(1){grid-column:2;grid-row:1}.search-results td:nth-child(2){grid-column:1;grid-row:1}.search-results td:nth-child(3){grid-column:1/-1;grid-row:2}.search-results td:nth-child(3)::before{content:'名称空间：'}.search-results td:nth-child(4){grid-column:1/-1;grid-row:3;min-width:0;max-width:none}.search-results td:nth-child(5){display:none}.result-name{overflow-wrap:anywhere}}
</style>
