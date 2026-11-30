<script setup lang="ts">
import { computed } from 'vue'
import DetailDrawer from './DetailDrawer.vue'

const props = defineProps<{
  mode: 'loading' | 'error'
  label?: string
  drawer?: boolean
  message?: string
  retried?: boolean
}>()
defineEmits<{ retry: []; close: [] }>()

const errorText = computed(() =>
  props.retried
    ? '重试后仍未成功，可能平台刚发布了新版本，请刷新页面（当前页面参数会保留）'
    : props.message || '可能刚刚发布新版本或网络暂时中断，请重试或刷新页面。',
)

function reloadPage() {
  window.location.reload()
}
</script>

<template>
  <DetailDrawer
    v-if="drawer"
    open
    :title="mode === 'loading' ? `正在加载${label || '面板'}…` : `${label || '面板'}加载失败`"
    @close="$emit('close')"
  >
    <div v-if="mode === 'loading'" class="loading-block" role="status" :aria-label="`正在加载${label || '组件'}`">
      <div v-for="n in 4" :key="n" class="skeleton"></div>
    </div>
    <div v-else class="async-error" role="alert">
      <div class="inline-note error-note">
        <div>
          <strong>模块资源加载失败</strong>
          <p>{{ errorText }}</p>
        </div>
      </div>
      <div class="async-actions">
        <button v-if="retried" type="button" class="btn primary" @click="reloadPage">刷新页面</button>
        <button type="button" :class="['btn', { primary: !retried }]" @click="$emit('retry')">重试</button>
        <button v-if="!retried" type="button" class="btn" @click="reloadPage">刷新页面</button>
      </div>
    </div>
    <template v-if="mode === 'error'" #footer>
      <button type="button" class="btn" @click="$emit('close')">关闭</button>
    </template>
  </DetailDrawer>
  <div v-else-if="mode === 'loading'" class="panel loading-block" role="status" :aria-label="`正在加载${label || '组件'}`">
    <div v-for="n in 4" :key="n" class="skeleton"></div>
  </div>
  <div v-else class="panel empty-pad async-error" role="alert">
    <div class="inline-note error-note">
      <div>
        <strong>{{ label ? `${label}加载失败` : '模块资源加载失败' }}</strong>
        <p>{{ errorText }}</p>
      </div>
    </div>
    <div class="async-actions">
      <button v-if="retried" type="button" class="btn primary" @click="reloadPage">刷新页面</button>
      <button type="button" :class="['btn', { primary: !retried }]" @click="$emit('retry')">重试</button>
      <button v-if="!retried" type="button" class="btn" @click="reloadPage">刷新页面</button>
    </div>
  </div>
</template>

<style scoped>
.async-error { display: grid; gap: 14px; }
.async-error p { margin: 4px 0 0; font-size: 12px; line-height: 1.7; }
.async-actions { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
</style>
