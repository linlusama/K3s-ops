import { defineAsyncComponent, defineComponent, h, ref, type Component } from 'vue'
import AsyncChunkFallback from '../components/common/AsyncChunkFallback.vue'

interface LazyOptions {
  label?: string
  drawer?: boolean
}

/** 懒加载非首屏组件，并在分包拉取失败时提供可见错误与重试/刷新入口。 */
export function lazyComponent<T extends Component>(
  loader: () => Promise<T | { default: T }>,
  options: LazyOptions = {},
): T {
  return defineComponent({
    name: 'LazyComponentHost',
    inheritAttrs: false,
    setup(_, { attrs, slots, expose }) {
      const attempt = ref(0)
      const lastError = ref('')
      const inner = ref<Record<string, unknown> | null>(null)
      let loadToken = 0

      const close = () => {
        if (typeof attrs.onClose === 'function') (attrs.onClose as () => void)()
      }

      const Inner = defineAsyncComponent({
        loader: async () => {
          const token = ++loadToken
          try {
            return await loader()
          } catch (e) {
            if (token === loadToken) lastError.value = (e as Error)?.message || ''
            throw e
          }
        },
        delay: 150,
        timeout: 30000,
        loadingComponent: () =>
          h(AsyncChunkFallback, {
            mode: 'loading',
            label: options.label,
            drawer: options.drawer,
            onClose: close,
          }),
        errorComponent: (errorProps: { error?: unknown }) => {
          const err = errorProps?.error
          const rawMessage = lastError.value || (err instanceof Error ? err.message : '')
          const cssPreloadFailed = rawMessage.startsWith('Unable to preload CSS for')
          const timedOut = err instanceof Error && /timed out/i.test(err.message)
          return h(AsyncChunkFallback, {
            mode: 'error',
            label: options.label,
            drawer: options.drawer,
            message: timedOut
              ? '加载超时，请重试或刷新页面'
              : cssPreloadFailed
                ? '样式文件加载失败，重试会刷新页面，当前页面参数会保留'
                : rawMessage,
            retried: attempt.value >= 1,
            onRetry: () => {
              if (cssPreloadFailed) {
                window.location.reload()
                return
              }
              lastError.value = ''
              attempt.value++
            },
            onClose: close,
          })
        },
      })

      expose({
        location: (...args: unknown[]) => {
          const fn = inner.value?.location
          return typeof fn === 'function' ? fn(...args) : undefined
        },
      })

      return () => h(Inner, { ...attrs, key: attempt.value, ref: inner }, slots)
    },
  }) as unknown as T
}
