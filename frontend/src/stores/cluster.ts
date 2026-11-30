import { defineStore } from 'pinia'
import { ref } from 'vue'
import { clusterApi } from '../api/endpoints'
import { api } from '../api/http'
import type { ClusterBrief, OverviewData } from '../api/types'

/**
 * 集群状态缓存：错误时保留上次成功数据并标记本地过期（设计文档 §7.1）。
 */
export const useClusterStore = defineStore('cluster', () => {
  const cluster = ref<ClusterBrief | null>(null)
  const overview = ref<OverviewData | null>(null)
  const lastSuccessAt = ref<string>('')
  const localStale = ref(false) // 前端请求失败标记（区别于后端 meta.stale）

  let generation=0
  function reset(){generation++;cluster.value=null;overview.value=null;lastSuccessAt.value="";localStale.value=false}
  async function loadCluster() {
    const version=generation
    try {
      const list = await clusterApi.list()
      if(version!==generation)return
      cluster.value = list[0] ?? null
      localStale.value = false
    } catch {
      if(version===generation)localStale.value = true
    }
  }

  async function loadOverview() {
    const version=generation
    try {
      const env = await api<OverviewData>('/api/v1/clusters/k3s-main/overview')
      if(version!==generation)return
      overview.value = env.data
      lastSuccessAt.value = env.meta.servedAt
      localStale.value = false
    } catch {
      if(version===generation)localStale.value = true // 保留旧 overview
    }
  }

  return { reset, cluster, overview, lastSuccessAt, localStale, loadCluster, loadOverview }
})
