import { defineStore } from 'pinia'
import { ref } from 'vue'

/**
 * 顶部范围选择器（设计文档 §3.1/§3.3）：全局 / 某环境。
 * 切换只改变列表过滤与聚合，不改变节点等集群级资源的归属。
 */
export const useScopeStore = defineStore('scope', () => {
  const businessId=ref('')
  function setBusiness(id:string){businessId.value=id}
  const envId = ref<string>('') // 空=全局
  function set(id: string) {
    envId.value = id
  }
  return { envId, set, businessId, setBusiness }
})
