<script setup lang="ts">
import { onUnmounted, ref } from 'vue'

/** 全局 Toast：操作反馈（成功/失败）。用法：window.dispatchEvent(new CustomEvent('toast', {detail:{...}})) */
interface ToastItem {
  id: number
  kind: 'ok' | 'error' | 'info'
  text: string
}

const items = ref<ToastItem[]>([])
const timers = new Map<number, ReturnType<typeof setTimeout>>()
let seq = 0

function dismiss(id: number) {
  const timer = timers.get(id)
  if (timer) {
    clearTimeout(timer)
    timers.delete(id)
  }
  items.value = items.value.filter((i) => i.id !== id)
}

function onToast(e: Event) {
  const d = (e as CustomEvent).detail as { kind?: string; text: string }
  const kind: ToastItem['kind'] = d.kind === 'error' || d.kind === 'ok' || d.kind === 'info' ? d.kind : 'info'
  const item: ToastItem = { id: ++seq, kind, text: d.text }
  items.value.push(item)
  const timer = setTimeout(() => dismiss(item.id), kind === 'error' ? 6000 : 3000)
  timers.set(item.id, timer)
}

window.addEventListener('toast', onToast)
onUnmounted(() => {
  window.removeEventListener('toast', onToast)
  for (const timer of timers.values()) clearTimeout(timer)
  timers.clear()
})
</script>

<template>
  <teleport to="body">
    <div class="toasts">
      <transition-group name="fade">
        <div
          v-for="t in items"
          :key="t.id"
          class="toast"
          :class="t.kind"
          :role="t.kind === 'error' ? 'alert' : 'status'"
          :aria-live="t.kind === 'error' ? 'assertive' : 'polite'"
        >
          <span class="toast-icon" aria-hidden="true">{{ t.kind === 'error' ? '✕' : t.kind === 'ok' ? '✓' : 'ⓘ' }}</span>
          <span class="toast-text">{{ t.text }}</span>
          <button type="button" class="toast-close" aria-label="关闭通知" @click="dismiss(t.id)">✕</button>
        </div>
      </transition-group>
    </div>
  </teleport>
</template>

<style scoped>
.toasts {
  position: fixed;
  top: 60px;
  right: 20px;
  z-index: 300;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 8px;
  max-width: calc(100vw - 40px);
  pointer-events: none;
}
.toast {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 9px 12px 9px 14px;
  border-radius: 8px;
  font-size: 13px;
  line-height: 1.5;
  box-shadow: var(--floating-shadow);
  max-width: min(420px, 100%);
  pointer-events: auto;
}
.toast-icon { flex-shrink: 0; }
.toast-text { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.toast-close {
  flex-shrink: 0;
  border: 0;
  background: transparent;
  color: inherit;
  opacity: .8;
  padding: 0 3px;
  line-height: 1.4;
  font-size: 12px;
  border-radius: 4px;
}
.toast-close:hover { opacity: 1; }
.toast-close:focus-visible { outline: 2px solid currentColor; outline-offset: 2px; opacity: 1; }
.toast.ok { background: var(--ok); color: var(--on-ok); }
.toast.error { background: var(--danger); color: var(--on-danger); }
.toast.info { background: var(--primary); color: var(--on-primary); }
@media (max-width: 600px) {
  .toasts { top: 12px; left: 16px; right: 16px; max-width: none; align-items: stretch; }
  .toast { max-width: 100%; }
}
</style>
