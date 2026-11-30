/** 全局 Toast 触发器（Toast.vue 监听渲染） */
export function toast(text: string, kind: 'ok' | 'error' | 'info' = 'info') {
  window.dispatchEvent(new CustomEvent('toast', { detail: { kind, text } }))
}
