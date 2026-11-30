import { ref } from 'vue'
import type { NodeDetail, NodeAssetEvent } from '../api/types'

export function useNodeDetail(api: {
  node: (name: string) => Promise<NodeDetail>
  assets: (name: string) => Promise<NodeAssetEvent[] | null>
}) {
  const name = ref(''), detail = ref<NodeDetail | null>(null)
  const assets = ref<NodeAssetEvent[]>([])
  const loading = ref(false), assetsLoading = ref(false)
  const error = ref(''), assetsError = ref('')
  let request = 0

  function close() {
    request++
    name.value = ''
    detail.value = null
    assets.value = []
    loading.value = assetsLoading.value = false
    error.value = assetsError.value = ''
  }

  async function open(node: string) {
    close()
    name.value = node
    const current = request
    loading.value = true
    try {
      const data = await api.node(node)
      if (current !== request) return
      if (!data) throw new Error('接口未返回节点信息')
      detail.value = { ...data, roles: data.roles ?? [], pods: data.pods ?? [] }
    } catch (e) {
      if (current === request) error.value = '节点详情加载失败：' + (e as Error).message
      return
    } finally {
      if (current === request) loading.value = false
    }
    assetsLoading.value = true
    try {
      const data = await api.assets(node)
      if (current === request) assets.value = data ?? []
    } catch (e) {
      if (current === request) assetsError.value = '操作历史加载失败：' + (e as Error).message
    } finally {
      if (current === request) assetsLoading.value = false
    }
  }

  return { name, detail, assets, loading, assetsLoading, error, assetsError, open, close }
}
