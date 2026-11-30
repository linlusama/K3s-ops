import { watch, onUnmounted } from 'vue'
import { usePollStore } from '../stores/poll'

/**
 * 页面级轮询：跟随全局 interval/暂停状态；
 * 页面隐藏（document.hidden）自动停表，恢复可见立即触发一次。
 */
export function usePolling(fn: () => unknown | Promise<unknown>, opts: { immediate?: boolean } = {}) {
  const poll = usePollStore()
  let timer: ReturnType<typeof setInterval> | null = null

  function run() {
    try {
      void Promise.resolve(fn()).catch(()=>{/* 页面自行展示错误，避免未处理的异步异常 */})
    } catch {
      /* 轮询函数自身处理错误 */
    }
  }

  function start() {
    stop()
    if (!poll.enabled || document.hidden) return
    timer = setInterval(run, poll.intervalMs)
  }
  function stop() {
    if (timer) clearInterval(timer)
    timer = null
  }

  function onVisibility() {
    if (document.hidden) {
      stop()
    } else if (poll.enabled) {
      run()
      start()
    }
  }

  watch(
    () => [poll.enabled, poll.intervalMs] as const,
    () => start(),
    { immediate: false },
  )
  document.addEventListener('visibilitychange', onVisibility)

  if (opts.immediate !== false) run()
  start()

  onUnmounted(() => {
    stop()
    document.removeEventListener('visibilitychange', onVisibility)
  })
}
