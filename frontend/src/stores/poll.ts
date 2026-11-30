import { defineStore } from 'pinia'
import { ref, computed } from 'vue'

/**
 * 全局刷新控制：默认 15s，可切 30s / 暂停（设计文档 §3.3）。
 * document.hidden 时各 usePolling 自行停表。
 */
export const usePollStore = defineStore('poll', () => {
  const intervalMs = ref(15000)
  const paused = ref(false)
  const enabled = computed(() => !paused.value && intervalMs.value > 0)

  function set(ms: number) {
    intervalMs.value = ms
    paused.value = ms <= 0
  }
  function togglePause() {
    paused.value = !paused.value
  }

  return { intervalMs, paused, enabled, set, togglePause }
})
